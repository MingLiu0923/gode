package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gode/internal/ai"
	"gode/internal/engine"
)

func TestImportedScheduleLinksHistoryWithoutChangingCurrentChat(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	project := t.TempDir()
	eng, err := engine.New(project, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	prev := app.ai.activeID
	app.ai.input = "unfinished question"

	dir := filepath.Join(home, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "session-1.jsonl")
	if err := os.WriteFile(file, []byte(`{"type":"user","message":{"role":"user","content":"Generate a report"}}`+"\n"+`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Finished report"}]}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	item := ai.ExternalSchedule{
		Task: ai.ScheduledTask{ExternalID: "example", Source: "claude", Name: "Report", BackendID: "claude_cli"},
		Runs: []ai.ScheduledRun{{ExternalID: "run-1", Source: "claude", TranscriptID: "session-1", Status: ai.RunRunning, StartedAt: time.Now()}},
	}
	app.importSelectedSchedule(item)
	app.importSelectedSchedule(item)
	tasks, runs, err := app.readAISchedules()
	if err != nil || len(tasks) != 1 || tasks[0].Enabled || len(runs) != 1 || len(app.ai.schedules.running) != 1 {
		t.Fatalf("imported snapshot: tasks=%v runs=%v err=%v", tasks, runs, err)
	}
	seen := false
	app.openExternalRun(runs[0], func(id string, err error) {
		seen = true
		if err != nil {
			t.Fatal(err)
		}
		session, _, _, ok := app.ai.mgr.SnapshotSession(id)
		if !ok || len(session.Messages) != 2 || session.Messages[1].PlainText() != "Finished report" {
			t.Fatalf("preview: %+v", session)
		}
	})
	if !seen || app.ai.activeID != prev || app.ai.input != "unfinished question" {
		t.Fatal("import or preview displaced the current conversation")
	}
	item.Runs[0].Status = ai.RunSucceeded
	item.Runs[0].FinishedAt = time.Now()
	app.importSelectedSchedule(item)
	if len(app.ai.schedules.running) != 0 || len(app.ai.schedules.runs) != 1 || app.ai.schedules.runs[0].Status != ai.RunSucceeded {
		t.Fatal("history did not converge to the terminal state")
	}
}

func TestImportedRunningIndicatorClearsAfterSourceRemovesRecord(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	eng, err := engine.New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	cleanupTestApp(t, app)
	item := ai.ExternalSchedule{Task: ai.ScheduledTask{Source: "codex", ExternalID: "task", Name: "Check"}, Runs: []ai.ScheduledRun{{Source: "codex", ExternalID: "run", Status: ai.RunRunning}}}
	app.importSelectedSchedule(item)
	s := app.workspaceScheduleStore()
	if _, err := s.syncSources(false); err != nil {
		t.Fatal(err)
	}
	app.scheduleStatusChanged(s)
	if len(app.ai.schedules.running) != 0 || len(app.ai.schedules.runs) != 1 || app.ai.schedules.runs[0].Status != ai.RunUnknown {
		t.Fatalf("stale indicator or lost history: %+v", app.ai.schedules.runs)
	}
}

func (a *App) readAISchedules() ([]ai.ScheduledTask, []ai.ScheduledRun, error) {
	return a.workspaceScheduleStore().store.Snapshot()
}

func (s *workspaceSchedules) syncSources(inspect bool) ([]ai.ExternalSchedule, error) {
	tasks, runs, err := s.store.Snapshot()
	if err != nil {
		return nil, err
	}
	return s.syncSourceItems(inspect, tasks, runs)
}
