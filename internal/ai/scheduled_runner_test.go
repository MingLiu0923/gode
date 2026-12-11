package ai

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
)

type scheduledBackend struct {
	run func(context.Context, TurnRequest, func(Event)) error
}

func (b *scheduledBackend) ID() string                                       { return "test-scheduled" }
func (b *scheduledBackend) Kind() BackendKind                                { return BackendOpenAICompat }
func (b *scheduledBackend) Name() string                                     { return "Scheduled test backend" }
func (b *scheduledBackend) Capabilities() BackendCapabilities                { return BackendCapabilities{} }
func (b *scheduledBackend) withScheduledTools(*scheduledToolService) Backend { return b }
func (b *scheduledBackend) RunTurn(ctx context.Context, req TurnRequest, emit func(Event)) error {
	return b.run(ctx, req, emit)
}

func dueTask(t *testing.T, store *ScheduledStore, backendID string) ScheduledTask {
	t.Helper()
	task, err := store.SaveTask(ScheduledTask{
		Name: "Daily report", Prompt: "Summarize the project", BackendID: backendID, Model: "test-model",
		Mode: ModePlan, Approval: ApprovalReview,
		Frequency: ScheduleOnce, FirstAt: time.Now().Add(-time.Minute), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func awaitScheduledRun(t *testing.T, store *ScheduledStore, status RunStatus) ScheduledRun {
	t.Helper()
	timeout := time.After(5 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		_, runs, err := store.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].Status == status {
			return runs[0]
		}
		select {
		case <-timeout:
			t.Fatalf("waiting for one %s run, got %+v", status, runs)
		case <-tick.C:
		}
	}
}

func TestScheduledRunnerPersistsActualOutcome(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     RunStatus
		errorText  string
		register   bool
		backendRun func(context.Context, TurnRequest, func(Event)) error
	}{
		{"success", RunSucceeded, "", true, func(_ context.Context, _ TurnRequest, emit func(Event)) error {
			emit(Event{Kind: EventTextDelta, Text: "Report ready"})
			emit(Event{Kind: EventDone})
			return nil
		}},
		{"returned failure", RunFailed, "offline", true, func(context.Context, TurnRequest, func(Event)) error {
			return errors.New("offline")
		}},
		{"streamed failure", RunFailed, "step limit", true, func(_ context.Context, _ TurnRequest, emit func(Event)) error {
			emit(Event{Kind: EventError, Err: "step limit"})
			emit(Event{Kind: EventDone})
			return nil
		}},
		{"missing backend", RunFailed, "missing-backend", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			eng, err := engine.New(root, "gui")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = eng.Close() })
			manager := NewManager(eng, NewSessionStore(t.TempDir()), nil)
			store := NewScheduledStore(t.TempDir(), root)
			requests := make(chan TurnRequest, 1)
			backendID := "missing-backend"
			if tc.register {
				backend := &scheduledBackend{run: func(ctx context.Context, req TurnRequest, emit func(Event)) error {
					requests <- req
					return tc.backendRun(ctx, req, emit)
				}}
				manager.RegisterBackend(backend)
				backendID = backend.ID()
			}
			task := dueTask(t, store, backendID)
			task.ScopeRoot = eng.WorkspaceRoots()[0].Name
			if _, err := store.SaveTask(task); err != nil {
				t.Fatal(err)
			}
			runner := StartScheduledRunner(manager, store, root, nil)
			t.Cleanup(runner.Close)
			run := awaitScheduledRun(t, store, tc.status)
			if run.FinishedAt.Before(run.StartedAt) || run.TaskID != task.ID || !strings.Contains(run.Error, tc.errorText) {
				t.Fatalf("incorrect history entry: %+v", run)
			}
			if !tc.register && (run.ErrorText(false) == run.ErrorText(true) || !strings.Contains(run.ErrorText(false), backendID)) {
				t.Fatalf("missing localized history for scheduler error: %+v", run)
			}
			if tc.register && run.ErrorZh != "" {
				t.Fatalf("scheduler translated model output: %+v", run)
			}
			session, err := manager.Store().Load(root, run.SessionID)
			if err != nil || len(session.Messages) != 2 || session.Messages[0].Text != task.Prompt || !session.Messages[1].Done {
				t.Fatalf("missing final transcript: %+v, %v", session, err)
			}
			if !strings.Contains(session.Messages[1].Error, tc.errorText) {
				t.Errorf("transcript did not preserve %q: %+v", tc.errorText, session.Messages[1])
			}
			if tc.register {
				req := <-requests
				if req.SessionID != run.SessionID || req.PrimaryRoot != root || req.Approval != task.Approval ||
					req.Mode != task.Mode || req.Model != task.Model || req.ScopeRoot != task.ScopeRoot || len(req.History) != 0 {
					t.Fatalf("wrong scheduled session configuration: %+v", req)
				}
			}
		})
	}
}

