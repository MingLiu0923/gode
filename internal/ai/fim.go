package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"gode/internal/config"
	"gode/internal/engine"
)

// FIMRequest carries the editor cursor prefix/suffix context for lightweight
// Fill-In-the-Middle ghost code completion.
type FIMRequest struct {
	FilePath string
	Language string
	Prefix   string
	Suffix   string
	Model    string
}

// InlineEditRequest carries the selected code range and user instruction for
// editor Inline AI Edit (⌥⌘K).
type InlineEditRequest struct {
	FilePath       string
	Language       string
	SelectedCode   string
	Prefix         string
	Suffix         string
	Instruction    string
	StartLine      int
	EndLine        int
	PrimaryRoot    string
	WorkspaceRoots []engine.WorkspaceRoot
}

// RequestFIMCompletion queries an OpenAI-compatible Chat Completions endpoint
// (e.g., Ollama / DeepSeek / OpenAI) for a fast, non-streaming ghost completion.
func RequestFIMCompletion(ctx context.Context, preset config.AIProviderPreset, req FIMRequest) (string, error) {
	return RequestFIMCompletionWithClient(ctx, preset, req, nil)
}

// RequestFIMCompletionWithClient is identical to RequestFIMCompletion but allows
// injecting an *http.Client for deterministic tests.
func RequestFIMCompletionWithClient(ctx context.Context, preset config.AIProviderPreset, req FIMRequest, cli *http.Client) (string, error) {
	apiKey, err := ResolveAPIKey(preset.KeyRef)
	if err != nil {
		return "", err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(preset.Model)
	}
	if model == "" {
		return "", errors.New("FIM 预设未配置模型名称")
	}

	prefix := trimLeftRunes(req.Prefix, 2400)
	suffix := trimRightRunes(req.Suffix, 800)

	lang := strings.TrimSpace(req.Language)
	if lang == "" {
		lang = strings.TrimPrefix(filepath.Ext(req.FilePath), ".")
	}

	sysPrompt := "You are a fast Fill-In-the-Middle (FIM) code completion engine inside an IDE. " +
		"Output ONLY the exact code snippet that belongs at `<CURSOR>` to connect `<PREFIX>` and `<SUFFIX>`. " +
		"Do NOT include markdown fences, explanations, or repeat text already present before or after `<CURSOR>`. " +
		"Keep completions concise (usually 1-4 lines). If nothing sensible should be inserted, output an empty string."

	userPrompt := fmt.Sprintf(
		"File: %s (language: %s)\n<PREFIX>\n%s<CURSOR>\n</PREFIX>\n<SUFFIX>\n%s\n</SUFFIX>",
		filepath.Base(req.FilePath), lang, prefix, suffix,
	)

	bodyObj := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userPrompt},
		},
		"max_tokens":  128,
		"temperature": 0.1,
		"stream":      false,
	}
	rawBody, err := json.Marshal(bodyObj)
	if err != nil {
		return "", err
	}

	base := strings.TrimRight(strings.TrimSpace(preset.BaseURL), "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	endpoint := base
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	for k, v := range preset.Headers {
		if strings.TrimSpace(k) != "" {
			httpReq.Header.Set(k, v)
		}
	}

	if cli == nil {
		cli = &http.Client{Timeout: 8 * time.Second, Transport: defaultTransport}
	}
	resp, err := cli.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("FIM API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var payload struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			Text string `json:"text"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if len(payload.Choices) == 0 {
		return "", nil
	}
	raw := payload.Choices[0].Message.Content
	if raw == "" {
		raw = payload.Choices[0].Text
	}
	return cleanFIMOutput(raw, prefix, suffix), nil
}

