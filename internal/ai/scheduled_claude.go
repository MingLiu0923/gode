package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type claudeTaskMeta struct {
	ID, DisplayName, CronExpression, Cwd, FilePath, LastScheduledFor, LastRunAt string
}
type claudeTaskRegistry struct {
	ScheduledTasks []claudeTaskMeta
	RecordedSkips  map[string][]struct {
		At     int64
		Reason string
	}
}
type claudeRunMeta struct {
	ScheduledTaskID, SessionID, CLISessionID, Title string
	LastAssistantUUID, PostTurnSummaryFor, Cwd      string
	CreatedAt, LastTurnEdgeAt, LatestUserFrameAt    int64
	LastTurnCutShort                                bool
	PostTurnSummary                                 struct {
		Category string `json:"status_category"`
		Detail   string `json:"status_detail"`
	}
	TurnWrapUp struct{ Description string }
}
type claudeRunCache struct {
	mtime time.Time
	size  int64
	meta  claudeRunMeta
}

func readScheduleJSON(path string, dst any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return scheduleErrorf("not a regular schedule file: %s", "定时任务文件 %s 不是普通文件", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(dst)
}

func (s *ScheduleSources) claudePrompt(id, path string) string {
	if s.claudeHome == "" {
		return ""
	}
	base := filepath.Join(s.claudeHome, "scheduled-tasks")
	if path == "" {
		if filepath.Base(id) != id || !filepath.IsLocal(id) {
			return ""
		}
		path = filepath.Join(base, id, "SKILL.md")
	}
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(rel) || filepath.Base(rel) != "SKILL.md" {
		return ""
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return ""
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return ""
	}
	body := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.HasPrefix(body, "---\n") {
		if _, after, found := strings.Cut(body[4:], "\n---\n"); found {
			body = after
		}
	}
	return strings.TrimSpace(body)
}

func (s *ScheduleSources) claudeLiveSessions() map[string]bool {
	files, _ := sourceMatches(s.claudeHome, "sessions/*.json")
	live := make(map[string]bool)
	for _, f := range files {
		var session struct {
			SessionID, HostSessionID, Status, PIDDomain string
			PID                                         int
		}
		if readScheduleJSON(f, &session) != nil {
			continue
		}
		if session.PIDDomain != "" && session.PIDDomain != runtime.GOOS &&
			!(runtime.GOOS == "windows" && session.PIDDomain == "win32") {
			continue // A live PID in another OS namespace does not identify this process.
		}
		switch strings.ToLower(session.Status) {
		case "working", "running", "busy", "waiting_for_approval", "waiting_for_input":
			if schedulePIDAlive(session.PID) {
				live[session.SessionID] = true
				live[session.HostSessionID] = true
			}
		}
	}
	delete(live, "")
	return live
}

func (s *ScheduleSources) cachedClaudeRun(path string) (claudeRunMeta, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return claudeRunMeta{}, err
	}
	if c, ok := s.claudeFiles[path]; ok && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
		return c.meta, nil
	}
	var meta claudeRunMeta
	if err = readScheduleJSON(path, &meta); err != nil {
		return meta, err
	}
	if meta.ScheduledTaskID == "" {
		meta = claudeRunMeta{}
	}
	if s.claudeFiles == nil {
		s.claudeFiles = make(map[string]claudeRunCache)
	}
	s.claudeFiles[path] = claudeRunCache{info.ModTime(), info.Size(), meta}
	return meta, nil
}

func (m claudeRunMeta) run(live map[string]bool) ScheduledRun {
	r := ScheduledRun{Source: ExternalSourceClaude, ExternalID: m.SessionID, TranscriptID: m.CLISessionID, Status: RunUnknown}
	if m.CreatedAt > 0 {
		r.StartedAt = time.UnixMilli(m.CreatedAt)
	}
	currentSummary := m.LastTurnEdgeAt >= m.LatestUserFrameAt &&
		(m.LastAssistantUUID == "" || m.PostTurnSummaryFor == "" || m.LastAssistantUUID == m.PostTurnSummaryFor)
	if currentSummary {
		r.Summary = m.PostTurnSummary.Detail
	}
	if r.Summary == "" && currentSummary {
		r.Summary = m.TurnWrapUp.Description
	}
	if r.Summary == "" {
		r.Summary = m.Title
	}
	if live[m.CLISessionID] || live[m.SessionID] {
		r.Status = RunRunning
		return r
	}
	if m.LastTurnCutShort {
		r.Status = RunInterrupted
	} else if currentSummary {
		switch m.PostTurnSummary.Category {
		case "completed", "review_ready":
			r.Status = RunSucceeded
		case "failed", "error", "blocked":
			r.Status = RunFailed
		}
	}
	if r.Status != RunUnknown && m.LastTurnEdgeAt > 0 {
		r.FinishedAt = time.UnixMilli(m.LastTurnEdgeAt)
	}
	return r
}

