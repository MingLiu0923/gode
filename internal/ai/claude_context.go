package ai

import (
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Claude Code's native long-context models no longer require [1m].
// 4.6 still needs the explicit variant. Match versioned IDs, including
// cloud provider prefixes, without guessing what a custom alias means.
var claudeVersion = regexp.MustCompile(`(?:^|[.:/])(?:claude-)?(opus|sonnet|haiku|fable)-([0-9]{1,2})(?:[-.]([0-9]{1,2}))?(?:$|[-:@])`)

func nativeClaudeMillion(model string) bool {
	m := claudeVersion.FindStringSubmatch(model)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[2])
	minor, _ := strconv.Atoi(m[3])
	switch m[1] {
	case "opus":
		return major >= 5 || major == 4 && minor >= 7
	case "sonnet":
		return major >= 5
	case "haiku":
		return major == 5 && minor == 5
	case "fable":
		return true
	}
	return false
}

// ResolveContextModel maps a picker alias using the local CLI handshake.
// Never send the resolved ID in place of the user's selection.
func (b *ClaudeCLIBackend) ResolveContextModel(selected string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	selected = strings.TrimSpace(selected)
	if selected == "" {
		selected = b.DefaultModel
	}
	if selected == "" || strings.EqualFold(selected, "default") {
		return b.currentModel
	}
	for _, m := range b.cachedModels {
		if strings.EqualFold(m.ID, selected) && m.ResolvedID != "" {
			if strings.HasSuffix(strings.ToLower(selected), "[1m]") && !strings.HasSuffix(strings.ToLower(m.ResolvedID), "[1m]") {
				return m.ResolvedID + "[1m]"
			}
			return m.ResolvedID
		}
	}
	return selected
}

func ClaudeContextEstimate(model string) int {
	switch strings.ToLower(os.Getenv("CLAUDE_CODE_DISABLE_1M_CONTEXT")) {
	case "true", "1", "yes":
		return 200_000
	}
	return EstimateContextWindow(model)
}

// A result can contain both the parent model and a different subagent.
// Resolve the exact key first, then a single unambiguous variant.
func reportedClaudeWindow(usage map[string]claudeModelUsagePayload, model string) int {
	preferred := strings.ToLower(strings.TrimSpace(model))
	base := strings.TrimSuffix(preferred, "[1m]")
	if v := usage[preferred].window(); v > 0 {
		return v
	}
	for id, u := range usage {
		if strings.EqualFold(strings.TrimSpace(id), preferred) && u.window() > 0 {
			return u.window()
		}
	}
	for id, u := range usage {
		key := strings.ToLower(strings.TrimSpace(id))
		if (strings.TrimSuffix(key, "[1m]") == base || len(usage) == 1 && (preferred == "" || preferred == "default" || strings.Contains(key, "-"+base+"-"))) && u.window() > 0 {
			return u.window()
		}
	}
	return 0
}

func (p *claudeStreamParser) observeModel(model string) {
	if model == "" || strings.HasPrefix(model, "<") {
		return
	}
	// Message chunks may use the bare ID for a selected long variant.
	if strings.HasSuffix(strings.ToLower(p.lastModel), "[1m]") && !strings.HasSuffix(strings.ToLower(model), "[1m]") {
		model += "[1m]"
	}
	p.lastModel = model
}
