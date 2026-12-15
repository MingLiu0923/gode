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
	if r.Status != "pending" && r.Status != "in_progress" && r.Status != change.Status {
		return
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
	for i, r := range m.Subagents {
		if r.Status == "in_progress" || r.Status == "pending" {
			m.Subagents[i].Status = status
		}
	}
}
