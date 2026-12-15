package ai

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

const (
	maxSingleRuleBytes = 8 * 1024
	maxTotalRulesBytes = 16 * 1024
)

var projectRuleRelPaths = []string{
	"AGENTS.md",
	"CLAUDE.md",
	".cursorrules",
	filepath.Join(".github", "copilot-instructions.md"),
}

// EstimateContextWindow returns the approximate context window size (in tokens)
// for a given model ID when a backend doesn't explicitly report one.
func EstimateContextWindow(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasSuffix(m, "[1m]") || strings.Contains(m, "gemini") || nativeClaudeMillion(m):
		return 1_000_000
	case strings.Contains(m, "gpt-5") || strings.Contains(m, "gpt-6") || strings.Contains(m, "o3") || strings.Contains(m, "o4"):
		return 272_000
	case strings.Contains(m, "gpt-4.1"):
		return 1_000_000
	case strings.Contains(m, "deepseek"):
		return 128_000
	case strings.Contains(m, "claude") || strings.Contains(m, "opus") || strings.Contains(m, "sonnet") || strings.Contains(m, "haiku") || strings.Contains(m, "fable"):
		return 200_000
	default:
		return 200_000
	}
}

// EstimateSessionContextUsed returns the current context window usage (in tokens)
// for sess. When the backend or importer recorded an exact ContextUsed value it is
// returned with estimated=false; otherwise, for non-empty sessions (e.g. legacy
// imported sessions persisted before ContextUsed tracking), it falls back to a
// lightweight UTF-8 byte-based token estimate (~4 bytes/token across English/code
// and CJK) with estimated=true.
func EstimateSessionContextUsed(sess Session) (used int, estimated bool) {
	if sess.ContextUsed > 0 {
		return sess.ContextUsed, false
	}
	if len(sess.Messages) == 0 {
		return 0, false
	}
	totalBytes := 0
	for _, msg := range sess.Messages {
		totalBytes += len(msg.Text)
		for _, att := range msg.Attachments {
			totalBytes += len(att.Label) + len(att.Path) + len(att.Content)
		}
		for _, blk := range msg.Blocks {
			totalBytes += len(blk.Text)
			if blk.Tool != nil {
				totalBytes += len(blk.Tool.Name) + len(blk.Tool.InputJSON) + len(blk.Tool.Output)
			}
		}
	}
	// Baseline system/tool prompt overhead (~1.2k tok) + ~24 tok framing per message.
	est := 1200 + len(sess.Messages)*24 + totalBytes/4
	if sess.InputTokens > 0 && len(sess.Messages) <= 2 && sess.InputTokens > est {
		est = sess.InputTokens
	}
	return est, true
}

// NormalizePlanStepStatus preserves cancellation separately from failure.
func NormalizePlanStepStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "done", "finished", "success", "passed":
		return "done"
	case "in_progress", "in-progress", "running", "active", "working":
		return "in_progress"
	case "cancelled", "canceled":
		return "cancelled"
	case "interrupted":
		return "interrupted"
	case "failed", "error":
		return "failed"
	default:
		return "pending"
	}
}

// IsPlanToolName reports whether a tool name represents a task/plan checklist update.
func IsPlanToolName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, kw := range []string{"todowrite", "update_plan", "update_steps", "update steps"} {
		if strings.Contains(n, kw) {
			return true
		}
	}
	return false
}

// ParsePlanStepsFromJSON parses structured task steps from ACP `plan` notifications
// or TodoWrite / update_plan / update_steps tool inputs.
func ParsePlanStepsFromJSON(raw []byte) ([]PlanStep, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var p struct {
		Entries []struct {
			Content string `json:"content"`
			Title   string `json:"title"`
			Status  string `json:"status"`
		} `json:"entries"`
		Steps []struct {
			Title  string `json:"title"`
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"steps"`
		Plan []struct {
			Title  string `json:"title"`
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
		Todos []struct {
			Content    string `json:"content"`
			ActiveForm string `json:"activeForm"`
			Status     string `json:"status"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false
	}
	var out []PlanStep
	for _, e := range p.Entries {
		t := strings.TrimSpace(e.Content)
		if t == "" {
			t = strings.TrimSpace(e.Title)
		}
		if t != "" {
			out = append(out, PlanStep{Title: t, Status: NormalizePlanStepStatus(e.Status)})
		}
	}
	if len(out) > 0 {
		return out, true
	}
	for _, s := range p.Steps {
		t := strings.TrimSpace(s.Title)
		if t == "" {
			t = strings.TrimSpace(s.Step)
		}
		if t != "" {
			out = append(out, PlanStep{Title: t, Status: NormalizePlanStepStatus(s.Status)})
		}
	}
	if len(out) > 0 {
		return out, true
	}
	for _, s := range p.Plan {
		t := strings.TrimSpace(s.Step)
		if t == "" {
			t = strings.TrimSpace(s.Title)
		}
		if t != "" {
			out = append(out, PlanStep{Title: t, Status: NormalizePlanStepStatus(s.Status)})
		}
	}
	if len(out) > 0 {
		return out, true
	}
	for _, td := range p.Todos {
		t := strings.TrimSpace(td.Content)
		if t == "" {
			t = strings.TrimSpace(td.ActiveForm)
		}
		if t != "" {
			out = append(out, PlanStep{Title: t, Status: NormalizePlanStepStatus(td.Status)})
		}
	}
	return out, len(out) > 0
}
