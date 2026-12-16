package ui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
)

func showCommandRequest(t *testing.T, a *App, req ai.PendingApproval) <-chan ai.ApprovalDecision {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(cancel)
	broker := a.ai.mgr.Broker()
	ch := make(chan ai.ApprovalDecision, 1)
	go func() { d, _ := broker.RequestDecision(ctx, req); ch <- d }()
	end := time.Now().Add(2 * time.Second)
	for broker.Pending(req.SessionID) == nil && time.Now().Before(end) {
		time.Sleep(time.Millisecond)
	}
	if broker.Pending(req.SessionID) == nil {
		t.Fatal("expected pending approval")
	}
	return ch
}

func TestCommandApprovalCardBoundToOriginalProject(t *testing.T) {
	a, left, right := workspacePair(t)
	a.ai.show = true
	a.ai.width = 420
	s := a.ensureActiveAISession()
	full := "printf 'start'\\n\n" + strings.Repeat("printf 1234567890\n", 27) + "echo END_OF_COMMAND\n"
	req := ai.PendingApproval{SessionID: s.ID, ToolName: "Bash", Category: "exec", Provider: "ACP · Fixture", Reason: "核对工作目录", Command: &ai.CommandContext{Text: full, Directory: left, TargetDir: left, Project: "harbor", ScopeRoot: "harbor"}}
	ch := showCommandRequest(t, a, req)
	a.chooseGitRoot(right)
	a.openFileTab(filepath.Join(right, "dashboard.txt"))
	tt := ui.NewTester(a.view, 1440, 900)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	all := strings.Join(tt.Texts(), " ")
	for _, want := range []string{"允许执行这条命令吗？", "ACP · Fixture", "核对工作目录", left, "END_OF_COMMAND", "仅允许本次"} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q on approval card: %s", want, all)
		}
	}
	if tt.HasText("本会话允许") || tt.HasText("在终端确认…") {
		t.Fatal("live approval offered an unsafe alternative")
	}
	chatClick(t, tt, "仅允许本次")
	if <-ch != ai.DecisionAllowOnce || a.ai.terminalCommand != nil || a.showBottom {
		t.Fatal("one-time ACP approval should only answer the provider")
	}
	req.Command = &ai.CommandContext{Text: "pwd", Directory: right, TargetDir: t.TempDir(), OutsideWorkspace: true}
	ch = showCommandRequest(t, a, req)
	tt.Frame()
	if !tt.HasText("工作区外") {
		t.Fatal("outside workspace was hidden")
	}
	chatClick(t, tt, "拒绝")
	if <-ch != ai.DecisionDeny {
		t.Fatal("deny did not reach the broker")
	}
}

