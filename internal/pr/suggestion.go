package pr

import "strings"

// SuggestionBlock represents a parsed GitHub ```suggestion``` code block
// embedded within a Pull Request review comment body.
type SuggestionBlock struct {
	Code       string
	BeforeText string
	AfterText  string
}

// ParseSuggestion extracts the first GitHub ```suggestion ... ``` fenced block
// from a comment body, preserving exact indentation inside Code while trimming
// surrounding prose into BeforeText and AfterText.
func ParseSuggestion(body string) (SuggestionBlock, bool) {
	norm := strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	openIdx := -1
	fenceLen := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		n := leadingBackticks(trimmed)
		if n < 3 {
			continue
		}
		rest := trimmed[n:]
		if isSuggestionInfoString(rest) {
			openIdx = i
			fenceLen = n
			break
		}
	}
	if openIdx < 0 {
		return SuggestionBlock{}, false
	}

	closeIdx := -1
	for i := openIdx + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if len(trimmed) >= fenceLen && isAllBackticks(trimmed) {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		return SuggestionBlock{}, false
	}

	before := strings.TrimSpace(strings.Join(lines[:openIdx], "\n"))
	code := strings.Join(lines[openIdx+1:closeIdx], "\n")
	after := ""
	if closeIdx+1 < len(lines) {
		after = strings.TrimSpace(strings.Join(lines[closeIdx+1:], "\n"))
	}
	return SuggestionBlock{
		Code:       code,
		BeforeText: before,
		AfterText:  after,
	}, true
}

// FormatSuggestion builds a GitHub review comment body containing optional
// comment prose followed by a fenced ```suggestion``` block.
func FormatSuggestion(commentText, code string) string {
	normCode := strings.ReplaceAll(code, "\r\n", "\n")
	normCode = strings.TrimSuffix(normCode, "\n")

	fenceLen := 3
	if maxRun := maxBacktickRun(normCode); maxRun >= fenceLen {
		fenceLen = maxRun + 1
	}
	fence := strings.Repeat("`", fenceLen)

	var sb strings.Builder
	comment := strings.TrimSpace(strings.ReplaceAll(commentText, "\r\n", "\n"))
	if comment != "" {
		sb.WriteString(comment)
		sb.WriteString("\n\n")
	}
	sb.WriteString(fence)
	sb.WriteString("suggestion\n")
	if normCode != "" {
		sb.WriteString(normCode)
		sb.WriteByte('\n')
	}
	sb.WriteString(fence)
	return sb.String()
}

func leadingBackticks(s string) int {
	n := 0
	for n < len(s) && s[n] == '`' {
		n++
	}
	return n
}

func isAllBackticks(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '`' {
			return false
		}
	}
	return true
}

func isSuggestionInfoString(info string) bool {
	if !strings.HasPrefix(strings.ToLower(info), "suggestion") {
		return false
	}
	if len(info) == len("suggestion") {
		return true
	}
	next := info[len("suggestion")]
	return next == ' ' || next == '\t' || next == ':'
}

func maxBacktickRun(s string) int {
	best, cur := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			cur++
			if cur > best {
				best = cur
			}
		} else {
			cur = 0
		}
	}
	return best
}