// Only the scheduled-tasks directory, a registry entry, or an explicit
// scheduledTaskId establishes that a Claude skill/session belongs to a schedule.
func (s *ScheduleSources) scanClaude(ctx context.Context) ([]ExternalSchedule, error) {
	var items []ExternalSchedule
	var errs []error
	live := s.claudeLiveSessions()
	accounts := make(map[string]bool)
	for _, name := range []string{"claude-code-sessions", "scheduled-task-grants"} {
		base := filepath.Join(s.desktop, name)
		dirs, _ := sourceMatches(s.desktop, name+"/*/*")
		for _, dir := range dirs {
			if info, err := os.Lstat(dir); err == nil && info.IsDir() {
				account, _ := filepath.Rel(base, dir)
				accounts[account] = true
			}
		}
	}
	known := make(map[string]bool)
	for account := range accounts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		reg, err := s.readClaudeRegistry(account)
		if err != nil {
			errs = append(errs, err)
		}
		byID := make(map[string]int)
		add := func(t claudeTaskMeta) int {
			if i, ok := byID[t.ID]; ok {
				return i
			}
			i := len(items)
			byID[t.ID], known[t.ID] = i, true
			items = append(items, s.externalClaudeTask(account, t))
			return i
		}
		for _, t := range reg.ScheduledTasks {
			if !validClaudeTaskID(t.ID) {
				continue
			}
			i := add(t)
			for _, skip := range reg.RecordedSkips[t.ID] {
				if skip.At > 0 {
					items[i].Runs = append(items[i].Runs, ScheduledRun{Source: ExternalSourceClaude, ExternalID: fmt.Sprintf("skip-%d", skip.At), ScheduledAt: time.UnixMilli(skip.At), Status: RunSkipped, Summary: skip.Reason})
				}
			}
		}
		sessionDir := filepath.Join(s.desktop, "claude-code-sessions", account)
		entries, err := os.ReadDir(sessionDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
		hasSession := make(map[string]bool)
		for _, f := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".json") || f.Name() == "scheduled-tasks.json" {
				continue
			}
			meta, err := s.cachedClaudeRun(filepath.Join(sessionDir, f.Name()))
			if err != nil || !validClaudeTaskID(meta.ScheduledTaskID) || meta.SessionID == "" {
				continue // Account metadata and ordinary chats have no explicit task link.
			}
			i := add(claudeTaskMeta{ID: meta.ScheduledTaskID, Cwd: meta.Cwd})
			hasSession[meta.ScheduledTaskID] = true
			items[i].Runs = append(items[i].Runs, meta.run(live))
		}
		for _, t := range reg.ScheduledTasks {
			i, ok := byID[t.ID]
			if !ok || hasSession[t.ID] {
				continue
			}
			if last, err := time.Parse(time.RFC3339, t.LastRunAt); err == nil {
				at, _ := time.Parse(time.RFC3339, t.LastScheduledFor)
				items[i].Runs = append(items[i].Runs, ScheduledRun{Source: ExternalSourceClaude, ExternalID: "last-" + last.UTC().Format(time.RFC3339Nano), StartedAt: last, ScheduledAt: at, Status: RunUnknown})
			}
		}
	}
	// Some installations retain only the dedicated scheduled skill after losing
	// the desktop registry. Do not search the general-purpose skills directory.
	if s.claudeHome == "" {
		return items, errors.Join(errs...)
	}
	dir := filepath.Join(s.claudeHome, "scheduled-tasks")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.IsDir() || known[e.Name()] || !validClaudeTaskID(e.Name()) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(dir, e.Name(), "SKILL.md")); err != nil || !info.Mode().IsRegular() {
			continue
		}
		items = append(items, s.externalClaudeTask("scheduled-tasks", claudeTaskMeta{ID: e.Name()}))
	}
	return items, errors.Join(errs...)
}

func validClaudeTaskID(id string) bool {
	return id != "" && filepath.IsLocal(id) && filepath.Base(id) == id && id != "."
}

func (s *ScheduleSources) externalClaudeTask(account string, t claudeTaskMeta) ExternalSchedule {
	name := t.DisplayName
	if name == "" {
		name = t.ID
	}
	return ExternalSchedule{Task: ScheduledTask{
		Source: ExternalSourceClaude, ExternalID: filepath.ToSlash(filepath.Join(account, t.ID)), Name: name,
		Prompt: s.claudePrompt(t.ID, t.FilePath), SourceSchedule: t.CronExpression, SourceWorkspace: t.Cwd,
		BackendID: "claude_cli", Mode: ModeAgent, Approval: ApprovalReview,
	}}
}

// Prefer the primary desktop catalog, falling back to the grants catalog when
// it is absent or being rewritten. Never count both copies of a task.
func (s *ScheduleSources) readClaudeRegistry(account string) (claudeTaskRegistry, error) {
	var errs []error
	for _, folder := range []string{"claude-code-sessions", "scheduled-task-grants"} {
		var reg claudeTaskRegistry
		path := filepath.Join(s.desktop, folder, account, "scheduled-tasks.json")
		err := readScheduleJSON(path, &reg)
		if err == nil {
			return reg, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return claudeTaskRegistry{}, errors.Join(errs...)
}
