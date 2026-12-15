package ai

import (
	"encoding/json"
	"testing"
)

func TestACPAgentActivity(t *testing.T) {
	var msg Message
	var other []Event
	turn := acpTurnState{tools: make(map[string]*acpToolTracker), emit: func(e Event) {
		if e.Kind == EventSubagentUpdate {
			msg.updateSubagent(*e.Subagent)
		} else {
			other = append(other, e)
		}
	}}
	feed := func(s string) { turn.handleToolUpdate(json.RawMessage(s)) }
	feed(`{"toolCallId":"a","name":"spawn_agent","rawInput":{"agent_type":"explorer","message":"Inspect logs"},"status":"in_progress"}`)
	feed(`{"toolCallId":"a","status":"completed","rawOutput":{"agent_id":"x"}}`)
	if len(msg.Subagents) != 1 || msg.Subagents[0].Title != "Inspect logs" || msg.Subagents[0].Status != "in_progress" {
		t.Fatalf("launch alone finished agent: %+v", msg)
	}
	feed(`{"toolCallId":"b","name":"Agent","status":"in_progress"}`)
	feed(`{"toolCallId":"b","rawInput":{"subagent_type":"Explore","description":"Find tests"},"status":"failed","rawOutput":"Denied"}`)
	feed(`{"toolCallId":"w","name":"wait_agent","status":"completed","rawOutput":{"status":{"x":{"completed":"Found logs"},"y":"running"}}}`)
	feed(`{"toolCallId":"c","name":"Agent","status":"in_progress","rawInput":{"description":"Unfinished"}}`)
	turn.finalizePendingTools()
	if len(msg.Subagents) != 3 || msg.Subagents[0].Status != "done" || msg.Subagents[0].Result != "Found logs" || msg.Subagents[1].Title != "Find tests" || msg.Subagents[1].Status != "failed" || msg.Subagents[2].Status == "done" {
		t.Fatalf("wrong lifecycles %+v", msg)
	}
	for _, e := range other {
		if e.ToolCallID == "a" || e.ToolCallID == "b" || e.ToolCallID == "c" || e.ToolCallID == "w" {
			t.Fatal("nested tool duplicated")
		}
	}
}

func TestACPAgentAnswersHidePrivateBlocks(t *testing.T) {
	for _, raw := range []string{
		`{"result":{"private":"hidden"},"reasoning":"hidden"}`,
		`[{"type":"thinking","text":"hidden"},{"type":"text","text":"ok"}]`,
		`{"summary":"ok","private":"hidden"}`,
	} {
		if got := acpAgentAnswer(json.RawMessage(raw), json.RawMessage(`[{"type":"content","content":{"type":"text","text":"ok"}}]`)); got != "ok" {
			t.Fatalf("unexpected visible answer %q", got)
		}
	}
}

func TestUnfinishedTurnStatuses(t *testing.T) {
	for _, tc := range []struct {
		cancelled, failed bool
		want              string
	}{{true, false, "cancelled"}, {false, true, "failed"}, {false, false, "interrupted"}} {
		m := Message{PlanSteps: []PlanStep{{Status: "done"}, {Status: "in_progress"}, {Status: "pending"}}, Subagents: []SubagentRun{{ID: "one", Status: "in_progress"}, {ID: "two", Status: "done"}}}
		m.finishProgress(tc.cancelled, tc.failed)
		if m.PlanSteps[0].Status != "done" || m.PlanSteps[1].Status != tc.want || m.PlanSteps[2].Status != "pending" || m.Subagents[0].Status != tc.want || m.Subagents[1].Status != "done" {
			t.Fatalf("wrong end state: %+v", m)
		}
	}
}
