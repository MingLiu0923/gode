package ui

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/engine"
)

type proposalTestBackend struct{ reply string }

func (b proposalTestBackend) ID() string                           { return "draft-provider" }
func (b proposalTestBackend) Name() string                         { return "Draft Provider" }
func (b proposalTestBackend) Kind() ai.BackendKind                 { return ai.BackendOpenAICompat }
func (b proposalTestBackend) Capabilities() ai.BackendCapabilities { return ai.BackendCapabilities{} }
func (b proposalTestBackend) RunTurn(_ context.Context, _ ai.TurnRequest, emit func(ai.Event)) error {
	emit(ai.Event{Kind: ai.EventTextDelta, Text: b.reply})
	emit(ai.Event{Kind: ai.EventDone, StopReason: "stop"})
	return nil
}

func TestConversationalScheduleReviewAndCreate(t *testing.T) {
	root := t.TempDir()
	eng, err := engine.New(root, "gui")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.ai.show = true
	app.ai.mgr = ai.NewManager(eng, ai.NewSessionStore(t.TempDir()), nil)
	proposal := ai.ScheduleProposal{Name: "每周项目检查", Prompt: "总结最近一周的改动", Frequency: ai.ScheduleWeekly,
		FirstAt: time.Now().AddDate(0, 0, 7).Format(scheduleTimeLayout), Model: "test-model", Mode: ai.ModePlan, ExecutionTarget: ai.ScheduleWorktree}
	raw, _ := json.Marshal(proposal)
	backend := proposalTestBackend{reply: "请核对执行时间。\n\n" + strings.Repeat("`", 3) + "gode-schedule\n" + string(raw) + "\n" + strings.Repeat("`", 3)}
	app.ai.mgr.RegisterBackend(backend)
	session := ai.NewDraftSession(root, backend.ID(), backend.Kind(), "default-model", ai.ModeAsk, ai.ApprovalReadOnly)
	app.ai.mgr.PutSession(session)
	app.ai.activeID = session.ID
	app.ai.popover = "schedules"
	app.ai.input = "每周用独立 worktree 总结改动"
	tt := ui.NewTester(app.view, 1480, 1050)
	tt.Frame()
	if err := tt.Click("用 AI 创建"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(app.ai.input, "每周用独立 worktree 总结改动") {
		t.Fatal("the chat entry lost the original draft")
	}
	app.submitAIComposer()
	deadline := time.Now().Add(3 * time.Second)
	for app.ai.mgr.IsRunning(session.ID) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("定时任务草稿") || !tt.HasText("每周项目检查") {
		t.Fatalf("missing proposal card: %v", tt.Texts())
	}
	tasks, _, err := app.readAISchedules()
	if err != nil || len(tasks) != 0 {
		t.Fatal("a proposal created a task before the user confirmed")
	}
	if err := tt.Click("调整设置"); err != nil {
		t.Fatal(err)
	}
	form := app.ai.schedules.form
	if form.Model != "test-model" || form.ExecutionTarget != ai.ScheduleWorktree || form.Frequency != ai.ScheduleWeekly || form.Mode != ai.ModePlan {
		t.Fatalf("form lost proposal fields: %+v", form)
	}
	app.ai.popover = ""
	tt.Frame()
	if err := tt.Click("确认创建"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("已创建定时任务") {
		t.Fatalf("missing saved status: %v", tt.Texts())
	}
	tasks, _, err = app.readAISchedules()
	if err != nil || len(tasks) != 1 || tasks[0].ChatProposalID == "" || tasks[0].Model != "test-model" || tasks[0].Mode != ai.ModePlan || tasks[0].Approval != ai.ApprovalReadOnly || tasks[0].ExecutionTarget != ai.ScheduleWorktree || !tasks[0].Enabled {
		t.Fatalf("unexpected stored task %+v, %v", tasks, err)
	}
	// Another window confirming the same reply retains the original task and edits.
	form.Name = "stale window title"
	if err := app.saveAISchedule(form); err != nil {
		t.Fatal(err)
	}
	tasks, _, _ = app.readAISchedules()
	if len(tasks) != 1 || tasks[0].Name != proposal.Name {
		t.Fatalf("duplicate confirmation overwrote the schedule: %+v", tasks)
	}
}
