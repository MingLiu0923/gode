package ai

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gode/internal/config"
)

type ScheduleExecutionTarget string

const (
	ScheduleWorkspace ScheduleExecutionTarget = "workspace"
	ScheduleWorktree  ScheduleExecutionTarget = "worktree"
)

type ScheduleFrequency string

const (
	ScheduleOnce   ScheduleFrequency = "once"
	ScheduleDaily  ScheduleFrequency = "daily"
	ScheduleWeekly ScheduleFrequency = "weekly"
	ScheduleSource ScheduleFrequency = "source"
)

// ScheduledTask stores the prompt and assistant settings independently of the chat it was created in.
type ScheduledTask struct {
	Permission      SchedulePermission      `json:"permission,omitempty"`
	ExecutionTarget ScheduleExecutionTarget `json:"execution_target,omitempty"`
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	Prompt          string                  `json:"prompt"`
	BackendID       string                  `json:"backend_id"`
	Model           string                  `json:"model,omitempty"`
	Effort          string                  `json:"effort,omitempty"`
	ServiceTier     string                  `json:"service_tier,omitempty"`
	ScopeRoot       string                  `json:"scope_root,omitempty"`
	Mode            AgentMode               `json:"mode"`
	Approval        ApprovalPolicy          `json:"approval"`
	Frequency       ScheduleFrequency       `json:"frequency"`
	FirstAt         time.Time               `json:"first_at"`
	NextAt          time.Time               `json:"next_at"`
	Enabled         bool                    `json:"enabled"`
	Source          string                  `json:"source,omitempty"`
	ExternalID      string                  `json:"external_id,omitempty"`
	SourceSchedule  string                  `json:"source_schedule,omitempty"`
	LocalSourceRule string                  `json:"local_source_rule,omitempty"`
	SourceWorkspace string                  `json:"source_workspace,omitempty"`
	ChatProposalID  string                  `json:"chat_proposal_id,omitempty"`
}

func (t ScheduledTask) Origin() string {
	if t.Source != "" {
		return t.Source
	}
	return "gode"
}

type RunStatus string

const (
	RunRunning     RunStatus = "running"
	RunSucceeded   RunStatus = "succeeded"
	RunFailed      RunStatus = "failed"
	RunInterrupted RunStatus = "interrupted"
	RunUnknown     RunStatus = "unknown"
	RunSkipped     RunStatus = "skipped"
)

type ScheduledRun struct {
	ExecutionRoot string    `json:"execution_root,omitempty"`
	ID            string    `json:"id"`
	TaskID        string    `json:"task_id"`
	TaskName      string    `json:"task_name"`
	TaskSource    string    `json:"task_source,omitempty"`
	SessionID     string    `json:"session_id"`
	ScheduledAt   time.Time `json:"scheduled_at"`
	StartedAt     time.Time `json:"started_at"`
	FinishedAt    time.Time `json:"finished_at"`
	Status        RunStatus `json:"status"`
	Error         string    `json:"error,omitempty"`
	Source        string    `json:"source,omitempty"`
	ExternalID    string    `json:"external_id,omitempty"`
	TranscriptID  string    `json:"transcript_id,omitempty"`
	Summary       string    `json:"summary,omitempty"`
}

type scheduleState struct {
	Version int             `json:"version"`
	Tasks   []ScheduledTask `json:"tasks"`
	Runs    []ScheduledRun  `json:"runs"`
}

// ScheduledStore uses a per-workspace transaction lock for edits and a separate,
// long-lived runner lock. The OS releases both when the process exits.
type ScheduledStore struct {
	dir           string
	workspaceRoot string
	runnerMu      sync.Mutex
	runner        *os.File
}

func NewScheduledStore(baseDir, workspaceRoot string) *ScheduledStore {
	if baseDir == "" {
		baseDir = filepath.Join(filepath.Dir(config.DefaultPath()), "ai_schedules")
	}
	return &ScheduledStore{dir: filepath.Join(baseDir, workspaceHash(workspaceRoot)), workspaceRoot: workspaceRoot}
}

