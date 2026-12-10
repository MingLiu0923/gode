package ui

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/engine"
	"gode/internal/theme"
)

// A task imported from another agent can run both there and in Gode. Its
// history should continue identifying both roles after the task is deleted.
func TestAIScheduleProvenanceChipsInNarrowHistory(t *testing.T) {
	eng, err := engine.New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	app.ai.popover = "schedules"
	tt := ui.NewTester(func(c *ui.Context) { app.aiSidebarView(c, app.activePalette(c)) }, 300, 700)
	for _, test := range []struct {
		name, origin, executor, wantOrigin, wantExecutor string
		tasks                                            []ai.ScheduledTask
	}{
		{"Codex task run in Gode, task deleted", "codex", "", "Codex", "Gode 本地", nil},
		{"native Gode run after deletion", "gode", "", "Gode 本地", "Gode 本地", nil},
		{"old Claude history record", "", "claude", "Claude Code", "Claude Code", nil},
		{"adopted legacy task", "", "", "Claude Code", "Gode 本地", []ai.ScheduledTask{{ID: "t", Source: "claude"}}},
		{"older deleted task, origin indeterminate", "", "", "", "Gode 本地", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			app.ai.schedules = aiScheduleView{page: "history", tasks: test.tasks, runs: []ai.ScheduledRun{{
				ID: "run", TaskID: "t", TaskSource: test.origin, Source: test.executor, TaskName: "Review", Status: ai.RunSucceeded,
			}}}
			tt.Frame()
			expect := []string{"执行来源 · " + test.wantExecutor}
			if test.wantOrigin != "" {
				expect = append(expect, "任务来源 · "+test.wantOrigin)
			} else if tt.HasText("任务来源 · ") {
				t.Error("history invented a missing task origin")
			}
			for _, label := range expect {
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 300 {
					t.Errorf("missing or clipped chip %q: %v", label, r)
				}
			}
		})
	}
	t.Run("English dark theme", func(t *testing.T) {
		prev := UILocale()
		SetUILocale("en")
		t.Cleanup(func() { SetUILocale(prev) })
		app.cfg.Theme = theme.Dark
		app.ai.schedules = aiScheduleView{page: "history", runs: []ai.ScheduledRun{{
			ID: "r", TaskName: "Nightly check", TaskSource: ai.ExternalSourceClaude, Status: ai.RunSucceeded,
		}}}
		tt.Frame()
		for _, text := range []string{"Task source · Claude Code", "Run source · Gode (local)"} {
			r, ok := tt.Find(text)
			if !ok || r.X < 0 || r.X+r.W > 300 {
				t.Errorf("%s did not fit in 300px: %v", text, r)
			}
		}
	})
	t.Run("worktree path can be copied", func(t *testing.T) {
		const dir = "/workspace/demo/worktrees/nightly-test"
		app.ai.schedules = aiScheduleView{page: "history", runs: []ai.ScheduledRun{{
			ID: "r", TaskName: "Nightly check", TaskSource: "gode", Status: ai.RunSucceeded, ExecutionRoot: dir,
		}}}
		tt.Frame()
		if !tt.HasText(dir) {
			t.Fatal("the history row did not include the worktree actually used for the run")
		}
		if err := tt.Click("复制路径"); err != nil {
			t.Fatal(err)
		}
		if got := tt.Clipboard(); got != dir {
			t.Errorf("copied %q, want %q", got, dir)
		}
	})
	t.Run("reopen transcript from worktree storage", func(t *testing.T) {
		root := t.TempDir()
		session := ai.NewDraftSession(root, "test", ai.BackendOpenAICompat, "", ai.ModeAsk, ai.ApprovalReview)
		session.Messages = []ai.Message{{ID: "reply", Role: "user", Text: "Worktree result", Done: true}}
		if err := app.ai.mgr.Store().Save(session); err != nil {
			t.Fatal(err)
		}
		app.viewScheduleRun(ai.ScheduledRun{SessionID: session.ID, Status: ai.RunSucceeded, ExecutionRoot: root})
		tt.Frame()
		if !tt.HasText("Worktree result") || app.eng.RootDir() == root {
			t.Fatal("expected persisted worktree transcript inside the original workspace")
		}
	})
}
