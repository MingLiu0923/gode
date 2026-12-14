package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gode/internal/engine"
	"gode/internal/pr"
)

type stubPRToolProvider struct {
	prs           []pr.PullRequest
	detail        *pr.PRDetail
	inlineCalls   []pr.AddInlineCommentParams
	reviewCalls   []pr.SubmitReviewParams
	commentBodies []string
}

func (s *stubPRToolProvider) Name() string { return "github" }
func (s *stubPRToolProvider) Viewer(context.Context) (pr.User, error) {
	return pr.User{Login: "tester"}, nil
}
func (s *stubPRToolProvider) AuthStatus(context.Context) pr.AuthStatus {
	return pr.AuthStatus{Authenticated: true, Source: "gh", Host: "github.com"}
}
func (s *stubPRToolProvider) ListPRs(context.Context, pr.RepoRef, pr.ListOptions) ([]pr.PullRequest, error) {
	return s.prs, nil
}
func (s *stubPRToolProvider) FindBranchPR(context.Context, pr.RepoRef, string) (*pr.PullRequest, error) {
	return nil, nil
}
func (s *stubPRToolProvider) GetPRDetail(context.Context, pr.RepoRef, int) (*pr.PRDetail, error) {
	return s.detail, nil
}
func (s *stubPRToolProvider) GetCheckLog(context.Context, pr.RepoRef, pr.CheckRun) (string, error) {
	return "", nil
}
func (s *stubPRToolProvider) CreatePR(context.Context, pr.RepoRef, pr.CreatePRParams) (*pr.PullRequest, error) {
	return nil, nil
}
func (s *stubPRToolProvider) UpdatePR(context.Context, pr.RepoRef, int, pr.UpdatePRParams) (*pr.PullRequest, error) {
	return nil, nil
}
func (s *stubPRToolProvider) AddComment(_ context.Context, _ pr.RepoRef, _ int, _, body string) (*pr.Comment, error) {
	s.commentBodies = append(s.commentBodies, body)
	return &pr.Comment{ID: "CM1", Body: body}, nil
}
func (s *stubPRToolProvider) ReplyToThread(context.Context, pr.RepoRef, int, string, int64, string) (*pr.Comment, error) {
	return nil, nil
}
func (s *stubPRToolProvider) AddInlineComment(_ context.Context, _ pr.RepoRef, p pr.AddInlineCommentParams) (*pr.ReviewThread, error) {
	s.inlineCalls = append(s.inlineCalls, p)
	return &pr.ReviewThread{ID: "TH1", ReviewID: "REV1", Path: p.Path, Line: p.Line, IsPending: p.AsPending}, nil
}
func (s *stubPRToolProvider) ResolveThread(context.Context, pr.RepoRef, string, bool) error {
	return nil
}
func (s *stubPRToolProvider) SubmitReview(_ context.Context, _ pr.RepoRef, p pr.SubmitReviewParams) error {
	s.reviewCalls = append(s.reviewCalls, p)
	return nil
}
func (s *stubPRToolProvider) MergePR(context.Context, pr.RepoRef, pr.MergeParams) error { return nil }
func (s *stubPRToolProvider) RequestReviewers(context.Context, pr.RepoRef, int, []string) error {
	return nil
}
func (s *stubPRToolProvider) ListRepoLabels(context.Context, pr.RepoRef) ([]pr.Label, error) {
	return nil, nil
}
func (s *stubPRToolProvider) SetPRLabels(context.Context, pr.RepoRef, int, []string) ([]pr.Label, error) {
	return nil, nil
}

type prConfirmPermService struct {
	engine.Service
	allow   bool
	prompts []string
	records []engine.MCPCallRecord
}

func (s *prConfirmPermService) RequestMCPPermission(_ context.Context, tool, risk, argsJSON string) error {
	s.prompts = append(s.prompts, tool+":"+risk+":"+argsJSON)
	if !s.allow {
		return errors.New("permission denied for " + tool)
	}
	return nil
}

func (s *prConfirmPermService) RecordMCPCall(_ context.Context, rec engine.MCPCallRecord) error {
	s.records = append(s.records, rec)
	return nil
}

func TestPRMCPToolsAlwaysRequireHumanConfirmationEvenForBuiltinAI(t *testing.T) {
	prov := &stubPRToolProvider{
		prs: []pr.PullRequest{{Number: 412, Title: "fix guard", State: pr.StateOpen}},
		detail: &pr.PRDetail{
			PR: pr.PullRequest{ID: "PR_412", Number: 412, Title: "fix guard", HeadSHA: "abc123", State: pr.StateOpen},
		},
	}
	permSvc := &prConfirmPermService{allow: false}
	ref := &pr.RepoRef{Provider: "github", Host: "github.com", Owner: "banmashushu", Repo: "gode", Remote: "origin"}

	// SkipExternalPermission=true simulates Gode's built-in AI sidebar caller.
	srv := NewWithOptions(permSvc, ServerOptions{
		Source:                 "builtin-claude",
		SkipExternalPermission: true,
		PRProvider:             prov,
		PRRepoRef:              ref,
	})

	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer cs.Close()

	// 1. Read-only pr_list / pr_get run without prompting.
	rList, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "pr_list", Arguments: map[string]any{}})
	if err != nil || rList.IsError {
		t.Fatalf("pr_list failed: %+v %v", rList, err)
	}
	if len(permSvc.prompts) != 0 {
		t.Fatalf("expected read-only pr_list to skip permission prompt, got %v", permSvc.prompts)
	}

	// 2. pr_submit_review MUST trigger pr_review confirmation even with SkipExternalPermission=true!
	rDeny, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "pr_submit_review",
		Arguments: map[string]any{"pr_number": 412, "event": "APPROVE", "body": "LGTM"},
	})
	if err == nil && (rDeny == nil || !rDeny.IsError) {
		t.Fatalf("expected denied pr_submit_review to fail, got %+v", rDeny)
	}
	if len(permSvc.prompts) != 1 || !strings.HasPrefix(permSvc.prompts[0], "pr_submit_review:pr_review:") {
		t.Fatalf("expected pr_review confirmation prompt, got %v", permSvc.prompts)
	}
	if len(prov.reviewCalls) != 0 {
		t.Fatalf("denied review must not hit provider")
	}

	// 3. When human approves, pr_add_inline_comment (defaults to as_pending=true) and pr_submit_review succeed.
	permSvc.allow = true
	rInl, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "pr_add_inline_comment",
		Arguments: map[string]any{"pr_number": 412, "path": "shift.go", "line": 4, "body": "Guard zero too"},
	})
	if err != nil || rInl.IsError {
		t.Fatalf("approved pr_add_inline_comment failed: %+v %v", rInl, err)
	}
	if len(prov.inlineCalls) != 1 || !prov.inlineCalls[0].AsPending {
		t.Fatalf("expected inline comment defaulted to AsPending=true, got %+v", prov.inlineCalls)
	}

	rOK, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "pr_submit_review",
		Arguments: map[string]any{"pr_number": 412, "event": "APPROVE", "body": "LGTM"},
	})
	if err != nil || rOK.IsError {
		t.Fatalf("approved pr_submit_review failed: %+v %v", rOK, err)
	}
	if len(prov.reviewCalls) != 1 || prov.reviewCalls[0].Event != pr.ReviewEventApprove {
		t.Fatalf("expected APPROVE submitted, got %+v", prov.reviewCalls)
	}
}
