package ai

import (
	"slices"
	"strings"
)

// Older histories only have a session-wide plan. Keep it with the reply
// that produced it before the next turn replaces the current plan.
func (s *Session) attachLegacyPlan() {
	if len(s.PlanSteps) == 0 || len(s.Messages) == 0 {
		return
	}
	last := &s.Messages[len(s.Messages)-1]
	if last.Role == "assistant" && len(last.PlanSteps) == 0 {
		last.PlanSteps = slices.Clone(s.PlanSteps)
	}
}

func (m *Message) updateSubagent(change SubagentRun) {
	if strings.TrimSpace(change.ID) == "" {
		return
	}
	i := slices.IndexFunc(m.Subagents, func(r SubagentRun) bool { return r.ID == change.ID })
	if i < 0 {
		i = len(m.Subagents)
		m.Subagents = append(m.Subagents, SubagentRun{ID: change.ID, Status: "in_progress"})
	}
	r := &m.Subagents[i]
	// An out-of-order heartbeat must not reopen a finished agent.
	// An interruption is provisional until a final task notification.
	// Only a deliberate recovery can reopen work on a later heartbeat.
	restarting := r.Status == "interrupted" && (m.RecoveryReason != "" || change.Status == "done")
	if !restarting && r.Status != "pending" && r.Status != "in_progress" && r.Status != change.Status {
		return
	}
	if restarting {
		r.Result, r.Detail = "", ""
	}
	if change.Title != "" {
		r.Title = truncatePreview(change.Title, 180)
	}
	if change.Kind != "" {
		r.Kind = truncatePreview(change.Kind, 64)
	}
	if change.Detail != "" {
		r.Detail = truncatePreview(change.Detail, 200)
	}
	if change.Result != "" {
		r.Result = truncatePreview(change.Result, 1200)
	}
	if change.Status != "" {
		r.Status = NormalizePlanStepStatus(change.Status)
	}
}

// Background command lifecycle events can follow the Bash tool result.
// Keep the tool row in sync, including the final state in saved history.
func (m *Message) updateBackgroundTasks(tasks []BackgroundTask) {
	m.BackgroundTasks = slices.Clone(tasks)
	for _, job := range tasks {
		if job.ToolID == "" {
			continue
		}
		for i := len(m.Blocks) - 1; i >= 0; i-- {
			t := m.Blocks[i].Tool
			if t == nil || t.ID != job.ToolID {
				continue
			}
			t.BackgroundStatus = job.Status
			t.Running = job.Status == "in_progress"
			t.IsError = job.Status == "failed"
			if !t.Running && job.Detail != "" {
				t.Output = job.Detail
			}
			break
		}
	}
}

// Ending a stream doesn't prove that an active step or child succeeded.
func (m *Message) finishProgress(cancelled, failed bool) {
	status := "interrupted"
	if cancelled {
		status = "cancelled"
	} else if failed {
		status = "failed"
	}
	for i, s := range m.PlanSteps {
		if s.Status == "in_progress" {
			m.PlanSteps[i].Status = status
		}
	}
	m.finishJobs(status)
}

func (m *Message) finishJobs(status string) {
	for i, r := range m.Subagents {
		if r.Status == "in_progress" || r.Status == "pending" {
			m.Subagents[i].Status = status
		}
	}
	for _, block := range m.Blocks {
		if tool := block.Tool; tool != nil && tool.BackgroundStatus == "in_progress" {
			tool.BackgroundStatus, tool.Running = status, false
			tool.IsError = status == "failed"
		}
	}
	m.BackgroundTasks = nil
}
