package diagram

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxSourceBytes = 256 << 10

// Screen out configuration and actions before a parser can silently drop
// them. Compatibility mode uses the isolated, strict local renderer.
var activeSyntax = regexp.MustCompile(`(?i)(^|;)\s*(click|link|callback|links|linkStyle|classDef|style)\s|</?[a-z][^>]*>|%%\s*\{`)

// Parse preserves physical line numbers, including comments and blank lines.
func Parse(src string) (Model, error) {
	if len(src) > MaxSourceBytes {
		return nil, problem(Limit, 0, "Diagram exceeds 256 KiB")
	}
	if !utf8.ValidString(src) || strings.ContainsRune(src, 0) {
		return nil, problem(Invalid, 0, "Expected UTF-8 text")
	}
	src = strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n")
	header, line := "", 0
	statements := 0
	// Do not hand an oversized input to the compatibility renderer just
	// because the first line already identified an unsupported feature.
	var unsupported error
	for raw := range strings.SplitSeq(src, "\n") {
		line++
		s := strings.TrimSpace(raw)
		if len(s) > 8192 || line > 4096 {
			return nil, problem(Limit, line, "Too many lines or line too long")
		}
		if s == "" {
			continue
		}
		if unsupported == nil && (activeSyntax.MatchString(s) || s == "---") {
			unsupported = problem(Unsupported, line, "Directive, action or markup")
		}
		if strings.HasPrefix(s, "%%") {
			continue
		}
		statements += 1 + strings.Count(s, ";")
		if statements > 4096 {
			return nil, problem(Limit, line, "Too many statements")
		}
		if header == "" && unsupported == nil {
			header = strings.ToLower(strings.TrimSuffix(strings.Fields(s)[0], ";"))
			switch header {
			case "gantt", "flowchart", "graph", "sequencediagram", "mindmap":
			default:
				unsupported = problem(Unsupported, line, "Unknown diagram type")
			}
		}
	}
	if unsupported != nil {
		return nil, unsupported
	}
	switch header {
	case "gantt":
		return parseGantt(src)
	case "flowchart", "graph":
		return parseFlowchart(src)
	case "sequencediagram":
		return parseSequence(src)
	case "mindmap":
		return parseMindmap(src)
	}
	return nil, problem(Invalid, 0, "Empty diagram")
}
