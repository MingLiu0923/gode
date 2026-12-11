package ai

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

var errScheduledBusy = errors.New("an AI conversation is running")

// ScheduledRunner executes one task at a time while this workspace is open.
// Only the window holding the store's runner lock may claim and recover runs.
type ScheduledRunner struct {
	manager  *Manager
	store    *ScheduledStore
	root     string
	onChange func()
	cancel   context.CancelFunc
	wake     chan struct{}
	done     chan struct{}
	errMu    sync.Mutex
	lastErr  error
}

func StartScheduledRunner(manager *Manager, store *ScheduledStore, root string, onChange func()) *ScheduledRunner {
	ctx, cancel := context.WithCancel(context.Background())
	r := &ScheduledRunner{
		manager: manager, store: store, root: root, onChange: onChange,
		cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	go r.loop(ctx)
	return r
}

// Wake requests an immediate scan after a schedule changes in this window.
func (r *ScheduledRunner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Stop prevents new runs and cancels the active turn without waiting on the GUI thread.
func (r *ScheduledRunner) Stop() { r.cancel() }

// Close waits until any active turn and its history update finish before
// another window can assume ownership of the workspace's scheduled tasks.
func (r *ScheduledRunner) Close() {
	r.cancel()
	<-r.done
}

// Err returns the last scheduling/storage error, separate from per-run failures.
func (r *ScheduledRunner) Err() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	return r.lastErr
}

func (r *ScheduledRunner) setError(err error) {
	r.errMu.Lock()
	prev := r.lastErr
	r.lastErr = err
	r.errMu.Unlock()
	if (prev == nil) != (err == nil) || (err != nil && prev.Error() != err.Error()) {
		r.notify()
	}
}

func (r *ScheduledRunner) notify() {
	if r.onChange != nil {
		r.onChange()
	}
}

func (r *ScheduledRunner) loop(ctx context.Context) {
	defer close(r.done)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	owner := false
	for ctx.Err() == nil {
		var err error
		if !owner {
			owner, err = r.store.AcquireRunner(time.Now())
			if owner {
				defer r.store.ReleaseRunner()
				r.notify()
			}
		}
		if owner && !r.manager.AnyRunning() {
			var task *ScheduledTask
			var run *ScheduledRun
			task, run, err = r.store.ClaimDue(time.Now())
			if err == nil && run != nil {
				r.notify()
				r.execute(ctx, *task, *run, ticker.C)
				continue
			}
		}
		r.setError(err)
		r.wait(ctx, ticker.C)
	}
}

func (r *ScheduledRunner) wait(ctx context.Context, tick <-chan time.Time) {
	select {
	case <-ctx.Done():
	case <-r.wake:
	case <-tick:
	}
}

func (r *ScheduledRunner) execute(ctx context.Context, task ScheduledTask, run ScheduledRun, tick <-chan time.Time) {
	if strings.HasPrefix(task.BackendID, "acp:") && r.manager.Backend(task.BackendID) == nil {
		r.manager.discoverScheduledACP(ctx, task.BackendID)
	}
	session := &Session{
		ID: run.SessionID, WorkspaceRoot: r.root, Title: task.Name, ScopeRoot: task.ScopeRoot,
		BackendID: task.BackendID, Model: task.Model, Mode: task.Mode, Approval: task.Approval,
		Effort: task.Effort, ServiceTier: task.ServiceTier, CreatedAt: run.StartedAt, UpdatedAt: run.StartedAt,
	}
	finished := make(chan error, 1)
	err := task.applySchedulePermission()
	var environment *scheduledEnvironment
	if err == nil {
		session.Approval = task.Approval
		if task.Permission == ScheduleReadOnly && session.Mode != ModePlan {
			session.Mode = ModeAsk
		}
		environment, err = r.prepareEnvironment(ctx, task, run)
		if err == nil && environment != nil && environment.isolated {
			session.WorkspaceRoot = environment.service.RootDir()
			session.ScopeRoot = ""
		}
	}

	submitted := false
	for err == nil {
		if err = ctx.Err(); err != nil {
			break
		}
		err = r.manager.sendPrompt(ctx, session, task.BackendID, task.Prompt, nil, false, finished, environment)
		if !errors.Is(err, errScheduledBusy) {
			if err == nil {
				submitted = true
				err = <-finished
			}
			break
		}
		// A foreground turn may have started between checking and claiming.
		r.wait(ctx, tick)
		err = nil
	}
	if environment != nil {
		environment.close()
		if !submitted && environment.discardUnstarted != nil {
			err = errors.Join(err, environment.discardUnstarted())
		}
	}
	if err != nil && !submitted {
		// The run already has a session ID. Preserve what it attempted and why
		// it failed even when backend/checkout initialization never completed.
		if run.ExecutionRoot != "" {
			session.WorkspaceRoot = run.ExecutionRoot
		}
		session.Messages = []Message{
			{Role: "user", Text: task.Prompt, Done: true, CreatedAt: run.StartedAt},
			{Role: "assistant", Error: err.Error(), Done: true, CreatedAt: time.Now()},
		}
		err = errors.Join(err, r.manager.store.Save(session))
	}
	status := RunSucceeded
	if errors.Is(err, context.Canceled) {
		status = RunInterrupted
	} else if err != nil {
		status = RunFailed
	}
	detail, detailZh := ScheduleErrorText(err, true), ScheduleErrorText(err, false)
	if detailZh == detail {
		detailZh = ""
	}
	finishedAt := time.Now()
	for {
		err = r.store.finishRun(run.ID, status, detail, detailZh, finishedAt)
		r.setError(err)
		if err == nil || ctx.Err() != nil {
			break
		}
		// A transient disk error must not turn a completed task into a second execution.
		r.wait(ctx, tick)
	}
	r.notify()
}

func (m *Manager) discoverScheduledACP(ctx context.Context, backendID string) {
	m.mu.RLock()
	cfg, configured := m.lastCfg, m.hasCfg
	m.mu.RUnlock()
	if !configured || cfg.DisabledCLIs[backendID] {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	list := DiscoverACPCLIs(probeCtx, DiscoverACPOptions{DisabledCLIs: cfg.DisabledCLIs, CustomACPs: cfg.CustomACPs})
	for _, entry := range list {
		if entry.ID == backendID && entry.Enabled && ctx.Err() == nil {
			m.SetDiscoveredACP(list)
			return
		}
	}
}

// RefreshScheduledTranscript picks up a turn completed by a different window.
// A newer local edit or live turn remains authoritative in this window.
func (m *Manager) RefreshScheduledTranscript(root, sessionID string) {
	saved, err := m.store.Load(root, sessionID)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rt := m.sessions[sessionID]
	if rt == nil {
		m.sessions[sessionID] = &SessionRuntime{Session: saved}
	} else if !rt.Running && saved.UpdatedAt.After(rt.Session.UpdatedAt) {
		rt.Session = saved
	}
}
