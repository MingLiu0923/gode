package ui

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/engine"
)

func TestScheduleLocaleForHistoryAndApproval(t *testing.T) {
	previous := UILocale()
	t.Cleanup(func() { SetUILocale(previous) })
	eng, err := engine.New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.ai.schedules.runs = []ai.ScheduledRun{
		{ID: "local", TaskID: "a", Status: ai.RunFailed, Error: "Workspace unavailable", ErrorZh: "工作区不可用"},
		{ID: "external", TaskID: "a", Source: "codex", Status: ai.RunFailed, Error: "Provider message"},
	}
	app.ai.schedules.historyID = "a"
	req := &ai.PendingApproval{Verb: "运行测试", ToolName: "go_test_run", Reason: "任务需要确认", ReasonEN: "This task needs approval"}
	view := ui.NewTester(func(c *ui.Context) {
		p := app.activePalette(c)
		ui.Column(c).Fill().Children(func() {
			app.aiScheduleHistory(c, p)
			app.aiStickyApprovalCard(c, p, req)
		})
	}, 400, 650)
	for _, tc := range []struct{ lang, failure, hint, title string }{
		{"zh-Hans", "工作区不可用", "任务需要确认", "等待确认 · 运行测试"},
		{"en", "Workspace unavailable", "This task needs approval", "Approval Required · go_test_run"},
	} {
		SetUILocale(tc.lang)
		view.Frame()
		for _, want := range []string{tc.failure, tc.hint, tc.title, "Provider message"} {
			if !view.HasText(want) {
				t.Fatalf("%s missing %q: %v", tc.lang, want, view.Texts())
			}
		}
	}
}
