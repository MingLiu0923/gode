package ai

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// ScheduleProposal is an editable suggestion attached to an assistant reply.
// Only an explicit user action creates a ScheduledTask from it.
type ScheduleProposal struct {
	Permission      SchedulePermission      `json:"permission,omitempty"`
	Name            string                  `json:"name"`
	Prompt          string                  `json:"prompt"`
	Frequency       ScheduleFrequency       `json:"frequency"`
	FirstAt         string                  `json:"first_at"`
	Backend         string                  `json:"backend,omitempty"`
	Model           string                  `json:"model,omitempty"`
	Mode            AgentMode               `json:"mode,omitempty"`
	ExecutionTarget ScheduleExecutionTarget `json:"execution_target,omitempty"`
}

const scheduleProposalOpener = "```gode-schedule"
const scheduleDraftTimeLayout = "2006-01-02 15:04"

func (req TurnRequest) scheduleInstructions() string {
	if req.interactiveAt.IsZero() {
		return ""
	}
	return fmt.Sprintf(
		"Local date/time for this turn: %s. When the user asks to create or revise a Gode scheduled AI task, use the conversation to identify its prompt and schedule. Ask a short question if essential information is missing or the requested recurrence is unsupported. Describe the draft in the user's language, then end your final answer with exactly one standalone Markdown fence labelled gode-schedule containing one JSON object. Required string fields: name, prompt (self-contained instructions for each future run), frequency (once/daily/weekly), first_at (the next intended local date and time in YYYY-MM-DD HH:MM; weekly uses its weekday). Optional strings: backend (Gode backend ID), model, mode (ask/plan/agent), execution_target (workspace/worktree, default workspace), permission (read_only/require_approval/automatic). Only propose automatic when the user explicitly asks for automatic execution. Ask and Plan support read_only; omit optional fields unless requested. The user must review and save the draft. Do not claim it is scheduled, register it using another tool, or use this fence for examples or unrelated replies.\n",
		req.interactiveAt.Format("Monday 2006-01-02 15:04 MST (UTC-07:00)"))
}

// ParseScheduleProposal extracts a single, final, top-level protocol fence.
// All other Markdown, including a nested example in a longer fence, remains literal.
func ParseScheduleProposal(text string) (string, *ScheduleProposal) {
	if !strings.Contains(text, scheduleProposalOpener) {
		return text, nil
	}
	end := strings.TrimRight(text, " \t\r\n")
	var marker byte
	var width, start, body int
	var collecting, found bool
	for offset := 0; offset < len(end); {
		next := strings.IndexByte(end[offset:], '\n')
		if next < 0 {
			next = len(end)
		} else {
			next += offset
		}
		line := strings.TrimSuffix(end[offset:next], "\r")
		i := 0
		for i < len(line) && i < 3 && line[i] == ' ' {
			i++
		}
		if i < len(line) && (line[i] == '`' || line[i] == '~') {
			char := line[i]
			j := i
			for j < len(line) && line[j] == char {
				j++
			}
			n, info := j-i, strings.TrimSpace(line[j:])
			switch {
			case width > 0 && marker == char && n >= width && info == "":
				if collecting && next == len(end) {
					if proposal := decodeScheduleProposal(end[body:offset]); proposal != nil {
						return strings.TrimRight(text[:start], "\r\n"), proposal
					}
				}
				width, collecting = 0, false
			case width == 0 && n >= 3 && (char != '`' || !strings.ContainsRune(info, '`')):
				marker, width = char, n
				collecting = i == 0 && strings.TrimRight(line, " \t") == scheduleProposalOpener
				if collecting {
					if found {
						return text, nil
					}
					found, start, body = true, offset, next+1
				}
			}
		}
		offset = next + 1
	}
	return text, nil
}

func decodeScheduleProposal(raw string) *ScheduleProposal {
	dec := json.NewDecoder(strings.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil
	}
	var p ScheduleProposal
	seen := make(map[string]bool, 8)
	for dec.More() {
		key, err := dec.Token()
		k, ok := key.(string)
		if err != nil || !ok || seen[k] {
			return nil
		}
		seen[k] = true
		tok, err := dec.Token()
		v, ok := tok.(string)
		if err != nil || !ok {
			return nil
		}
		v = strings.TrimSpace(v)
		switch k {
		case "name":
			p.Name = v
		case "prompt":
			p.Prompt = v
		case "frequency":
			p.Frequency = ScheduleFrequency(v)
		case "first_at":
			p.FirstAt = v
		case "backend":
			p.Backend = v
		case "model":
			p.Model = v
		case "mode":
			p.Mode = AgentMode(v)
		case "execution_target":
			p.ExecutionTarget = ScheduleExecutionTarget(v)
		case "permission":
			p.Permission = SchedulePermission(v)
		default:
			return nil
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	if p.Name == "" || p.Prompt == "" || (p.Frequency != ScheduleOnce && p.Frequency != ScheduleDaily && p.Frequency != ScheduleWeekly) {
		return nil
	}
	if p.Mode != "" && p.Mode != ModeAgent && p.Mode != ModePlan && p.Mode != ModeAsk {
		return nil
	}
	switch p.Permission {
	case "", ScheduleReadOnly:
	case ScheduleRequireApproval, ScheduleAutomatic:
		if p.Mode == ModeAsk || p.Mode == ModePlan {
			return nil
		}
	default:
		return nil
	}
	switch p.ExecutionTarget {
	case "":
		p.ExecutionTarget = ScheduleWorkspace
	case ScheduleWorkspace, ScheduleWorktree:
	default:
		return nil
	}
	t, err := time.ParseInLocation(scheduleDraftTimeLayout, p.FirstAt, time.Local)
	if err != nil || t.Format(scheduleDraftTimeLayout) != p.FirstAt {
		return nil
	}
	return &p
}

// Finalize only the assistant's own concluding text, never tool output, thinking
// or an imported transcript. Older suggestions remain editable after restarting Gode.
func (m *Message) captureScheduleProposal(req TurnRequest, backendID string) {
	var body *string
	if n := len(m.Blocks); n > 0 {
		if m.Blocks[n-1].Type != "text" {
			return
		}
		body = &m.Blocks[n-1].Text
	} else {
		body = &m.Text
	}
	visible, p := ParseScheduleProposal(*body)
	if p == nil {
		return
	}
	if p.Backend == "" {
		p.Backend = backendID
	}
	if p.Model == "" && p.Backend == backendID {
		p.Model = req.Model
	}
	if p.Mode == "" {
		p.Mode = req.Mode
		if p.Permission == ScheduleAutomatic || p.Permission == ScheduleRequireApproval {
			p.Mode = ModeAgent
		}
	}
	if m.Text == *body {
		m.Text = visible
	}
	*body = visible
	m.ScheduleProposal = p
}

func (m Message) modelHistoryText(textLimit int) string {
	text := strings.TrimSpace(m.PlainText())
	if textLimit > 0 && len(text) > textLimit {
		text = strings.ToValidUTF8(text[:textLimit], "") + "…"
	}
	if m.Role != "assistant" || m.ScheduleProposal == nil {
		return text
	}
	raw, err := json.Marshal(m.ScheduleProposal)
	if err != nil {
		return text
	}
	return text + "\n\n" + scheduleProposalOpener + "\n" + string(raw) + "\n```"
}
