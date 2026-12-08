package ai

import (
	"fmt"
	"strings"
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
}

// FollowUpSuggestion represents one predicted next user prompt (either from
// Claude Code's native `--prompt-suggestions` stream or Gode's live IDE state).
type FollowUpSuggestion struct {
	Label         string // concise chip label shown above composer
	Prompt        string // full prompt text populated on Tab or sent on click
	Source        string // "native" or "ide"
	SwitchToAgent bool   // true when accepting a Plan follow-up should exit Plan mode
}

// BuildFollowUpSuggestions returns up to 3 high-signal, deduplicated next-turn
// suggestions combining any native CLI suggestion with live IDE context.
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

	// 2. Just completed a Plan turn -> offer 1-click transition to implementation!
	if sess.Mode == ModePlan && len(sess.Messages) >= 2 {
		last := sess.Messages[len(sess.Messages)-1]
		if last.Role == "assistant" && last.Done && last.Error == "" {
			add(FollowUpSuggestion{
				Label:         "按此方案开始实施",
				Prompt:        "这个方案可以，请直接按上述步骤开始实施代码改动并补充测试验证。",
				Source:        "ide",
				SwitchToAgent: true,
			})
		}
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

	return out
}
