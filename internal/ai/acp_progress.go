package ai

import (
	"cmp"
	"encoding/json"
	"strings"
)

// ACP standardizes plan snapshots but not the individual names or payloads
// of delegation tools. Only recognize explicit provider events. This code
// observes updates and never authorizes a tool.
func (t *acpTurnState) agentEvents(tr *acpToolTracker, id, name, status string, output, content json.RawMessage) ([]Event, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "wait_agent" || name == "wait" || name == "wait_agent_completion" {
		if tr.subagent || len(t.childCalls) > 0 {
			tr.subagent = true
			if status == "completed" && !tr.done {
				tr.done = true
				return t.completedAgents(extractACPToolOutput(output, content)), true
			}
			return nil, true
		}
		return nil, false
	}
	if !tr.subagent {
		if tr.started || (name != "agent" && name != "task" && name != "spawn_agent" && name != "delegate_task") {
			return nil, false
		}
		tr.subagent = true
		tr.started = true
		tr.spawn = name == "spawn_agent"
	}
	if tr.done {
		return nil, true
	}
	var args struct {
		Description, Prompt, Message string
		Type                         string `json:"subagent_type"`
		AgentType                    string `json:"agent_type"`
	}
	_ = json.Unmarshal([]byte(tr.inputJSON), &args)
	run := SubagentRun{ID: id, Kind: cmp.Or(args.Type, args.AgentType), Title: cmp.Or(args.Description, args.Message, args.Prompt, tr.title), Status: NormalizePlanStepStatus(status)}
	if status == "" {
		run.Status = "in_progress"
	}
	if run.Status == "done" || run.Status == "cancelled" || run.Status == "failed" {
		tr.done = true
		if tr.spawn && run.Status == "done" {
			result := extractACPToolOutput(output, content)
			// spawn_agent completes when the worker starts. Only a later
			// wait result can establish success or failure.
			var response struct {
				ID string `json:"agent_id"`
			}
			if json.Unmarshal([]byte(result), &response) == nil && response.ID != "" {
				if t.childCalls == nil {
					t.childCalls = make(map[string]string)
				}
				t.childCalls[response.ID] = id
			}
			run.Status = "in_progress"
		} else {
			run.Result = truncatePreview(acpAgentAnswer(output, content), 1200)
		}
	}
	return []Event{{Kind: EventSubagentUpdate, Subagent: &run}}, true
}

// Unlike ordinary tools, agent envelopes can include the whole private
// transcript. Only expose explicit answer fields and text blocks.
func acpAgentAnswer(output, content json.RawMessage) string {
	var text string
	if json.Unmarshal(output, &text) == nil && text != "" {
		return text
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(output, &obj) == nil {
		for _, key := range []string{"summary", "result", "message"} {
			if json.Unmarshal(obj[key], &text) == nil && text != "" {
				return text
			}
		}
		output = obj["content"]
	}
	for _, raw := range []json.RawMessage{output, content} {
		var parts []struct {
			Type, Text string
			Content    struct{ Type, Text string }
		}
		if json.Unmarshal(raw, &parts) != nil {
			continue
		}
		var visible []string
		for _, p := range parts {
			if p.Type == "text" {
				visible = append(visible, p.Text)
			} else if p.Type == "content" && p.Content.Type == "text" {
				visible = append(visible, p.Content.Text)
			}
		}
		if len(visible) > 0 {
			return strings.Join(visible, "\n")
		}
	}
	return ""
}

func (t *acpTurnState) completedAgents(text string) []Event {
	var result struct{ Status map[string]json.RawMessage }
	if json.Unmarshal([]byte(text), &result) != nil {
		return nil
	}
	var updates []Event
	for child, raw := range result.Status {
		id := t.childCalls[child]
		if id == "" {
			continue
		}
		run := SubagentRun{ID: id, Status: "failed"}
		var state struct{ Completed, Errored, Failed *string }
		if err := json.Unmarshal(raw, &state); err != nil {
			continue
		}
		switch {
		case state.Completed != nil:
			run.Status = "done"
			run.Result = *state.Completed
		case state.Errored != nil:
			run.Result = *state.Errored
		case state.Failed != nil:
			run.Result = *state.Failed
		default:
			continue
		}
		delete(t.childCalls, child)
		updates = append(updates, Event{Kind: EventSubagentUpdate, Subagent: &run})
	}
	return updates
}
