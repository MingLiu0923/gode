package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// PRDraft holds an AI-generated Pull Request title and Markdown body.
type PRDraft struct {
	Title string
	Body  string
}

// PRReviewHotspot points to a specific file/line risk identified by AI review.
type PRReviewHotspot struct {
	FilePath string
	Line     int
	Severity string // "high", "medium", "low"
	Note     string
}

// PRReviewReport contains a structured AI review report for a Pull Request diff.
type PRReviewReport struct {
	Summary  string
	Bullets  []string
	Hotspots []PRReviewHotspot
	RawText  string
}

const (
	maxPRDraftDiffBytes  = 18 * 1024
	maxPRReviewDiffBytes = 24 * 1024
	maxPRReviewBodyBytes = 4 * 1024
	maxPRDraftCommits    = 50
)

// GeneratePRDraft synthesizes a concise Pull Request title and Markdown
// description from branch metadata, commit history, and unified diff text.
func GeneratePRDraft(ctx context.Context, mgr *Manager, backendID, primaryRoot, headBranch, baseBranch string, commits []string, diffText string) (PRDraft, error) {
	if mgr == nil {
		return PRDraft{}, errors.New("AI 管理器未初始化")
	}
	backend := resolveUtilityBackend(mgr, backendID)
	if backend == nil {
		return PRDraft{}, errors.New("未找到可用的 AI 后端，请先在设置中配置 CLI 或 API 预设")
	}

	diffText = strings.TrimSpace(diffText)
	cleanCommits := make([]string, 0, len(commits))
	for _, c := range commits {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			cleanCommits = append(cleanCommits, trimmed)
		}
	}
	if len(cleanCommits) == 0 && diffText == "" {
		return PRDraft{}, errors.New("当前没有可分析的分支提交或 Diff 内容")
	}
	if len(cleanCommits) > maxPRDraftCommits {
		cleanCommits = cleanCommits[:maxPRDraftCommits]
	}
	if len(diffText) > maxPRDraftDiffBytes {
		diffText = truncateUTF8Bytes(diffText, maxPRDraftDiffBytes) + "\n... [diff truncated]"
	}

	var sb strings.Builder
	sb.WriteString("You are generating a clear, high-signal Pull Request title and description.\n")
	sb.WriteString("Return ONLY a valid JSON object matching this exact schema (no markdown fences, no extra prose):\n")
	sb.WriteString("{\"title\": \"concise PR title (<= 72 chars)\", \"body\": \"markdown body with ## Summary, bullet points, and ## Test Plan\"}\n")
	sb.WriteString("Match the language/style evident in the commit messages and diff (concise Chinese or English).\n\n")
	if strings.TrimSpace(headBranch) != "" || strings.TrimSpace(baseBranch) != "" {
		fmt.Fprintf(&sb, "Branches: %s -> %s\n", strings.TrimSpace(headBranch), strings.TrimSpace(baseBranch))
	}
	if len(cleanCommits) > 0 {
		sb.WriteString("\n<commits>\n")
		for _, c := range cleanCommits {
			sb.WriteString("- ")
			sb.WriteString(c)
			sb.WriteByte('\n')
		}
		sb.WriteString("</commits>\n")
	}
	if diffText != "" {
		sb.WriteString("\n<git_diff>\n")
		sb.WriteString(diffText)
		sb.WriteString("\n</git_diff>\n")
	}

	raw, err := runSingleShotBackend(ctx, backend, TurnRequest{
		SessionID:    "pr-draft-" + NewSessionID(),
		TurnID:       fmt.Sprintf("prd-%d", time.Now().UnixNano()),
		Prompt:       sb.String(),
		Mode:         ModeAsk,
		Approval:     ApprovalReadOnly,
		PrimaryRoot:  primaryRoot,
		DisableTools: true,
	})
	if err != nil {
		return PRDraft{}, err
	}

	draft, ok := parsePRDraftOutput(raw)
	if !ok {
		return PRDraft{}, errors.New("AI 未返回有效的 PR 标题和描述")
	}
	return draft, nil
}

