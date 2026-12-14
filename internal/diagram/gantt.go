package diagram

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/diagrams/gantt"
)

const (
	ganttDay  = 24 * time.Hour
	ganttSpan = 3660 * ganttDay
)

var (
	ganttID       = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	ganttRefs     = regexp.MustCompile(`^[a-zA-Z0-9_ -]+$`)
	ganttDuration = regexp.MustCompile(`^([0-9]+)([mhdw])$`)
	ganttUnits    = map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": ganttDay, "w": 7 * ganttDay}
	ganttFormats  = map[string]string{"%m/%d": "01/02", "%m-%d": "01-02", "%Y-%m-%d": time.DateOnly, "%H:%M": "15:04", "%d": "02", "%b %d": "Jan 02"}
)

type ganttRow struct {
	id, name, section, duration string
	line, sectionLine           int
	status                      string
	after                       []string
	start, end, barEnd          time.Time
	milestone                   bool
	tone, soft                  Tone
}

type ganttPlan struct {
	title, axis, dateFmt string
	titleLine, axisLine  int
	start, end           time.Time
	weekends             bool
	excluded             map[string]bool
	rows                 []ganttRow
}

func parseGantt(src string) (Model, error) {
	g, err := readGantt(src)
	if err != nil {
		return nil, err
	}
	return g, nil
}

