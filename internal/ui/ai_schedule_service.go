package ui

import (
	"context"
	"errors"
	"path/filepath"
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
	store   *ai.ScheduledStore
	sources *ai.ScheduleSources
	runner  *ai.ScheduledRunner
	ctx     context.Context
	cancel  context.CancelFunc
	inspect chan struct{}
	active  map[string]bool // touched on the UI thread only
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
			ctx: ctx, cancel: cancel, inspect: make(chan struct{}, 1),
		}
	}
	return a.schedules
}

func (a *App) startWorkspaceSchedules() {
	s := a.workspaceScheduleStore()
	if s.runner != nil {
		return
	}
	s.runner = ai.StartScheduledRunner(a.ai.mgr, s.store, a.eng.RootDir(), func() {
		a.postUI(func() {
			if a.schedules == s {
				a.scheduleStatusChanged(s)
			}
		})
	})
	go a.watchScheduleSources(s)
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
	if s != nil && s.runner != nil {
		s.runner.Close()
	}
}

func (a *App) readAISchedules() ([]ai.ScheduledTask, []ai.ScheduledRun, error) {
	s := a.workspaceScheduleStore()
	tasks, runs, err := s.store.Snapshot()
	if err == nil && s.runner != nil {
		err = s.runner.Err()
	}
	return tasks, runs, err
}

func (a *App) scheduleStatusChanged(s *workspaceSchedules) {
	a.ai.schedules.dirty = true
	a.refreshAIScheduleView()
	if a.ai.schedules.readError != "" {
		return
	}
	active := make(map[string]bool)
	for _, run := range a.ai.schedules.running {
		active[run.ID] = true
		if !s.active[run.ID] {
			a.notifyToast(a.tr("定时任务运行中", "Scheduled task running"), run.TaskName, "info")
		}
	}
	if view := &a.ai.schedules; view.page == "transcript" && view.transcriptID != "" {
		for _, run := range view.runs {
			if run.SessionID == view.transcriptID && s.active[run.ID] && !active[run.ID] {
				root := a.eng.RootDir()
				if run.ExecutionRoot != "" {
					root = run.ExecutionRoot
				}
				a.ai.mgr.RefreshScheduledTranscript(root, run.SessionID)
				break
			}
		}
	}
	s.active = active
}

func (a *App) scheduleEdited(err error) error {
	if err == nil {
		a.ai.schedules.dirty = true
		if r := a.workspaceScheduleStore().runner; r != nil {
			r.Wake()
		}
	}
	return err
}

func (a *App) saveAISchedule(task ai.ScheduledTask) error {
	if err := a.validateScheduleSettings(task); err != nil {
		return err
	}
	if task.ScopeRoot != "" {
		valid := false
		for _, r := range a.eng.WorkspaceRoots() {
			if r.Name == task.ScopeRoot {
				valid = true
				break
			}
		}
		if !valid {
			return errors.New(a.tr("任务指定的目录已从工作区移除。", "The task's selected root is no longer attached."))
		}
	}
	_, err := a.workspaceScheduleStore().store.SaveTask(task)
	return a.scheduleEdited(err)
}
func (a *App) setAIScheduleEnabled(id string, enabled bool) error {
	return a.scheduleEdited(a.workspaceScheduleStore().store.SetEnabled(id, enabled, time.Now()))
}
func (a *App) deleteAISchedule(id string) error {
	return a.scheduleEdited(a.workspaceScheduleStore().store.DeleteTask(id))
}

func (a *App) openScheduleImport() {
	a.ai.popover = "schedule-import"
	a.scheduleImport.loading = true
	a.scheduleImport.err = ""
	s := a.workspaceScheduleStore()
	if s.runner == nil { // The headless view also supports an explicit refresh.
		items, err := s.sources.Scan(s.ctx, true, true)
		a.displayScheduleCandidates(items, err)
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
		a.scheduleImport.err = err.Error()
	}
}

// Poll only sources the user imported. A manual scan also lists unimported schedules.
func (a *App) watchScheduleSources(s *workspaceSchedules) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	inspect := false
	for s.ctx.Err() == nil {
		items, err := s.syncSources(inspect)
		show := inspect
		a.postUI(func() {
			if a.schedules != s {
				return
			}
			if show {
				a.displayScheduleCandidates(items, err)
			} else if err != nil && a.ai.popover == "schedule-import" {
				a.scheduleImport.err = err.Error()
			}
			a.scheduleStatusChanged(s)
		})
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			inspect = false
		case <-s.inspect:
			inspect = true
		}
	}
}

func (s *workspaceSchedules) syncSources(inspect bool) ([]ai.ExternalSchedule, error) {
	tasks, runs, err := s.store.Snapshot()
	if err != nil {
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
			seen[runKey{key, run.ExternalID}] = true
		}
		if err := s.store.RefreshExternal(item.Task, item.Runs); err != nil {
			return items, errors.Join(scanErr, err)
		}
	}
	if scanErr != nil {
		return items, scanErr
	}
	// A source may rotate or remove a session file. Preserve its historical
	// record but stop advertising a running process that can no longer be seen.
	for _, run := range runs {
		task, ok := byID[run.TaskID]
		if !ok || run.Source == "" || run.Status != ai.RunRunning || seen[runKey{sourceKey{task.Source, task.ExternalID}, run.ExternalID}] {
			continue
		}
		update := ai.ScheduledRun{ExternalID: run.ExternalID, Status: ai.RunUnknown}
		if err := s.store.RefreshExternal(task, []ai.ScheduledRun{update}); err != nil {
			return items, err
		}
	}
	return items, nil
}

func (a *App) importSelectedSchedule(item ai.ExternalSchedule) {
	s := a.workspaceScheduleStore()
	if err := s.store.UpsertExternal(item.Task, item.Runs); err != nil {
		a.scheduleImport.err = err.Error()
		return
	}
	a.scheduleStatusChanged(s)
	a.notifyToast(a.tr("已同步任务和执行历史", "Task and run history synced"), item.Task.Name, "success")
}

// External transcripts are contextual previews; opening one leaves the current
// conversation and composer intact. Use a stable runtime key for repeated views.
func (a *App) openExternalRun(run ai.ScheduledRun, done func(string, error)) {
	s := a.workspaceScheduleStore()
	mgr := a.ai.mgr
	root := a.eng.RootDir()
	load := func() (*ai.Session, error) {
		ext, err := s.sources.Transcript(s.ctx, run)
		if err != nil {
			return nil, err
		}
		session, err := ai.LoadExternalSession(ext)
		if err != nil {
			return nil, err
		}
		session.ID = "schedule-preview-" + run.ID
		session.WorkspaceRoot = root
		return session, nil
	}
	apply := func(session *ai.Session, err error) {
		if a.schedules != s || s.ctx.Err() != nil {
			return
		}
		if err != nil {
			done("", err)
			return
		}
		mgr.PutSession(session)
		done(session.ID, nil)
	}
	if a.win == nil {
		apply(load())
		return
	}
	go func() {
		session, err := load()
		a.postUI(func() { apply(session, err) })
	}()
}