// RequestInlineEdit asks the selected AI backend (Claude CLI, ACP, or Direct API)
// to rewrite the selected code range according to req.Instruction and returns the
// clean replacement code snippet with outer Markdown fences stripped.
func RequestInlineEdit(ctx context.Context, mgr *Manager, backendID string, req InlineEditRequest) (string, error) {
	if mgr == nil {
		return "", errors.New("AI 管理器未初始化")
	}
	backend := resolveUtilityBackend(mgr, backendID)
	if backend == nil {
		return "", errors.New("未找到可用的 AI 后端，请先在设置中配置 CLI 或 API 预设")
	}
	instruction := strings.TrimSpace(req.Instruction)
	if instruction == "" {
		return "", errors.New("请输入编辑指令")
	}

	prefix := trimLeftRunes(req.Prefix, 2000)
	suffix := trimRightRunes(req.Suffix, 1200)
	lang := strings.TrimSpace(req.Language)
	if lang == "" {
		lang = strings.TrimPrefix(filepath.Ext(req.FilePath), ".")
	}

	var sb strings.Builder
	sb.WriteString("You are performing an IDE inline code edit.\n")
	sb.WriteString("Return ONLY the exact replacement code for the `<SELECTION>` block — no explanations, no prose, no diff markers, and no surrounding code outside `<SELECTION>`.\n")
	sb.WriteString("Preserve indentation and language idioms.\n\n")
	fmt.Fprintf(&sb, "File: %s (lines %d-%d, language: %s)\n", req.FilePath, req.StartLine, req.EndLine, lang)
	fmt.Fprintf(&sb, "Instruction: %s\n\n", instruction)
	if prefix != "" {
		sb.WriteString("<BEFORE_CONTEXT>\n" + prefix + "\n</BEFORE_CONTEXT>\n\n")
	}
	sb.WriteString("<SELECTION>\n" + req.SelectedCode + "\n</SELECTION>\n\n")
	if suffix != "" {
		sb.WriteString("<AFTER_CONTEXT>\n" + suffix + "\n</AFTER_CONTEXT>\n")
	}

	raw, err := runSingleShotBackend(ctx, backend, TurnRequest{
		SessionID:      "inline-edit-" + NewSessionID(),
		TurnID:         fmt.Sprintf("ie-%d", time.Now().UnixNano()),
		Prompt:         sb.String(),
		Mode:           ModeAsk,
		Approval:       ApprovalReadOnly,
		PrimaryRoot:    req.PrimaryRoot,
		WorkspaceRoots: req.WorkspaceRoots,
		ActiveFile:     req.FilePath,
		DisableTools:   true,
	})
	if err != nil {
		return "", err
	}
	code := cleanCodeOutput(raw)
	if strings.TrimSpace(code) == "" && strings.TrimSpace(req.SelectedCode) != "" {
		return "", errors.New("AI 未返回有效的替换代码")
	}
	return code, nil
}

// GenerateCommitMessage summarizes a staged or working-tree Git diff into a
// concise Conventional Commit message using the selected AI backend.
func GenerateCommitMessage(ctx context.Context, mgr *Manager, backendID, primaryRoot, diffText string) (string, error) {
	if mgr == nil {
		return "", errors.New("AI 管理器未初始化")
	}
	backend := resolveUtilityBackend(mgr, backendID)
	if backend == nil {
		return "", errors.New("未找到可用的 AI 后端，请先在设置中配置 CLI 或 API 预设")
	}
	diffText = strings.TrimSpace(diffText)
	if diffText == "" {
		return "", errors.New("当前没有可分析的 Git 变更内容")
	}
	const maxDiffBytes = 12 * 1024
	if len(diffText) > maxDiffBytes {
		diffText = diffText[:maxDiffBytes] + "\n... [diff truncated]"
	}

	prompt := "Generate a concise, high-signal Conventional Commit message for the following Git diff.\n" +
		"Rules:\n" +
		"1. Output ONLY the raw commit message (no markdown code fences, no surrounding quotes, no preamble).\n" +
		"2. First line: `<type>(<scope>): <subject>` (<= 72 chars; types: feat, fix, refactor, perf, test, docs, chore, style).\n" +
		"3. Optionally add a blank line followed by 2-4 concise bullet points (`- ...`) if the diff spans multiple meaningful changes.\n" +
		"4. Match the language/style already evident in the diff (concise Chinese or English).\n\n" +
		"<git_diff>\n" + diffText + "\n</git_diff>"

	raw, err := runSingleShotBackend(ctx, backend, TurnRequest{
		SessionID:    "git-commit-" + NewSessionID(),
		TurnID:       fmt.Sprintf("cm-%d", time.Now().UnixNano()),
		Prompt:       prompt,
		Mode:         ModeAsk,
		Approval:     ApprovalReadOnly,
		PrimaryRoot:  primaryRoot,
		DisableTools: true,
	})
	if err != nil {
		return "", err
	}
	msg := cleanCommitMessageOutput(raw)
	if msg == "" {
		return "", errors.New("AI 未返回有效的提交说明")
	}
	return msg, nil
}

