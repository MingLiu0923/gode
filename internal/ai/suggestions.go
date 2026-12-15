package ai

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// IDEContextState summarizes live IDE signals used to synthesize relevant
// follow-up prompt suggestions when the AI composer is idle.
type IDEContextState struct {
	ReviewFileCount  int
	FailedTests      int
	ErrorDiagnostics int
	DebugPaused      bool
	HasGitChanges    bool
	ActiveFile       string
	ModelSuggestions []string
	English          bool
}

// FollowUpSuggestion represents one predicted next user prompt.
type FollowUpSuggestion struct {
	Label         string // concise chip label shown above composer
	Prompt        string // full prompt text populated on Tab or sent on click
	Source        string // "native", "ide", "model" or "conversation"
	SwitchToAgent bool   // true when accepting a Plan follow-up should exit Plan mode
}

// BuildFollowUpSuggestions returns up to 3 high-signal, deduplicated next-turn
// suggestions combining the last exchange with native CLI and live IDE hints.
func BuildFollowUpSuggestions(sess Session, nativeSuggestion string, ide IDEContextState) []FollowUpSuggestion {
	var out []FollowUpSuggestion
	seen := make(map[string]bool)
	add := func(s FollowUpSuggestion) {
		s.Prompt = strings.TrimSpace(s.Prompt)
		s.Label = strings.TrimSpace(s.Label)
		if s.Prompt == "" || len(out) >= 3 {
			return
		}
		if s.Label == "" {
			s.Label = DeriveTitleFromPrompt(s.Prompt)
		}
		key := strings.ToLower(s.Prompt)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, s)
	}

	// 1. Native CLI prompt suggestion (highest fidelity — e.g. Claude `--prompt-suggestions`).
	if ns := strings.TrimSpace(nativeSuggestion); ns != "" {
		add(FollowUpSuggestion{
			Label:  truncatePreview(ns, 26),
			Prompt: ns,
			Source: "native",
		})
	}

	// 2. Just completed a Plan turn -> offer 1-click transition to implementation
	// unless the reply already presents a pending interactive Plan Card with its own Approve button.
	hasPendingPlanCard := false
	if len(sess.Messages) >= 2 {
		last := sess.Messages[len(sess.Messages)-1]
		hasPendingPlanCard = last.Role == "assistant" && last.Done && last.Error == "" &&
			last.PlanProposal != nil && last.PlanProposal.Status == PlanStatusPending
		if sess.Mode == ModePlan && last.Role == "assistant" && last.Done && last.Error == "" && !hasPendingPlanCard {
			add(FollowUpSuggestion{
				Label:         "按此方案开始实施",
				Prompt:        "这个方案可以，请直接按上述步骤开始实施代码改动并补充测试验证。",
				Source:        "ide",
				SwitchToAgent: true,
			})
		}
	}

	// Show conversational prompts ahead of generic workspace actions. Keep
	// the Plan handoff and native hints in their original positions.
	// When a pending interactive Plan Card is already awaiting Approve/Revise,
	// skip generic conversational fillers so the Plan Card buttons stay the focal CTA.
	local := conversationPrompts(sess, ide.English)
	if len(local) != 0 && !hasPendingPlanCard {
		for _, prompt := range ide.ModelSuggestions {
			add(FollowUpSuggestion{Label: truncatePreview(prompt, 26), Prompt: prompt, Source: "model"})
		}
		if len(ide.ModelSuggestions) == 0 && sess.Mode != ModePlan && len(out) == 0 {
			add(local[0])
		}
	}

	if hasPendingPlanCard && len(out) == 0 {
		return nil
	}

	// 3. Live failing tests or compiler errors (actionable immediate next step!).
	if ide.FailedTests > 0 {
		add(FollowUpSuggestion{
			Label:  fmt.Sprintf("修复 %d 个失败测试", ide.FailedTests),
			Prompt: "请定位当前失败的 Go 测试根因，在编辑缓冲区中修复并重新运行测试验证通过。",
			Source: "ide",
		})
	}
	if ide.ErrorDiagnostics > 0 {
		add(FollowUpSuggestion{
			Label:  fmt.Sprintf("修复 %d 个编译错误", ide.ErrorDiagnostics),
			Prompt: "请检查当前工作区的 LSP 编译诊断错误并逐一修复，确保编译通过。",
			Source: "ide",
		})
	}

	// 4. AI just modified files waiting in Review Tray -> suggest running tests & edge-case review.
	if ide.ReviewFileCount > 0 {
		add(FollowUpSuggestion{
			Label:  fmt.Sprintf("测试验证这 %d 个改动文件", ide.ReviewFileCount),
			Prompt: "请运行受影响包的 go test（包含 -race），验证刚才的改动并检查边界情况。",
			Source: "ide",
		})
	}

	// 5. Delve debugger paused at a breakpoint.
	if ide.DebugPaused {
		add(FollowUpSuggestion{
			Label:  "分析当前调试栈与变量",
			Prompt: "请结合当前 Delve 暂停位置的调用栈与局部变量值，分析异常原因并提出修复建议。",
			Source: "ide",
		})
	}

	// 6. Uncommitted Git changes after conversation activity -> review diff & commit msg.
	if ide.HasGitChanges && len(sess.Messages) > 0 {
		add(FollowUpSuggestion{
			Label:  "审查 Diff 并生成提交说明",
			Prompt: "请审查当前 Git 未提交改动中的潜在风险，并给出一条简洁规范的提交说明。",
			Source: "ide",
		})
	}

	if len(ide.ModelSuggestions) == 0 {
		for _, s := range local {
			add(s)
		}
	}
	return out
}

// Keep history and offline conversations useful without starting a model
// request on render. Only inspect a bounded part of the last visible answer.
func conversationPrompts(sess Session, english bool) []FollowUpSuggestion {
	n := len(sess.Messages)
	if n < 2 || sess.Messages[n-2].Role != "user" {
		return nil
	}
	reply := sess.Messages[n-1]
	if reply.Role != "assistant" || !reply.Done || reply.Error != "" {
		return nil
	}
	text := reply.Text
	for i := len(reply.Blocks) - 1; i >= 0; i-- {
		if b := reply.Blocks[i]; b.Type == "text" && b.Text != "" {
			text = b.Text
			break
		}
	}
	text = strings.TrimSpace(truncateUTF8Bytes(text, 1800))
	if text == "" {
		return nil
	}
	example, verify := "能举个具体例子吗？", "怎么验证这个结论？"
	if english {
		example, verify = "Can you give a concrete example?", "How can I verify this?"
	}
	if _, rest, ok := strings.Cut(text, "`"); ok {
		if name, _, ok := strings.Cut(rest, "`"); ok && name != "" && !strings.ContainsAny(name, " \t\r\n") && utf8.RuneCountInString(name) <= 32 {
			if english {
				example = "Can you show an example using " + name + "?"
			} else {
				example = "能用 " + name + " 举个例子吗？"
			}
		}
	}
	return []FollowUpSuggestion{
		{Label: truncatePreview(example, 26), Prompt: example, Source: "conversation"},
		{Label: verify, Prompt: verify, Source: "conversation"},
	}
}
