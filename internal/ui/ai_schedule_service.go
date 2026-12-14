package ui

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/config"
)

type scheduleImportState struct {
	loading      bool
	items        []ai.ExternalSchedule
	err          string
	scroll       ui.ScrollState
	sourceFilter string
	statusFilter string
}

type workspaceSchedules struct {
	snapshotMu                  sync.Mutex
	snapshotSeq                 uint64 // protected by snapshotMu
	appliedSeq                  uint64 // UI thread only
	ioMu                        sync.Mutex
	ioClosing                   bool
	uiIO                        sync.WaitGroup
	reading, readAgain, writing bool // UI thread only
	approvalID                  string
	watchDone                   chan struct{}
	store                       *ai.ScheduledStore
	sources                     *ai.ScheduleSources
	runner                      *ai.ScheduledRunner
	ctx                         context.Context
	cancel                      context.CancelFunc
	inspect                     chan struct{}
	refresh                     chan struct{}
	active                      map[string]bool // touched on the UI thread only
}

func (a *App) workspaceScheduleStore() *workspaceSchedules {
	if a.schedules == nil {
		base := ""
		if a.cfgPath != "" && a.cfgPath != config.DefaultPath() {
			base = filepath.Join(filepath.Dir(a.cfgPath), "ai_schedules")
		}
		ctx, cancel := context.WithCancel(context.Background())
		a.schedules = &workspaceSchedules{
			store: ai.NewScheduledStore(base, a.eng.RootDir()), sources: ai.LocalScheduleSources(),
			ctx: ctx, cancel: cancel, inspect: make(chan struct{}, 1), refresh: make(chan struct{}, 1),
		}
	}
	return a.schedules
}

func (a *App) startWorkspaceSchedules() {
	s := a.workspaceScheduleStore()
	if s.runner != nil {
		return
	}
	a.eng.StartBackgroundService(func() func() {
		s.runner = ai.StartScheduledRunner(a.ai.mgr, s.store, a.eng.RootDir(), func() {
			a.postUI(func() {
				if a.schedules == s {
					a.scheduleStatusChanged(s)
				}
			})
		})
		s.watchDone = make(chan struct{})
		go func() { defer close(s.watchDone); a.watchScheduleSources(s) }()
		return s.close
	})
}

func (a *App) detachWorkspaceSchedules() *workspaceSchedules {
	s := a.schedules
	if s != nil {
		s.cancel()
		if s.runner != nil {
			s.runner.Stop()
		}
	}
	a.schedules = nil
	a.scheduleImport = scheduleImportState{}
	return s
}

func (s *workspaceSchedules) close() {
	if s == nil {
		return
	}
	s.cancel()
	if s.runner != nil {
		s.runner.Close()
	}
	if s.watchDone != nil {
		<-s.watchDone
	}
	s.drainUIIO()
}

type scheduleSnapshot struct {
	seq       uint64
	tasks     []ai.ScheduledTask
	runs      []ai.ScheduledRun
	retention int
	err       error
}

func (s *workspaceSchedules) snapshot(runner *ai.ScheduledRunner) scheduleSnapshot {
	s.snapshotMu.Lock()
	defer s.snapshotMu.Unlock()
	s.snapshotSeq++
	tasks, runs, retention, err := s.store.SnapshotWithRetention()
	if err == nil && runner != nil {
		err = runner.Err()
	}
	return scheduleSnapshot{seq: s.snapshotSeq, tasks: tasks, runs: runs, retention: retention, err: err}
}

func (s *workspaceSchedules) startUIIO() bool {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	if s.ioClosing || s.ctx.Err() != nil {
		return false
	}
	s.uiIO.Add(1)
	return true
}

func (s *workspaceSchedules) drainUIIO() {
	s.ioMu.Lock()
	s.ioClosing = true
	s.ioMu.Unlock()
	s.uiIO.Wait()
}

// Snapshot reads are disposable after a workspace switch. An accepted user
// write finishes on its original store even if the window is already closed.
func (a *App) scheduleIO(s *workspaceSchedules, work, apply func()) {
	a.runScheduleIO(s, false, work, apply)
}