func failedApprovalApp(t *testing.T) (*App, string, string) {
	t.Helper()
	a := chatTestApp(t)
	a.ai.width = 384
	s := a.ensureActiveAISession()
	outside := filepath.Join(t.TempDir(), "pr-release-hook")
	if err := os.Mkdir(outside, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := "cd '" + outside + "' && python3 - <<'PY'\nprint('safe')\nPY\n"
	mock := &scriptedCapBackend{id: "error-only", onTurn: func(req ai.TurnRequest, emit func(ai.Event)) {
		for idx, script := range []string{"cd '" + outside + "' && pwd", cmd} {
			input, _ := json.Marshal(map[string]string{"command": script, "cwd": req.PrimaryRoot})
			tool := ai.Event{Kind: ai.EventToolStart, ToolCallID: fmt.Sprint(idx), ToolName: "Bash", InputJSON: string(input)}
			emit(tool)
			tool.Kind = ai.EventToolDone
			tool.IsError = true
			tool.Output = "This command requires approval"
			emit(tool)
		}
		emit(ai.Event{Kind: ai.EventTextDelta, Text: "命令等待确认。"})
		emit(ai.Event{Kind: ai.EventDone})
	}}
	a.ai.mgr.RegisterBackend(mock)
	a.ai.mgr.UpdateSession(s.ID, func(s *ai.Session) { s.BackendID = mock.id; s.Mode = ai.ModeAgent; s.Approval = ai.ApprovalReview })
	a.sendRawAIPrompt(s, "检查钩子")
	waitForSavedChat(t, a, s, 2)
	return a, cmd, outside
}

func TestCommandApprovalMissingRecovery(t *testing.T) {
	a, cmd, outside := failedApprovalApp(t)
	tt := ui.NewTester(a.view, 1320, 850)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("未收到审批请求") || tt.HasText("仅允许本次") || !tt.HasText("工作区外") || a.ai.mgr.AnyPendingApproval() != nil {
		t.Fatalf("error misrepresented as permission: %v", tt.Texts())
	}
	chatClick(t, tt, "命令记录")
	if !strings.Contains(strings.Join(tt.Texts(), " "), cmd) || !tt.HasText("2 次未执行") {
		t.Fatalf("missing original commands: %v", tt.Texts())
	}
	chatClick(t, tt, "命令记录")
	chatClick(t, tt, "在终端确认…")
	if p := a.ai.terminalCommand; p == nil || p.code != cmd || p.dir != a.eng.RootDir() || a.showBottom {
		t.Fatalf("lost exact input or started terminal early: %+v", p)
	}
	chatClick(t, tt, "取消")
	if a.ai.terminalCommand != nil || a.showBottom {
		t.Fatal("cancel started a terminal")
	}
	chatClick(t, tt, "加入工作区…")
	if a.eng.IsMultiRoot() || !strings.Contains(strings.Join(tt.Texts(), " "), outside) {
		t.Fatal("must confirm the external path before attaching")
	}
	chatClick(t, tt, "取消")
	if a.eng.IsMultiRoot() {
		t.Fatal("cancel attached the folder")
	}
	chatClick(t, tt, "加入工作区…")
	chatClick(t, tt, "确认加入")
	if !a.eng.IsMultiRoot() || a.showBottom || a.ai.mgr.AnyPendingApproval() != nil || a.ai.mgr.AnyRunning() {
		t.Fatal("adding must not launch a process or grant approval")
	}
	if _, _, ok := a.eng.RootForAbsPath(outside); !ok {
		t.Fatal("wrong folder attached")
	}
	if tt.HasText("加入工作区…") {
		t.Fatal("stale attach action")
	}
}

func TestCommandApprovalRetryIsAnEditableDraft(t *testing.T) {
	a, _, _ := failedApprovalApp(t)
	tt := ui.NewTester(a.view, 1250, 760)
	tt.Frame()
	a.ai.input = "已有草稿"
	chatClick(t, tt, "重新请求审批")
	s, running, _, _ := a.ai.mgr.SnapshotSession(a.ai.activeID)
	if running || len(s.Messages) != 2 || !strings.Contains(a.ai.input, "已有草稿") || !strings.Contains(a.ai.input, "审批") || a.ai.mgr.AnyPendingApproval() != nil || a.ai.terminalCommand != nil {
		t.Fatalf("retry should preserve user input and require explicit send: %q", a.ai.input)
	}
}

func TestCommandApprovalNotificationFindsBackgroundSession(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	a.newAIDraftSession()
	other := a.ai.activeID
	a.ai.input = "另一个对话的草稿"
	a.ai.show = false
	req := ai.PendingApproval{SessionID: s.ID, Category: "exec", ToolName: "Bash", Provider: "ACP · Local", Command: &ai.CommandContext{Directory: a.eng.RootDir(), TargetDir: a.eng.RootDir(), Text: "pwd", Project: "demo"}}
	decision := showCommandRequest(t, a, req)
	a.notifyCommandApproval()
	a.notifyCommandApproval()
	var show func()
	count := 0
	for _, toast := range a.pendingToasts {
		if toast.Title == "命令等待审批" {
			count++
			show = toast.OnAction
		}
	}
	if count != 1 || show == nil || a.ai.show || a.ai.activeID != other {
		t.Fatalf("background approval notification: %d", count)
	}
	show()
	if a.ai.activeID != s.ID || !a.ai.show || a.ai.drafts[other].text != "另一个对话的草稿" {
		t.Fatal("notification did not preserve the previous conversation")
	}
	tt := ui.NewTester(a.view, 1300, 810)
	tt.Frame()
	chatClick(t, tt, "拒绝")
	if <-decision != ai.DecisionDeny {
		t.Fatal("failed to reject from notification")
	}
	a.selectAIConversation(other)
	a.ai.show = false
	next := showCommandRequest(t, a, req)
	show()
	if a.ai.show || a.ai.activeID != other {
		t.Fatal("stale notification opened the wrong request")
	}
	tt.Frame()
	chatClick(t, tt, "待审批")
	if !a.ai.show || a.ai.activeID != s.ID || !tt.HasText("仅允许本次") {
		t.Fatal("status bar did not reopen the waiting conversation")
	}
	chatClick(t, tt, "仅允许本次")
	if <-next != ai.DecisionAllowOnce {
		t.Fatal("wrong request approved")
	}
}

// A minimal ACP process. Like actual providers, it announces the input
// first, then asks permission with a partial update for the same tool ID.
func TestACPCommandUIHelper(t *testing.T) {
	target := os.Getenv("GODE_TEST_ACP_UI_TARGET")
	if target == "" {
		return
	}
	in := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var m struct {
			ID     int
			Method string
		}
		if json.Unmarshal(in.Bytes(), &m) != nil {
			os.Exit(2)
		}
		result := map[string]any{}
		switch m.Method {
		case "initialize":
			result["protocolVersion"] = 1
		case "session/new":
			result["sessionId"] = "remote-session"
		case "session/prompt":
			command := os.Getenv("GODE_TEST_ACP_COMMAND")
			if command == "" {
				command = "printf 'from ACP'"
			}
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "remote-session", "update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "c1", "kind": "execute", "title": "Bash", "rawInput": map[string]string{"command": command, "description": "检查项目"}}}})
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/request_permission", "id": 71, "params": map[string]any{
				"sessionId": "remote-session", "toolCall": map[string]any{"toolCallId": "c1", "rawInput": map[string]string{"cwd": target}},
				"options": []map[string]string{{"kind": "allow_always", "optionId": "forever"}, {"kind": "reject_once", "optionId": "declined"}, {"kind": "allow_once", "optionId": "single"}},
			}})
			if !in.Scan() {
				os.Exit(2)
			}
			var reply struct {
				ID     int
				Result struct{ Outcome struct{ OptionID string } }
			}
			if json.Unmarshal(in.Bytes(), &reply) != nil || reply.ID != 71 {
				os.Exit(2)
			}
			id := reply.Result.Outcome.OptionID
			if id == "declined" {
				fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"remote-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"failed","rawOutput":"This command requires approval"}}}`)
			}
			fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"remote-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"decision=%s"}}}}`+"\n", id)
			result["stopReason"] = "end_turn"
		}
		if m.ID != 0 {
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
		}
	}
	os.Exit(0)
}

