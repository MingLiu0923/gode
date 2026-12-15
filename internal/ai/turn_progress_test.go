package ai

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTurnProgressIsolation(t *testing.T) {
	m := NewManager(nil, NewSessionStore(t.TempDir()), nil)
	defer m.Close()
	s := NewDraftSession(t.TempDir(), "fixture", BackendOpenAICompat, "", ModeAgent, ApprovalReview)
	s.Messages = []Message{{Role: "user", Text: "inspect"}, {Role: "assistant"}}
	rt := m.PutSession(s)
	send := func(ev Event) { m.applyEvent(rt, 1, ev, nil) }
	send(Event{Kind: EventPlanUpdate, PlanSteps: []PlanStep{{Title: "Inspect", Status: "in_progress"}, {Title: "Report", Status: "pending"}}})
	send(Event{Kind: EventSubagentUpdate, Subagent: &SubagentRun{ID: "a", Title: "Inspect storage", Status: "in_progress"}})
	send(Event{Kind: EventSubagentUpdate, Subagent: &SubagentRun{ID: "b", Title: "Inspect UI", Status: "in_progress"}})
	snap, _, _, _ := m.SnapshotSession(s.ID)
	send(Event{Kind: EventSubagentUpdate, Subagent: &SubagentRun{ID: "a", Status: "done", Result: "Found"}})
	send(Event{Kind: EventSubagentUpdate, Subagent: &SubagentRun{ID: "a", Status: "in_progress"}})
	if len(snap.Messages[1].Subagents) != 2 || snap.Messages[1].Subagents[0].Status != "in_progress" || len(snap.Messages[1].PlanSteps) != 2 {
		t.Fatal("snapshot is missing progress or changed")
	}
	snap.Messages[1].PlanSteps[0].Title = "changed"
	got := s.Messages[1]
	if got.PlanSteps[0].Title != "Inspect" || got.Subagents[0].Title != "Inspect storage" || got.Subagents[0].Status != "done" || got.Subagents[1].Status != "in_progress" {
		t.Fatalf("wrong update: %+v", got)
	}
	s.Messages[1].Done = true
	m.RegisterBackend(&staticTextBackend{id: "fixture", resp: "reply"})
	if err := m.SendPromptWait(context.Background(), s, "fixture", "follow-up", nil); err != nil {
		t.Fatal(err)
	}
	saved, err := m.Store().Load(s.WorkspaceRoot, s.ID)
	if err != nil || len(saved.PlanSteps) != 0 || len(saved.Messages[1].Subagents) != 2 || len(saved.Messages[3].PlanSteps) != 0 {
		t.Fatalf("stale or missing plan: %v %+v", err, saved)
	}
	fork := saved.Fork(1)
	if len(fork.PlanSteps) != 2 || len(saved.Fork(0).PlanSteps) != 0 {
		t.Fatal("fork lost its own plan")
	}
	fork.Messages[1].Subagents[0].Title = "modified"
	if saved.Messages[1].Subagents[0].Title != "Inspect storage" {
		t.Fatal("fork shares progress")
	}
}

func TestProgressFollowsMidTurnSteering(t *testing.T) {
	m := NewManager(nil, NewSessionStore(t.TempDir()), nil)
	defer m.Close()
	s := NewDraftSession(t.TempDir(), "fixture", BackendOpenAICompat, "", ModeAgent, ApprovalReview)
	s.Messages = []Message{{Role: "user", Text: "inspect"}, {Role: "assistant"}}
	rt := m.PutSession(s)
	m.applyEvent(rt, 1, Event{Kind: EventPlanUpdate, PlanSteps: []PlanStep{{Title: "Inspect", Status: "in_progress"}}}, nil)
	m.applyEvent(rt, 1, Event{Kind: EventSubagentUpdate, Subagent: &SubagentRun{ID: "a", Title: "Check tests", Status: "in_progress"}}, nil)
	index := m.applyEvent(rt, 1, Event{Kind: EventUserInjected, Text: "also check tests"}, nil)
	m.applyEvent(rt, index, Event{Kind: EventSubagentUpdate, Subagent: &SubagentRun{ID: "a", Status: "done"}}, nil)
	if index != 3 || !s.Messages[1].Done || len(s.Messages[1].PlanSteps) != 0 || len(s.Messages[1].Subagents) != 0 {
		t.Fatal("steering duplicated or stranded progress on the previous segment")
	}
	last := s.Messages[index]
	if len(last.PlanSteps) != 1 || len(last.Subagents) != 1 || last.Subagents[0].Title != "Check tests" || last.Subagents[0].Status != "done" {
		t.Fatal("the continuing message lost the current plan or agent details")
	}
}

func TestClaudeInteractiveAgentOnly(t *testing.T) {
	r := TurnRequest{Mode: ModeAgent, Approval: ApprovalReview, interactiveAt: time.Now()}
	args := BuildClaudeArgs(r, "config", "")
	if !slices.Contains(args, "--agents") || !strings.Contains(strings.Join(args, " "), "TaskCreate") {
		t.Fatalf("missing agent or plan guidance: %v", args)
	}
	var defs map[string]struct {
		Model, PermissionMode string
		Tools                 []string
	}
	if err := json.Unmarshal([]byte(args[slices.Index(args, "--agents")+1]), &defs); err != nil {
		t.Fatal(err)
	}
	worker := defs["gode-worker"]
	if worker.Model != "inherit" || worker.PermissionMode != "" || !slices.Contains(worker.Tools, "mcp__gode__editor_edit") || slices.Contains(worker.Tools, "Bash") || slices.Contains(worker.Tools, "Agent") || slices.Contains(defs["gode-research"].Tools, "mcp__gode__editor_edit") {
		t.Fatalf("unexpected child permissions: %+v", defs)
	}
	limited := r
	limited.Approval = ApprovalReadOnly
	if strings.Contains(strings.Join(BuildClaudeArgs(limited, "config", ""), " "), "gode-worker") {
		t.Fatal("worker was advertised to a read-only session")
	}
	for _, change := range []func(*TurnRequest){
		func(r *TurnRequest) { r.Mode = ModeAsk },
		func(r *TurnRequest) { r.Mode = ModePlan },
		func(r *TurnRequest) { r.DisableTools = true },
		func(r *TurnRequest) { r.schedulePermission = ScheduleAutomatic },
		func(r *TurnRequest) { r.interactiveAt = time.Time{} },
	} {
		restricted := r
		change(&restricted)
		if restricted.canDelegate() || slices.Contains(BuildClaudeArgs(restricted, "config", ""), "--agents") {
			t.Fatal("delegate available outside Agent chat")
		}
	}
}