// ReviewPullRequest asks the selected AI backend to inspect a Pull Request diff
// and return a structured summary, key bullets, and file/line risk hotspots.
func ReviewPullRequest(ctx context.Context, mgr *Manager, backendID, primaryRoot, prTitle, prBody, diffText string) (PRReviewReport, error) {
	if mgr == nil {
		return PRReviewReport{}, errors.New("AI 管理器未初始化")
	}
	backend := resolveUtilityBackend(mgr, backendID)
	if backend == nil {
		return PRReviewReport{}, errors.New("未找到可用的 AI 后端，请先在设置中配置 CLI 或 API 预设")
	}

	diffText = strings.TrimSpace(diffText)
	if diffText == "" {
		return PRReviewReport{}, errors.New("当前 PR 没有可供审查的 Diff 内容")
	}
	if len(diffText) > maxPRReviewDiffBytes {
		diffText = truncateUTF8Bytes(diffText, maxPRReviewDiffBytes) + "\n... [diff truncated]"
	}
	prBody = strings.TrimSpace(prBody)
	if len(prBody) > maxPRReviewBodyBytes {
		prBody = truncateUTF8Bytes(prBody, maxPRReviewBodyBytes) + "\n... [body truncated]"
	}

	var sb strings.Builder
	sb.WriteString("You are a senior software engineer performing a focused Pull Request code review.\n")
	sb.WriteString("Focus on correctness bugs, race conditions, security vulnerabilities, error-handling gaps, and edge cases; avoid style nitpicks.\n")
	sb.WriteString("Return ONLY a valid JSON object matching this exact schema (no markdown fences, no extra prose):\n")
	sb.WriteString(`{"summary": "1-2 sentence overall assessment", "bullets": ["key change or finding 1"], "hotspots": [{"file_path": "relative/path.go", "line": 42, "severity": "high|medium|low", "note": "concrete issue and fix"}]}` + "\n")
	sb.WriteString("Match the language/style evident in the PR title/body/diff.\n\n")
	if t := strings.TrimSpace(prTitle); t != "" {
		fmt.Fprintf(&sb, "PR Title: %s\n", t)
	}
	if prBody != "" {
		sb.WriteString("<pr_body>\n")
		sb.WriteString(prBody)
		sb.WriteString("\n</pr_body>\n")
	}
	sb.WriteString("\n<pr_diff>\n")
	sb.WriteString(diffText)
	sb.WriteString("\n</pr_diff>\n")

	raw, err := runSingleShotBackend(ctx, backend, TurnRequest{
		SessionID:    "pr-review-" + NewSessionID(),
		TurnID:       fmt.Sprintf("prr-%d", time.Now().UnixNano()),
		Prompt:       sb.String(),
		Mode:         ModeAsk,
		Approval:     ApprovalReadOnly,
		PrimaryRoot:  primaryRoot,
		DisableTools: true,
	})
	if err != nil {
		return PRReviewReport{}, err
	}

	report, ok := parsePRReviewOutput(raw)
	if !ok {
		return PRReviewReport{}, errors.New("AI 未返回有效的 PR 审查报告")
	}
	return report, nil
}

