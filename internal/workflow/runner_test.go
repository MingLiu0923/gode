package workflow

import (
	"context"
	"strings"
	"sync"
	"testing"

	"gode/internal/ai"
	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/gotools"
)

type fakeWorkflowSvc struct {
	engine.Service
	mu            sync.Mutex
	status        *git.StatusSnapshot
	createdBranch string
	createdWT     string
	stashed       bool
	testCalls     int
	failFirstTest bool
}

func (f *fakeWorkflowSvc) ListWorkspaceRoots(context.Context) ([]engine.WorkspaceRoot, error) {
	return []engine.WorkspaceRoot{{Name: "repo", Dir: "/tmp/repo"}}, nil
}

func (f *fakeWorkflowSvc) GitStatus(context.Context, string) (*git.StatusSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != nil {
		return f.status, nil
	}
	return &git.StatusSnapshot{IsRepo: true, Branch: "main"}, nil
}

func (f *fakeWorkflowSvc) GitCreateBranch(_ context.Context, name, _ string, _ bool, _ string) error {
	f.mu.Lock()
	f.createdBranch = name
	f.mu.Unlock()
	return nil
}

func (f *fakeWorkflowSvc) GitCreateWorktree(_ context.Context, opts git.CreateWorktreeOptions, _ string) (string, error) {
	f.mu.Lock()
	f.createdBranch = opts.Branch
	f.createdWT = opts.DirPath
	f.mu.Unlock()
	return opts.DirPath, nil
}

func (f *fakeWorkflowSvc) GitPushBranch(context.Context, string, string) error { return nil }

func (f *fakeWorkflowSvc) GitStashSave(context.Context, string, bool, string) error {
	f.mu.Lock()
	f.stashed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeWorkflowSvc) RunGoCheck(context.Context, string, string, string) (*engine.GoCheckResult, error) {
	return &engine.GoCheckResult{OK: true}, nil
}

func (f *fakeWorkflowSvc) RunTests(context.Context, gotools.TestRequest) (*gotools.TestReport, error) {
	f.mu.Lock()
	f.testCalls++
	call := f.testCalls
	failFirst := f.failFirstTest
	f.mu.Unlock()
	if failFirst && call == 1 {
		return &gotools.TestReport{
			Failed: 1,
			Cases:  []gotools.TestCaseResult{{Name: "TestRefund", Package: "gode/internal/order", Status: "fail", Output: "want 200 got 500"}},
		}, nil
	}
	return &gotools.TestReport{Passed: 5}, nil
}

func TestSuggestBranchName(t *testing.T) {
	got := SuggestBranchName("PROJ-123", "PROJ-123 Fix Refund Idempotency Check!")
	if got != "feat/PROJ-123-fix-refund-idempotency-check" {
		t.Fatalf("unexpected branch name: %q", got)
	}
	got2 := SuggestBranchName("YAAS-42", "中文标题")
	if got2 != "feat/YAAS-42" {
		t.Fatalf("unexpected non-ascii branch name: %q", got2)
	}
}

func TestRunnerDefaultBranchAndAutoFixLoop(t *testing.T) {
	svc := &fakeWorkflowSvc{failFirstTest: true}
	var aiPrompts []string
	var stages []Stage

	res := Run(context.Background(), svc, RunSpec{
		IssueKey:     "PROJ-123",
		Prompt:       "Implement refund idempotency",
		Git:          GitPrepOptions{BranchName: "feat/PROJ-123-refund"},
		RunVet:       true,
		RunTests:     true,
		MaxFixRounds: 2,
		ChangedFiles: func(string) []string { return []string{"internal/order/refund.go"} },
		RunAITurn: func(_ context.Context, prompt string, _ []ai.ContextAttachment, _ string) error {
			aiPrompts = append(aiPrompts, prompt)
			return nil
		},
		OnProgress: func(ev ProgressEvent) {
			stages = append(stages, ev.Stage)
		},
	})

	if res.Err != nil || res.Stage != StageReviewReady {
		t.Fatalf("expected ReviewReady without error, got stage=%s err=%v", res.Stage, res.Err)
	}
	if !res.Check.OK || res.FixAttempts != 1 {
		t.Fatalf("expected 1 auto-fix round and OK checks, got ok=%v fixes=%d", res.Check.OK, res.FixAttempts)
	}
	if svc.createdBranch != "feat/PROJ-123-refund" || svc.createdWT != "" {
		t.Fatalf("expected new branch in current workspace, got branch=%q wt=%q", svc.createdBranch, svc.createdWT)
	}
	if len(aiPrompts) != 2 || !strings.Contains(aiPrompts[1], "TestRefund") {
		t.Fatalf("expected second AI prompt to contain failed test name, got %v", aiPrompts)
	}
	if len(stages) < 4 {
		t.Fatalf("expected multiple progress events, got %v", stages)
	}
}

func TestPrepareGitSpaceDirtyTreePolicies(t *testing.T) {
	dirty := &git.StatusSnapshot{
		IsRepo:   true,
		Branch:   "develop",
		Unstaged: []git.FileStatus{{RelPath: "main.go", Code: "M", Unstaged: true}},
	}

	// Default policy aborts on dirty tree to protect WIP.
	svc := &fakeWorkflowSvc{status: dirty}
	if _, err := PrepareGitSpace(context.Background(), svc, GitPrepOptions{BranchName: "feat/PROJ-1"}); err == nil {
		t.Fatal("expected error on dirty tree when no DirtyPolicy specified")
	}

	// Worktree fallback succeeds cleanly without touching current workspace.
	res, err := PrepareGitSpace(context.Background(), svc, GitPrepOptions{
		BranchName:  "feat/PROJ-1",
		DirtyPolicy: DirtyPolicyUseWorktree,
	})
	if err != nil || res.Mode != ModeWorktree || res.WorktreePath == "" {
		t.Fatalf("expected worktree fallback, got (%+v, %v)", res, err)
	}

	// Stash policy stashes and creates branch.
	svc2 := &fakeWorkflowSvc{status: dirty}
	res2, err := PrepareGitSpace(context.Background(), svc2, GitPrepOptions{
		BranchName:  "feat/PROJ-2",
		DirtyPolicy: DirtyPolicyStashAndBranch,
	})
	if err != nil || !res2.Stashed || svc2.createdBranch != "feat/PROJ-2" {
		t.Fatalf("expected stash+branch, got (%+v, %v)", res2, err)
	}
}
