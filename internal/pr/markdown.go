package pr

import (
	"regexp"
	"strings"
)

var (
	htmlCommentRE = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlBrRE      = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlDetailsRE = regexp.MustCompile(`(?i)</?details(?:\s+[^>]*)?>`)
	htmlSummaryRE = regexp.MustCompile(`(?is)<summary(?:\s+[^>]*)?>(.*?)</summary>`)
	excessBlankRE = regexp.MustCompile(`\n{3,}`)
)

// SanitizeMarkdown cleans GitHub-flavored Markdown before native rendering:
//   - Strips HTML comments (<!-- ... -->) outside fenced code blocks and inline code spans
//     (e.g. bot metadata like <!-- codex-ocr-finding:... -->).
//   - Converts <br> tags to line breaks and unwraps <details>/<summary> blocks outside code.
//   - Normalizes line endings and collapses excess consecutive blank lines.
func SanitizeMarkdown(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if strings.TrimSpace(s) == "" {
		return ""
	}

	// Split into fenced-code and prose segments so fenced blocks are preserved verbatim.
	lines := strings.Split(s, "\n")
	var out strings.Builder
	var proseBuf strings.Builder

	flushProse := func() {
		if proseBuf.Len() == 0 {
			return
		}
		out.WriteString(sanitizeProseSegment(proseBuf.String()))
		proseBuf.Reset()
	}

	inFence := false
	fenceChar := byte(0)
	fenceLen := 0

	for i, line := range lines {
		if !inFence {
			if fc, fl, ok := parseFenceOpen(line); ok {
				flushProse()
				inFence = true
				fenceChar = fc
				fenceLen = fl
				out.WriteString(line)
				if i < len(lines)-1 {
					out.WriteByte('\n')
				}
				continue
			}
			proseBuf.WriteString(line)
			if i < len(lines)-1 {
				proseBuf.WriteByte('\n')
			}
		} else {
			out.WriteString(line)
			if i < len(lines)-1 {
				out.WriteByte('\n')
			}
			if isFenceClose(line, fenceChar, fenceLen) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
		}
	}
	flushProse()

	cleaned := excessBlankRE.ReplaceAllString(out.String(), "\n\n")
	return strings.TrimSpace(cleaned)
}

func parseFenceOpen(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	// Backtick info strings cannot contain backticks (CommonMark spec).
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(line string, ch byte, minLen int) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < minLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

// sanitizeProseSegment strips HTML comments and normalizes simple HTML tags
// while preserving inline backtick code spans verbatim.
func sanitizeProseSegment(seg string) string {
	var out strings.Builder
	var plain strings.Builder

	flushPlain := func() {
		if plain.Len() == 0 {
			return
		}
		chunk := plain.String()
		plain.Reset()
		chunk = htmlCommentRE.ReplaceAllString(chunk, "")
		chunk = htmlSummaryRE.ReplaceAllStringFunc(chunk, func(m string) string {
			sub := htmlSummaryRE.FindStringSubmatch(m)
			if len(sub) < 2 {
				return ""
			}
			title := strings.TrimSpace(sub[1])
			if title == "" {
				return ""
			}
			return "\n**" + title + "**\n\n"
		})
		chunk = htmlDetailsRE.ReplaceAllString(chunk, "\n")
		chunk = htmlBrRE.ReplaceAllString(chunk, "  \n")
		out.WriteString(chunk)
	}

	n := len(seg)
	for i := 0; i < n; {
		if seg[i] == '`' {
			ticks := 0
			for i+ticks < n && seg[i+ticks] == '`' {
				ticks++
			}
			delim := seg[i : i+ticks]
			// Find matching closing backtick delimiter of exact length.
			searchStart := i + ticks
			closeIdx := -1
			for j := searchStart; j < n; {
				if seg[j] == '`' {
					c := 0
					for j+c < n && seg[j+c] == '`' {
						c++
					}
					if c == ticks {
						closeIdx = j
						break
					}
					j += c
					continue
				}
				j++
			}
			if closeIdx >= 0 {
				flushPlain()
				out.WriteString(seg[i : closeIdx+ticks])
				i = closeIdx + ticks
				continue
			}
			// Unmatched backticks: treat as plain text.
			plain.WriteString(delim)
			i += ticks
			continue
		}
		plain.WriteByte(seg[i])
		i++
	}
	flushPlain()

	// Remove empty lines that only contained stripped HTML comments while preserving intentional spacing.
	lines := strings.Split(out.String(), "\n")
	for i := range lines {
		if strings.TrimSpace(lines[i]) == "" {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}
