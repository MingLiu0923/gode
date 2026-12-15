package ai

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Claude has two independent kinds of task identifiers. The Agent tool's
// runtime tasks produce lifecycle notifications. TaskCreate/TaskUpdate
// instead edit a numbered checklist, and their changes need a tool result.
type claudeProgress struct {
	agents        map[string]SubagentRun
	background    map[string]bool
	byRun, byTask map[string]string
	plan          []claudePlanTask
}

// Short child operations can complete between two progress heartbeats.
// Surface the tool name on that child's row without copying its arguments,
// response, internal checklist or reasoning into the parent transcript.
func (p *claudeStreamParser) childToolActivity(parent, agentID string, raw json.RawMessage) {
	id := cmp.Or(p.progress.byTask[agentID], parent)
	run, ok := p.progress.agents[id]
	if !ok || run.Status != "in_progress" {
		return
	}
	var msg struct{ Content []struct{ Type, Name string } }
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	for _, blk := range msg.Content {
		if blk.Type != "tool_use" || blk.Name == "" || IsPlanToolName(blk.Name) || strings.HasPrefix(blk.Name, "Task") {
			continue
		}
		run.Detail = truncatePreview(blk.Name, 80)
		p.emitClaudeAgent(run)
	}
}

func (p *claudeStreamParser) emitClaudeAgent(run SubagentRun) {
	if run.ID == "" {
		return
	}
	if p.progress.agents == nil {
		p.progress.agents = make(map[string]SubagentRun)
	}
	old, exists := p.progress.agents[run.ID]
	if exists && (old == run || (old.Status != "in_progress" && old.Status != run.Status)) {
		return
	}
	p.progress.agents[run.ID] = run
	p.emit(Event{Kind: EventSubagentUpdate, Subagent: &run})
}

func (c *claudeProgress) markBackground(id string) {
	if c.background == nil {
		c.background = make(map[string]bool)
	}
	c.background[id] = true
}

func (p *claudeStreamParser) startClaudeAgent(id, input string) {
	var args struct {
		Description string
		Kind        string `json:"subagent_type"`
		Background  bool   `json:"run_in_background"`
	}
	_ = json.Unmarshal([]byte(input), &args)
	if args.Background {
		p.progress.markBackground(id)
	}
	run := p.progress.agents[id]
	run.ID, run.Status = id, "in_progress"
	run.Title = truncatePreview(cmp.Or(args.Description, run.Title), 180)
	run.Kind = cmp.Or(args.Kind, run.Kind)
	p.emitClaudeAgent(run)
}

