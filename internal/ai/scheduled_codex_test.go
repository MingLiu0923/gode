package ai

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCodexReadOnlyDBURI(t *testing.T) {
	for _, path := range []string{"C:/Users/Name #1/database.db", "/home/name #1/db", "//host/path/database.db"} {
		u, err := url.Parse(codexDBURI(path))
		if err != nil || u.Scheme != "file" || u.Host != "" || u.Query().Get("mode") != "ro" || !slices.Contains(u.Query()["_pragma"], "query_only(1)") || !slices.Contains(u.Query()["_pragma"], "busy_timeout(2000)") {
			t.Fatalf("incorrect read-only URI for %q: %+v, %v", path, u, err)
		}
	}
	path := filepath.Join(t.TempDir(), "test.db")
	writeCodexDBFixture(t, path, "CREATE TABLE sample(id TEXT)")
	db, err := sql.Open("sqlite", codexDBURI(filepath.ToSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ms, readOnly int
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&ms); err != nil || ms != 2000 {
		t.Fatalf("SQLite busy timeout is %d: %v", ms, err)
	}
	if err := db.QueryRow("PRAGMA query_only").Scan(&readOnly); err != nil || readOnly != 1 {
		t.Fatalf("SQLite read-only mode is %d: %v", readOnly, err)
	}
}

func writeCodexFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func writeCodexDBFixture(t *testing.T, path, statements string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(statements); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCodexScheduleDBAndTOMLMerge(t *testing.T) {
	home := t.TempDir()
	const schema = `CREATE TABLE automations(id TEXT, name TEXT, prompt TEXT, legacy_automation_id TEXT, rrule TEXT, cwds TEXT, model TEXT, reasoning_effort TEXT, updated_at INTEGER);
CREATE TABLE automation_runs(thread_id TEXT, automation_id TEXT, status TEXT, created_at INTEGER, updated_at INTEGER, inbox_summary TEXT);`
	writeCodexDBFixture(t, filepath.Join(home, "sqlite", "codex-dev.db"), schema+`
INSERT INTO automations VALUES ('code-report','Old title','Old prompt',NULL,'FREQ=DAILY','[]','','',1770000000000);
INSERT INTO automation_runs VALUES ('report-thread','code-report','IN_PROGRESS',1770000001000,1770000001000,NULL);`)
	writeCodexDBFixture(t, filepath.Join(home, "sqlite", "codex.db"), schema+`
CREATE TABLE active_chat_turns(thread_id TEXT,launch_id TEXT);
INSERT INTO automations VALUES ('code-report','New report','Build report','legacy-report','FREQ=WEEKLY','["/project-a","/project-b"]','model-1','high',1770000003000);
INSERT INTO automation_runs VALUES ('report-thread','legacy-report','COMPLETED',1770000001000,1770000002000,'Build passed');
INSERT INTO automation_runs VALUES ('deleted-thread','deleted-task','ARCHIVED',1770000001000,1770000002000,'Inbox summary');
INSERT INTO automation_runs VALUES ('active-thread','code-report','IN_PROGRESS',1770000005000,1770000006000,NULL);
INSERT INTO active_chat_turns VALUES ('active-thread','launch-1');`)
	writeCodexFixture(t, filepath.Join(home, "automations", "legacy-report", "automation.toml"), "id='legacy-report'\nname='Old file'\nprompt='Old prompt'\nupdated_at=1770000000000\n")
	writeCodexFixture(t, filepath.Join(home, "automations", "toml-only", "automation.toml"), "id='toml-only'\nname='Documentation'\nprompt=\"\"\"First line\nSecond line\"\"\"\nrrule='FREQ=DAILY'\n")
	items, err := scanCodexSchedules(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ExternalSchedule{}
	for _, item := range items {
		byID[item.Task.ExternalID] = item
	}
	report := byID["code-report"]
	if len(items) != 3 || report.Task.Name != "New report" || report.Task.SourceSchedule != "FREQ=WEEKLY" || report.Task.Model != "model-1" || report.Task.Effort != "high" || report.Task.SourceWorkspace != "/project-a\n/project-b" {
		t.Fatalf("bad definitions %+v", items)
	}
	if len(report.Runs) != 2 || report.Runs[0].Status != RunRunning || report.Runs[1].ExternalID != "report-thread" || report.Runs[1].TranscriptID != "report-thread" || report.Runs[1].Status != RunSucceeded || report.Runs[1].Summary != "Build passed" || report.Runs[1].FinishedAt.UnixMilli() != 1770000002000 {
		t.Fatalf("run history %+v", report.Runs)
	}
	if r := byID["deleted-task"].Runs[0]; r.Status != RunUnknown || !r.FinishedAt.IsZero() {
		t.Fatalf("archive action treated as successful execution: %+v", r)
	}
	if v := byID["toml-only"].Task; v.Prompt != "First line\nSecond line" || v.Enabled || !v.NextAt.IsZero() {
		t.Fatalf("TOML import %+v", v)
	}
}

func TestCodexScheduleHeartbeatAttribution(t *testing.T) {
	home := t.TempDir()
	def := func(id string) {
		writeCodexFixture(t, filepath.Join(home, "automations", id, "automation.toml"), "id='"+id+"'\nkind='heartbeat'\ntarget_thread_id='shared'\nprompt='Summarize'\n")
	}
	def("first")
	transcript := filepath.Join(home, "archived_sessions", "rollout-2026-01-01T12-00-00-shared.jsonl")
	const records = `{"type":"session_meta","payload":{"id":"shared","cwd":"/project"}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"setup","turn_attribution":{"turn_trigger":"scheduled_task_setup"}}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"setup","last_agent_message":"Setup content"}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"ordinary","turn_attribution":{"turn_trigger":"composer"}}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"ordinary","last_agent_message":"Private chat"}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"scheduled","started_at":1770000000,"turn_attribution":{"turn_trigger":"automation_heartbeat_scheduled"}}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"scheduled","completed_at":1770000060,"last_agent_message":"Report ready"}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"manual","started_at":1770000065,"turn_attribution":{"turn_trigger":"automation_heartbeat_run_now","automation_id":"first"}}}
{"type":"event_msg","timestamp":"2026-02-02T02:00:00Z","payload":{"type":"turn_aborted","turn_id":"manual","reason":"user_cancelled"}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"unconfirmed","started_at":1770000070,"turn_attribution":{"turn_trigger":"automation_heartbeat_scheduled"}}}
`
	writeCodexFixture(t, transcript, records)
	cache := map[string]codexHeartbeatFile{}
	check := func() map[string]ExternalSchedule {
		items, err := scanCodexSchedules(context.Background(), home, cache)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]ExternalSchedule{}
		for _, i := range items {
			m[i.Task.ExternalID] = i
		}
		return m
	}
	first := check()["first"]
	if first.Task.SourceWorkspace != "/project" || len(first.Runs) != 3 {
		t.Fatalf("unexpected heartbeat records: %+v", first)
	}
	if first.Runs[0].Status != RunUnknown || first.Runs[1].Status != RunInterrupted || first.Runs[1].Error != "user_cancelled" || first.Runs[2].Status != RunSucceeded || first.Runs[2].Summary != "Report ready" || first.Runs[2].TranscriptID != "" {
		t.Fatalf("bad heartbeat outcomes: %+v", first.Runs)
	}
	writeCodexDBFixture(t, filepath.Join(home, "sqlite", "codex.db"), `CREATE TABLE active_chat_turns(thread_id TEXT,launch_id TEXT,observed_at_ms INTEGER);
INSERT INTO active_chat_turns VALUES ('shared','desktop-launch',1770000075000);`)
	if run := check()["first"].Runs[0]; run.Status != RunRunning {
		t.Fatalf("active heartbeat was missed: %+v", run)
	}
	writeCodexFixture(t, transcript, records+`{"type":"event_msg","payload":{"type":"task_started","turn_id":"later-chat","turn_attribution":{"turn_trigger":"composer"}}}
`)
	if run := check()["first"].Runs[0]; run.Status != RunUnknown {
		t.Fatalf("unrelated foreground turn marked an older heartbeat active: %+v", run)
	}
	def("second")
	multi := check()
	if len(multi["first"].Runs) != 1 || multi["first"].Runs[0].ExternalID != "manual" || len(multi["second"].Runs) != 0 {
		t.Fatalf("ambiguous shared thread was attributed: %+v", multi)
	}
	if len(cache) != 1 {
		t.Fatalf("unexpected cache size: %d", len(cache))
	}
}

func TestCodexScheduleMissingAndCancelledSources(t *testing.T) {
	home := t.TempDir()
	if items, err := scanCodexSchedules(context.Background(), home); err != nil || len(items) != 0 {
		t.Fatalf("empty sources: %v %v", items, err)
	}
	writeCodexFixture(t, filepath.Join(home, "automations", "a", "automation.toml"), "id='a'\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanCodexSchedules(ctx, home); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
}

func TestCodexCanonicalSourceWinsTiesAndClearsStaleActiveTurns(t *testing.T) {
	home := filepath.Join(t.TempDir(), "[literal")
	const schema = "CREATE TABLE automations(id TEXT, name TEXT, legacy_automation_id TEXT); CREATE TABLE active_chat_turns(thread_id TEXT, launch_id TEXT); CREATE TABLE automation_runs(thread_id TEXT, automation_id TEXT, status TEXT);"
	writeCodexDBFixture(t, filepath.Join(home, "sqlite", "codex-dev.db"), schema+"INSERT INTO automations VALUES ('canonical','Development','old-name');INSERT INTO active_chat_turns VALUES ('thread','stale');")
	writeCodexDBFixture(t, filepath.Join(home, "sqlite", "codex.db"), schema+"INSERT INTO automations VALUES ('canonical','Primary','old-name');INSERT INTO automation_runs VALUES ('thread','canonical','IN_PROGRESS');")
	writeCodexFixture(t, filepath.Join(home, "automations", "old-name", "automation.toml"), "name='Alias'\n")
	writeCodexFixture(t, filepath.Join(home, "automations", "canonical", "automation.toml"), "name='File'\n")
	writeCodexFixture(t, filepath.Join(home, "automations", "other", "automation.toml"), "name='From file'\n")
	items, err := scanCodexSchedules(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ExternalSchedule{}
	for _, item := range items {
		byID[item.Task.ExternalID] = item
	}
	task := byID["canonical"]
	if len(byID) != 2 || byID["other"].Task.Name != "From file" || task.Task.Name != "Primary" || len(task.Runs) != 1 || task.Runs[0].Status != RunUnknown {
		t.Fatalf("source merge with tied timestamps: %+v", items)
	}
}

func TestScheduleScanAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if items, err := new(ScheduleSources).Scan(ctx, true, true); items != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan: %v %v", items, err)
	}
}

func TestScheduleMissingHomeDoesNotScanWorkingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, env := range []string{"HOME", "USERPROFILE", "AppData", "XDG_CONFIG_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(env, "")
	}
	writeCodexFixture(t, filepath.Join(".codex", "automations", "local", "automation.toml"), "name='Unrelated'\n")
	writeClaudeFixture(t, filepath.Join("scheduled-tasks", "local", "SKILL.md"), "unrelated")
	s := LocalScheduleSources()
	if s.claudeHome != "" || s.desktop != "" || s.codexHome != "" {
		t.Fatalf("missing provider homes yielded paths: %+v", s)
	}
	items, err := s.Scan(context.Background(), true, true)
	if err != nil || len(items) != 0 {
		t.Fatalf("scanned working directory: %+v %v", items, err)
	}
}

func TestHeartbeatUnrelatedEventDoesNotFinishTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	writeCodexFixture(t, path, `{"type":"event_msg","payload":{"type":"task_started","turn_id":"example","turn_attribution":{"turn_trigger":"automation_heartbeat_scheduled"}}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"example"}}
{"timestamp":"2026-01-04T00:00:00Z","type":"event_msg","payload":{"type":"token_count","turn_id":"example"}}
`)
	got, err := readCodexHeartbeat(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if r := got.turns["example"].run; r.Status != RunSucceeded || !r.FinishedAt.IsZero() {
		t.Fatalf("unrelated event supplied completion time: %+v", r)
	}
}