func TestACPCommandUIEndToEnd(t *testing.T) {
	a, left, right := workspacePair(t)
	a.ai.show = true
	a.ai.width = 400
	s := a.ensureActiveAISession()
	backend := &ai.ACPBackend{Info: ai.DiscoveredACP{ID: "acp:ui-test", Name: "Local fixture", Path: os.Args[0], Args: []string{"-test.run=^TestACPCommandUIHelper$"}, Env: map[string]string{"GODE_TEST_ACP_UI_TARGET": right}}, Broker: a.ai.mgr.Broker()}
	a.ai.mgr.RegisterBackend(backend)
	tt := ui.NewTester(a.view, 1240, 790)
	for i, tc := range []struct{ label, want string }{{"仅允许本次", "single"}, {"拒绝", "declined"}} {
		a.openFileTab(filepath.Join(left, "harbor.txt"))
		a.ai.mgr.UpdateSession(s.ID, func(s *ai.Session) {
			s.BackendID = backend.ID()
			s.BackendKind = ai.BackendACP
			s.Approval = ai.ApprovalReview
			s.Mode = ai.ModeAgent
			s.ScopeRoot = "harbor"
		})
		a.sendRawAIPrompt(s, "test command")
		limit := time.Now().Add(6 * time.Second)
		for a.ai.mgr.PendingApproval(s.ID) == nil && time.Now().Before(limit) {
			time.Sleep(time.Millisecond * 5)
		}
		p := a.ai.mgr.PendingApproval(s.ID)
		if p == nil {
			t.Fatal("no live ACP request received")
		}
		a.chooseGitRoot(right)
		a.openFileTab(filepath.Join(right, "dashboard.txt"))
		a.ai.mgr.UpdateSession(s.ID, func(s *ai.Session) { s.ScopeRoot = "dashboard" })
		tt.Frame()
		if !tt.HasText("printf 'from ACP'") || !tt.HasText("超出 AI 范围") || p.Command == nil || p.Command.Text != "printf 'from ACP'" || p.Reason != "检查项目" || p.Command.ScopeRoot != "harbor" || p.Command.Project != "dashboard" || p.Command.Directory != right {
			t.Fatalf("partial ACP request lost original context: %+v", p.Command)
		}
		chatClick(t, tt, tc.label)
		store := waitForSavedChat(t, a, s, 2*(i+1))
		tt.Frame()
		last := store.Messages[len(store.Messages)-1]
		if !strings.Contains(last.PlainText(), "decision="+tc.want) || tt.HasText("未收到审批请求") || a.ai.terminalCommand != nil || a.ai.mgr.AnyPendingApproval() != nil {
			t.Fatalf("wrong ACP response or local replay: %q", last.PlainText())
		}
	}
}

