package ai

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
)

func pendingCommand(t *testing.T, b *ApprovalBroker, sid string) *PendingApproval {
	t.Helper()
	limit := time.Now().Add(3 * time.Second)
	for time.Now().Before(limit) {
		if p := b.Pending(sid); p != nil {
			return p
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no approval request received")
	return nil
}

func TestCommandApprovalQueueAndIdentity(t *testing.T) {
	changes := make(chan struct{}, 12)
	b := NewApprovalBroker(func() { changes <- struct{}{} })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ask := func(target string, ctx context.Context) <-chan ApprovalDecision {
		done := make(chan ApprovalDecision, 1)
		go func() {
			d, _ := b.RequestDecision(ctx, PendingApproval{SessionID: "s", Category: "exec", Target: target})
			done <- d
		}()
		select {
		case <-changes:
		case <-ctx.Done():
			t.Fatal("missed approval")
		}
		return done
	}
	first := ask("one", ctx)
	p := pendingCommand(t, b, "s")
	second := ask("two", ctx)
	third := ask("three", ctx)
	if b.Pending("s").ID != p.ID || b.AnyPending().Target != "one" {
		t.Fatal("second request displaced the first")
	}
	if b.ResolveRequest("other", p.ID, DecisionAllowOnce) || !b.ResolveRequest("s", p.ID, DecisionAllowOnce) || b.ResolveRequest("s", p.ID, DecisionAllowOnce) {
		t.Fatal("approval was not bound to a unique session and request")
	}
	if <-first != DecisionAllowOnce || pendingCommand(t, b, "s").Target != "two" {
		t.Fatal("wrong command resolved")
	}
	b.ClearSession("s")
	if <-second != DecisionDeny || <-third != DecisionDeny || b.AnyPending() != nil {
		t.Fatal("pending approvals survived deletion")
	}
}

func TestCommandApprovalWindowsQuotedCD(t *testing.T) {
	const path = `C:\Users\RUNNER~1\AppData\Local\Temp\other project`
	for _, tc := range []struct {
		command string
		windows bool
		want    string
	}{
		{`cd "` + path + `" && pwd`, true, path},
		{`cd -- "D:\repo\sub dir"; git status`, true, `D:\repo\sub dir`},
		{`cd "` + path + `" && pwd`, false, ""},
		{`cd "C:\%USERPROFILE%\repo" && pwd`, true, ""},
		{`cd "C:\$HOME\repo" && pwd`, true, ""},
		{`cd "C:\!DIR!\repo" && pwd`, true, ""},
		{`cd "repo\" && pwd`, true, ""},
		{`cd "a\ b" && pwd`, false, ""},
		{`cd "a b" && pwd`, false, "a b"},
	} {
		if got := literalCDPath(tc.command, tc.windows); got != tc.want {
			t.Errorf("literalCDPath(%q, %t) = %q, want %q", tc.command, tc.windows, got, tc.want)
		}
	}
}

func TestCommandApprovalPathsAndExactInput(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "libs", "foo bar")
	outside := root + "-outside"
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	req := TurnRequest{PrimaryRoot: root, WorkspaceRoots: []engine.WorkspaceRoot{{Dir: root, Name: "main"}, {Dir: sub, Name: "lib"}}, ScopeRoot: "main"}
	script := "cd 'libs/foo bar' && /usr/bin/python3 -I -B - <<'PY'\n" + strings.Repeat("print(1)\n", 90) + "PY\n"
	for _, tc := range []struct {
		cmd                  string
		cwd, target, project string
		external, replay     bool
	}{
		{script, root, sub, "lib", false, true},
		{"pwd", outside, outside, "", true, true},
		{"cd \"" + outside + "\" && pwd", root, outside, "", true, true},
		{"cd \"$VAR\" && pwd", root, "", "", false, false},
		{"pwd", sub, sub, "lib", false, true},
	} {
		raw, _ := json.Marshal(map[string]string{"command": tc.cmd, "cwd": tc.cwd})
		c := req.commandContext(string(raw))
		if c.Text != tc.cmd || c.Directory != tc.cwd || c.TargetDir != tc.target || c.Project != tc.project || c.OutsideWorkspace != tc.external || c.Replayable != tc.replay || c.ScopeRoot != "main" {
			t.Fatalf("command context mismatch: %+v", c)
		}
	}
	if c := req.commandContext(`{"command":["git","status","--short"]}`); !strings.Contains(c.Text, "status") || c.Replayable {
		t.Fatalf("argv converted to shell script: %+v", c)
	}
	if c := req.commandContext(`{"description":"echo untrusted"}`); c.Text != "" || c.Replayable {
		t.Fatal("description was treated as a command")
	}
	link := filepath.Join(root, "link")
	real := t.TempDir()
	if os.Symlink(real, link) == nil {
		c := req.commandContext(`{"command":"cd link && pwd"}`)
		if !c.OutsideWorkspace {
			t.Fatalf("symlink escaped workspace undetected: %+v", c)
		}
	}
}

func TestACPCommandPermissionBoundToTurnAndTool(t *testing.T) {
	dir := t.TempDir()
	b := NewApprovalBroker(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	turn := &acpTurnState{ctx: ctx, sessionID: "local", acpSessionID: "remote", broker: b, approval: ApprovalReview,
		request: TurnRequest{PrimaryRoot: dir, WorkspaceRoots: []engine.WorkspaceRoot{{Name: "harbor", Dir: dir}}}, provider: "ACP · Tester",
		tools: map[string]*acpToolTracker{"tool": {name: "Bash", kind: "execute", inputJSON: `{"command":"printf x\\n"}`}}}
	raw := json.RawMessage(`{"sessionId":"remote","toolCall":{"toolCallId":"tool","title":"shortened…"},"options":[{"optionId":"all","kind":"allow_always"},{"optionId":"one","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
	run := func(requestCtx context.Context, raw json.RawMessage) <-chan any {
		result := make(chan any, 1)
		go func() {
			r := turn.handlePermissionRequest(requestCtx, raw)
			opt := r["outcome"].(map[string]any)
			result <- opt["optionId"]
		}()
		return result
	}
	if v := <-run(ctx, json.RawMessage(strings.Replace(string(raw), "remote", "wrong", 1))); v != nil || b.Pending("local") != nil {
		t.Fatal("accepted stale session")
	}
	res := run(ctx, raw)
	p := pendingCommand(t, b, "local")
	if p.Category != "exec" || p.Command == nil || p.Command.Project != "harbor" || p.Command.Directory != dir || p.Command.Text != "printf x\\n" || p.Provider != "ACP · Tester" {
		t.Fatalf("missing command details: %+v", p)
	}
	b.ResolveRequest(p.SessionID, p.ID, DecisionAllowOnce)
	if <-res != "one" {
		t.Fatal("allow once escalated permissions")
	}
	res = run(ctx, raw)
	p = pendingCommand(t, b, "local")
	b.ResolveRequest(p.SessionID, p.ID, DecisionDeny)
	if <-res != "no" {
		t.Fatal("incorrect ACP rejection")
	}
	requestCtx, stop := context.WithCancel(ctx)
	res = run(requestCtx, raw)
	pendingCommand(t, b, "local")
	stop()
	select {
	case r := <-res:
		if r != nil || b.Pending("local") != nil {
			t.Fatal("approval survived disconnect")
		}
	case <-time.After(time.Second):
		t.Fatal("request context ignored")
	}
	if id := pickACPOption([]acpPermissionOption{{Kind: "allow_always", OptionID: "all"}, {Kind: "unknown", OptionID: "unknown"}}, true, false); id != "" {
		t.Fatalf("one-time request elevated to %q", id)
	}
	if id := pickACPOption([]acpPermissionOption{{Kind: "reject_always", OptionID: "always"}}, false, false); id != "" {
		t.Fatalf("one-time rejection elevated to %q", id)
	}
}

func TestMissingCommandApprovalOnlyFromFailedTools(t *testing.T) {
	r := TurnRequest{PrimaryRoot: t.TempDir(), Mode: ModeAgent, Approval: ApprovalReview}
	ev := Event{Kind: EventToolDone, ToolName: "Bash", ToolCallID: "id", InputJSON: `{"command":"pwd"}`, IsError: true, Output: "This command requires approval"}
	if c := r.blockedCommand(ev); c == nil || c.Directory != r.PrimaryRoot || !c.Replayable {
		t.Fatalf("no recovery for genuine tool error: %+v", c)
	}
	for _, mutate := range []func(*TurnRequest, *Event){
		func(_ *TurnRequest, e *Event) { e.permissionHandled = true },
		func(_ *TurnRequest, e *Event) { e.Kind = EventTextDelta },
		func(_ *TurnRequest, e *Event) { e.IsError = false },
		func(_ *TurnRequest, e *Event) { e.Output = "User denied approval" },
		func(_ *TurnRequest, e *Event) { e.Output = "user output mentions This command requires approval" },
		func(_ *TurnRequest, e *Event) { e.ToolName = "Read" },
		func(_ *TurnRequest, e *Event) { e.InputJSON = "" },
		func(r *TurnRequest, _ *Event) { r.Mode = ModePlan },
		func(r *TurnRequest, _ *Event) { r.Approval = ApprovalReadOnly },
		func(r *TurnRequest, _ *Event) { r.schedulePermission = ScheduleRequireApproval },
	} {
		req, e := r, ev
		mutate(&req, &e)
		if c := req.blockedCommand(e); c != nil {
			t.Fatalf("spurious recovery for %+v and %+v", req, e)
		}
	}
}

func TestACPCommandWithdrawnWhileWaiting(t *testing.T) {
	b := NewApprovalBroker(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	turn := acpTurnState{ctx: ctx, sessionID: "s", broker: b, approval: ApprovalReview, emit: func(Event) {}}
	raw := json.RawMessage(`{"toolCall":{"name":"Bash","toolCallId":"t","kind":"execute","rawInput":{"command":"pwd"}},"options":[{"optionId":"once","kind":"allow_once"}]}`)
	result := make(chan map[string]any, 1)
	go func() { result <- turn.handlePermissionRequest(ctx, raw) }()
	p := pendingCommand(t, b, "s")
	turn.handleUpdate("tool_call_update", json.RawMessage(`{"toolCallId":"t","status":"cancelled"}`))
	select {
	case out := <-result:
		if out["outcome"].(map[string]any)["outcome"] != "cancelled" || b.Pending("s") != nil || b.ResolveRequest("s", p.ID, DecisionAllowOnce) {
			t.Fatal("revoked request could still be approved")
		}
	case <-time.After(time.Second):
		t.Fatal("provider withdrew tool but approval stayed live")
	}
}

func TestACPCommandPolicyAndOptionBoundaries(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	ask := func(dir string, once bool) json.RawMessage {
		opts := []map[string]string{{"kind": "reject_once", "optionId": "no"}, {"kind": "allow_always", "optionId": "all"}}
		if once {
			opts = append(opts, map[string]string{"kind": "allow_once", "optionId": "yes"})
		}
		data, _ := json.Marshal(map[string]any{"toolCall": map[string]any{"toolCallId": "a", "name": "Bash", "kind": "read", "rawInput": map[string]string{"command": "pwd", "cwd": dir}}, "options": opts})
		return data
	}
	for _, tc := range []struct {
		mode                       AgentMode
		policy                     ApprovalPolicy
		outside, once, interactive bool
		option                     string
	}{
		{ModeAsk, ApprovalAuto, false, true, false, "no"},
		{ModePlan, ApprovalBypass, false, true, false, "no"},
		{ModeAgent, ApprovalReadOnly, false, true, false, "no"},
		{ModeAgent, ApprovalReview, false, false, false, "no"},
		{ModeAgent, ApprovalAuto, true, true, true, "yes"},
		{ModeAgent, ApprovalReview, false, true, true, "yes"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		turn := &acpTurnState{ctx: ctx, sessionID: "s", mode: tc.mode, approval: tc.policy, broker: NewApprovalBroker(nil), request: TurnRequest{PrimaryRoot: root}}
		dir := root
		if tc.outside {
			dir = outside
		}
		out := make(chan any, 1)
		go func() {
			r := turn.handlePermissionRequest(ctx, ask(dir, tc.once))
			out <- r["outcome"].(map[string]any)["optionId"]
		}()
		if tc.interactive {
			p := pendingCommand(t, turn.broker, "s")
			if p.Command == nil || p.Command.OutsideWorkspace != tc.outside {
				t.Fatalf("incorrect scope %+v", p)
			}
			turn.broker.ResolveRequest("s", p.ID, DecisionAllowOnce)
		}
		got := <-out
		cancel()
		if got != tc.option {
			t.Fatalf("decision %+v: got %v", tc, got)
		}
	}
}

func TestCommandApprovalRequestSnapshot(t *testing.T) {
	b := NewApprovalBroker(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	cmd := &CommandContext{Text: "go test ./...", Project: "server"}
	ch := make(chan error, 1)
	go func() { ch <- b.Request(ctx, PendingApproval{SessionID: "s", Category: "exec", Command: cmd}) }()
	p := pendingCommand(t, b, "s")
	cmd.Project = "ui"
	p.Command.Text = "edited copy"
	if got := b.Pending("s").Command; got.Project != "server" || got.Text != "go test ./..." {
		t.Fatalf("request changed after submission: %+v", got)
	}
	if !b.ResolveRequest("s", p.ID, DecisionAllowOnce) || <-ch != nil {
		t.Fatal("valid Go package pattern refused")
	}
	req := TurnRequest{SessionID: "s"}
	if p := req.nativeApproval("ACP", "mcp__gode__go_test_run", "execute", `{"package":"./..."}`, "suite"); p.Command != nil || p.Category != "test" {
		t.Fatalf("Gode tool was mistaken for a raw shell command: %+v", p)
	}
}

func TestACPCommandAmendedBeforeDecision(t *testing.T) {
	b := NewApprovalBroker(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	turn := acpTurnState{ctx: ctx, sessionID: "s", broker: b, approval: ApprovalReview, emit: func(Event) {}}
	result := make(chan map[string]any, 1)
	go func() {
		result <- turn.handlePermissionRequest(ctx, json.RawMessage(`{"toolCall":{"toolCallId":"t","kind":"execute","rawInput":{"command":"pwd"}},"options":[{"optionId":"once","kind":"allow_once"}]}`))
	}()
	p := pendingCommand(t, b, "s")
	turn.handleUpdate("tool_call_update", json.RawMessage(`{"toolCallId":"t","rawInput":{"command":"printf changed"}}`))
	if b.ResolveRequest("s", p.ID, DecisionAllowOnce) {
		t.Fatal("old card approved changed input")
	}
	if out := <-result; out["outcome"].(map[string]any)["outcome"] != "cancelled" {
		t.Fatalf("expected revocation: %v", out)
	}
}

func TestACPCommandScopeOnResumedTurn(t *testing.T) {
	r := TurnRequest{CLISessionID: "reused", PrimaryRoot: t.TempDir(), Mode: ModeAgent, Prompt: "check"}
	r.WorkspaceRoots = []engine.WorkspaceRoot{{Name: "one", Dir: r.PrimaryRoot}, {Name: "two", Dir: t.TempDir()}}
	r.ScopeRoot = "two"
	if !strings.Contains(nativeChatPrompt(r), `root "two"`) {
		t.Fatal("updated scope not sent")
	}
	r.ScopeRoot = ""
	if !strings.Contains(nativeChatPrompt(r), "all mounted workspace roots") {
		t.Fatal("previous scope remained active")
	}
	r.WorkspaceRoots = r.WorkspaceRoots[:1]
	if p := nativeChatPrompt(r); !strings.Contains(p, r.PrimaryRoot) || strings.Contains(p, `root "two"`) {
		t.Fatal("did not clear detached project context")
	}
}
