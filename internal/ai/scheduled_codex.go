package ai

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	_ "modernc.org/sqlite"
)

type codexScheduleDef struct {
	ID       string   `toml:"id"`
	Name     string   `toml:"name"`
	Prompt   string   `toml:"prompt"`
	Rule     string   `toml:"rrule"`
	CWDs     []string `toml:"cwds"`
	Model    string   `toml:"model"`
	Effort   string   `toml:"reasoning_effort"`
	Kind     string   `toml:"kind"`
	Thread   string   `toml:"target_thread_id"`
	Created  int64    `toml:"created_at"`
	Updated  int64    `toml:"updated_at"`
	priority int      // On timestamp ties: primary DB, development DB, then TOML.
}

type codexRunRow struct {
	taskID, thread, cwd, status, summary string
	started, updated                     int64
}

type codexActiveTurn struct {
	launch   string
	observed time.Time
}

type codexScheduleIndex struct {
	defs    map[string]codexScheduleDef
	aliases map[string]string
	rows    map[string]codexRunRow
	active  map[string]codexActiveTurn
}

func (x *codexScheduleIndex) addDef(d codexScheduleDef) {
	if d.ID == "" {
		return
	}
	old, ok := x.defs[d.ID]
	if ok {
		age := codexTimestamp(old.Updated).Compare(codexTimestamp(d.Updated))
		if age > 0 || (age == 0 && old.priority >= d.priority) {
			return
		}
	}
	x.defs[d.ID] = d
}

func codexTimestamp(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	if v < 1e11 {
		return time.Unix(v, 0)
	}
	return time.UnixMilli(v)
}

func scanCodexSchedules(ctx context.Context, home string, caches ...map[string]codexHeartbeatFile) ([]ExternalSchedule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if home == "" {
		return nil, nil
	}
	x := codexScheduleIndex{
		defs: make(map[string]codexScheduleDef), aliases: make(map[string]string),
		rows: make(map[string]codexRunRow), active: make(map[string]codexActiveTurn),
	}
	var errs []error
	// Read older development data first. The main database wins ties.
	for i, name := range []string{"codex-dev.db", "codex.db"} {
		if err := x.readDB(ctx, filepath.Join(home, "sqlite", name), i+1); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	files, err := sourceMatches(home, "automations/*/automation.toml")
	if err != nil {
		return nil, err
	}
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var d codexScheduleDef
		err := func() error {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				return err
			}
			if info.Size() > maxHistoryLineBytes {
				return scheduleErrorf("automation definition exceeds %d bytes", "任务定义超过 %d 字节", maxHistoryLineBytes)
			}
			return toml.NewDecoder(f).Decode(&d)
		}()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
			continue
		}
		if d.ID == "" {
			d.ID = filepath.Base(filepath.Dir(path))
		}
		x.addDef(d)
	}

	for _, alias := range slices.Sorted(maps.Keys(x.aliases)) {
		id := x.aliases[alias]
		if d, exists := x.defs[alias]; exists && alias != id {
			delete(x.defs, alias)
			d.ID = id
			x.addDef(d)
		}
	}
	items := make(map[string]*ExternalSchedule)
	targets := make(map[string][]string)
	for id, d := range x.defs {
		items[id] = &ExternalSchedule{Task: ScheduledTask{
			Source: ExternalSourceCodex, ExternalID: id, Name: d.Name, Prompt: d.Prompt,
			SourceSchedule: d.Rule, SourceWorkspace: strings.Join(d.CWDs, "\n"),
			BackendID: "acp:codex-acp", Model: d.Model, Effort: d.Effort, Mode: ModeAgent, Approval: ApprovalReview,
		}}
		if d.Thread != "" && (d.Kind == "heartbeat" || d.Kind == "") {
			targets[d.Thread] = append(targets[d.Thread], id)
		}
	}
	for _, row := range x.rows {
		id := row.taskID
		if mapped := x.aliases[id]; mapped != "" {
			id = mapped
		}
		item := items[id]
		if item == nil {
			item = &ExternalSchedule{Task: ScheduledTask{Source: ExternalSourceCodex, ExternalID: id, Name: id, BackendID: "acp:codex-acp", Mode: ModeAgent, Approval: ApprovalReview}}
			items[id] = item
		}
		if item.Task.SourceWorkspace == "" && row.cwd != "" {
			item.Task.SourceWorkspace = row.cwd
		}
		status := codexRunStatus(row.status)
		if _, active := x.active[row.thread]; active && (strings.EqualFold(row.status, "IN_PROGRESS") || strings.EqualFold(row.status, "RUNNING")) {
			status = RunRunning
		}
		run := ScheduledRun{Source: ExternalSourceCodex, ExternalID: row.thread, TranscriptID: row.thread, StartedAt: codexTimestamp(row.started), Status: status, Summary: row.summary}
		switch status {
		case RunSucceeded, RunInterrupted, RunFailed, RunSkipped:
			run.FinishedAt = codexTimestamp(row.updated)
		}
		item.Runs = append(item.Runs, run)
	}

	var cache map[string]codexHeartbeatFile
	if len(caches) > 0 {
		cache = caches[0]
	}
	if len(targets) > 0 {
		errs = append(errs, x.readHeartbeats(ctx, home, targets, items, cache))
	}
	out := make([]ExternalSchedule, 0, len(items))
	for _, item := range items {
		if item.Task.Name == "" {
			item.Task.Name = item.Task.ExternalID
		}
		sort.Slice(item.Runs, func(i, j int) bool {
			a, b := item.Runs[i], item.Runs[j]
			if a.StartedAt.Equal(b.StartedAt) {
				return a.ExternalID < b.ExternalID
			}
			return a.StartedAt.After(b.StartedAt)
		})
		out = append(out, *item)
	}
	return out, errors.Join(errs...)
}

