package ai

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// A real workspace task service shares the editor engine with the foreground
// chat. Hold the backend open until cancellation so dispatch ordering is exact.
type scheduledChatFixture struct {
	manager     *Manager
	service     *scheduledToolService
	task        *Session
	started     chan TurnRequest
	releaseChat chan struct{}
	stopTask    func()
}

func startScheduledChatFixture(t *testing.T, mode AgentMode) *scheduledChatFixture {
	t.Helper()
	root := t.TempDir()
	eng, err := engine.New(root, "gui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	eng.SetMCPPolicy("Auto", true)
	f := &scheduledChatFixture{
		manager:     NewManager(eng, NewSessionStore(t.TempDir()), nil),
		started:     make(chan TurnRequest, 3),
		releaseChat: make(chan struct{}),
	}
	t.Cleanup(f.manager.Close)
	backend := &scheduledBackend{run: func(ctx context.Context, req TurnRequest, emit func(Event)) error {
		f.started <- req
		switch req.Prompt {
		case "scheduled":
			<-ctx.Done()
			return ctx.Err()
		case "foreground":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-f.releaseChat:
			}
		}
		emit(Event{Kind: EventTextDelta, Text: "reply"})
		return nil
	}}
	f.manager.RegisterBackend(backend)
	f.task = NewDraftSession(root, backend.ID(), backend.Kind(), "", mode, ApprovalAuto)
	permission := (ScheduledTask{Mode: mode, Approval: f.task.Approval}).EffectivePermission()
	f.service = newWorkspaceTaskService(eng, f.manager.broker, TurnRequest{
		SessionID: f.task.ID, Mode: mode, Approval: f.task.Approval, schedulePermission: permission,
	})
	env := &scheduledEnvironment{service: f.service, permission: permission}
	t.Cleanup(env.close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	if err := f.manager.sendPrompt(ctx, f.task, backend.ID(), "scheduled", nil, false, done, env); err != nil {
		cancel()
		t.Fatal(err)
	}
	f.stopTask = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("wrong task outcome: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("scheduled task did not stop")
		}
	})
	t.Cleanup(f.stopTask)
	return f
}

func (f *scheduledChatFixture) next(t *testing.T, prompt string) TurnRequest {
	t.Helper()
	select {
	case req := <-f.started:
		if req.Prompt != prompt {
			t.Fatalf("got %q, want %q", req.Prompt, prompt)
		}
		return req
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not start", prompt)
		return TurnRequest{}
	}
}

func TestSendPromptWaitDuringScheduledRun(t *testing.T) {
	f := startScheduledChatFixture(t, ModeAgent)
	task := f.next(t, "scheduled")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A scheduled session cannot complete another blocking caller's channel
	// or turn its follow-up into an ordinary interactive prompt.
	if err := f.manager.SendPromptWait(ctx, f.task, f.task.BackendID, "duplicate", nil); err == nil || ctx.Err() != nil {
		t.Fatalf("reentered active scheduled session: %v", err)
	}
	if err := f.manager.SendPrompt(f.task, f.task.BackendID, "duplicate", nil, false); err == nil || f.manager.QueueFollowUp(task.SessionID, "duplicate") {
		t.Fatal("accepted an interactive prompt on the running scheduled session")
	}
	if _, _, queue, _ := f.manager.SnapshotSession(task.SessionID); len(queue) != 0 {
		t.Fatal("queued a hidden turn on the scheduled session")
	}

	fg := NewDraftSession(task.PrimaryRoot, f.task.BackendID, BackendOpenAICompat, "", ModeAgent, ApprovalReview)
	if err := f.manager.SendPromptWait(ctx, fg, fg.BackendID, "workflow", nil); err != nil {
		t.Fatalf("workflow blocked by unrelated scheduled turn: %v", err)
	}
	saved, err := f.manager.Store().Load(task.PrimaryRoot, fg.ID)
	if err != nil || len(saved.Messages) != 2 || !saved.Messages[1].Done || saved.Messages[1].PlainText() != "reply" || !f.manager.IsRunning(task.SessionID) {
		t.Fatalf("workflow did not finish independently: %+v, %v", saved, err)
	}
}

