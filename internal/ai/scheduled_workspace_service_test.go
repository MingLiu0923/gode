package ai

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gode/internal/dap"
	"gode/internal/engine"
	"gode/internal/gotools"
)

func TestScheduledMCPActivityUsesOwningService(t *testing.T) {
	host := testWorktreeEngine(t)
	task := newWorkspaceTaskService(host, nil, TurnRequest{SessionID: "scheduled"})
	t.Cleanup(task.stop)
	ctx := context.Background()
	call := engine.MCPCallRecord{Tool: "git_status", Status: "ok", Source: "external"}
	if err := host.RecordMCPCall(ctx, call); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"external", "builtin-direct"} {
		call.Source = source
		if err := task.RecordMCPCall(ctx, call); err != nil {
			t.Fatal(err)
		}
	}
	log := host.MCPActivity()
	if len(log) != 3 || log[0].Source != "builtin-scheduled" || log[1].Source != "builtin-scheduled" || log[2].Source != "external" {
		t.Fatalf("incorrect MCP activity attribution: %+v", log)
	}
}

func TestScheduledWorkspacePreservesBuffersAndChecksBothRenamePaths(t *testing.T) {
	host := testWorktreeEngine(t)
	second, _, err := host.AddWorkspaceRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host.SetMCPPolicy("Auto", true)
	path := filepath.Join(second.Dir, "edited.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	req := TurnRequest{SessionID: "sched", Mode: ModeAgent, Approval: ApprovalAuto, schedulePermission: ScheduleAutomatic, ScopeRoot: second.Name, WorkspaceRoots: host.WorkspaceRoots()}
	s := newWorkspaceTaskService(host, nil, req)
	ctx := context.Background()
	rep, err := s.EditFile(ctx, engine.EditRequest{Path: path, OldText: "original", NewText: "new"})
	if err != nil || rep.Saved || !rep.Modified {
		t.Fatalf("expected buffered edit: %+v, %v", rep, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "original" {
		t.Fatalf("editor buffer auto-saved: %s", b)
	}
	if err := s.SaveFile(ctx, path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Fatalf("explicit save ignored: %s", b)
	}
	outside := filepath.Join(host.RootDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, move := range [][2]string{{path, filepath.Join(host.RootDir(), "moved")}, {outside, filepath.Join(second.Dir, "pulled-in")}} {
		if _, err := s.RenameWorkspacePath(ctx, move[0], move[1]); err == nil || !strings.Contains(err.Error(), "approval") {
			t.Fatalf("cross-root rename proceeded without approval: %v", err)
		}
	}
	s.stop()
	if _, err := host.ReadFile(ctx, path, 0, 0); err != nil {
		t.Fatalf("stopping the task closed its workspace engine: %v", err)
	}
}

func TestScheduledWorkspacePermissionOverridesAuto(t *testing.T) {
	host := testWorktreeEngine(t)
	host.SetMCPPolicy("Auto", true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	notice := make(chan struct{}, 4)
	broker := NewApprovalBroker(func() {
		select {
		case notice <- struct{}{}:
		default:
		}
	})
	req := TurnRequest{SessionID: "scheduled-approval", Mode: ModeAgent, Approval: ApprovalAuto, schedulePermission: ScheduleRequireApproval}
	s := newWorkspaceTaskService(host, broker, req)
	defer s.stop()
	done := make(chan error, 1)
	go func() { _, err := s.CreateWorkspaceFile(ctx, "review.txt", "proposed"); done <- err }()
	select {
	case <-notice:
	case <-ctx.Done():
		t.Fatal("explicit approval policy did not prompt")
	}
	pending := broker.Pending(req.SessionID)
	if pending == nil || pending.ToolName != "workspace_create_file" {
		t.Fatalf("wrong approval: %+v", pending)
	}
	if _, err := os.Stat(filepath.Join(host.RootDir(), "review.txt")); !os.IsNotExist(err) {
		t.Fatal("file written before user decision")
	}
	broker.Resolve(req.SessionID, DecisionDeny)
	if err := <-done; err == nil {
		t.Fatal("denied operation ran")
	}
	req.schedulePermission = ScheduleReadOnly
	sRead := newWorkspaceTaskService(host, broker, req)
	defer sRead.stop()
	check := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("expected read-only denial, got %v", err)
		}
	}
	_, err := sRead.CreateWorkspaceFile(ctx, "denied", "")
	check(err)
	_, err = sRead.FormatFile(ctx, "denied")
	check(err)
	_, err = sRead.RunTests(ctx, gotools.TestRequest{})
	check(err)
	_, err = sRead.RunGoCheck(ctx, "vet", ".", "")
	check(err)
	_, err = sRead.DebugLaunch(ctx, dap.LaunchConfig{})
	check(err)
	_, err = sRead.DebugEval(ctx, "1", 0)
	check(err)
	_, err = sRead.DebugSelectFrame(ctx, 0)
	check(err)
	check(sRead.GitCommit(ctx, "message", ""))
}