// SQLite schema revisions have added optional fields to all three tables.
// Select just the attributes used for importing; missing optional fields read as empty.
func codexRows(ctx context.Context, tx *sql.Tx, table string, fields []string, visit func(map[string]string)) error {
	cols, err := tx.QueryContext(ctx, "SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return err
	}
	available := make(map[string]bool)
	for cols.Next() {
		var s string
		if err := cols.Scan(&s); err != nil {
			cols.Close()
			return err
		}
		available[s] = true
	}
	err = cols.Err()
	cols.Close()
	if err != nil || len(available) == 0 {
		return err
	}
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = "''"
		if available[f] {
			names[i] = f
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(names, ",")+" FROM "+table)
	if err != nil {
		return err
	}
	defer rows.Close()
	vals := make([]sql.NullString, len(fields))
	dests := make([]any, len(fields))
	for i := range vals {
		dests[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(dests...); err != nil {
			return err
		}
		row := make(map[string]string, len(fields))
		for i, f := range fields {
			row[f] = vals[i].String
		}
		visit(row)
	}
	return rows.Err()
}

func (x *codexScheduleIndex) readDB(ctx context.Context, path string, priority int) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	// Activity is a snapshot, not additive history. A present primary DB
	// supersedes all development DB activity, including when it is empty.
	clear(x.active)
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", codexDBURI(filepath.ToSlash(abs)))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	num := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }
	err = codexRows(ctx, tx, "automations", strings.Fields("id legacy_automation_id name prompt rrule cwds model reasoning_effort kind target_thread_id created_at updated_at"), func(r map[string]string) {
		d := codexScheduleDef{ID: r["id"], Name: r["name"], Prompt: r["prompt"], Rule: r["rrule"], Model: r["model"], Effort: r["reasoning_effort"], Kind: r["kind"], Thread: r["target_thread_id"], Created: num(r["created_at"]), Updated: num(r["updated_at"]), priority: priority}
		_ = json.Unmarshal([]byte(r["cwds"]), &d.CWDs)
		x.addDef(d)
		if alias := r["legacy_automation_id"]; alias != "" && d.ID != "" && alias != d.ID {
			x.aliases[alias] = d.ID
		}
	})
	if err != nil {
		return err
	}
	err = codexRows(ctx, tx, "automation_runs", strings.Fields("thread_id automation_id status source_cwd inbox_summary inbox_title thread_title created_at updated_at"), func(r map[string]string) {
		thread, id := r["thread_id"], r["automation_id"]
		if thread == "" || id == "" {
			return
		}
		newer := num(r["updated_at"])
		if old, ok := x.rows[thread]; ok && old.updated > newer {
			return
		}
		summary := r["inbox_summary"]
		if summary == "" {
			summary = r["inbox_title"]
		}
		if summary == "" {
			summary = r["thread_title"]
		}
		x.rows[thread] = codexRunRow{taskID: id, thread: thread, cwd: r["source_cwd"], status: r["status"], summary: summary, started: num(r["created_at"]), updated: newer}
	})
	if err != nil {
		return err
	}
	return codexRows(ctx, tx, "active_chat_turns", strings.Fields("thread_id launch_id observed_at_ms"), func(r map[string]string) {
		if r["thread_id"] != "" && r["launch_id"] != "" {
			x.active[r["thread_id"]] = codexActiveTurn{r["launch_id"], codexTimestamp(num(r["observed_at_ms"]))}
		}
	})
}