func (a *App) runScheduleIO(s *workspaceSchedules, committed bool, work, apply func()) {
	if !s.startUIIO() {
		return
	}
	run := func() bool {
		defer s.uiIO.Done()
		if committed || s.ctx.Err() == nil {
			work()
		}
		return s.ctx.Err() == nil
	}
	complete := func() {
		if a.schedules == s && s.ctx.Err() == nil {
			apply()
		}
	}
	if a.win == nil {
		if run() {
			complete()
		}
		return
	}
	go func() {
		if run() {
			a.postUI(complete)
		}
	}()
}

func (a *App) scheduleStatusChanged(s *workspaceSchedules) {
	if s.reading {
		s.readAgain = true
		return
	}
	s.reading = true
	runner := s.runner
	var snapshot scheduleSnapshot
	a.scheduleIO(s, func() { snapshot = s.snapshot(runner) }, func() {
		s.reading = false
		a.applyScheduleSnapshot(s, snapshot)
		if s.readAgain {
			s.readAgain = false
			a.scheduleStatusChanged(s)
		}
	})
}

func (a *App) applyScheduleSnapshot(s *workspaceSchedules, snapshot scheduleSnapshot) {
	if snapshot.seq != 0 {
		if snapshot.seq < s.appliedSeq {
			return
		}
		s.appliedSeq = snapshot.seq
	}
	view := &a.ai.schedules
	if snapshot.err != nil {
		view.readError = scheduleErrorText(snapshot.err)
		return
	}
	view.readError = ""
	view.tasks, view.runs, view.retentionDays = snapshot.tasks, snapshot.runs, snapshot.retention
	view.running = nil
	active := make(map[string]bool)
	for _, run := range view.runs {
		if view.page == "transcript" && view.transcriptRun.ID != "" && run.ID == view.transcriptRun.ID {
			view.transcriptRun = run
		}
		if run.Status == ai.RunRunning {
			view.running = append(view.running, run)
			active[run.ID] = true
			if !s.active[run.ID] {
				a.notifyToast(a.tr("定时任务运行中", "Scheduled task running"), run.TaskName, "info")
			}
		} else if a.ai.popover == "schedules" && view.page == "transcript" && s.active[run.ID] {
			if run.SessionID != "" && run.SessionID == view.transcriptID {
				root := a.eng.RootDir()
				if run.ExecutionRoot != "" {
					root = run.ExecutionRoot
				}
				mgr := a.ai.mgr
				a.scheduleIO(s, func() { mgr.RefreshScheduledTranscript(root, run.SessionID) }, func() {})
			} else if run.SessionID == "" && run.ID == view.transcriptRun.ID {
				a.reloadActiveScheduleTranscript()
			}
		}
	}
	s.active = active
	a.notifyScheduleApproval()
}

func (a *App) changeSchedule(work func(*ai.ScheduledStore) error, done func(error)) {
	s := a.workspaceScheduleStore()
	if s.writing {
		done(errors.New(a.tr("正在保存任务更改，请稍后重试。", "A task change is being saved. Try again shortly.")))
		return
	}
	s.writing = true
	var err error
	runner := s.runner
	var snapshot scheduleSnapshot
	a.runScheduleIO(s, true, func() {
		err = work(s.store)
		if err == nil && s.ctx.Err() == nil {
			snapshot = s.snapshot(runner)
		}
	}, func() {
		s.writing = false
		if err == nil {
			a.applyScheduleSnapshot(s, snapshot)
			if s.runner != nil {
				s.runner.Wake()
			}
		}
		done(err)
	})
}

func (a *App) saveAISchedule(task ai.ScheduledTask, done func(error)) {
	validate := a.scheduleValidator()
	if err := validate(task); err != nil {
		done(err)
		return
	}
	a.changeSchedule(func(store *ai.ScheduledStore) error { _, err := store.SaveTask(task); return err }, done)
}

func (a *App) scheduleValidator() func(ai.ScheduledTask) error {
	mgr, roots := a.ai.mgr, a.eng.WorkspaceRoots()
	return func(task ai.ScheduledTask) error {
		if err := validateScheduleSettingsFor(mgr, task); err != nil {
			return err
		}
		if task.ScopeRoot != "" {
			for _, root := range roots {
				if task.ScopeRoot == root.Name {
					return nil
				}
			}
			return errors.New(tr("任务指定的目录已从工作区移除。", "The task's selected root is no longer attached."))
		}
		return nil
	}
}

