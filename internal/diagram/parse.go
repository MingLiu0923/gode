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
	if strings.Count(src, "\n") >= 4096 {
		return nil, problem(Limit, 4097, "Too many lines")
	}
	lines := strings.Split(src, "\n")
	var parse func(string) (Model, error)
	hasComments := false
	statements := 0
	// Do not hand an oversized input to the compatibility renderer just
	// because the first line already identified an unsupported feature.
	var unsupported error
	for i, raw := range lines {
		line := i + 1
		if len(raw) > 8192 {
			return nil, problem(Limit, line, "Line too long")
		}
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if unsupported == nil && (activeSyntax.MatchString(s) || s == "---") {
			unsupported = problem(Unsupported, line, "Directive, action or markup")
		}
		if strings.HasPrefix(s, "%%") {
			// Some parsers do not accept comments. Preserve physical lines
			// in the parser input without changing the original preview text.
			lines[i], hasComments = "", true
			continue
		}
		statements += 1 + strings.Count(s, ";")
		if statements > 4096 {
			return nil, problem(Limit, line, "Too many statements")
		}
		if parse == nil && unsupported == nil {
			parse = parserFor(strings.TrimSuffix(strings.Fields(s)[0], ";"))
			if parse == nil {
				unsupported = problem(Unsupported, line, "Unknown diagram type")
			}
		}
	}
	if unsupported != nil {
		return nil, unsupported
	}
	if parse == nil {
		return nil, problem(Invalid, 0, "Empty diagram")
	}
	if hasComments {
		src = strings.Join(lines, "\n")
	}
	return parse(src)
}

func parserFor(header string) func(string) (Model, error) {
	switch strings.ToLower(header) {
	case "gantt":
		return parseGantt
	case "flowchart", "graph":
		return parseFlowchart
	case "sequencediagram":
		return parseSequence
	case "mindmap":
		return parseMindmap
	case "pie":
		return parsePie
	case "timeline":
		return parseTimeline
	case "journey":
		return parseJourney
	case "classdiagram":
		return parseClass
	case "erdiagram":
		return parseER
	case "statediagram-v2":
		return parseState
	case "xychart", "xychart-beta":
		return parseXYChart
	}
	return nil
}