func codexDBURI(absoluteSlashPath string) string {
	// Without the leading slash, net/url encodes a Windows drive as an authority (file://C:/...).
	if len(absoluteSlashPath) > 2 && absoluteSlashPath[1:3] == ":/" {
		absoluteSlashPath = "/" + absoluteSlashPath
	}
	q := url.Values{"mode": {"ro"}, "_pragma": {"query_only(1)", "busy_timeout(2000)"}}
	u := url.URL{Scheme: "file", Path: absoluteSlashPath, RawQuery: q.Encode()}
	return u.String()
}

func codexRunStatus(s string) RunStatus {
	switch strings.ToUpper(s) {
	case "COMPLETED", "SUCCEEDED", "SUCCESS":
		return RunSucceeded
	case "FAILED", "ERROR":
		return RunFailed
	case "CANCELLED", "CANCELED", "INTERRUPTED", "ABORTED":
		return RunInterrupted
	case "SKIPPED":
		return RunSkipped
	}
	// Inbox states such as ARCHIVED or PENDING_REVIEW do not attest to success.
	return RunUnknown
}

type codexHeartbeatTurn struct {
	automation string
	run        ScheduledRun
}
type codexHeartbeatFile struct {
	size                    int64
	modTime                 time.Time
	thread, cwd, latestTurn string
	turns                   map[string]codexHeartbeatTurn
}

