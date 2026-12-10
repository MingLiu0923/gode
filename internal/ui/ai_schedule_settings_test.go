package ui

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/engine"
)

func TestScheduleSettingsNarrowFormPersistsWithoutChangingChat(t *testing.T) {
	eng, err := engine.New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	extra, _, err := eng.AddWorkspaceRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	original := app.currentAISessionSnapshot()
	originalInput := "unfinished chat draft"
	app.ai.input = originalInput
	app.ai.mgr.UpdateSession(original.ID, func(s *ai.Session) {
		s.Mode, s.Approval = ai.ModeAgent, ai.ApprovalBypass
	})
	next := time.Now().Add(24 * time.Hour).Truncate(time.Minute)
	draft := ai.ScheduledTask{Name: "Review", Prompt: "Review my changes", Frequency: ai.ScheduleWeekly, FirstAt: next}
	app.editSchedule(draft)
	if got := app.ai.schedules.form; got.Approval != ai.ApprovalBypass || got.Name != draft.Name || got.Prompt != draft.Prompt || got.Frequency != ai.ScheduleWeekly || app.ai.schedules.firstAt != next.Format(scheduleTimeLayout) {
		t.Fatalf("wrong draft defaults: %+v", got)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Gap(3).Children(func() { app.aiScheduleForm(c, app.activePalette(c)) })
	}, 300, 1180)
	tt.Frame()
	click := func(text string) {
		t.Helper()
		r, ok := tt.Find(text)
		if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 301 {
			t.Fatalf("%q clipped or unavailable at width 300: %v %v", text, r, tt.Texts())
		}
		if err := tt.Click(text); err != nil {
			t.Fatalf("click %q: %v (%v)", text, err, tt.Texts())
		}
		tt.Frame()
	}
	click("AI 执行设置")
	click("选择后端")
	click("OpenAI 兼容")
	click("选择模型")
	click("gpt-5-mini")
	click("high")
	click("快速模式")
	if got := app.ai.schedules.form; got.BackendID != "openai" || got.Model != "gpt-5-mini" || got.Effort != "high" || got.ServiceTier != "priority" {
		t.Fatalf("selected model settings missing: %+v", got)
	}
	click("自动放行")
	click("规划")
	click("执行")
	if got := app.ai.schedules.form.Approval; got != ai.ApprovalReadOnly {
		t.Fatalf("switching out of Plan escalated approvals: %q", got)
	}
	click("选择后端")
	click("Ollama 本地模型")
	if got := app.ai.schedules.form; got.Model != "" || got.Effort != "" || got.ServiceTier != "" || got.Approval != ai.ApprovalReadOnly {
		t.Fatalf("incompatible settings carried over: %+v", got)
	}
	click("自定义模型 ID")
	tt.Type("my-local-model:v2")
	tt.Frame()
	if tt.HasText("快速模式") || tt.HasText("推理强度") {
		t.Fatal("unsupported parameters offered for a custom Ollama model")
	}
	click("选择模型")
	click("默认模型")
	if app.ai.schedules.form.Model != "" {
		t.Fatal("default model retained a custom override")
	}
	click("自定义模型 ID")
	tt.Type("my-local-model:v2")
	tt.Frame()
	click("独立 Git 工作树")
	click("项目目录")
	click(extra.Name)
	click("保存任务")
	tasks, _, err := app.readAISchedules()
	if err != nil || len(tasks) != 1 || tasks[0].BackendID != "ollama" || tasks[0].Model != "my-local-model:v2" || tasks[0].ExecutionTarget != ai.ScheduleWorktree || tasks[0].ScopeRoot != extra.Name || tasks[0].Approval != ai.ApprovalReadOnly {
		t.Fatalf("saved settings: %+v, %v; form error %s", tasks, err, app.ai.schedules.message)
	}
	app.editSchedule(tasks[0])
	if got := app.ai.schedules.form; got.Model != tasks[0].Model || got.ExecutionTarget != ai.ScheduleWorktree {
		t.Fatalf("reopened settings: %+v", got)
	}
	current := app.currentAISessionSnapshot()
	if current.ID != original.ID || current.BackendID != original.BackendID || current.Approval != ai.ApprovalBypass || app.ai.input != originalInput || app.cfg.AI.DefaultBackend != original.BackendID {
		t.Fatalf("schedule editor mutated chat or global defaults: %+v", current)
	}
}

func TestScheduleSettingsValidationAndUnavailableBackend(t *testing.T) {
	eng, err := engine.New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	task := ai.ScheduledTask{BackendID: "missing", Enabled: true, Mode: ai.ModeAsk, Approval: ai.ApprovalReadOnly}
	if err := app.validateScheduleSettings(task); err == nil {
		t.Fatal("active task accepted an unavailable backend")
	}
	task.Enabled = false
	if err := app.validateScheduleSettings(task); err != nil {
		t.Fatalf("cannot save a paused task: %v", err)
	}
	task.Approval = ai.ApprovalBypass
	if err := app.validateScheduleSettings(task); err == nil {
		t.Fatal("read-only execution accepted bypass approval")
	}
	task.Approval = ai.ApprovalReview
	task.ExecutionTarget = "elsewhere"
	if err := app.validateScheduleSettings(task); err == nil {
		t.Fatal("unknown execution target accepted")
	}
	app.ai.mgr.UpdateSession(app.ai.activeID, func(s *ai.Session) {
		s.Mode, s.Approval = ai.ModeAgent, ai.ApprovalBypass
	})
	proposal := ai.ScheduledTask{BackendID: "openai", Prompt: "Answer questions", Mode: ai.ModeAsk, Approval: ai.ApprovalReadOnly, ExecutionTarget: ai.ScheduleWorktree}
	app.editSchedule(proposal)
	if got := app.ai.schedules.form; got.Mode != ai.ModeAsk || got.Approval != ai.ApprovalReadOnly || got.BackendID != "openai" || got.ExecutionTarget != ai.ScheduleWorktree {
		t.Fatalf("chat proposal was overridden by foreground session: %+v", got)
	}
}
