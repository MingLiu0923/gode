package ai

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func storeTestTask(name string, first time.Time, frequency ScheduleFrequency) ScheduledTask {
	return ScheduledTask{Name: name, Prompt: "report", BackendID: "local", FirstAt: first, Frequency: frequency, Enabled: true}
}

func TestScheduledStoreCatchupAndRecovery(t *testing.T) {
	base := t.TempDir()
	a, b := NewScheduledStore(base, "/workspace"), NewScheduledStore(base, "/workspace")
	first := time.Date(2026, 1, 2, 9, 0, 0, 0, time.Local)
	now := first.AddDate(0, 0, 99).Add(2 * time.Hour)
	task, err := a.SaveTask(storeTestTask("check", first, ScheduleDaily))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := a.AcquireRunner(now); err != nil || !ok {
		t.Fatalf("acquire first: %v %v", ok, err)
	}
	t.Cleanup(a.ReleaseRunner)
	_, run, err := a.ClaimDue(now)
	if err != nil || run == nil || !run.ScheduledAt.Equal(now.Add(-2*time.Hour)) || run.SessionID == "" {
		t.Fatalf("overdue run: %+v %v", run, err)
	}
	if ok, err := b.AcquireRunner(now); err != nil || ok {
		t.Fatalf("second window acquired live owner's lock: %v %v", ok, err)
	}
	tasks, runs, err := b.Snapshot()
	if err != nil || len(runs) != 1 || runs[0].Status != RunRunning || !tasks[0].NextAt.Equal(first.AddDate(0, 0, 100)) {
		t.Fatalf("live snapshot: %+v %+v %v", tasks, runs, err)
	}
	if _, second, err := a.ClaimDue(now); err != nil || second != nil {
		t.Fatalf("duplicate run: %+v %v", second, err)
	}
	a.ReleaseRunner() // simulate dropping the runner before FinishRun
	if ok, err := b.AcquireRunner(now); err != nil || !ok {
		t.Fatalf("takeover: %v %v", ok, err)
	}
	t.Cleanup(b.ReleaseRunner)
	if err := b.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
	tasks, runs, err = a.Snapshot()
	if err != nil || len(tasks) != 0 || len(runs) != 1 || runs[0].Status != RunInterrupted || runs[0].TaskName != "check" || !runs[0].FinishedAt.Equal(now) {
		t.Fatalf("orphan history: %+v %+v %v", tasks, runs, err)
	}
}

func TestScheduledStorePauseEditCompleteOnce(t *testing.T) {
	store := NewScheduledStore(t.TempDir(), "root")
	first := time.Now().In(time.Local).Add(-12 * 24 * time.Hour)
	task, err := store.SaveTask(storeTestTask("task", first, ScheduleWeekly))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetEnabled(task.ID, false, first); err != nil {
		t.Fatal(err)
	}
	now := first.AddDate(0, 0, 12)
	if err := store.SetEnabled(task.ID, true, now); err != nil {
		t.Fatal(err)
	}
	tasks, _, err := store.Snapshot()
	if err != nil || !tasks[0].NextAt.Equal(first.AddDate(0, 0, 14)) {
		t.Fatalf("resume should skip paused slots: %+v %v", tasks, err)
	}
	task.Prompt = "updated"
	task, err = store.SaveTask(task)
	if err != nil || !task.NextAt.Equal(tasks[0].NextAt) {
		t.Fatalf("editing prompt reset next occurrence: %+v %v", task, err)
	}
	task.Frequency = ScheduleOnce
	task.FirstAt = now
	if _, err := store.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.AcquireRunner(now); !ok || err != nil {
		t.Fatalf("acquire: %v %v", ok, err)
	}
	defer store.ReleaseRunner()
	_, run, err := store.ClaimDue(now)
	if err != nil || run == nil {
		t.Fatalf("due: %+v %v", run, err)
	}
	if err := store.FinishRun(run.ID, RunFailed, "backend unavailable", now); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRun(run.ID, RunSucceeded, "", now); err != nil {
		t.Fatal(err)
	}
	tasks, runs, err := store.Snapshot()
	if err != nil || tasks[0].Enabled || !tasks[0].NextAt.IsZero() || runs[0].Status != RunFailed || runs[0].Error != "backend unavailable" {
		t.Fatalf("terminal state: %+v %+v %v", tasks, runs, err)
	}
	if err := store.SetEnabled(task.ID, true, now); err == nil {
		t.Fatal("consumed one-time task enabled without setting a new time")
	}
}

