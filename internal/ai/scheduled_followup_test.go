package ai

import (
	"context"
	"strings"
	"testing"
	"time"
)

type followUpFakeBackend struct {
	id       string
	kind     BackendKind
	lastReq  TurnRequest
	runCount int
}

func (f *followUpFakeBackend) ID() string        { return f.id }
func (f *followUpFakeBackend) Name() string      { return f.id }
func (f *followUpFakeBackend) Kind() BackendKind { return f.kind }
func (f *followUpFakeBackend) Capabilities() BackendCapabilities {
	return BackendCapabilities{SupportsNativeResume: f.kind == BackendClaudeCLI}
}
func (f *followUpFakeBackend) RunTurn(_ context.Context, req TurnRequest, emit func(Event)) error {
	f.lastReq = req
	f.runCount++
	emit(Event{Kind: EventTextDelta, Text: "follow-up ok"})
	emit(Event{Kind: EventDone})
	return nil
}

func TestFormatPriorConversationPreservesLongChineseReportAndTail(t *testing.T) {
	// Simulate a long scheduled task report (~3500 bytes of UTF-8 Chinese + code block at bottom)
	// that previously got cut off at 1200 bytes.
	report := strings.Repeat("1. 巡检详情：所有核心单测均已执行并通过，分支状态正常。\n", 40) +
		"\n5. 逾期和阻塞\n- Jira 和 Confluence 不可用，T6 卡住了。\n```code\n### 开工 10:33\n- 阻塞: progress.md 写不进去\n```"
	history := []Message{
		{Role: "user", Text: "执行每日推进巡检", Done: true},
		{Role: "assistant", Blocks: []ContentBlock{{Type: "text", Text: report}}, Done: true},
	}

	out := buildPromptWithAttachments(TurnRequest{
		Prompt:  "帮我把最后那个日志直接写入 progress.md",
		History: history,
	})
	if !strings.Contains(out, "<prior_conversation>") {
		t.Fatalf("expected <prior_conversation> handoff block, got: %s", out)
	}
	if !strings.Contains(out, "5. 逾期和阻塞") || !strings.Contains(out, "progress.md 写不进去") {
		t.Fatalf("expected bottom section and code block preserved intact, got len=%d", len(out))
	}
	if !strings.Contains(out, "帮我把最后那个日志直接写入 progress.md") {
		t.Fatalf("missing current follow-up prompt in output")
	}

	// Huge individual message (>12KB) should keep BOTH head and tail cleanly without invalid UTF-8.
	huge := "头部标记：" + strings.Repeat("中文长日志内容记录。", 900) + "尾部关键结论：T6 需要手动流转。"
	outHuge := formatPriorConversation([]Message{{Role: "assistant", Text: huge, Done: true}})
	if !strings.Contains(outHuge, "头部标记：") || !strings.Contains(outHuge, "尾部关键结论：T6 需要手动流转。") {
		t.Fatalf("expected head+tail preservation for oversized message, got len=%d", len(outHuge))
	}
	if !strings.Contains(outHuge, "…[truncated]…") {
		t.Fatalf("expected truncation marker for oversized message")
	}
}