func TestScheduledRunnerRejectsDetachedScope(t *testing.T) {
	root := t.TempDir()
	eng, err := engine.New(root, "gui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	manager := NewManager(eng, NewSessionStore(t.TempDir()), nil)
	called := make(chan struct{}, 1)
	backend := &scheduledBackend{run: func(context.Context, TurnRequest, func(Event)) error {
		called <- struct{}{}
		return nil
	}}
	manager.RegisterBackend(backend)
	store := NewScheduledStore(t.TempDir(), root)
	task := dueTask(t, store, backend.ID())
	task.ScopeRoot = "detached-project"
	if _, err := store.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	runner := StartScheduledRunner(manager, store, root, nil)
	t.Cleanup(runner.Close)
	run := awaitScheduledRun(t, store, RunFailed)
	if !strings.Contains(run.Error, task.ScopeRoot) || len(called) != 0 {
		t.Fatalf("scheduled turn executed in the wrong root: %+v", run)
	}
}

func TestScheduledTranscriptRefreshFromOwnerWindow(t *testing.T) {
	store, root := NewSessionStore(t.TempDir()), t.TempDir()
	viewer := NewManager(nil, store, nil)
	s := NewDraftSession(root, "fixture", BackendOpenAICompat, "", ModeAsk, ApprovalReview)
	s.Messages = []Message{{Role: "user", Text: "report"}}
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	viewer.GetRuntime(root, s.ID)
	s.Messages = append(s.Messages, Message{Role: "assistant", Text: "finished", Done: true})
	s.UpdatedAt = s.UpdatedAt.Add(time.Second)
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	viewer.RefreshScheduledTranscript(root, s.ID)
	snapshot, _, _, ok := viewer.SnapshotSession(s.ID)
	if !ok || len(snapshot.Messages) != 2 || !snapshot.Messages[1].Done {
		t.Fatalf("second window shows stale history: %+v", snapshot)
	}
}

func TestScheduledRunnerWaitsForInteractiveChatAndInterruptsOnClose(t *testing.T) {
	root := t.TempDir()
	eng, err := engine.New(root, "gui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	manager := NewManager(eng, NewSessionStore(t.TempDir()), nil)
	started := make(chan TurnRequest, 2)
	releaseInteractive := make(chan struct{})
	backend := &scheduledBackend{run: func(ctx context.Context, req TurnRequest, _ func(Event)) error {
		started <- req
		if req.Prompt == "interactive" {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-releaseInteractive:
				return nil
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}}
	manager.RegisterBackend(backend)
	interactive := NewDraftSession(root, backend.ID(), backend.Kind(), "", ModeAsk, ApprovalReadOnly)
	if err := manager.SendPrompt(interactive, backend.ID(), "interactive", nil, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Cancel(interactive.ID) })
	<-started
	store := NewScheduledStore(t.TempDir(), root)
	dueTask(t, store, backend.ID())
	owner := make(chan struct{}, 1)
	runner := StartScheduledRunner(manager, store, root, func() {
		select {
		case owner <- struct{}{}:
		default:
		}
	})
	t.Cleanup(runner.Close)
	select {
	case <-owner:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not start")
	}
	if _, runs, err := store.Snapshot(); err != nil || len(runs) != 0 {
		t.Fatalf("background turn claimed during foreground conversation: %+v, %v", runs, err)
	}
	close(releaseInteractive)
	deadline := time.After(5 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for manager.IsRunning(interactive.ID) {
		select {
		case <-deadline:
			t.Fatal("foreground conversation did not finish")
		case <-tick.C:
		}
	}
	runner.Wake()
	select {
	case req := <-started:
		if req.SessionID == interactive.ID || len(req.History) > 0 {
			t.Fatalf("scheduled turn reused interactive chat: %+v", req)
		}
	case <-deadline:
		t.Fatal("scheduled turn did not start")
	}
	run := awaitScheduledRun(t, store, RunRunning)
	runner.Close()
	if final := awaitScheduledRun(t, store, RunInterrupted); final.ID != run.ID || final.FinishedAt.IsZero() {
		t.Fatalf("shutdown did not finalize the active run: %+v", final)
	}
}

func TestScheduledCheckpointDoesNotCaptureInteractiveEdits(t *testing.T) {
	for _, mode := range []AgentMode{ModeAgent, ModeAsk} {
		t.Run(string(mode), func(t *testing.T) {
			root := t.TempDir()
			eng, err := engine.New(root, "gui")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = eng.Close() })
			manager := NewManager(eng, NewSessionStore(t.TempDir()), nil)
			started := make(chan struct{})
			interactiveDone := make(chan struct{})
			backend := &scheduledBackend{run: func(ctx context.Context, req TurnRequest, _ func(Event)) error {
				if req.Prompt == "scheduled" {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				}
				close(interactiveDone)
				return nil
			}}
			manager.RegisterBackend(backend)
			scheduled := NewDraftSession(root, backend.ID(), backend.Kind(), "", mode, ApprovalReview)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			permission := (ScheduledTask{Mode: mode, Approval: ApprovalReview}).EffectivePermission()
			env := &scheduledEnvironment{service: newWorkspaceTaskService(eng, manager.broker, TurnRequest{schedulePermission: permission}), permission: permission}
			defer env.close()
			if err := manager.sendPrompt(ctx, scheduled, backend.ID(), "scheduled", nil, false, done, env); err != nil {
				t.Fatal(err)
			}
			<-started
			checkpoint := eng.ActiveCheckpointTurnID()
			fg := NewDraftSession(root, backend.ID(), backend.Kind(), "", ModeAgent, ApprovalReview)
			err = manager.SendPrompt(fg, backend.ID(), "foreground", nil, false)
			if mode == ModeAgent {
				if err == nil || checkpoint == "" || eng.ActiveCheckpointTurnID() != checkpoint || len(fg.Messages) > 0 {
					t.Fatal("an interactive edit replaced the active scheduled checkpoint")
				}
			} else if err != nil || checkpoint != "" {
				t.Fatalf("read-only scheduled turn blocked an interactive turn: %v", err)
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if mode == ModeAgent {
				if err := manager.SendPrompt(fg, backend.ID(), "foreground", nil, false); err != nil {
					t.Fatalf("interactive turn could not retry: %v", err)
				}
			}
			<-interactiveDone
			// The backend returns before the manager's transcript-save goroutine finishes.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				saved, err := manager.Store().Load(root, fg.ID)
				if err == nil && len(saved.Messages) > 1 && saved.Messages[1].Done {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatal("interactive result did not persist")
		})
	}
}
