package diagram

import (
	"fmt"
	"iter"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/diagrams/xychart"
)

const maxXYPoints = 2000

type xyModel struct {
	*xychart.Chart
	titleLine, xLine, yLine int
	plotLines               []int
}

func (m *xyModel) EstimatedBytes() int {
	// Category strings refer to the source. Each point retains a string
	// header and a float64, in addition to the plot and its source line.
	n := 160 + 16*cap(m.X.Categories) + 80*cap(m.Plots) + 8*cap(m.plotLines)
	for _, plot := range m.Plots {
		n += 24 * cap(plot.Points)
	}
	return n
}

// A list may start immediately after its keyword, e.g. bar[1,2].
func xyStatement(s string) (key, body string) {
	s = strings.TrimSpace(s)
	i := strings.IndexAny(s, " \t[")
	if i < 0 {
		return strings.ToLower(s), ""
	}
	return strings.ToLower(s[:i]), strings.TrimSpace(s[i:])
}

// A comma inside a quoted category or data label is not a point separator.
func xyEntries(s string) iter.Seq[string] {
	return func(yield func(string) bool) {
		start, quoted := 0, false
		for i, r := range s {
			if r == '"' {
				quoted = !quoted
			} else if r == ',' && !quoted {
				if !yield(strings.TrimSpace(s[start:i])) {
					return
				}
				start = i + 1
			}
		}
		yield(strings.TrimSpace(s[start:]))
	}
}

func xyLabel(s string, line int) error {
	s = strings.TrimSpace(s)
	// The bundled parser joins adjacent bare words without a space.
	// mermaid-go preserves a space. Only quoted phrases agree.
	if !strings.HasPrefix(s, `"`) && strings.ContainsAny(s, " \t") {
		return problem(Unsupported, line, "Unquoted multi-word XY chart label")
	}
	if utf8.RuneCountInString(strings.Trim(s, `"`)) > 512 {
		return problem(Limit, line, "XY chart label too long")
	}
	return nil
}

