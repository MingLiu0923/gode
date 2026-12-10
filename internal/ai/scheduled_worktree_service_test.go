package ai

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
	"gode/internal/gotools"
	"gode/internal/lsp"
)

func testWorktreeEngine(t *testing.T) *engine.Engine {
	t.Helper()
	e, err := engine.New(t.TempDir(), "headless")
	if err != nil {
		t.Fatal(err)
	}
	e.ConfigureLSPs(nil)
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func TestScheduledWorktreeWritesStayInCheckout(t *testing.T) {
	e, host := testWorktreeEngine(t), testWorktreeEngine(t)
	host.SetMCPPolicy("Auto", false)
	s := newWorktreeService(e, nil, TurnRequest{Mode: ModeAgent, Approval: ApprovalAuto, SessionID: "scheduled"}, host)
	ctx := context.Background()
	for _, root := range []string{s.RootDir(), host.RootDir()} {
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package demo\nfunc f()int{return 1}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.EditFile(ctx, engine.EditRequest{Path: "main.go", OldText: "return 1", NewText: "return 2"})
	if err != nil || !res.Saved {
		t.Fatalf("edit: %+v, %v", res, err)
	}
	s.SetFormatterConfig(engine.FormatterConfig{Formatters: map[string]string{"go": "gofmt"}})
	res, err = s.FormatFile(ctx, "main.go")
	if err != nil || !res.Saved {
		t.Fatalf("format: %+v, %v", res, err)
	}
	path := filepath.Join(s.RootDir(), "main.go")
	pre, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(pre), "func f() int { return 2 }") {
		t.Fatalf("worktree file: %s; %v", pre, err)
	}
	action := engine.CodeActionInfo{Title: "Rename declaration", Edit: &lsp.WorkspaceEdit{
		Changes: map[string][]lsp.TextEdit{lsp.PathToURI(path): {{Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 6}}, NewText: "g"}}},
	}}
	if _, err = s.ApplyCodeAction(ctx, action); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(updated), "func g() int") {
		t.Fatalf("refactor not saved: %s %v", updated, err)
	}
	outside := filepath.Join(host.RootDir(), "main.go")
	if err := os.Symlink(outside, filepath.Join(e.RootDir(), "link.go")); err == nil {
		if _, err := s.EditFile(ctx, engine.EditRequest{Path: "link.go", FullFile: true, NewText: "outside"}); err == nil {
			t.Fatal("modified file outside checkout through symbolic link")
		}
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "package demo\nfunc f()int{return 1}\n" {
		t.Fatalf("original checkout changed: %s %v", data, err)
	}
}

func TestScheduledWorktreeRequiresSessionApproval(t *testing.T) {
	e, host := testWorktreeEngine(t), testWorktreeEngine(t)
	changed := make(chan struct{}, 4)
	broker := NewApprovalBroker(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	run := TurnRequest{SessionID: "scheduled-run", Mode: ModeAgent, Approval: ApprovalAuto}
	s := newWorktreeService(e, broker, run, host)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.CreateWorkspaceFile(ctx, "notes.txt", "draft"); done <- err }()
	select {
	case <-changed:
	case <-ctx.Done():
		t.Fatal("host Ask policy did not create an approval card")
	}
	pending := broker.Pending(run.SessionID)
	if pending == nil || pending.ToolName != "workspace_create_file" {
		t.Fatalf("wrong approval: %+v", pending)
	}
	if _, err := os.Stat(filepath.Join(e.RootDir(), "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("write before approval: %v", err)
	}
	if !broker.Resolve(run.SessionID, DecisionAllowOnce) {
		t.Fatal("could not approve scheduled operation")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	host.SetMCPPolicy("Auto", false)
	s.req.Approval = ApprovalReview
	if test := newWorktreeService(e, nil, s.req, host); test.DeleteWorkspacePath(ctx, "notes.txt") == nil {
		t.Fatal("review policy with unavailable broker must fail closed")
	}
}

func TestScheduledWorktreeReadOnlyCannotPersistOrExecute(t *testing.T) {
	e, host := testWorktreeEngine(t), testWorktreeEngine(t)
	host.SetMCPPolicy("Auto", true)
	name := filepath.Join(e.RootDir(), "hello.txt")
	if err := os.WriteFile(name, []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, req := range []TurnRequest{{Mode: ModePlan, Approval: ApprovalBypass}, {Mode: ModeAsk, Approval: ApprovalAuto}, {Mode: ModeAgent, Approval: ApprovalReadOnly}} {
		s := newWorktreeService(e, nil, req, host)
		if err := s.RequestMCPPermission(ctx, "editor_edit", "write", ""); err == nil {
			t.Fatal("MCP preflight accepted a read-only write")
		}
		if _, err := s.EditFile(ctx, engine.EditRequest{Path: name, OldText: "initial", NewText: "overwritten", Save: false}); err == nil {
			t.Fatal("direct call wrote despite read-only permission")
		}
		if err := s.SaveFile(ctx, name); err == nil {
			t.Fatal("save was accepted")
		}
		if _, err := s.RunTests(ctx, gotools.TestRequest{}); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("executed test process under read-only mode: %v", err)
		}
		if err := s.GitStage(ctx, []string{"hello.txt"}, ""); err == nil {
			t.Fatal("staged a file under read-only mode")
		}
		got, err := s.ReadFile(ctx, name, 0, 0)
		if err != nil || got.Content != "initial" {
			t.Fatalf("read-only context lost: %+v %v", got, err)
		}
	}
}

func TestScheduledWorktreeStopClearsPendingApproval(t *testing.T) {
	e, host := testWorktreeEngine(t), testWorktreeEngine(t)
	changed := make(chan struct{}, 4)
	broker := NewApprovalBroker(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	s := newWorktreeService(e, broker, TurnRequest{SessionID: "run", Mode: ModeAgent, Approval: ApprovalReview}, host)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.CreateWorkspaceFile(ctx, "unapproved", "draft"); done <- err }()
	select {
	case <-changed:
	case <-ctx.Done():
		t.Fatal("approval was never shown")
	}
	s.stop()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("wrote after run closed")
		}
	case <-ctx.Done():
		t.Fatal("pending card survived run closure")
	}
	if broker.Pending("run") != nil {
		t.Fatal("stale approval still visible")
	}
	host.SetMCPPolicy("Auto", true)
	s.req.Approval = ApprovalAuto
	if _, err := s.CreateWorkspaceFile(context.Background(), "after", ""); err == nil {
		t.Fatal("accepted a new write after closing")
	}
}