func TestScheduledStoreConcurrentWritesAndCorruptFile(t *testing.T) {
	base := t.TempDir()
	a, b := NewScheduledStore(base, "root"), NewScheduledStore(base, "root")
	now := time.Now()
	var group sync.WaitGroup
	for i := 0; i < 12; i++ {
		group.Go(func() {
			if _, err := NewScheduledStore(base, "root").SaveTask(storeTestTask("task", now, ScheduleOnce)); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	tasks, _, err := b.Snapshot()
	if err != nil || len(tasks) != 12 {
		t.Fatalf("lost concurrent writes: %d, %v", len(tasks), err)
	}
	path := filepath.Join(a.dir, "tasks.json")
	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.DeleteTask(tasks[0].ID); err == nil {
		t.Fatal("overwrote corrupt history")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "broken" {
		t.Fatalf("corrupt file replaced: %q %v", got, err)
	}
}

func TestScheduledStoreImportRefreshAndLiveRun(t *testing.T) {
	a := NewScheduledStore(t.TempDir(), "root")
	now := time.Now()
	task := ScheduledTask{Source: "codex", ExternalID: "check", Name: "source title", Prompt: "check", SourceSchedule: "RRULE", Enabled: true}
	foreign := ScheduledRun{ExternalID: "run-1", Status: RunRunning, StartedAt: now, Summary: "started"}
	if err := a.UpsertExternal(task, []ScheduledRun{foreign}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(a.dir, "tasks.json")
	mtime := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := a.UpsertExternal(task, []ScheduledRun{foreign}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || !info.ModTime().Equal(mtime) {
		t.Fatalf("identical external snapshot rewrote file: %v %v", info, err)
	}
	tasks, runs, err := a.Snapshot()
	if err != nil || len(tasks) != 1 || tasks[0].Enabled || runs[0].Status != RunRunning {
		t.Fatalf("first import: %+v %+v %v", tasks, runs, err)
	}
	if err := a.SetEnabled(tasks[0].ID, true, now); err == nil {
		t.Fatal("adopted external schedule without local timing")
	}
	local := tasks[0]
	local.Name, local.FirstAt, local.BackendID, local.Frequency, local.Enabled = "my title", now, "fake", ScheduleOnce, true
	if _, err := a.SaveTask(local); err != nil {
		t.Fatal(err)
	}
	if ok, err := a.AcquireRunner(now); !ok || err != nil {
		t.Fatalf("acquire: %v %v", ok, err)
	}
	defer a.ReleaseRunner()
	if _, run, err := a.ClaimDue(now); err != nil || run == nil {
		t.Fatalf("external live run blocked local run: %+v %v", run, err)
	}
	_, runs, err = a.Snapshot()
	if err != nil || len(runs) != 2 || runs[0].Status != RunRunning || runs[1].Status != RunRunning {
		t.Fatalf("owner interrupted imported live run: %+v %v", runs, err)
	}
	foreign.Status, foreign.Summary, foreign.FinishedAt = RunSucceeded, "done", now.Add(time.Minute)
	if err := a.UpsertExternal(task, []ScheduledRun{foreign}); err != nil {
		t.Fatal(err)
	}
	partial := ScheduledRun{ExternalID: foreign.ExternalID, Status: RunRunning}
	if err := a.UpsertExternal(task, []ScheduledRun{partial}); err != nil {
		t.Fatal(err)
	}
	tasks, runs, err = a.Snapshot()
	if err != nil || len(tasks) != 1 || tasks[0].Name != "my title" || tasks[0].Prompt != task.Prompt || len(runs) != 2 {
		t.Fatalf("re-import: %+v %+v %v", tasks, runs, err)
	}
	for _, run := range runs {
		if run.Source == "codex" && (run.Status != RunSucceeded || run.Summary != "done" || run.FinishedAt.IsZero()) {
			t.Fatalf("partial snapshot overwrote completed result: %+v", run)
		}
	}
}

func TestScheduledStoreLocalCalendarAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	local := func(m time.Month, d, h, min int) time.Time { return time.Date(2026, m, d, h, min, 0, 0, loc) }
	for _, tc := range []struct {
		first, now, previous, next time.Time
		frequency                  ScheduleFrequency
	}{
		{local(time.March, 7, 2, 30), local(time.March, 8, 3, 45), local(time.March, 8, 3, 30), local(time.March, 9, 2, 30), ScheduleDaily},
		{local(time.March, 2, 9, 0), local(time.March, 8, 18, 0), local(time.March, 2, 9, 0), local(time.March, 9, 9, 0), ScheduleWeekly},
		{local(time.October, 31, 1, 30), local(time.November, 1, 2, 0), local(time.November, 1, 1, 30), local(time.November, 2, 1, 30), ScheduleDaily},
	} {
		prev, next := recurringSlots(ScheduledTask{FirstAt: tc.first, Frequency: tc.frequency}, tc.now, loc)
		if !prev.Equal(tc.previous) || !next.Equal(tc.next) {
			t.Errorf("adjacent slots at %v: got %v / %v, want %v / %v", tc.now, prev, next, tc.previous, tc.next)
		}
	}
}

func TestRecurringSlotsMidnightDSTAndDifferentAnchorZone(t *testing.T) {
	havana, err := time.LoadLocation("America/Havana")
	if err != nil {
		t.Fatal(err)
	}
	// The clocks jumped directly from March 7 23:59 to March 8 01:00.
	date := func(day, hour, minute int) time.Time {
		return time.Date(2026, time.March, day, hour, minute, 0, 0, havana)
	}
	task := ScheduledTask{FirstAt: date(5, 0, 30), Frequency: ScheduleDaily}
	for _, tc := range []struct{ now, prev, next time.Time }{
		{date(7, 23, 45), date(7, 0, 30), date(8, 1, 30)},
		{date(8, 1, 15), date(7, 0, 30), date(8, 1, 30)},
		{date(8, 1, 30), date(8, 1, 30), date(9, 0, 30)},
	} {
		previous, next := recurringSlots(task, tc.now, havana)
		if !previous.Equal(tc.prev) || !next.Equal(tc.next) || !next.After(tc.now) {
			t.Errorf("at %v: slots %v / %v, want %v / %v", tc.now, previous, next, tc.prev, tc.next)
		}
	}
	task.Frequency = ScheduleWeekly
	task.FirstAt = date(1, 23, 30).UTC() // Monday in UTC, Sunday in Havana.
	prev, next := recurringSlots(task, date(8, 23, 45), havana)
	if !prev.Equal(date(8, 23, 30)) || !next.Equal(date(15, 23, 30)) {
		t.Fatalf("weekly anchor was not converted into the schedule location: %v / %v", prev, next)
	}
}

func TestIdleScheduledStoreDoesNotWriteTaskFile(t *testing.T) {
	s := NewScheduledStore(t.TempDir(), t.TempDir())
	now := time.Now()
	if ok, err := s.AcquireRunner(now); !ok || err != nil {
		t.Fatalf("acquire: %v %v", ok, err)
	}
	defer s.ReleaseRunner()
	if _, run, err := s.ClaimDue(now); err != nil || run != nil {
		t.Fatalf("claim: %v %v", run, err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "tasks.json")); !os.IsNotExist(err) {
		t.Fatalf("idle workspace should not materialize tasks.json: %v", err)
	}
}

func TestScheduledStoreExternalRefreshAfterDeleteAndLostLiveSignal(t *testing.T) {
	store := NewScheduledStore(t.TempDir(), "root")
	task := ScheduledTask{Source: "claude", ExternalID: "external", Name: "triage"}
	report := []ScheduledRun{{ExternalID: "run", Status: RunRunning}}
	if err := store.UpsertExternal(task, report); err != nil {
		t.Fatal(err)
	}
	report[0].Status = RunUnknown
	if err := store.RefreshExternal(task, report); err != nil {
		t.Fatal(err)
	}
	tasks, runs, err := store.Snapshot()
	if err != nil || len(runs) != 1 || runs[0].Status != RunUnknown {
		t.Fatalf("lost live signal: %+v %v", runs, err)
	}
	if err := store.DeleteTask(tasks[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshExternal(task, report); err != nil {
		t.Fatal(err)
	}
	tasks, runs, err = store.Snapshot()
	if err != nil || len(tasks) != 0 || len(runs) != 1 {
		t.Fatalf("refresh recreated deleted task: %+v %+v %v", tasks, runs, err)
	}
	if err := store.UpsertExternal(task, report); err != nil {
		t.Fatal(err)
	}
	tasks, runs, err = store.Snapshot()
	if err != nil || len(tasks) != 1 || len(runs) != 1 || runs[0].TaskID != tasks[0].ID {
		t.Fatalf("explicit re-import duplicated orphan history: %+v %+v %v", tasks, runs, err)
	}
}

func TestScheduledStoreAdoptSourceRule(t *testing.T) {
	store := NewScheduledStore(t.TempDir(), "root")
	task := ScheduledTask{Source: "claude", ExternalID: "daily", Name: "Report", BackendID: "claude_cli", SourceSchedule: "0 9 * * *"}
	if err := store.UpsertExternal(task, nil); err != nil {
		t.Fatal(err)
	}
	tasks, _, err := store.Snapshot()
	if err != nil || len(tasks) != 1 || tasks[0].Frequency != ScheduleSource || tasks[0].Enabled || !tasks[0].NextAt.IsZero() {
		t.Fatalf("source import: %+v %v", tasks, err)
	}
	now := time.Date(2026, 5, 4, 8, 0, 0, 0, time.Local)
	if err := store.SetEnabled(tasks[0].ID, true, now); err == nil {
		t.Fatal("enabled an imported source task with an empty prompt")
	}
	change := tasks[0]
	change.Prompt = "run report"
	if _, err := store.SaveTask(change); err != nil {
		t.Fatal(err)
	}
	if err := store.SetEnabled(change.ID, true, now); err != nil {
		t.Fatal(err)
	}
	task.SourceSchedule = "0 11 * * *"
	if err := store.RefreshExternal(task, nil); err != nil {
		t.Fatal(err)
	}
	tasks, _, err = store.Snapshot()
	if err != nil || tasks[0].LocalSourceRule != "0 9 * * *" || tasks[0].SourceSchedule != task.SourceSchedule || !tasks[0].NextAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("refresh changed adopted time: %+v %v", tasks, err)
	}
	task.SourceSchedule = "unsupported provider rule"
	if err := store.RefreshExternal(task, nil); err != nil {
		t.Fatal(err)
	}
	change = tasks[0]
	change.Name = "Renamed"
	change, err = store.SaveTask(change)
	if err != nil || change.Name != "Renamed" || !change.NextAt.Equal(now.Add(time.Hour)) || change.LocalSourceRule != "0 9 * * *" {
		t.Fatalf("source change prevented editing adopted schedule: %+v %v", change, err)
	}
	if err := store.SetEnabled(change.ID, false, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetEnabled(change.ID, true, now); err != nil {
		t.Fatalf("could not resume frozen rule after source change: %v", err)
	}
	later := now.AddDate(0, 0, 7)
	if ok, err := store.AcquireRunner(later); err != nil || !ok {
		t.Fatalf("acquire: %v %v", ok, err)
	}
	defer store.ReleaseRunner()
	_, run, err := store.ClaimDue(later)
	if err != nil || run == nil || !run.ScheduledAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("missed source slot: %+v %v", run, err)
	}
	tasks, _, err = store.Snapshot()
	if err != nil || !tasks[0].NextAt.Equal(later.Add(time.Hour)) {
		t.Fatalf("source catchup left a stale next slot: %+v %v", tasks, err)
	}
}
