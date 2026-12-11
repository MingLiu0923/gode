package ai

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryRetentionPreservesActiveRunsAndDoesNotReimportExpiredRows(t *testing.T) {
	st := NewScheduledStore(t.TempDir(), t.TempDir())
	worktree := t.TempDir()
	marker := filepath.Join(worktree, "keep")
	if err := os.WriteFile(marker, []byte("my changes"), 0600); err != nil {
		t.Fatal(err)
	}
	task := ScheduledTask{Source: "claude", ExternalID: "example", Name: "Example"}
	now := time.Now()
	old := now.AddDate(0, 0, -31)
	runs := []ScheduledRun{
		{ExternalID: "expired", Status: RunSucceeded, FinishedAt: old},
		{ExternalID: "late-finish", Status: RunSucceeded, StartedAt: old, FinishedAt: now},
		{ExternalID: "live", Status: RunRunning, StartedAt: old},
		{ExternalID: "no-time", Status: RunUnknown},
	}
	if err := st.UpsertExternal(task, runs); err != nil {
		t.Fatal(err)
	}
	if err := st.update(func(state *scheduleState) (bool, error) {
		state.Runs = append(state.Runs, ScheduledRun{ID: "local-1", ExecutionRoot: worktree, Status: RunFailed, FinishedAt: old})
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	_, all, days, err := st.SnapshotWithRetention()
	if err != nil || len(all) != 5 || days != 0 {
		t.Fatalf("default policy: %d %d %v", days, len(all), err)
	}
	if err := st.SetHistoryRetention(30); err != nil {
		t.Fatal(err)
	}
	if err := st.RefreshExternal(task, runs); err != nil {
		t.Fatal(err)
	}
	got, err := st.read()
	if err != nil || got.RetentionDays != 30 || len(got.Runs) != 3 {
		t.Fatalf("unexpected retained history: %+v %v", got, err)
	}
	for _, r := range got.Runs {
		if r.ExternalID == "expired" || r.ID == "local-1" {
			t.Fatal("expired history resurfaced")
		}
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "my changes" {
		t.Fatal("retention touched worktree")
	}
	if err := st.SetHistoryRetention(-1); err == nil {
		t.Fatal("invalid retention accepted")
	}
	if err := st.SetHistoryRetention(0); err != nil {
		t.Fatal(err)
	}
	// Disabling the limit allows a future explicit import of provider history.
	if err := st.UpsertExternal(task, runs); err != nil {
		t.Fatal(err)
	}
	_, all, days, err = st.SnapshotWithRetention()
	if err != nil || days != 0 || len(all) != 4 {
		t.Fatal("disabling retention did not stick")
	}
}