func TestCommandApprovalTerminalConfirmationUsesOriginalDirectory(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal unavailable: %v", err)
	}
	a, left, right := workspacePair(t)
	a.ai.show = true
	s := a.ensureActiveAISession()
	outside := t.TempDir()
	command := "printf 'approved\\n' >> result.txt"
	first := &ai.CommandContext{Text: "cd '" + outside + "' && pwd", Directory: left, TargetDir: outside, OutsideWorkspace: true, Replayable: true}
	last := &ai.CommandContext{Text: command, Directory: left, TargetDir: left, Project: "harbor", Replayable: true}
	a.ai.mgr.UpdateSession(s.ID, func(s *ai.Session) {
		s.Mode = ai.ModeAgent
		s.Approval = ai.ApprovalReview
		m := ai.Message{ID: "last", Role: "assistant", Done: true}
		for i, c := range []*ai.CommandContext{first, last} {
			m.Blocks = append(m.Blocks, ai.ContentBlock{Type: "tool", Tool: &ai.ToolCallBlock{ID: fmt.Sprint(i), Name: "Bash", BlockedCommand: c, IsError: true, Output: "This command requires approval"}})
		}
		s.Messages = []ai.Message{m}
	})
	a.openFileTab(filepath.Join(right, "dashboard.txt"))
	tt := ui.NewTester(a.view, 1400, 900)
	tt.Frame()
	chatClick(t, tt, "命令记录")
	chatClick(t, tt, "查看第 1 次")
	if !tt.HasText("加入工作区…") || !tt.HasText("工作区外") {
		t.Fatal("original cd target unavailable")
	}
	chatClick(t, tt, "命令记录")
	chatClick(t, tt, "查看第 2 次")
	chatClick(t, tt, "在终端确认…")
	if a.ai.terminalCommand == nil || a.ai.terminalCommand.code != command || a.ai.terminalCommand.dir != left || len(a.termSessions) != 0 {
		t.Fatal("attempt inherited a different working directory or ran before confirmation")
	}
	chatClick(t, tt, "确认运行")
	if len(a.termSessions) != 1 || a.termSessions[0].term == nil {
		t.Fatal("expected one new terminal")
	}
	session := a.termSessions[0]
	select {
	case <-session.term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("terminal did not finish")
	}
	body, err := os.ReadFile(filepath.Join(left, "result.txt"))
	if err != nil || string(body) != "approved\n" {
		t.Fatalf("expected one confirmed run in original repo: %q %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(right, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("active editor redirected terminal")
	}
	tt.Frame()
	if tt.HasText("在终端确认…") || a.ai.mgr.AnyPendingApproval() != nil {
		t.Fatal("confirmed command offered again")
	}
	chatClick(t, tt, "关闭终端 "+session.name)
}

