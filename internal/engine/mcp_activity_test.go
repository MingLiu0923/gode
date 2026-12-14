package engine

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPermissionBrokerAndActivityLog(t *testing.T) {
	dir := t.TempDir()
	eng, err := New(dir, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	// 1. Headless / non-GUI attached auto-allows without blocking.
	if err := eng.RequestMCPPermission(context.Background(), "editor_edit", "write", `{"path":"a.go"}`); err != nil {
		t.Fatalf("expected non-GUI engine to auto-allow, got %v", err)
	}

	// 2. Attach GUI in "Ask" mode -> should block until resolved.
	eng.SetGUIAttached(true)
	eng.SetMCPPolicy("Ask", false)

	errCh := make(chan error, 1)
	go func() {
		errCh <- eng.RequestMCPPermission(context.Background(), "editor_edit", "write", `{"path":"main.go"}`)
	}()

	var pending *PermissionRequest
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := eng.PendingPermission(); p != nil {
			pending = p
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending == nil || pending.Tool != "editor_edit" || pending.Risk != "write" {
		t.Fatalf("expected pending permission for editor_edit, got %+v", pending)
	}

	// Deny first request.
	eng.ResolvePermission(pending.ID, "deny")
	if err := <-errCh; err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("expected permission denied error, got %v", err)
	}

	// 3. Allow Once succeeds once, next request still prompts.
	go func() {
		errCh <- eng.RequestMCPPermission(context.Background(), "debug_launch", "debug", `{}`)
	}()
	deadline = time.Now().Add(2 * time.Second)
	pending = nil
	for time.Now().Before(deadline) {
		if p := eng.PendingPermission(); p != nil {
			pending = p
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending == nil {
		t.Fatalf("expected second pending permission")
	}
	eng.ResolvePermission(pending.ID, "allow_once")
	if err := <-errCh; err != nil {
		t.Fatalf("expected allow_once to succeed, got %v", err)
	}

	// 4. Allow for Session grants subsequent requests without prompting.
	go func() {
		errCh <- eng.RequestMCPPermission(context.Background(), "go_test_run", "exec", `{}`)
	}()
	deadline = time.Now().Add(2 * time.Second)
	pending = nil
	for time.Now().Before(deadline) {
		if p := eng.PendingPermission(); p != nil {
			pending = p
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending == nil {
		t.Fatalf("expected third pending permission")
	}
	eng.ResolvePermission(pending.ID, "allow_session")
	if err := <-errCh; err != nil {
		t.Fatalf("expected allow_session to succeed, got %v", err)
	}
	if !eng.MCPSessionAllowed() {
		t.Fatalf("expected MCPSessionAllowed() == true")
	}
	if err := eng.RequestMCPPermission(context.Background(), "editor_save", "write", `{}`); err != nil {
		t.Fatalf("expected session-allowed call to succeed immediately, got %v", err)
	}

	// 5. Timeout test when revoked.
	eng.SetMCPPolicy("Ask", false)
	eng.permTimeout = 60 * time.Millisecond
	if err := eng.RequestMCPPermission(context.Background(), "editor_edit", "write", `{}`); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}

	// 6. Activity ring buffer records newest first and caps at 100.
	for i := 0; i < 110; i++ {
		_ = eng.RecordMCPCall(context.Background(), MCPCallRecord{
			Tool:       "workspace_search",
			Args:       `{"query":"foo"}`,
			DurationMs: int64(i),
			Status:     "ok",
		})
	}
	logs := eng.MCPActivity()
	if len(logs) != maxMCPActivityRecords {
		t.Fatalf("expected %d activity records, got %d", maxMCPActivityRecords, len(logs))
	}
	if logs[0].DurationMs != 109 {
		t.Fatalf("expected newest record first (109ms), got %d", logs[0].DurationMs)
	}
}

func TestPRReviewPermissionAlwaysPromptsEvenInAutoMode(t *testing.T) {
	dir := t.TempDir()
	eng, err := New(dir, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	eng.SetGUIAttached(true)
	eng.SetMCPPolicy("Auto", true)

	// Normal write tools auto-pass in Auto/session-allowed mode.
	if err := eng.RequestMCPPermission(context.Background(), "editor_edit", "write", `{}`); err != nil {
		t.Fatalf("expected normal write tool auto-allowed in Auto mode, got %v", err)
	}

	// PR review tools MUST still prompt even in Auto + sessionAllowed mode.
	errCh := make(chan error, 1)
	go func() {
		errCh <- eng.RequestMCPPermission(context.Background(), "pr_submit_review", "pr_review", `{"pr_number":412,"event":"APPROVE"}`)
	}()

	var pending *PermissionRequest
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := eng.PendingPermission(); p != nil {
			pending = p
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending == nil || pending.Tool != "pr_submit_review" || pending.Risk != "pr_review" {
		t.Fatalf("expected pending pr_review confirmation even in Auto mode, got %+v", pending)
	}
	// Even if allow_tool is sent, it must NOT whitelist subsequent pr_review calls.
	eng.ResolvePermission(pending.ID, "allow_tool")
	if err := <-errCh; err != nil {
		t.Fatalf("expected resolved pr_review call to succeed, got %v", err)
	}

	// Second pr_review call still prompts and respects deny.
	go func() {
		errCh <- eng.RequestMCPPermission(context.Background(), "pr_submit_review", "pr_review", `{"pr_number":412,"event":"APPROVE"}`)
	}()
	pending = nil
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := eng.PendingPermission(); p != nil {
			pending = p
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending == nil {
		t.Fatalf("expected second pr_review call to prompt again without whitelisting")
	}
	eng.ResolvePermission(pending.ID, "deny")
	if err := <-errCh; err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("expected denied error on second pr_review call, got %v", err)
	}
}
