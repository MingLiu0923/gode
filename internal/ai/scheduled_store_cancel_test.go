package ai

import (
	"context"
	"errors"
	"testing"
)

func TestScheduledSourceRefreshCancelsBeforeCommit(t *testing.T) {
	store := NewScheduledStore(t.TempDir(), t.TempDir())
	task := ScheduledTask{Source: ExternalSourceCodex, ExternalID: "task", Name: "Nightly"}
	run := ScheduledRun{ExternalID: "run", Status: RunRunning}
	if err := store.UpsertExternal(task, []ScheduledRun{run}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A cancellation after reading the state must still prevent its replacement.
	err := store.updateContext(ctx, func(state *scheduleState) (bool, error) {
		state.Runs[0].Status = RunUnknown
		cancel()
		return true, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled source update succeeded: %v", err)
	}
	run.Status = RunUnknown
	if err := store.RefreshExternalContext(ctx, task, []ScheduledRun{run}); !errors.Is(err, context.Canceled) {
		t.Fatalf("late source refresh succeeded: %v", err)
	}
	_, runs, err := store.Snapshot()
	if err != nil || len(runs) != 1 || runs[0].Status != RunRunning {
		t.Fatalf("cancelled scan overwrote live run: %+v %v", runs, err)
	}
}