func TestCommandApprovalIncompleteInputCannotBeApproved(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	ch := showCommandRequest(t, a, ai.PendingApproval{SessionID: s.ID, ToolName: "Bash", Provider: "ACP", Category: "exec", Target: "summary only", Command: &ai.CommandContext{Directory: a.eng.RootDir()}})
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	if tt.HasText("仅允许本次") || !tt.HasText("未提供完整命令") {
		t.Fatal("offered an opaque command for approval")
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if a.ai.mgr.PendingApproval(s.ID) == nil {
		t.Fatal("shortcut approved missing command")
	}
	chatClick(t, tt, "拒绝")
	if <-ch != ai.DecisionDeny {
		t.Fatal("missing input should be rejectable")
	}
}

func TestCommandApprovalModeChangeWhileWaiting(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	a.ai.mgr.UpdateSession(s.ID, func(s *ai.Session) { s.Mode = ai.ModeAgent; s.Approval = ai.ApprovalReview })
	ch := showCommandRequest(t, a, ai.PendingApproval{SessionID: s.ID, ToolName: "Bash", Provider: "ACP", Category: "exec", Command: &ai.CommandContext{Text: "pwd", Directory: a.eng.RootDir(), TargetDir: a.eng.RootDir()}})
	tt := ui.NewTester(a.view, 1220, 740)
	tt.Frame()
	if !tt.HasText("仅允许本次") {
		t.Fatal("missing initial action")
	}
	pending := a.ai.mgr.PendingApproval(s.ID)
	a.ai.mgr.UpdateSession(s.ID, func(s *ai.Session) { s.Mode = ai.ModePlan })
	tt.Frame()
	if tt.HasText("仅允许本次") || !tt.HasText("只读模式，命令审批已暂停") {
		t.Fatal("can still allow a command in Plan")
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if a.ai.mgr.ResolveApprovalRequest(pending, ai.DecisionAllowOnce) {
		t.Fatal("stale click bypassed read-only mode")
	}
	a.ai.mgr.UpdateSession(s.ID, func(s *ai.Session) { s.Mode = ai.ModeAgent; s.Approval = ai.ApprovalAuto })
	tt.Frame()
	select {
	case <-ch:
		t.Fatal("changing policy resolved a waiting command")
	default:
	}
	chatClick(t, tt, "拒绝")
	if <-ch != ai.DecisionDeny {
		t.Fatal("rejection did not reach provider")
	}
}

func setupGitApprovalCard(t *testing.T, a *App, left, command string) (*ai.Session, *ui.Tester, func()) {
	t.Helper()
	a.ai.show = true
	a.ai.width = 368
	s := a.ensureActiveAISession()
	mgr := a.ai.mgr
	backend := &ai.ACPBackend{Info: ai.DiscoveredACP{ID: "acp:grant", Name: "Git fixture", Path: os.Args[0], Args: []string{"-test.run=^TestACPCommandUIHelper$"}, Env: map[string]string{"GODE_TEST_ACP_UI_TARGET": left, "GODE_TEST_ACP_COMMAND": command}}, Broker: mgr.Broker()}
	mgr.RegisterBackend(backend)
	mgr.UpdateSession(s.ID, func(s *ai.Session) {
		s.BackendID = backend.ID()
		s.BackendKind = ai.BackendACP
		s.Mode = ai.ModeAgent
		s.Approval = ai.ApprovalReview
	})
	tt := ui.NewTester(a.view, 1320, 825)
	request := func() {
		t.Helper()
		a.sendRawAIPrompt(s, "run the requested Git command")
		end := time.Now().Add(6 * time.Second)
		for mgr.PendingApproval(s.ID) == nil && time.Now().Before(end) {
			time.Sleep(time.Millisecond * 5)
		}
		if mgr.PendingApproval(s.ID) == nil {
			t.Fatal("expected live request")
		}
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	return s, tt, request
}

func TestSessionCommandGrantUIAndRevocation(t *testing.T) {
	a, left, right := workspacePair(t)
	s, tt, request := setupGitApprovalCard(t, a, left, "git -C '"+filepath.ToSlash(right)+"' add -- dashboard.txt")
	mgr := a.ai.mgr
	request()
	if !tt.HasText("允许暂存 1 个文件吗？") || !tt.HasText("Git 分支") {
		t.Fatalf("missing Git action and scope: %v", tt.Texts())
	}
	chatClick(t, tt, "本会话允许…")
	if !tt.HasText("仅限以下文件") || !tt.HasText("dashboard.txt") || !tt.HasText("同时允许普通提交") || !tt.HasText("不包含推送") {
		t.Fatalf("scope not explained: %v", tt.Texts())
	}
	chatClick(t, tt, "返回")
	if mgr.PendingApproval(s.ID) == nil || len(mgr.Broker().CommandGrants(s.ID)) != 0 {
		t.Fatal("opening a dialog authorized a command")
	}
	chatClick(t, tt, "本会话允许…")
	chatClick(t, tt, "同时允许普通提交")
	chatClick(t, tt, "允许本次并记住")
	saved := waitForSavedChat(t, a, s, 2)
	if !strings.Contains(saved.Messages[1].PlainText(), "decision=single") || len(mgr.Broker().CommandGrants(s.ID)) != 2 {
		t.Fatal("wrong provider option or local scope")
	}
	tt.Frame()
	if !tt.HasText("本会话授权 2 项") {
		t.Fatalf("grants not visible: %v", tt.Texts())
	}
	a.newAIDraftSession()
	tt.Frame()
	if tt.HasText("本会话授权") {
		t.Fatal("grants leaked into another session")
	}
	a.selectAIConversation(s.ID)
	tt.Frame()
	chatClick(t, tt, "本会话授权 2 项")
	chatClick(t, tt, "撤销 git commit")
	if l := mgr.Broker().CommandGrants(s.ID); len(l) != 1 || l[0].Kind != ai.GrantGitAdd {
		t.Fatal("revoked the wrong grant")
	}
	chatClick(t, tt, "撤销全部授权")
	tt.Frame()
	if tt.HasText("本会话授权") || mgr.AnyPendingApproval() != nil {
		t.Fatal("stale grant UI")
	}
	request()
	chatClick(t, tt, "拒绝")
	waitForSavedChat(t, a, s, 4)
	if len(a.termSessions) > 0 || a.activeGitRootDir() != left {
		t.Fatal("session rule executed locally or switched repos")
	}
}

func TestSessionCommandGrantCommitRefreshOnShortcut(t *testing.T) {
	a, left, _ := workspacePair(t)
	stage := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(left, name), []byte("change\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "-C", left, "add", "--", name).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	stage("first.go")
	s, tt, request := setupGitApprovalCard(t, a, left, "git commit -m 'change'")
	request()
	mgr := a.ai.mgr
	first := mgr.PendingApproval(s.ID)
	if !tt.HasText("允许提交暂存区中的 1 个文件吗？") || !tt.HasText("first.go") {
		t.Fatal("missing staged file details")
	}
	stage("second.go")
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	newCard := mgr.PendingApproval(s.ID)
	if newCard == nil || first.ID == newCard.ID || !tt.HasText("允许提交暂存区中的 2 个文件吗？") || !tt.HasText("second.go") {
		t.Fatalf("shortcut did not refresh the outdated file list: %v", tt.Texts())
	}
	chatClick(t, tt, "仅允许本次")
	saved := waitForSavedChat(t, a, s, 2)
	if !strings.Contains(saved.Messages[1].PlainText(), "decision=single") || len(mgr.Broker().CommandGrants(s.ID)) != 0 {
		t.Fatal("one-time approval left a session grant or gave wrong ACP permission")
	}
}
