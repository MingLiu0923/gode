package docfmt

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// escapeMarkdownInline escapes the characters with which document text could
// open inline Markdown/GFM syntax of its own: links and images ([ ]), raw HTML
// and autolinks (<), code (`), emphasis (* _), strikethrough (~), table cells
// (|), display math ($$) and escapes themselves (\). Underscores inside words
// and lone dollar signs cannot open anything and are left alone.
func escapeMarkdownInline(s string) string {
	if !strings.ContainsAny(s, "\\`*_[]<~|$") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + len(s)/8)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '[':
			// "\[" opens display math (ExtMath); a character reference is plain text.
			b.WriteString("&#91;")
		case needsInlineEscape(s, i, r, size):
			b.WriteByte('\\')
			b.WriteString(s[i : i+size])
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

func needsInlineEscape(s string, i int, r rune, size int) bool {
	switch r {
	case '\\', '`', '*', ']', '<', '~', '|':
		return true
	case '_':
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[i+size:])
		return !isWordRune(before) || !isWordRune(after)
	case '$':
		return (i > 0 && s[i-1] == '$') || (i+1 < len(s) && s[i+1] == '$')
	}
	return false
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// escapeMarkdownLineStarts escapes what would turn a line of a paragraph into a
// heading, block quote, list item, thematic break or setext underline.
// escapeMarkdownInline already covers lines opening with *, `, ~, < or |.
func escapeMarkdownLineStarts(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	lineStart := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if lineStart {
			switch {
			case c == ' ' || c == '\t':
				b.WriteByte(c)
				continue
			case c == '#' || c == '>' || c == '-' || c == '+' || c == '=':
				b.WriteByte('\\')
			case c >= '0' && c <= '9':
				j := i
				for j < len(s) && s[j] >= '0' && s[j] <= '9' {
					j++
				}
				if j < len(s) && (s[j] == '.' || s[j] == ')') {
					// "2024. text" would start an ordered list.
					b.WriteString(s[i:j])
					b.WriteByte('\\')
					b.WriteByte(s[j])
					i = j
					lineStart = false
					continue
				}
			}
			lineStart = false
		}
		b.WriteByte(c)
		if c == '\n' {
			lineStart = true
		}
	}
	return b.String()
}