func (a *App) setAIScheduleEnabled(id string, enabled bool, done func(error)) {
	validate := a.scheduleValidator()
	a.changeSchedule(func(store *ai.ScheduledStore) error {
		return store.SetEnabledChecked(id, enabled, time.Now(), validate)
	}, done)
}
func (a *App) refreshScheduleRunningNow() {
	s := a.workspaceScheduleStore()
	if s.runner == nil {
		a.scheduleStatusChanged(s)
		return
	}
	if s.refresh != nil {
		select {
		case s.refresh <- struct{}{}:
		default:
		}
	} else {
		a.scheduleStatusChanged(s)
	}
}

func (a *App) openScheduleImport() {
	a.ai.popover = "schedule-import"
	a.scheduleImport.loading = true
	a.scheduleImport.err = ""
	s := a.workspaceScheduleStore()
	if s.runner == nil { // The headless view also supports an explicit refresh.
		var items []ai.ExternalSchedule
		var err error
		a.scheduleIO(s, func() { items, err = s.sources.Scan(s.ctx, true, true) }, func() { a.displayScheduleCandidates(items, err) })
		return
	}
	select {
	case s.inspect <- struct{}{}:
	default:
	}
}

func (a *App) displayScheduleCandidates(items []ai.ExternalSchedule, err error) {
	a.scheduleImport.items = items
	a.scheduleImport.loading = false
	a.scheduleImport.err = ""
	if err != nil {
		a.scheduleImport.err = scheduleErrorText(err)
	}
}

// The watcher owns its last observed state. Compare on this goroutine rather
// than asking the window to read the store again on every idle tick.
type schedulePoll struct {
	snapshot    scheduleSnapshot
	scanError   string
	initialized bool
}

func (p *schedulePoll) changed(snapshot scheduleSnapshot, scanErr error) bool {
	errorText := func(err error) string {
		if err == nil {
			return ""
		}
		return err.Error()
	}
	previous := p.snapshot
	change := !p.initialized || p.scanError != errorText(scanErr) || errorText(previous.err) != errorText(snapshot.err) ||
		previous.retention != snapshot.retention || !reflect.DeepEqual(previous.tasks, snapshot.tasks) || !reflect.DeepEqual(previous.runs, snapshot.runs)
	p.snapshot, p.scanError, p.initialized = snapshot, errorText(scanErr), true
	return change
}

func (s *workspaceSchedules) pollSources(inspect bool, last *schedulePoll, publish func([]ai.ExternalSchedule, scheduleSnapshot, error)) {
	snapshot := s.snapshot(s.runner)
	var items []ai.ExternalSchedule
	var scanErr error
	if snapshot.err == nil {
		imported := false
		for _, task := range snapshot.tasks {
			if task.Source != "" {
				imported = true
				break
			}
		}
		if inspect || imported {
			items, scanErr = s.syncSourceItems(inspect, snapshot.tasks, snapshot.runs)
			// A refresh can add runs or clear stale running flags.
			if imported && s.ctx.Err() == nil {
				snapshot = s.snapshot(s.runner)
			}
		}
	}
	if s.ctx.Err() != nil {
		return
	}
	if last.changed(snapshot, scanErr) || inspect {
		publish(items, snapshot, scanErr)
	}
}

func (a *App) watchScheduleSources(s *workspaceSchedules) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var last schedulePoll
	inspect := false
	for s.ctx.Err() == nil {
		show := inspect
		s.pollSources(show, &last, func(items []ai.ExternalSchedule, snap scheduleSnapshot, err error) {
			a.postUI(func() {
				if a.schedules != s || s.ctx.Err() != nil {
					return
				}
				if show {
					a.displayScheduleCandidates(items, errors.Join(snap.err, err))
				} else if a.ai.popover == "schedule-import" && !a.scheduleImport.loading {
					a.scheduleImport.err = scheduleErrorText(err)
				}
				a.applyScheduleSnapshot(s, snap)
			})
		})
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			inspect = false
		case <-s.refresh:
			inspect = false
		case <-s.inspect:
			inspect = true
		}
	}
}

