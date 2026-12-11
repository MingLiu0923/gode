package ai

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func writeClaudeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeScheduledTaskRegistryAndRuns(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home[brackets]")
	s := &ScheduleSources{claudeHome: filepath.Join(root, "claude"), desktop: filepath.Join(root, "desktop")}
	account := filepath.Join("org", "account")
	sessions := filepath.Join(s.desktop, "claude-code-sessions", account)
	grants := filepath.Join(s.desktop, "scheduled-task-grants", account)
	reg := `{"scheduledTasks":[{"id":"review","displayName":"Review","cronExpression":"0 9 * * 1-5","cwd":"/work"},{"id":"report","lastRunAt":"2026-05-01T10:00:30Z","lastScheduledFor":"2026-05-01T10:00:00Z"}],"recordedSkips":{"review":[{"at":1000,"reason":"paused"}],"report":[{"at":2000,"reason":"busy"}]}}`
	writeClaudeFixture(t, filepath.Join(sessions, "scheduled-tasks.json"), reg)
	writeClaudeFixture(t, filepath.Join(grants, "scheduled-tasks.json"), reg)
	writeClaudeFixture(t, filepath.Join(s.claudeHome, "scheduled-tasks", "review", "SKILL.md"), "---\r\nname: demo\r\n---\r\nReview tests.\r\n")
	writeClaudeFixture(t, filepath.Join(sessions, "completed.json"), `{"scheduledTaskId":"review","sessionId":"completed","cliSessionId":"transcript","createdAt":100,"lastTurnEdgeAt":300,"latestUserFrameAt":200,"postTurnSummaryFor":"msg","lastAssistantUuid":"msg","postTurnSummary":{"status_category":"completed","status_detail":"Reviewed."}}`)
	writeClaudeFixture(t, filepath.Join(sessions, "working.json"), `{"scheduledTaskId":"review","sessionId":"working","cliSessionId":"active","createdAt":400}`)
	writeClaudeFixture(t, filepath.Join(sessions, "idle.json"), `{"scheduledTaskId":"review","sessionId":"idle","cliSessionId":"unused","createdAt":500}`)
	writeClaudeFixture(t, filepath.Join(sessions, "plain.json"), `{"sessionId":"not-scheduled","title":"Review"}`)
	writeClaudeFixture(t, filepath.Join(s.claudeHome, "sessions", "live.json"), fmt.Sprintf(`{"sessionId":"active","pid":%d,"pidDomain":"%s","status":"working"}`, os.Getpid(), runtime.GOOS))
	writeClaudeFixture(t, filepath.Join(s.claudeHome, "sessions", "ended.json"), `{"sessionId":"unused","pid":-1,"status":"working"}`)
	if err := os.MkdirAll(filepath.Join(s.claudeHome, "session-env", "unused"), 0o700); err != nil {
		t.Fatal(err)
	}
	items, err := s.scanClaude(context.Background())
	if err != nil || len(items) != 2 {
		t.Fatalf("two tasks across two catalogs: %+v %v", items, err)
	}
	transcript := filepath.Join(s.claudeHome, "projects", "repo[1]", "transcript.jsonl")
	writeClaudeFixture(t, transcript, "")
	found, err := s.Transcript(context.Background(), ScheduledRun{Source: ExternalSourceClaude, TranscriptID: "transcript"})
	if err != nil || found.FilePath != transcript {
		t.Fatalf("locate Claude transcript in literal project path: %q %v", found.FilePath, err)
	}
	if task := items[0].Task; task.ExternalID != "org/account/review" || task.Prompt != "Review tests." || task.SourceWorkspace != "/work" || task.SourceSchedule != "0 9 * * 1-5" {
		t.Fatalf("task: %+v", task)
	}
	if len(items[0].Runs) != 4 || len(items[1].Runs) != 2 {
		t.Fatalf("unexpected run counts: %d, %d", len(items[0].Runs), len(items[1].Runs))
	}
	runs := make(map[string]ScheduledRun)
	for _, item := range items {
		for _, run := range item.Runs {
			runs[run.ExternalID] = run
		}
	}
	if done := runs["completed"]; done.Status != RunSucceeded || done.TranscriptID != "transcript" || done.Summary != "Reviewed." || done.FinishedAt.UnixMilli() != 300 {
		t.Fatalf("completed run: %+v", done)
	}
	if runs["working"].Status != RunRunning || runs["idle"].Status != RunUnknown || runs["skip-1000"].Status != RunSkipped || runs["skip-2000"].Summary != "busy" {
		t.Fatalf("live, unknown, skipped: %+v", runs)
	}
	if run := runs["last-2026-05-01T10:00:30Z"]; run.Status != RunUnknown || run.ScheduledAt.IsZero() || !run.FinishedAt.IsZero() {
		t.Fatalf("summary without session evidence: %+v", run)
	}
	writeClaudeFixture(t, filepath.Join(s.claudeHome, "sessions", "live.json"), fmt.Sprintf(`{"sessionId":"active","pid":%d,"status":"idle"}`, os.Getpid()))
	items, err = s.scanClaude(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range items[0].Runs {
		if run.ExternalID == "working" && run.Status != RunUnknown {
			t.Fatalf("cached metadata retained stale PID state: %+v", run)
		}
	}
}

func TestScheduledPIDDoesNotTruncateToLiveProcess(t *testing.T) {
	if strconv.IntSize == 64 {
		pid := int64(os.Getpid()) + 1<<32
		if schedulePIDAlive(int(pid)) {
			t.Fatal("out-of-range PID matched an unrelated live process")
		}
	}
}

func TestClaudeScheduledFallbackOnlyUsesExplicitEvidence(t *testing.T) {
	root := t.TempDir()
	s := &ScheduleSources{claudeHome: filepath.Join(root, "claude"), desktop: filepath.Join(root, "desktop")}
	for _, name := range []string{"orphan", "with-run"} {
		writeClaudeFixture(t, filepath.Join(s.claudeHome, "scheduled-tasks", name, "SKILL.md"), "scheduled body")
	}
	writeClaudeFixture(t, filepath.Join(s.claudeHome, "skills", "ordinary", "SKILL.md"), "not scheduled")
	dir := filepath.Join(s.desktop, "claude-code-sessions", "org", "account")
	writeClaudeFixture(t, filepath.Join(dir, "ordinary.json"), `{"sessionId":"unrelated","title":"with-run"}`)
	writeClaudeFixture(t, filepath.Join(dir, "scheduled.json"), `{"scheduledTaskId":"with-run","sessionId":"run","createdAt":100,"lastTurnEdgeAt":400,"lastTurnCutShort":true}`)
	items, err := s.scanClaude(context.Background())
	if err != nil || len(items) != 2 {
		t.Fatalf("missing registry fallback: %+v %v", items, err)
	}
	for _, item := range items {
		if item.Task.SourceSchedule != "" || item.Task.Prompt != "scheduled body" {
			t.Fatalf("fabricated schedule or missing body: %+v", item)
		}
		switch item.Task.Name {
		case "orphan":
			if len(item.Runs) != 0 {
				t.Fatalf("fabricated orphan history: %+v", item)
			}
		case "with-run":
			if len(item.Runs) != 1 || item.Runs[0].Status != RunInterrupted || item.Runs[0].ExternalID != "run" {
				t.Fatalf("unregistered task history: %+v", item)
			}
		default:
			t.Fatalf("ordinary skill/chat imported: %+v", item)
		}
	}
	if s.claudePrompt("../skills/ordinary", "") != "" || s.claudePrompt("ordinary", filepath.Join(s.claudeHome, "skills", "ordinary", "SKILL.md")) != "" {
		t.Fatal("read ordinary skill outside scheduled-tasks")
	}
}

func TestClaudeScheduledStaleOutcome(t *testing.T) {
	meta := claudeRunMeta{SessionID: "run", CLISessionID: "cli", Title: "Review", LastAssistantUUID: "new", PostTurnSummaryFor: "older"}
	meta.PostTurnSummary.Category, meta.PostTurnSummary.Detail = "completed", "previous answer"
	if r := meta.run(nil); r.Status != RunUnknown || strings.Contains(r.Summary, "previous answer") {
		t.Fatalf("stale summary treated as current: %+v", r)
	}
	meta.PostTurnSummaryFor, meta.PostTurnSummary.Category = "new", "failed"
	if r := meta.run(nil); r.Status != RunFailed {
		t.Fatalf("explicit failed outcome: %+v", r)
	}
}