// The library resolves dates but silently drops cycles, treats unknown
// dependencies as a reference date and accepts unknown durations as zero.
// Validate this subset and retain the original IDs, dependencies and lines.
func readGantt(src string) (*ganttPlan, error) {
	g := &ganttPlan{dateFmt: time.DateOnly, excluded: make(map[string]bool)}
	header, auto, edges := 0, 0, 0
	sectionLine, exclusionLine := 0, 0
	ids := make(map[string]bool)
	var total time.Duration
	for n, raw := range strings.Split(src, "\n") {
		line := n + 1
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "%%") {
			continue
		}
		if header == 0 {
			if !strings.EqualFold(s, "gantt") {
				return nil, problem(Invalid, line, "Expected gantt")
			}
			header = line
			continue
		}
		key := strings.Fields(s)[0]
		value := strings.TrimSpace(s[len(key):])
		switch strings.ToLower(key) {
		case "title", "section":
			if value == "" {
				return nil, problem(Invalid, line, "Missing Gantt title or section")
			}
			if strings.EqualFold(key, "title") {
				g.title, g.titleLine = value, line
			} else {
				sectionLine = line
			}
			continue
		case "dateformat":
			if len(g.rows) > 0 {
				return nil, problem(Unsupported, line, "dateFormat must precede tasks")
			}
			switch value {
			case "YYYY-MM-DD":
				g.dateFmt = time.DateOnly
			case "YYYY-MM-DD HH:mm":
				g.dateFmt = "2006-01-02 15:04"
			case "HH:mm":
				g.dateFmt = "15:04"
			default:
				return nil, problem(Unsupported, line, "Unsupported Gantt date format")
			}
			continue
		case "axisformat":
			g.axis, g.axisLine = ganttFormats[value], line
			if g.axis == "" {
				return nil, problem(Unsupported, line, "Unsupported Gantt axis format")
			}
			continue
		case "todaymarker":
			if value != "off" {
				return nil, problem(Unsupported, line, "Custom today markers are unsupported")
			}
			continue
		case "excludes":
			exclusionLine = line
			exclusions := strings.Fields(strings.ReplaceAll(value, ",", " "))
			if len(exclusions) == 0 {
				return nil, problem(Invalid, line, "Missing excluded dates")
			}
			for _, token := range exclusions {
				if token == "weekends" {
					g.weekends = true
				} else if _, err := time.Parse(time.DateOnly, token); err == nil {
					g.excluded[token] = true
				} else {
					return nil, problem(Unsupported, line, "Expected weekends or calendar dates")
				}
				if len(g.excluded) > 128 {
					return nil, problem(Limit, line, "Too many excluded dates")
				}
			}
			continue
		}
		if len(g.rows) >= MaxNodes {
			return nil, problem(Limit, line, "Too many Gantt tasks")
		}
		name, data, ok := strings.Cut(s, ":")
		if !ok || strings.ContainsAny(s, "#;") {
			return nil, problem(Unsupported, line, "Unsupported Gantt statement")
		}
		row := ganttRow{line: line, sectionLine: sectionLine, name: strings.TrimSpace(name)}
		if utf8.RuneCountInString(row.name) > 512 {
			return nil, problem(Limit, line, "Gantt task name too long")
		}
		parts := strings.Split(data, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		for len(parts) > 0 && (parts[0] == "done" || parts[0] == "active" || parts[0] == "crit" || parts[0] == "milestone") {
			row.status = strings.TrimSpace(row.status + " " + parts[0])
			parts = parts[1:]
		}
		if len(parts) == 0 || len(parts) > 3 || row.name == "" {
			return nil, problem(Invalid, line, "Expected task name, optional ID, start and duration")
		}
		if len(parts) == 3 {
			row.id, parts = parts[0], parts[1:]
		} else {
			auto++
			row.id = fmt.Sprintf("task%d", auto)
		}
		if !ganttID.MatchString(row.id) || ids[row.id] {
			return nil, problem(Invalid, line, "Missing, duplicate or invalid task ID")
		}
		ids[row.id] = true
		if len(parts) == 1 {
			if len(g.rows) == 0 {
				return nil, problem(Invalid, line, "Missing first task start")
			}
			row.after = []string{g.rows[len(g.rows)-1].id}
		} else if after, ok := strings.CutPrefix(parts[0], "after "); ok {
			row.after = strings.Fields(after)
			if len(row.after) == 0 || !ganttRefs.MatchString(after) {
				return nil, problem(Unsupported, line, "Invalid task reference")
			}
		} else if _, err := time.Parse(g.dateFmt, parts[0]); err != nil {
			return nil, problem(Invalid, line, "Invalid task start date")
		}
		edges += len(row.after)
		if edges > MaxEdges {
			return nil, problem(Limit, line, "Too many Gantt dependencies")
		}

		last := parts[len(parts)-1]
		if m := ganttDuration.FindStringSubmatch(last); m != nil {
			n, err := strconv.Atoi(m[1])
			unit := ganttUnits[m[2]]
			if err != nil || n > int(ganttSpan/unit) {
				return nil, problem(Limit, line, "Gantt duration exceeds ten years")
			}
			total += time.Duration(n) * unit
			if total > 10*ganttSpan {
				return nil, problem(Limit, line, "Gantt duration budget exceeded")
			}
			row.duration = last
		} else if _, err := time.Parse(g.dateFmt, last); err != nil {
			return nil, problem(Invalid, line, "Invalid task end date or duration")
		}
		g.rows = append(g.rows, row)
	}
	if len(g.rows) == 0 {
		return nil, problem(Invalid, header, "Gantt has no tasks")
	}
	for _, r := range g.rows {
		for _, id := range r.after {
			if !ids[id] {
				return nil, problem(Invalid, r.line, "Unknown task %q", id)
			}
		}
	}
	// The upstream parser walks excluded days until a task's end. Mixed
	// timestamps with explicit ends could otherwise walk millions of dates.
	if g.dateFmt != time.DateOnly && exclusionLine != 0 {
		return nil, problem(Unsupported, exclusionLine, "Excluded dates require YYYY-MM-DD")
	}
	// The parser's omitted date format accepts ISO starts but ignores ISO
	// ends. Supply the matching default without altering source line mapping.
	if g.dateFmt == time.DateOnly {
		lines := strings.Split(src, "\n")
		lines[header-1] += "\ndateFormat YYYY-MM-DD"
		src = strings.Join(lines, "\n")
	}
	parsed, err := gantt.Parse(src)
	if err != nil {
		return nil, problem(Invalid, header, "Invalid Gantt schedule")
	}
	if err := g.resolve(parsed); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *ganttPlan) resolve(parsed *gantt.Gantt) error {
	for i := range g.rows {
		r := &g.rows[i]
		if i >= len(parsed.Tasks) || parsed.Tasks[i].ID != r.id || parsed.Tasks[i].Name != r.name {
			return problem(Invalid, r.line, "Unresolved or cyclic Gantt dependency")
		}
		task := parsed.Tasks[i]
		r.section, r.milestone = task.Section, task.Milestone
		r.start, r.end, r.barEnd = task.Start, task.End, task.End
		if task.RenderEnd != nil {
			r.barEnd = *task.RenderEnd
		}
		if r.end.Before(r.start) || r.end.Equal(r.start) != r.milestone {
			return problem(Unsupported, r.line, "Expected a positive duration or zero-length milestone")
		}
		if i == 0 || r.start.Before(g.start) {
			g.start = r.start
		}
		if i == 0 || r.end.After(g.end) {
			g.end = r.end
		}
		if g.end.Sub(g.start) > ganttSpan {
			return problem(Limit, r.line, "Gantt chart spans over ten years")
		}
		if g.dateFmt == "15:04" && g.end.Sub(g.start) >= ganttDay {
			return problem(Unsupported, r.line, "A multi-day schedule needs calendar dates")
		}
		switch {
		case r.milestone:
			r.tone, r.soft = Purple, PurpleSoft
		case task.Crit:
			r.tone, r.soft = Danger, DangerSoft
		case task.Done:
			r.tone, r.soft = Success, SuccessSoft
		case task.Active:
			r.tone, r.soft = Accent, AccentSoft
		default:
			r.tone, r.soft = Muted, Subtle
		}
	}
	if g.axis != "" && (g.axis == "15:04") != g.hourAxis() {
		return problem(Unsupported, g.axisLine, "Axis format does not match Gantt time scale")
	}
	return nil
}

func (g *ganttPlan) hourAxis() bool {
	span := g.end.Sub(g.start)
	return span < ganttDay && (span > 0 || g.dateFmt != time.DateOnly)
}