func TestScheduledCheckpointDoesNotCaptureInteractiveEdits(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      AgentMode
		taskFirst bool
	}{
		{"task cancelled first", ModeAgent, true},
		{"chat finishes first", ModeAgent, false},
		{"read-only task", ModeAsk, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startScheduledChatFixture(t, tc.mode)
			task := f.next(t, "scheduled")
			eng := f.manager.eng
			files := []string{"task.txt", "chat.txt", "late.txt"}
			for _, file := range files {
				if err := os.WriteFile(filepath.Join(task.PrimaryRoot, file), []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Native MCP requests have fresh contexts, independent of RunTurn.
			edit := func(svc engine.Service, file, value string) error {
				_, err := svc.EditFile(context.Background(), engine.EditRequest{Path: file, FullFile: true, NewText: value})
				return err
			}
			if tc.mode == ModeAgent {
				if err := edit(f.service, "task.txt", "task started"); err != nil {
					t.Fatal(err)
				}
			}
			fg := NewDraftSession(task.PrimaryRoot, f.task.BackendID, BackendOpenAICompat, "", ModeAgent, ApprovalAuto)
			if err := f.manager.SendPrompt(fg, fg.BackendID, "foreground", nil, false); err != nil {
				t.Fatalf("chat blocked by running task: %v", err)
			}
			defer f.manager.Cancel(fg.ID)
			chat := f.next(t, "foreground")
			if !f.manager.IsRunning(task.SessionID) || chat.SessionID != fg.ID || chat.TurnID == task.TurnID || eng.ActiveCheckpointTurnID() != chat.TurnID {
				t.Fatal("foreground did not start independently")
			}
			if task.DrainSteer != nil || chat.DrainSteer == nil {
				t.Fatal("only the interactive turn may receive mid-turn follow-ups")
			}
			if err := edit(eng, "chat.txt", "from chat"); err != nil {
				t.Fatal(err)
			}
			if tc.mode == ModeAgent {
				if err := edit(f.service, "task.txt", "from task"); err != nil {
					t.Fatal(err)
				}
				if err := edit(f.service, "chat.txt", "overwrite"); err == nil {
					t.Fatal("task overwrote a file owned by active chat")
				}
				if err := edit(eng, "task.txt", "overwrite"); err == nil {
					t.Fatal("chat overwrote a file owned by active task")
				}
			} else if err := edit(f.service, "task.txt", "forbidden"); err == nil {
				t.Fatal("read-only task edited the workspace")
			}

			chatPaths, taskPaths := []string{"chat.txt"}, []string{"task.txt"}
			if tc.taskFirst {
				f.stopTask()
				if eng.ActiveCheckpointTurnID() != chat.TurnID || !f.manager.IsRunning(fg.ID) {
					t.Fatal("cancelling the task stopped the active chat")
				}
				if err := edit(eng, "late.txt", "chat still running"); err != nil {
					t.Fatal(err)
				}
				chatPaths = append(chatPaths, "late.txt")
			}
			att := ContextAttachment{Kind: "file", Label: "test", Content: "chat attachment"}
			if !f.manager.QueueFollowUp(fg.ID, "steer", att) {
				t.Fatal("could not add a mid-turn message")
			}
			if got := chat.DrainSteer(); len(got) != 1 || got[0].Text != "steer" || len(got[0].Attachments) != 1 || got[0].Attachments[0].Content != att.Content {
				t.Fatalf("misrouted mid-turn message: %+v", got)
			}
			if !f.manager.QueueFollowUp(fg.ID, "follow-up", att) {
				t.Fatal("could not queue follow-up")
			}
			close(f.releaseChat)
			follow := f.next(t, "follow-up")
			if follow.SessionID != fg.ID || len(follow.Attachments) != 1 || follow.Attachments[0].Content != att.Content {
				t.Fatal("queued chat attachment was lost or misrouted")
			}
			// Completion of the backend precedes final transcript persistence.
			deadline := time.Now().Add(5 * time.Second)
			for {
				saved, err := f.manager.Store().Load(task.PrimaryRoot, fg.ID)
				if err == nil && len(saved.Messages) == 4 && saved.Messages[3].Done {
					if saved.Messages[0].CheckpointID != chat.TurnID || saved.Messages[3].PlainText() != "reply" {
						t.Fatal("chat transcript lost its own checkpoint or reply")
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("chat result did not persist: %v", err)
				}
				time.Sleep(5 * time.Millisecond)
			}
			if eng.ActiveCheckpointTurnID() != "" {
				t.Fatal("stale foreground checkpoint")
			}
			if !tc.taskFirst {
				if !f.manager.IsRunning(task.SessionID) {
					t.Fatal("chat completion stopped the task")
				}
				if tc.mode == ModeAgent {
					if err := edit(f.service, "late.txt", "task still running"); err != nil {
						t.Fatal(err)
					}
					taskPaths = []string{"late.txt", "task.txt"}
				}
				f.stopTask()
			}

			restore := func(id string, want []string) {
				t.Helper()
				paths, err := eng.RestoreToCheckpoint(id)
				if err != nil || !slices.Equal(paths, want) {
					t.Fatalf("restored %v, want %v: %v", paths, want, err)
				}
			}
			restore(chat.TurnID, chatPaths)
			if tc.mode == ModeAgent {
				r, err := eng.ReadFile(context.Background(), "task.txt", 0, 0)
				if err != nil || r.Content != "from task" {
					t.Fatalf("chat rollback changed task edits: %v", err)
				}
				restore(task.TurnID, taskPaths)
			} else if len(eng.ListCheckpoints(task.SessionID)) != 0 {
				t.Fatal("read-only task created a checkpoint")
			}
			for _, file := range files {
				r, err := eng.ReadFile(context.Background(), file, 0, 0)
				if err != nil || r.Content != "original" {
					t.Fatalf("failed to restore %s: %v", file, err)
				}
			}
		})
	}
}