func TestContinueScheduledRunSameWorkspaceClaudeForksAndPreservesOriginal(t *testing.T) {
	ws := t.TempDir()
	store := NewSessionStore(t.TempDir())
	mgr := NewManager(nil, store, nil)
	claude := &followUpFakeBackend{id: "claude_cli", kind: BackendClaudeCLI}
	mgr.RegisterBackend(claude)

	orig := Session{
		ID:            "sched-orig-1",
		WorkspaceRoot: ws,
		Title:         "YAAS-21006 每日推进",
		BackendID:     "claude_cli",
		BackendKind:   BackendClaudeCLI,
		Model:         "opus",
		Mode:          ModeAsk, // original scheduled run was read-only
		Approval:      ApprovalReadOnly,
		CLISessionID:  "cli-sess-abc",
		Messages: []Message{
			{ID: "u1", Role: "user", Text: "检查每日推进进度", Done: true},
			{ID: "a1", Role: "assistant", Text: "3. 剩余 T5/T6\n5. 阻塞 Jira 不可用", Done: true},
		},
	}
	mgr.PutSession(&orig)

	run := ScheduledRun{
		ID:        "run-1",
		TaskName:  "YAAS-21006 每日推进",
		SessionID: orig.ID,
		Status:    RunSucceeded,
		StartedAt: time.Now().Add(-5 * time.Minute),
	}

	follow, forkCLI, err := mgr.ContinueScheduledRun(orig, run, ScheduledRunFollowUpOptions{
		SourceRoot:       ws,
		WorkspaceRoot:    ws,
		FallbackBackend:  "claude_cli",
		FallbackMode:     ModeAgent,
		FallbackApproval: ApprovalReview,
	})
	if err != nil {
		t.Fatalf("ContinueScheduledRun: %v", err)
	}
	if follow.ID == orig.ID {
		t.Fatal("follow-up must create a new session ID so original archived run is never mutated")
	}
	if !forkCLI || follow.CLISessionID != "cli-sess-abc" {
		t.Fatalf("same-workspace Claude run should fork native CLI session; got forkCLI=%v cliID=%q", forkCLI, follow.CLISessionID)
	}
	if follow.Mode != ModeAgent || follow.Approval != ApprovalReview {
		t.Fatalf("follow-up should adopt interactive mode/approval, got mode=%s approval=%s", follow.Mode, follow.Approval)
	}
	if len(follow.Messages) != 2 || follow.Messages[1].PlainText() != orig.Messages[1].PlainText() {
		t.Fatalf("follow-up lost prior messages: %+v", follow.Messages)
	}

	// Mutating follow-up messages must not mutate original session.
	follow.Messages[0].Text = "modified"
	if orig.Messages[0].Text == "modified" {
		t.Fatal("follow-up shared message slice with original session")
	}
}

func TestContinueScheduledRunWorktreeOrForeignRootClearsCLISessionForHandoff(t *testing.T) {
	ws := t.TempDir()
	wt := t.TempDir()
	store := NewSessionStore(t.TempDir())
	mgr := NewManager(nil, store, nil)
	claude := &followUpFakeBackend{id: "claude_cli", kind: BackendClaudeCLI}
	mgr.RegisterBackend(claude)

	orig := Session{
		ID:            "schedule-preview-ext1",
		WorkspaceRoot: ws,
		Title:         "Worktree audit",
		BackendID:     "claude_cli",
		BackendKind:   BackendClaudeCLI,
		CLISessionID:  "foreign-cli-id",
		Messages: []Message{
			{ID: "u1", Role: "user", Text: "Run audit in worktree", Done: true},
			{ID: "a1", Role: "assistant", Text: "Found 2 issues in cmd/migrate/main.go", Done: true},
		},
	}
	run := ScheduledRun{
		ID:            "ext1",
		TaskName:      "Worktree audit",
		Source:        ExternalSourceClaude,
		ExecutionRoot: wt,
		Status:        RunSucceeded,
		Summary:       "Found 2 issues",
	}

	follow, forkCLI, err := mgr.ContinueScheduledRun(orig, run, ScheduledRunFollowUpOptions{
		SourceRoot:       wt,
		WorkspaceRoot:    ws,
		FallbackBackend:  "claude_cli",
		FallbackMode:     ModeAgent,
		FallbackApproval: ApprovalReview,
	})
	if err != nil {
		t.Fatalf("ContinueScheduledRun: %v", err)
	}
	if forkCLI || follow.CLISessionID != "" {
		t.Fatalf("cross-directory/worktree follow-up must clear CLISessionID for safe <prior_conversation> handoff; got forkCLI=%v cliID=%q", forkCLI, follow.CLISessionID)
	}

	att := BuildScheduledRunContextAttachment(run, ws, "cmd/migrate/main.go")
	if att.Kind != "scheduled_run" || !strings.Contains(att.Content, wt) || !strings.Contains(att.Content, "cmd/migrate/main.go") {
		t.Fatalf("unexpected context attachment: %+v", att)
	}
}