func (s *workspaceSchedules) syncSourceItems(inspect bool, tasks []ai.ScheduledTask, runs []ai.ScheduledRun) ([]ai.ExternalSchedule, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	byID := make(map[string]ai.ScheduledTask)
	type sourceKey struct{ source, id string }
	imported := make(map[sourceKey]bool)
	claude, codex := inspect, inspect
	for _, task := range tasks {
		if task.Source == "" {
			continue
		}
		byID[task.ID] = task
		imported[sourceKey{task.Source, task.ExternalID}] = true
		claude = claude || task.Source == ai.ExternalSourceClaude
		codex = codex || task.Source == ai.ExternalSourceCodex
	}
	if !claude && !codex {
		return nil, nil
	}
	items, scanErr := s.sources.Scan(s.ctx, claude, codex)
	type runKey struct {
		task sourceKey
		id   string
	}
	seen := make(map[runKey]bool)
	for _, item := range items {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		key := sourceKey{item.Task.Source, item.Task.ExternalID}
		if !imported[key] {
			continue
		}
		for _, run := range item.Runs {
			if err := s.ctx.Err(); err != nil {
				return nil, err
			}
			seen[runKey{key, run.ExternalID}] = true
		}
		if err := s.store.RefreshExternalContext(s.ctx, item.Task, item.Runs); err != nil {
			return items, errors.Join(scanErr, err)
		}
	}
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	if scanErr != nil {
		return items, scanErr
	}
	// A source may rotate or remove a session file. Preserve its historical
	// record but stop advertising a running process that can no longer be seen.
	for _, run := range runs {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		task, ok := byID[run.TaskID]
		if !ok || run.Source == "" || run.Status != ai.RunRunning || seen[runKey{sourceKey{task.Source, task.ExternalID}, run.ExternalID}] {
			continue
		}
		update := ai.ScheduledRun{ExternalID: run.ExternalID, Status: ai.RunUnknown}
		if err := s.store.RefreshExternalContext(s.ctx, task, []ai.ScheduledRun{update}); err != nil {
			return items, err
		}
	}
	return items, nil
}

func (a *App) importSelectedSchedule(item ai.ExternalSchedule) {
	a.changeSchedule(func(store *ai.ScheduledStore) error { return store.UpsertExternal(item.Task, item.Runs) }, func(err error) {
		if err != nil {
			a.scheduleImport.err = scheduleErrorText(err)
			return
		}
		a.scheduleImport.err = ""
		a.notifyToast(a.tr("已同步任务和执行历史", "Task and run history synced"), item.Task.Name, "success")
	})
}

// External transcripts are contextual previews; opening one leaves the current
// conversation and composer intact. Use a stable runtime key for repeated views.
func (a *App) openExternalRun(run ai.ScheduledRun, done func(string, error)) {
	a.openExternalRunWithSource(run, func(id, _ string, err error) {
		done(id, err)
	})
}

func (a *App) openExternalRunWithSource(run ai.ScheduledRun, done func(id, sourceRoot string, err error)) {
	s := a.workspaceScheduleStore()
	mgr := a.ai.mgr
	root := a.eng.RootDir()
	load := func() (*ai.Session, string, error) {
		ext, err := s.sources.Transcript(s.ctx, run)
		if err != nil {
			return nil, "", err
		}
		session, err := ai.LoadExternalSession(ext)
		if err != nil {
			return nil, "", err
		}
		sourceRoot := session.WorkspaceRoot
		session.ID = "schedule-preview-" + run.ID
		session.WorkspaceRoot = root
		return session, sourceRoot, nil
	}
	apply := func(session *ai.Session, sourceRoot string, err error) {
		if a.schedules != s || s.ctx.Err() != nil {
			return
		}
		if err != nil {
			done("", "", err)
			return
		}
		mgr.PutSession(session)
		done(session.ID, sourceRoot, nil)
	}
	var session *ai.Session
	var sourceRoot string
	var err error
	a.scheduleIO(s, func() { session, sourceRoot, err = load() }, func() { apply(session, sourceRoot, err) })
}