func resolveUtilityBackend(mgr *Manager, preferredID string) Backend {
	if mgr == nil {
		return nil
	}
	if id := strings.TrimSpace(preferredID); id != "" {
		if b := mgr.Backend(id); b != nil {
			return b
		}
	}
	all := mgr.Backends()
	if len(all) > 0 {
		return all[0]
	}
	return nil
}

func runSingleShotBackend(ctx context.Context, backend Backend, req TurnRequest) (string, error) {
	type sessionCloser interface {
		CloseSession(sessionID string)
	}
	if sc, ok := backend.(sessionCloser); ok && strings.TrimSpace(req.SessionID) != "" {
		defer sc.CloseSession(req.SessionID)
	}
	var (
		sb      strings.Builder
		reply   Message
		lastErr string
	)
	err := backend.RunTurn(ctx, req, func(ev Event) {
		switch ev.Kind {
		case EventTextDelta:
			if ev.textBlock == 0 {
				sb.WriteString(ev.Text)
			} else {
				reply.applyTextDelta(ev)
			}
		case EventError:
			if strings.TrimSpace(ev.Err) != "" {
				lastErr = strings.TrimSpace(ev.Err)
			}
		}
	})
	if err != nil {
		if lastErr != "" {
			return "", errors.New(lastErr)
		}
		return "", err
	}
	text := sb.String()
	if len(reply.Blocks) > 0 {
		text = reply.PlainText()
	}
	if lastErr != "" && strings.TrimSpace(text) == "" {
		return "", errors.New(lastErr)
	}
	return text, nil
}

// cleanCodeOutput strips outer Markdown fenced code blocks (```lang ... ```) while
// preserving internal indentation of the returned code snippet.
func cleanCodeOutput(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "```") {
		lines := strings.Split(trimmed, "\n")
		if len(lines) >= 2 {
			// Drop opening ```lang fence.
			lines = lines[1:]
			// Drop closing ``` fence if present at end.
			if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
				lines = lines[:len(lines)-1]
			}
			return strings.Join(lines, "\n")
		}
	}
	return strings.Trim(s, "\n")
}

// cleanFIMOutput strips markdown fences and accidental prefix/suffix overlap from
// an LLM's fill-in-the-middle completion string.
func cleanFIMOutput(raw, prefix, suffix string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.HasPrefix(strings.TrimSpace(s), "```") {
		s = cleanCodeOutput(s)
	}
	s = strings.TrimSuffix(s, "\n")
	// Avoid duplicating a short tail of the prefix if the model echoed it.
	if prefix != "" && s != "" {
		lastLineIdx := strings.LastIndex(prefix, "\n")
		linePrefix := prefix[lastLineIdx+1:]
		if linePrefix != "" && strings.HasPrefix(s, linePrefix) {
			s = strings.TrimPrefix(s, linePrefix)
		}
	}
	// Avoid duplicating an immediate suffix line if echoed.
	if suffix != "" && s != "" {
		firstNL := strings.IndexByte(suffix, '\n')
		lineSuffix := suffix
		if firstNL >= 0 {
			lineSuffix = suffix[:firstNL]
		}
		if len(lineSuffix) >= 3 && strings.HasSuffix(s, lineSuffix) {
			s = strings.TrimSuffix(s, lineSuffix)
		}
	}
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return s
}

func cleanCommitMessageOutput(raw string) string {
	s := cleanCodeOutput(raw)
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'`")
	return strings.TrimSpace(s)
}

func trimLeftRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[len(r)-max:])
}

func trimRightRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