// Keep the agent's answer only. The envelope also contains its input
// prompt, usage, workspace metadata and potentially private content.
func claudeAgentAnswer(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var content []struct{ Type, Text string }
	if json.Unmarshal(raw, &content) != nil {
		return ""
	}
	var parts []string
	for _, block := range content {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (p *claudeStreamParser) finishClaudeAgent(id string, content, raw json.RawMessage, failed bool) {
	var result struct {
		Status, AgentID, TaskID string
		Content                 json.RawMessage
		IsAsync                 bool
	}
	_ = json.Unmarshal(raw, &result)
	run := p.progress.agents[id]
	switch {
	case result.Status == "stopped" || result.Status == "cancelled" || result.Status == "killed":
		run.Status = "cancelled"
	case failed || result.Status == "failed":
		run.Status = "failed"
	case result.IsAsync || result.Status == "async_launched" || result.Status == "remote_launched" || (p.progress.background[id] && result.Status != "completed"):
		// A successful launch does not mean that the worker finished.
		p.progress.bindTask(id, cmp.Or(result.AgentID, result.TaskID), "")
		return
	default:
		run.Status = "done"
		if result.Content != nil {
			content = result.Content
		}
	}
	run.Result = truncatePreview(claudeAgentAnswer(content), 1200)
	p.emitClaudeAgent(run)
}

func (c *claudeProgress) bindTask(id, taskID, runID string) {
	if c.byTask == nil {
		c.byTask = make(map[string]string)
		c.byRun = make(map[string]string)
	}
	if taskID != "" {
		c.byTask[taskID] = id
	}
	if runID != "" {
		c.byRun[runID] = id
	}
}

func (p *claudeStreamParser) handleClaudeProgress(kind, line string) {
	var ev struct {
		TaskID                       string `json:"task_id"`
		RunID                        string `json:"run_id"`
		ToolID                       string `json:"tool_use_id"`
		Parent                       string `json:"parent_tool_use_id"`
		TaskType                     string `json:"task_type"`
		AgentType                    string `json:"subagent_type"`
		Background                   bool   `json:"is_backgrounded"`
		LastTool                     string `json:"last_tool_name"`
		Tool                         string `json:"tool_name"`
		Status, Description, Summary string
		Ambient                      bool
		Patch                        struct {
			Status, Description, Error string
			Background                 bool `json:"is_backgrounded"`
		}
	}
	if json.Unmarshal([]byte(line), &ev) != nil || ev.Ambient {
		return
	}
	c := &p.progress
	if kind == "tool_progress" {
		if run, ok := c.agents[ev.Parent]; ok && run.Status == "in_progress" && ev.Tool != "" {
			run.Detail = ev.Tool
			p.emitClaudeAgent(run)
		}
		return
	}
	// Shell, watch and MCP tasks also use these notifications. Require a
	// known Agent tool call or explicit agent metadata before showing a row.
	if ev.TaskType != "" && ev.TaskType != "local_agent" && ev.TaskType != "remote_agent" {
		return
	}
	id := cmp.Or(c.byRun[ev.RunID], ev.ToolID)
	if kind == "task_started" {
		// An asynchronous launch result may already have linked this task
		// to the tool call, even when the later notification omits tool_use_id.
		if launch := c.byTask[ev.TaskID]; id == "" && c.agents[launch].Status == "in_progress" {
			id = launch
		}
		// Resuming a task can create a new run under the same task_id.
		id = cmp.Or(id, ev.RunID, ev.TaskID)
		if id == "" {
			return
		}
		if _, ok := c.agents[id]; !ok && ev.TaskType == "" && ev.AgentType == "" {
			return
		}
		c.bindTask(id, ev.TaskID, ev.RunID)
	} else {
		id = cmp.Or(id, c.byTask[ev.TaskID])
	}
	run, ok := c.agents[id]
	if !ok && kind != "task_started" {
		return
	}
	if ok && run.Status != "in_progress" && (kind != "task_notification" || run.Result != "") {
		return
	}
	switch kind {
	case "task_started":
		run.ID, run.Status = id, "in_progress"
		run.Kind = cmp.Or(run.Kind, ev.AgentType)
		run.Title = truncatePreview(cmp.Or(run.Title, ev.Description), 180)
	case "task_progress":
		run.Detail = truncatePreview(cmp.Or(ev.Summary, ev.LastTool, ev.Description, run.Detail), 200)
	case "task_updated", "task_notification":
		switch cmp.Or(ev.Status, ev.Patch.Status) {
		case "completed":
			run.Status = "done"
		case "failed":
			run.Status = "failed"
		case "stopped", "killed", "cancelled":
			run.Status = "cancelled"
		}
		if run.Status != "in_progress" {
			run.Result = truncatePreview(cmp.Or(ev.Summary, ev.Patch.Error), 1200)
		}
		if ev.Patch.Description != "" {
			run.Title = truncatePreview(ev.Patch.Description, 180)
		}
	default:
		return
	}
	if ev.Background || ev.Patch.Background {
		c.markBackground(id)
	}
	p.emitClaudeAgent(run)
}

type claudePlanTask struct {
	ID, Subject, Status string
}

type claudePlanResult struct {
	Task          claudePlanTask
	Tasks         []claudePlanTask
	TaskID, Error string
	Success       *bool
	StatusChange  struct{ To string }
}

// Older CLI versions may expose only the human-readable tool result.
var claudeCreatedTask = regexp.MustCompile(`(?i)^Task #([0-9]+) created\b`)
var claudeListedTask = regexp.MustCompile(`(?m)^#([0-9]+) \[(pending|in_progress|completed)\] (.+)$`)

func (p *claudeStreamParser) updateClaudePlan(st claudeToolState, text string, response claudePlanResult) {
	var args struct{ TaskID, Subject, Status string }
	_ = json.Unmarshal([]byte(st.inputJSON), &args)
	tasks := p.progress.plan
	if st.name == "TaskList" {
		if response.Tasks == nil {
			for _, m := range claudeListedTask.FindAllStringSubmatch(text, -1) {
				response.Tasks = append(response.Tasks, claudePlanTask{ID: m[1], Subject: m[3], Status: m[2]})
			}
			if response.Tasks == nil {
				return
			}
		}
		if slices.Equal(tasks, response.Tasks) {
			return
		}
		tasks = response.Tasks
	} else {
		task := response.Task
		switch st.name {
		case "TaskCreate":
			if task.ID == "" {
				if m := claudeCreatedTask.FindStringSubmatch(strings.TrimSpace(text)); m != nil {
					task.ID = m[1]
				}
			}
			task.Subject = cmp.Or(task.Subject, args.Subject)
			task.Status = cmp.Or(task.Status, "pending")
		case "TaskUpdate":
			if response.TaskID != "" && args.TaskID != "" && args.TaskID != response.TaskID {
				return
			}
			task.ID = cmp.Or(response.TaskID, args.TaskID)
			task.Subject = args.Subject
			task.Status = cmp.Or(response.StatusChange.To, args.Status)
		}
		if task.ID == "" {
			return
		}
		idx := slices.IndexFunc(tasks, func(t claudePlanTask) bool { return t.ID == task.ID })
		switch {
		case task.Status == "deleted":
			if idx < 0 {
				return
			}
			tasks = slices.Delete(tasks, idx, idx+1)
		case idx < 0:
			if strings.TrimSpace(task.Subject) == "" {
				return
			}
			tasks = append(tasks, task)
		default:
			task.Subject = cmp.Or(task.Subject, tasks[idx].Subject)
			task.Status = cmp.Or(task.Status, tasks[idx].Status)
			if task == tasks[idx] {
				return
			}
			tasks[idx] = task
		}
	}
	p.progress.plan = tasks
	steps := make([]PlanStep, 0, len(tasks))
	for _, task := range tasks {
		if task.ID != "" && strings.TrimSpace(task.Subject) != "" {
			steps = append(steps, PlanStep{Title: task.Subject, Status: NormalizePlanStepStatus(task.Status)})
		}
	}
	p.emit(Event{Kind: EventPlanUpdate, PlanSteps: steps})
}