func parsePRDraftOutput(raw string) (PRDraft, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return PRDraft{}, false
	}

	// 1. Try JSON (after stripping outer fences or extracting outermost {...}).
	if candidate, ok := extractJSONObject(trimmed); ok {
		var payload struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if err := json.Unmarshal([]byte(candidate), &payload); err == nil {
			title := strings.TrimSpace(payload.Title)
			body := strings.TrimSpace(payload.Body)
			if title != "" || body != "" {
				return PRDraft{Title: title, Body: body}, true
			}
		}
	}

	// 2. Fallback to plain Markdown output.
	cleaned := strings.TrimSpace(cleanCodeOutput(trimmed))
	if cleaned == "" {
		return PRDraft{}, false
	}
	lines := strings.Split(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\n")
	titleIdx := -1
	var title string
	for i, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		l = strings.TrimLeft(l, "# ")
		for _, prefix := range []string{"Title:", "title:", "PR Title:", "标题：", "标题:"} {
			if strings.HasPrefix(l, prefix) {
				l = strings.TrimSpace(strings.TrimPrefix(l, prefix))
				break
			}
		}
		if l != "" {
			title = l
			titleIdx = i
			break
		}
	}
	if titleIdx < 0 {
		return PRDraft{}, false
	}
	body := ""
	if titleIdx+1 < len(lines) {
		body = strings.TrimSpace(strings.Join(lines[titleIdx+1:], "\n"))
	}
	return PRDraft{Title: title, Body: body}, true
}

func parsePRReviewOutput(raw string) (PRReviewReport, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return PRReviewReport{}, false
	}

	// 1. Try structured JSON output.
	if candidate, ok := extractJSONObject(trimmed); ok {
		var payload struct {
			Summary  string   `json:"summary"`
			Bullets  []string `json:"bullets"`
			Hotspots []struct {
				FilePath string `json:"file_path"`
				FileAlt  string `json:"filePath"`
				PathAlt  string `json:"path"`
				Line     int    `json:"line"`
				Severity string `json:"severity"`
				Note     string `json:"note"`
				Message  string `json:"message"`
			} `json:"hotspots"`
		}
		if err := json.Unmarshal([]byte(candidate), &payload); err == nil {
			summary := strings.TrimSpace(payload.Summary)
			bullets := make([]string, 0, len(payload.Bullets))
			for _, b := range payload.Bullets {
				if s := strings.TrimSpace(b); s != "" {
					bullets = append(bullets, s)
				}
			}
			hotspots := make([]PRReviewHotspot, 0, len(payload.Hotspots))
			for _, h := range payload.Hotspots {
				fp := strings.TrimSpace(h.FilePath)
				if fp == "" {
					fp = strings.TrimSpace(h.FileAlt)
				}
				if fp == "" {
					fp = strings.TrimSpace(h.PathAlt)
				}
				note := strings.TrimSpace(h.Note)
				if note == "" {
					note = strings.TrimSpace(h.Message)
				}
				if fp == "" && note == "" {
					continue
				}
				hotspots = append(hotspots, PRReviewHotspot{
					FilePath: fp,
					Line:     h.Line,
					Severity: normalizeHotspotSeverity(h.Severity),
					Note:     note,
				})
			}
			if summary != "" || len(bullets) > 0 || len(hotspots) > 0 {
				return PRReviewReport{
					Summary:  summary,
					Bullets:  bullets,
					Hotspots: hotspots,
					RawText:  trimmed,
				}, true
			}
		}
	}

	// 2. Fallback to plain Markdown prose + bullet extraction.
	cleaned := strings.TrimSpace(cleanCodeOutput(trimmed))
	if cleaned == "" {
		return PRReviewReport{}, false
	}
	lines := strings.Split(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\n")
	var (
		summaryLines []string
		bullets      []string
	)
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" {
			if len(summaryLines) > 0 && len(bullets) == 0 {
				// Stop collecting summary after first paragraph.
				break
			}
			continue
		}
		if strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* ") || strings.HasPrefix(l, "• ") {
			item := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(l, "- "), "* "), "• "))
			if item != "" {
				bullets = append(bullets, item)
			}
			continue
		}
		if len(bullets) == 0 {
			headingStripped := strings.TrimSpace(strings.TrimLeft(l, "#"))
			if headingStripped != "" {
				summaryLines = append(summaryLines, headingStripped)
			}
		}
	}
	// Collect any remaining bullets across the entire document.
	if len(bullets) == 0 {
		for _, line := range lines {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* ") || strings.HasPrefix(l, "• ") {
				item := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(l, "- "), "* "), "• "))
				if item != "" {
					bullets = append(bullets, item)
				}
			}
		}
	}

	summary := strings.TrimSpace(strings.Join(summaryLines, " "))
	if summary == "" && len(bullets) == 0 {
		summary = cleaned
	}
	return PRReviewReport{
		Summary: summary,
		Bullets: bullets,
		RawText: trimmed,
	}, true
}