func (x *codexScheduleIndex) readHeartbeats(ctx context.Context, home string, targets map[string][]string, items map[string]*ExternalSchedule, cache map[string]codexHeartbeatFile) error {
	var errs []error
	seen := map[string]bool{}
	for _, folder := range []string{"sessions", "archived_sessions"} {
		err := filepath.WalkDir(filepath.Join(home, folder), func(path string, d fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				if errors.Is(walkErr, os.ErrNotExist) {
					return nil
				}
				return walkErr
			}
			if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			thread := strings.TrimSuffix(d.Name(), ".jsonl")
			// Canonical rollout-YYYY-MM-DDThh-mm-ss-<thread-id>.jsonl or <thread-id>.jsonl.
			const prefix = "rollout-2006-01-02T15-04-05-"
			if strings.HasPrefix(thread, "rollout-") && len(thread) > len(prefix) {
				thread = thread[len(prefix):]
			}
			ids := targets[thread]
			if len(ids) == 0 || seen[thread] {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			meta, ok := cache[path]
			if !ok || info.Size() != meta.size || !info.ModTime().Equal(meta.modTime) {
				meta, err = readCodexHeartbeat(ctx, path)
				if err != nil {
					errs = append(errs, err)
					return nil
				}
				meta.modTime, meta.size = info.ModTime(), info.Size()
				if cache != nil {
					cache[path] = meta
				}
			}
			if meta.thread != thread {
				return nil
			}
			seen[thread] = true
			for _, id := range ids {
				if items[id].Task.SourceWorkspace == "" {
					items[id].Task.SourceWorkspace = meta.cwd
				}
			}
			for _, t := range meta.turns {
				id := t.automation
				if alias := x.aliases[id]; alias != "" {
					id = alias
				}
				if id == "" && len(ids) == 1 {
					id = ids[0]
				}
				if !slices.Contains(ids, id) {
					continue
				}
				run := t.run
				if created := codexTimestamp(x.defs[id].Created); !created.IsZero() && !run.StartedAt.IsZero() && run.StartedAt.Before(created.Truncate(time.Second)) {
					continue
				}
				// A heartbeat chat contains unrelated turns. Expose only this turn's result.
				active, ok := x.active[thread]
				// Desktop launch_id and model turn_id can differ. Correlate a live
				// observation only with the newest turn actually started in this chat.
				if ok && run.Status == RunUnknown && meta.latestTurn == run.ExternalID && (active.launch == run.ExternalID ||
					!run.StartedAt.IsZero() && !active.observed.Before(run.StartedAt)) {
					run.Status = RunRunning
				}
				items[id].Runs = append(items[id].Runs, run)
			}
			return nil
		})
		if err != nil {
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

func readCodexHeartbeat(ctx context.Context, path string) (codexHeartbeatFile, error) {
	var meta codexHeartbeatFile
	f, err := os.Open(path)
	if err != nil {
		return meta, err
	}
	defer f.Close()
	meta.turns = make(map[string]codexHeartbeatTurn)
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			return meta, err
		}
		line, readErr := readBoundedJSONLLine(br, maxHistoryLineBytes)
		var record struct {
			Type    string `json:"type"`
			Time    string `json:"timestamp"`
			Payload struct {
				ID, Cwd, Type, Reason string
				Turn                  string `json:"turn_id"`
				Automation            string `json:"automation_id"`
				Started               int64  `json:"started_at"`
				Completed             int64  `json:"completed_at"`
				Summary               string `json:"last_agent_message"`
				Attribution           struct {
					Trigger    string `json:"turn_trigger"`
					Turn       string `json:"turn_id"`
					Automation string `json:"automation_id"`
				} `json:"turn_attribution"`
			} `json:"payload"`
		}
		if len(line) > 0 && json.Unmarshal(line, &record) == nil {
			p := record.Payload
		recordType:
			switch record.Type {
			case "session_meta":
				meta.thread, meta.cwd = p.ID, p.Cwd
			case "event_msg":
				id := p.Turn
				if id == "" {
					id = p.Attribution.Turn
				}
				if id == "" {
					break
				}
				if p.Type == "task_started" {
					meta.latestTurn = id
				}
				if p.Type == "task_started" && (p.Attribution.Trigger == "automation_heartbeat_scheduled" || p.Attribution.Trigger == "automation_heartbeat_run_now") {
					run := ScheduledRun{Source: ExternalSourceCodex, ExternalID: id, Status: RunUnknown, StartedAt: codexTimestamp(p.Started)}
					if run.StartedAt.IsZero() {
						run.StartedAt = parseISOTime(record.Time)
					}
					automation := p.Attribution.Automation
					if automation == "" {
						automation = p.Automation
					}
					meta.turns[id] = codexHeartbeatTurn{automation: automation, run: run}
				} else if t, ok := meta.turns[id]; ok {
					switch p.Type {
					case "task_complete":
						t.run.Status, t.run.Summary = RunSucceeded, p.Summary
					case "turn_aborted":
						t.run.Status, t.run.Error = RunInterrupted, p.Reason
					case "turn_failed", "task_failed":
						t.run.Status, t.run.Error = RunFailed, p.Reason
					default:
						break recordType
					}
					if t.run.FinishedAt.IsZero() && t.run.Status != RunUnknown {
						t.run.FinishedAt = codexTimestamp(p.Completed)
						if t.run.FinishedAt.IsZero() {
							t.run.FinishedAt = parseISOTime(record.Time)
						}
					}
					meta.turns[id] = t
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			return meta, nil
		}
		if readErr != nil {
			return meta, readErr
		}
	}
}