func parseXYChart(src string) (Model, error) {
	// Count the original values before any unsupported feature can divert
	// an oversized chart to the compatibility renderer.
	lines := strings.Split(src, "\n")
	count := 0
	for i, raw := range lines {
		key, body := xyStatement(raw)
		if key != "bar" && key != "line" {
			continue
		}
		_, list, ok := strings.Cut(body, "[")
		if !ok {
			continue
		}
		for range xyEntries(list) {
			count++
			if count > maxXYPoints {
				return nil, problem(Limit, i+1, "Too many XY chart data points")
			}
		}
	}
	var m xyModel
	var header, categories int
	var kinds []bool
	for i, raw := range lines {
		line, s := i+1, strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.ContainsAny(s, ";\\<") || strings.Contains(s, "%%") || graphMarkup.MatchString(s) {
			return nil, problem(Unsupported, line, "XY chart markup or compound statements")
		}
		if strings.Count(s, `"`)%2 != 0 {
			return nil, problem(Invalid, line, "Unterminated XY chart label")
		}
		key, body := xyStatement(s)
		if header == 0 {
			if (key != "xychart" && key != "xychart-beta") ||
				(body != "" && !strings.EqualFold(body, "vertical")) {
				return nil, problem(Unsupported, line, "Expected a vertical XY chart")
			}
			header = line
			continue
		}
		switch key {
		case "title":
			if m.titleLine != 0 {
				return nil, problem(Unsupported, line, "Multiple XY chart titles")
			}
			if err := xyLabel(body, line); err != nil {
				return nil, err
			}
			m.titleLine = line
		case "y-axis":
			if m.yLine != 0 || len(m.plotLines) > 0 {
				return nil, problem(Unsupported, line, "Expected one y-axis before all plots")
			}
			lo, hi, ok := strings.Cut(body, "-->")
			if !ok || strings.Contains(hi, "-->") {
				return nil, problem(Unsupported, line, "Expected a simple numeric y-axis range")
			}
			lo = strings.TrimSpace(lo)
			start := strings.LastIndexAny(lo, " \t") + 1
			if err := xyLabel(lo[:start], line); err != nil {
				return nil, err
			}
			if err := xyNumber(lo[start:], line); err != nil {
				return nil, err
			}
			if err := xyNumber(strings.TrimSpace(hi), line); err != nil {
				return nil, err
			}
			m.yLine = line
		case "x-axis", "bar", "line":
			title, list, open := strings.Cut(body, "[")
			list, close := strings.CutSuffix(list, "]")
			if !open || !close || strings.ContainsAny(list, "[]") || strings.TrimSpace(list) == "" {
				return nil, problem(Unsupported, line, "Expected a single XY chart list")
			}
			if err := xyLabel(title, line); err != nil {
				return nil, err
			}
			if key == "x-axis" {
				if m.xLine != 0 || len(m.plotLines) > 0 {
					return nil, problem(Unsupported, line, "Expected one categorical x-axis before all plots")
				}
				m.xLine = line
				for cat := range xyEntries(list) {
					categories++
					if categories > maxXYPoints {
						return nil, problem(Limit, line, "Too many XY chart categories")
					}
					if err := xyLabel(cat, line); err != nil {
						return nil, err
					}
				}
				continue
			}
			// Check the original cardinality before mermaid-go truncates
			// excess values or pads a short series with NaN.
			if strings.Contains(list, `"`) || strings.Count(list, ",")+1 != categories {
				return nil, problem(Unsupported, line, "Expected one unlabeled value per category")
			}
			for v := range xyEntries(list) {
				if err := xyNumber(v, line); err != nil {
					return nil, err
				}
			}
			kinds = append(kinds, key == "bar")
			m.plotLines = append(m.plotLines, line)
		default:
			return nil, problem(Unsupported, line, "Unsupported XY chart statement")
		}
	}
	if len(m.plotLines) == 0 {
		return nil, problem(Invalid, header, "XY chart has no data")
	}
	c, err := xychart.Parse(src)
	if err != nil {
		line := header
		fmt.Sscanf(err.Error(), "xychart: line %d:", &line)
		return nil, problem(Unsupported, line, "Unsupported XY chart syntax")
	}
	if c.Horizontal || !c.X.Band || c.Y.Band || len(c.X.Categories) != categories || len(c.Plots) != len(m.plotLines) {
		return nil, problem(Unsupported, header, "XY chart axes or plots could not be matched")
	}
	if m.titleLine != 0 && c.Title == "" {
		return nil, problem(Invalid, m.titleLine, "Missing XY chart title")
	}
	seen := make(map[string]bool, categories)
	for _, cat := range c.X.Categories {
		// Mermaid's band scale collapses equal category names.
		if cat == "" || seen[cat] {
			return nil, problem(Unsupported, m.xLine, "Empty or duplicate XY chart category")
		}
		seen[cat] = true
	}
	if m.yLine == 0 {
		// The numeric range was derived from the series.
		m.yLine = m.plotLines[0]
	}
	if !(c.Y.Min < c.Y.Max) || math.IsInf(c.Y.Max-c.Y.Min, 0) {
		return nil, problem(Unsupported, m.yLine, "Expected a finite increasing y-axis range")
	}
	for i, p := range c.Plots {
		line := m.plotLines[i]
		if p.Bar != kinds[i] || len(p.Labels) != 0 || len(p.Points) != categories {
			return nil, problem(Unsupported, line, "XY chart series could not be matched")
		}
		for j, pt := range p.Points {
			if pt.X != c.X.Categories[j] || !(pt.Y >= c.Y.Min && pt.Y <= c.Y.Max) {
				return nil, problem(Unsupported, line, "XY point does not fit the declared axes")
			}
		}
	}
	m.Chart = c
	return &m, nil
}

func xyNumber(s string, line int) error {
	if s == "" || strings.EqualFold(s, "null") {
		return problem(Unsupported, line, "Missing XY chart value")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return problem(Invalid, line, "Expected a finite XY chart number")
	}
	return nil
}