// BuildPRReviewChatPrompt builds a clean interactive read-only review prompt and
// an attached PR context chip for streaming PR review inside Gode's AI sidebar.
// It explicitly instructs the model to stay read-only and NEVER post GitHub comments.
func BuildPRReviewChatPrompt(prNumber int, prTitle, headRef, baseRef, prBody string, filePaths []string, diffText string) (string, ContextAttachment) {
	var ctxBuf strings.Builder
	fmt.Fprintf(&ctxBuf, "Pull Request #%d: %s\n", prNumber, strings.TrimSpace(prTitle))
	if strings.TrimSpace(headRef) != "" || strings.TrimSpace(baseRef) != "" {
		fmt.Fprintf(&ctxBuf, "Branch: %s -> %s\n", strings.TrimSpace(headRef), strings.TrimSpace(baseRef))
	}
	if len(filePaths) > 0 {
		ctxBuf.WriteString("\nChanged Files:\n")
		limit := min(len(filePaths), 60)
		for _, fp := range filePaths[:limit] {
			ctxBuf.WriteString("- ")
			ctxBuf.WriteString(fp)
			ctxBuf.WriteByte('\n')
		}
		if len(filePaths) > limit {
			fmt.Fprintf(&ctxBuf, "... (+%d more files)\n", len(filePaths)-limit)
		}
	}
	if body := strings.TrimSpace(prBody); body != "" {
		if len(body) > maxPRReviewBodyBytes {
			body = truncateUTF8Bytes(body, maxPRReviewBodyBytes) + "\n... [body truncated]"
		}
		ctxBuf.WriteString("\n<pr_body>\n")
		ctxBuf.WriteString(body)
		ctxBuf.WriteString("\n</pr_body>\n")
	}
	if diff := strings.TrimSpace(diffText); diff != "" {
		if len(diff) > maxPRReviewDiffBytes {
			diff = truncateUTF8Bytes(diff, maxPRReviewDiffBytes) + "\n... [diff truncated]"
		}
		ctxBuf.WriteString("\n<pr_diff>\n")
		ctxBuf.WriteString(diff)
		ctxBuf.WriteString("\n</pr_diff>\n")
	}

	att := ContextAttachment{
		Kind:    "pr",
		Label:   fmt.Sprintf("PR #%d", prNumber),
		Content: ctxBuf.String(),
	}

	prompt := fmt.Sprintf(
		"请对 PR #%d（%s）做一次**本地只读代码审查**（当前处于 Plan 只读模式，不要修改任何代码文件，也不要自动向 GitHub 发表任何评论或 Review）。\n\n"+
			"请按以下结构简明输出：\n"+
			"1. **整体结论**：1-2 句话概括核心改动和总体风险。\n"+
			"2. **核心发现与风险热点**：重点关注正确性 Bug、边界条件、并发/安全风险、错误处理缺失（避免无意义的代码风格吹毛求疵）。每条尽量标注 `path/to/file.go:行号` 与风险等级（HIGH / MED / LOW）及可直接用于 Review 的修改建议。\n"+
			"3. **后续协作**：审完后如需我按你的意见起草 Pending 评论，或在退出 Plan 模式后替你发起带人工确认的 GitHub 审批/评论（`pr_add_inline_comment` / `pr_submit_review`），随时告诉我。",
		prNumber, strings.TrimSpace(prTitle),
	)
	return prompt, att
}