func (s *ScheduledStore) lock(name string, wait bool) (*os.File, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	locked, err := lockScheduleFile(f, wait)
	if !locked {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (s *ScheduledStore) read() (scheduleState, error) {
	var state scheduleState
	raw, err := os.ReadFile(filepath.Join(s.dir, "tasks.json"))
	if errors.Is(err, os.ErrNotExist) {
		return scheduleState{Version: 1}, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return state, fmt.Errorf("read scheduled tasks: %w", err)
	}
	if state.Version < 1 || state.Version > 3 {
		return state, fmt.Errorf("unsupported scheduled task file version %d", state.Version)
	}
	return state, nil
}

func (s *ScheduledStore) update(change func(*scheduleState) (bool, error)) error {
	lock, err := s.lock("tasks.lock", true)
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := s.read()
	if err != nil {
		return err
	}
	// Older runners ignore some execution restrictions. The shared transaction lock
	// prevents them from claiming newer tasks, and the version-specific runner lock
	// lets already-started legacy turns finish before the upgrade.
	upgrading := state.Version < 3
	if upgrading {
		if slices.ContainsFunc(state.Runs, func(r ScheduledRun) bool { return r.Source == "" && r.Status == RunRunning }) {
			lockName := "runner-v2.lock"
			if state.Version == 1 {
				lockName = "runner.lock"
			}
			legacy, err := s.lock(lockName, false)
			if err != nil {
				return err
			}
			if legacy == nil {
				return errors.New("旧版 Gode 的任务仍在执行，请等待本轮完成后重试")
			}
			defer legacy.Close()
		}
		state.Version = 3
	}
	changed, err := change(&state)
	if err != nil || (!changed && !upgrading) {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".tasks-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(state)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, "tasks.json"))
}

func (s *ScheduledStore) Snapshot() ([]ScheduledTask, []ScheduledRun, error) {
	// Windows disallows replacing a file while os.ReadFile has it open.
	lock, err := s.lock("tasks.lock", true)
	if err != nil {
		return nil, nil, err
	}
	defer lock.Close()
	state, err := s.read()
	if err != nil {
		return nil, nil, err
	}
	slices.SortStableFunc(state.Runs, func(a, b ScheduledRun) int {
		return runTime(b).Compare(runTime(a))
	})
	return state.Tasks, state.Runs, nil
}

func runTime(run ScheduledRun) time.Time {
	if !run.StartedAt.IsZero() {
		return run.StartedAt
	}
	if !run.ScheduledAt.IsZero() {
		return run.ScheduledAt
	}
	return run.FinishedAt
}

func (s *ScheduledStore) SaveTask(task ScheduledTask) (ScheduledTask, error) {
	if err := task.applySchedulePermission(); err != nil {
		return ScheduledTask{}, err
	}
	if task.ExecutionTarget != "" && task.ExecutionTarget != ScheduleWorkspace && task.ExecutionTarget != ScheduleWorktree {
		return ScheduledTask{}, fmt.Errorf("unknown execution target %q", task.ExecutionTarget)
	}
	task.Name, task.Prompt = strings.TrimSpace(task.Name), strings.TrimSpace(task.Prompt)
	if task.Name == "" || task.Prompt == "" || strings.TrimSpace(task.BackendID) == "" {
		return ScheduledTask{}, errors.New("task name, prompt and backend are required")
	}
	switch task.Frequency {
	case ScheduleOnce, ScheduleDaily, ScheduleWeekly:
		if task.FirstAt.IsZero() {
			return ScheduledTask{}, errors.New("first run time is required")
		}
	case ScheduleSource:
		if task.ID == "" {
			return ScheduledTask{}, errors.New("only an imported task can use a source schedule")
		}
	default:
		return ScheduledTask{}, fmt.Errorf("invalid schedule frequency %q", task.Frequency)
	}
	err := s.update(func(state *scheduleState) (bool, error) {
		if task.ID == "" {
			// A chat card can be confirmed concurrently in two windows or replayed after restart.
			if task.ChatProposalID != "" {
				for _, existing := range state.Tasks {
					if existing.ChatProposalID == task.ChatProposalID {
						task = existing
						return false, nil
					}
				}
			}
			task.ID = NewSessionID()
			task.FirstAt = task.FirstAt.In(time.Local)
			task.NextAt = task.FirstAt
			state.Tasks = append(state.Tasks, task)
			return true, nil
		}
		i := taskIndex(state, task.ID)
		if i < 0 {
			return false, fmt.Errorf("scheduled task %q does not exist", task.ID)
		}
		old := state.Tasks[i]
		task.Source, task.ExternalID = old.Source, old.ExternalID
		task.ChatProposalID = old.ChatProposalID
		task.SourceSchedule, task.SourceWorkspace = old.SourceSchedule, old.SourceWorkspace
		task.LocalSourceRule = ""
		if task.Frequency == ScheduleSource {
			task.FirstAt = time.Time{}
			task.NextAt = old.NextAt
			if old.Frequency == ScheduleSource {
				task.LocalSourceRule = old.LocalSourceRule
			}
			rule := task
			if rule.LocalSourceRule != "" {
				rule.SourceSchedule = rule.LocalSourceRule
			}
			if !rule.SupportsSourceSchedule() {
				return false, errors.New("unsupported source schedule")
			}
			if !task.Enabled {
				task.NextAt = time.Time{}
			} else if !old.Enabled || old.Frequency != ScheduleSource || task.NextAt.IsZero() {
				if err := s.resumeSchedule(&task, time.Now()); err != nil {
					return false, err
				}
			}
		} else if !old.FirstAt.Equal(task.FirstAt) || old.Frequency != task.Frequency {
			task.FirstAt = task.FirstAt.In(time.Local)
			task.NextAt = task.FirstAt
		} else {
			task.NextAt = old.NextAt
			if task.Enabled && !old.Enabled {
				if err := s.resumeSchedule(&task, time.Now()); err != nil {
					return false, err
				}
			}
		}
		state.Tasks[i] = task
		return true, nil
	})
	if err != nil {
		return ScheduledTask{}, err
	}
	return task, nil
}

func taskIndex(state *scheduleState, id string) int {
	return slices.IndexFunc(state.Tasks, func(t ScheduledTask) bool { return t.ID == id })
}

// UpsertExternal imports a source task without enabling local execution. The
// source controls its provenance and run reports; local edits to the task survive refreshes.
func (s *ScheduledStore) UpsertExternal(task ScheduledTask, runs []ScheduledRun) error {
	return s.mergeExternal(task, runs, true)
}

// RefreshExternal ignores tasks that the user deleted or never imported.
func (s *ScheduledStore) RefreshExternal(task ScheduledTask, runs []ScheduledRun) error {
	return s.mergeExternal(task, runs, false)
}

func (s *ScheduledStore) mergeExternal(task ScheduledTask, runs []ScheduledRun, allowNew bool) error {
	task.Source = strings.TrimSpace(task.Source)
	task.ExternalID = strings.TrimSpace(task.ExternalID)
	if task.Source == "" || task.ExternalID == "" {
		return errors.New("external task source and ID are required")
	}
	for _, run := range runs {
		if strings.TrimSpace(run.ExternalID) == "" {
			return errors.New("external run ID is required")
		}
	}
	return s.update(func(state *scheduleState) (bool, error) {
		index := slices.IndexFunc(state.Tasks, func(t ScheduledTask) bool {
			return t.Source == task.Source && t.ExternalID == task.ExternalID
		})
		changed := false
		if index < 0 {
			if !allowNew {
				return false, nil
			}
			// Keep orphaned history attached when an explicitly deleted task is
			// imported again. IDs are scoped to the workspace's own store.
			digest := sha256.Sum256([]byte(task.Source + "\x00" + task.ExternalID))
			task.ID = fmt.Sprintf("external-%x", digest[:16])
			task.Enabled = false
			task.FirstAt, task.NextAt = time.Time{}, time.Time{}
			task.LocalSourceRule, task.Frequency = "", ""
			if task.SupportsSourceSchedule() {
				task.Frequency = ScheduleSource
			}
			state.Tasks = append(state.Tasks, task)
			index = len(state.Tasks) - 1
			changed = true
		} else {
			old := &state.Tasks[index]
			before := *old
			if task.SourceSchedule != "" {
				old.SourceSchedule = task.SourceSchedule
			}
			if task.SourceWorkspace != "" {
				old.SourceWorkspace = task.SourceWorkspace
			}
			if old.LocalSourceRule == "" && !old.Enabled && (old.Frequency == "" || old.Frequency == ScheduleSource) {
				old.Frequency = ""
				if old.SupportsSourceSchedule() {
					old.Frequency = ScheduleSource
				}
			}
			changed = before != *old
		}
		stored := state.Tasks[index]
		byExternalID := make(map[string]int, len(runs))
		for i, run := range state.Runs {
			if run.TaskID == stored.ID && run.Source == stored.Source {
				byExternalID[run.ExternalID] = i
			}
		}
		for _, incoming := range runs {
			i, exists := byExternalID[incoming.ExternalID]
			if !exists {
				i = len(state.Runs)
				byExternalID[incoming.ExternalID] = i
				state.Runs = append(state.Runs, ScheduledRun{
					ID: NewSessionID(), TaskID: stored.ID, TaskName: stored.Name,
					Source: stored.Source, ExternalID: incoming.ExternalID, Status: RunUnknown,
				})
				changed = true
			}
			old := &state.Runs[i]
			before := *old
			old.TaskSource = stored.Source
			mergeExternalRun(old, incoming)
			if before != *old {
				changed = true
			}
		}
		return changed, nil
	})
}

func mergeExternalRun(run *ScheduledRun, incoming ScheduledRun) {
	if incoming.TaskName != "" {
		run.TaskName = incoming.TaskName
	}
	if incoming.SessionID != "" {
		run.SessionID = incoming.SessionID
	}
	if incoming.TranscriptID != "" {
		run.TranscriptID = incoming.TranscriptID
	}
	if !incoming.StartedAt.IsZero() && !incoming.StartedAt.Equal(run.StartedAt) {
		run.StartedAt = incoming.StartedAt
	}
	if !incoming.ScheduledAt.IsZero() && !incoming.ScheduledAt.Equal(run.ScheduledAt) {
		run.ScheduledAt = incoming.ScheduledAt
	}
	// A partial or stale snapshot must not replace a known terminal outcome.
	switch incoming.Status {
	case RunSucceeded, RunSkipped, RunFailed, RunInterrupted:
		run.Status = incoming.Status
	case RunRunning:
		if run.Status != RunRunning && run.Status != RunUnknown {
			return
		}
		run.Status = RunRunning
	case RunUnknown:
		if run.Status == RunRunning {
			run.Status = RunUnknown
		} else if run.Status != RunUnknown {
			return
		}
	}
	if !incoming.FinishedAt.IsZero() && !incoming.FinishedAt.Equal(run.FinishedAt) {
		run.FinishedAt = incoming.FinishedAt
	}
	if incoming.Error != "" {
		run.Error = incoming.Error
	}
	if incoming.Summary != "" {
		run.Summary = incoming.Summary
	}
}

func (s *ScheduledStore) SetEnabled(id string, enabled bool, now time.Time) error {
	return s.update(func(state *scheduleState) (bool, error) {
		i := taskIndex(state, id)
		if i < 0 {
			return false, fmt.Errorf("scheduled task %q does not exist", id)
		}
		task := &state.Tasks[i]
		if task.Enabled == enabled {
			return false, nil
		}
		if enabled {
			if err := s.resumeSchedule(task, now); err != nil {
				return false, err
			}
		}
		task.Enabled = enabled
		return true, nil
	})
}

func (s *ScheduledStore) resumeSchedule(task *ScheduledTask, now time.Time) error {
	if task.Frequency == ScheduleSource {
		if strings.TrimSpace(s.workspaceRoot) == "" || strings.TrimSpace(task.Prompt) == "" || strings.TrimSpace(task.BackendID) == "" {
			return errors.New("a workspace, prompt and backend are required to enable a source schedule")
		}
		if task.LocalSourceRule == "" {
			task.LocalSourceRule = task.SourceSchedule
		}
		task.NextAt = nextSourceOccurrence(*task, now)
		if task.NextAt.IsZero() {
			return errors.New("source schedule has no supported future occurrence")
		}
		return nil
	}
	if task.FirstAt.IsZero() || task.Frequency == "" {
		return errors.New("configure a local schedule before enabling this task")
	}
	if task.NextAt.After(now) {
		return nil
	}
	if task.Frequency == ScheduleOnce {
		return errors.New("set a new future time for this one-time task")
	}
	_, task.NextAt = recurringSlots(*task, now, time.Local)
	return nil
}

func (s *ScheduledStore) DeleteTask(id string) error {
	return s.update(func(state *scheduleState) (bool, error) {
		i := taskIndex(state, id)
		if i < 0 {
			return false, nil
		}
		// After removing an external task we stop monitoring its live source.
		for j := range state.Runs {
			run := &state.Runs[j]
			if run.TaskID != id {
				continue
			}
			if run.TaskSource == "" {
				run.TaskSource = state.Tasks[i].Origin()
			}
			if run.Source != "" && run.Status == RunRunning {
				run.Status = RunUnknown
			}
		}
		state.Tasks = slices.Delete(state.Tasks, i, i+1)
		return true, nil
	})
}

// recurringSlots computes adjacent local calendar slots in constant time even
// after a long shutdown. A DST spring gap advances the missing time by the gap.
func recurringSlots(task ScheduledTask, now time.Time, location *time.Location) (previous, next time.Time) {
	local := now.In(location)
	day := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, location)
	step := 1
	if task.Frequency == ScheduleWeekly {
		step = 7
		daysSince := (int(day.Weekday()) - int(task.FirstAt.Weekday()) + 7) % 7
		day = day.AddDate(0, 0, -daysSince)
	}
	onDay := func(d time.Time) time.Time {
		h, m, sec := task.FirstAt.Clock()
		at := time.Date(d.Year(), d.Month(), d.Day(), h, m, sec, task.FirstAt.Nanosecond(), location)
		if missing := (h-at.Hour())*60 + m - at.Minute(); missing > 0 {
			at = at.Add(time.Duration(missing) * time.Minute)
		}
		return at
	}
	at := onDay(day)
	if at.After(now) {
		return onDay(day.AddDate(0, 0, -step)), at
	}
	return at, onDay(day.AddDate(0, 0, step))
}

// AcquireRunner elects one window for the workspace. Only a newly elected owner
// may mark a previous owner's unfinished runs interrupted.
func (s *ScheduledStore) AcquireRunner(now time.Time) (bool, error) {
	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	if s.runner != nil {
		return true, nil
	}
	lock, err := s.lock("runner-v3.lock", false)
	if err != nil || lock == nil {
		return false, err
	}
	err = s.update(func(state *scheduleState) (bool, error) {
		changed := false
		for i := range state.Runs {
			if run := &state.Runs[i]; run.Status == RunRunning && run.Source == "" {
				run.Status = RunInterrupted
				run.FinishedAt = now
				changed = true
			}
		}
		return changed, nil
	})
	if err != nil {
		_ = lock.Close()
		return false, err
	}
	s.runner = lock
	return true, nil
}

func (s *ScheduledStore) ReleaseRunner() {
	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	if s.runner != nil {
		_ = s.runner.Close()
		s.runner = nil
	}
}

// ClaimDue atomically records the run before any prompt can reach an AI backend.
// Recurring tasks coalesce missed slots to the latest due occurrence.
func (s *ScheduledStore) ClaimDue(now time.Time) (*ScheduledTask, *ScheduledRun, error) {
	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	if s.runner == nil {
		return nil, nil, errors.New("scheduled task runner lock is required")
	}
	var claimed ScheduledTask
	var run ScheduledRun
	err := s.update(func(state *scheduleState) (bool, error) {
		if slices.ContainsFunc(state.Runs, func(run ScheduledRun) bool {
			return run.Source == "" && run.Status == RunRunning
		}) {
			return false, nil
		}
		index := -1
		for i, task := range state.Tasks {
			if task.Enabled && task.Frequency != "" && !task.NextAt.IsZero() && !task.NextAt.After(now) &&
				(index < 0 || task.NextAt.Before(state.Tasks[index].NextAt)) {
				index = i
			}
		}
		if index < 0 {
			return false, nil
		}
		t := &state.Tasks[index]
		claimed = *t
		scheduled := t.NextAt
		if t.Frequency == ScheduleOnce {
			t.Enabled = false
			t.NextAt = time.Time{}
		} else if t.Frequency == ScheduleSource {
			t.NextAt = nextSourceOccurrence(*t, now)
			t.Enabled = !t.NextAt.IsZero()
		} else {
			latest, next := recurringSlots(*t, now, time.Local)
			if latest.After(scheduled) {
				scheduled = latest
			}
			t.NextAt = next
		}
		run = ScheduledRun{
			ID: NewSessionID(), TaskID: t.ID, TaskName: t.Name, TaskSource: t.Origin(), SessionID: NewSessionID(),
			ScheduledAt: scheduled, StartedAt: now, Status: RunRunning,
		}
		if t.ExecutionTarget == ScheduleWorktree {
			// Persist the planned path with the claim. It survives a crash between checkout and the AI turn.
			run.ExecutionRoot = filepath.Join(s.dir, "worktrees", run.ID)
		}
		state.Runs = append(state.Runs, run)
		return true, nil
	})
	if err != nil || run.ID == "" {
		return nil, nil, err
	}
	return &claimed, &run, nil
}

func (s *ScheduledStore) FinishRun(id string, status RunStatus, detail string, now time.Time) error {
	switch status {
	case RunSucceeded, RunFailed, RunInterrupted:
	default:
		return fmt.Errorf("invalid final run status %q", status)
	}
	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	if s.runner == nil {
		return errors.New("scheduled task runner lock is required")
	}
	return s.update(func(state *scheduleState) (bool, error) {
		for i := len(state.Runs) - 1; i >= 0; i-- {
			run := &state.Runs[i]
			if run.ID == id && run.Source == "" {
				if run.Status != RunRunning {
					return false, nil
				}
				run.Status, run.Error, run.FinishedAt = status, detail, now
				return true, nil
			}
		}
		return false, fmt.Errorf("scheduled run %q does not exist", id)
	})
}