// ParsePRReviewReport parses an AI review response (either structured JSON or
// interactive Markdown chat output) into a PRReviewReport with clickable file:line
// hotspots matched against knownFiles when provided.
func ParsePRReviewReport(raw string, knownFiles []string) (PRReviewReport, bool) {
	rep, ok := parsePRReviewOutput(raw)
	if !ok {
		return PRReviewReport{}, false
	}
	if len(rep.Hotspots) == 0 {
		rep.Hotspots = extractMarkdownHotspots(raw, knownFiles)
	}
	return rep, true
}

var markdownFileLineRe = regexp.MustCompile("`?([A-Za-z0-9_./-]+\\.[A-Za-z0-9]{1,8}):(\\d{1,6})`?")

func extractMarkdownHotspots(raw string, knownFiles []string) []PRReviewHotspot {
	normKnown := make(map[string]string, len(knownFiles))
	baseKnown := make(map[string]string, len(knownFiles))
	for _, kf := range knownFiles {
		sl := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(kf)), "./")
		if sl == "" {
			continue
		}
		normKnown[strings.ToLower(sl)] = sl
		b := strings.ToLower(filepath.Base(sl))
		if _, dup := baseKnown[b]; !dup {
			baseKnown[b] = sl
		} else {
			baseKnown[b] = "" // ambiguous basename
		}
	}

	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	seen := make(map[string]bool)
	var out []PRReviewHotspot
	for _, line := range lines {
		m := markdownFileLineRe.FindStringSubmatch(line)
		if len(m) < 3 {
			continue
		}
		candPath := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(m[1])), "./")
		lineNum, err := strconv.Atoi(m[2])
		if err != nil || lineNum <= 0 {
			continue
		}
		resolved := candPath
		if len(normKnown) > 0 {
			low := strings.ToLower(candPath)
			if exact, ok := normKnown[low]; ok {
				resolved = exact
			} else if byBase := baseKnown[strings.ToLower(filepath.Base(candPath))]; byBase != "" {
				resolved = byBase
			} else {
				// Suffix match against known PR files
				for kLow, kOrig := range normKnown {
					if strings.HasSuffix(kLow, "/"+low) || strings.HasSuffix(low, "/"+kLow) {
						resolved = kOrig
						break
					}
				}
			}
		}
		key := fmt.Sprintf("%s:%d", resolved, lineNum)
		if seen[key] {
			continue
		}
		seen[key] = true

		lowLine := strings.ToLower(line)
		sev := "medium"
		switch {
		case strings.Contains(lowLine, "[high]") || strings.Contains(lowLine, "high") ||
			strings.Contains(lowLine, "critical") || strings.Contains(lowLine, "严重") || strings.Contains(lowLine, "高风险"):
			sev = "high"
		case strings.Contains(lowLine, "[low]") || strings.Contains(lowLine, "low") ||
			strings.Contains(lowLine, "minor") || strings.Contains(lowLine, "低风险"):
			sev = "low"
		}

		note := strings.TrimSpace(line)
		note = strings.TrimLeft(note, "-*•#0123456789. ")
		note = strings.ReplaceAll(note, "**", "")
		if len(note) > 200 {
			note = truncateUTF8Bytes(note, 200) + "…"
		}
		out = append(out, PRReviewHotspot{
			FilePath: resolved,
			Line:     lineNum,
			Severity: sev,
			Note:     note,
		})
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func extractJSONObject(raw string) (string, bool) {
	cleaned := strings.TrimSpace(cleanCodeOutput(raw))
	if strings.HasPrefix(cleaned, "{") && strings.HasSuffix(cleaned, "}") && json.Valid([]byte(cleaned)) {
		return cleaned, true
	}
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start >= 0 && end > start {
		sub := strings.TrimSpace(cleaned[start : end+1])
		if json.Valid([]byte(sub)) {
			return sub, true
		}
	}
	return "", false
}

func normalizeHotspotSeverity(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "high", "critical", "error":
		return "high"
	case "low", "info", "minor":
		return "low"
	default:
		return "medium"
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
