package diagram

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/diagrams/timeline"
)

type timelineModel struct {
	columnChart
	events [][]columnLabel
}

func (t *timelineModel) EstimatedBytes() int {
	n := 112 + 32*(cap(t.columns)+cap(t.sections)) + 24*cap(t.events)
	for _, events := range t.events {
		n += 24 * cap(events)
	}
	return n
}

func parseTimeline(src string) (Model, error) {
	t := &timelineModel{}
	eventCount := 0
	code, err := t.read(src, "timeline", func(s string, line int) error {
		period, rest, more := strings.Cut(s, ":")
		if period != "" {
			if err := t.add(strings.TrimSpace(period), line); err != nil {
				return err
			}
			t.events = append(t.events, nil)
		} else if len(t.events) == 0 {
			return problem(Invalid, line, "Timeline event needs a preceding period")
		} else if t.emptySection() {
			return problem(Unsupported, line, "Timeline continuation crosses a section")
		}
		index := len(t.events) - 1
		for more {
			eventCount++
			if eventCount > MaxNodes {
				return problem(Limit, line, "Too many timeline events")
			}
			// Mermaid keeps embedded colons (e.g. 10:30) inside an
			// event. The library would split them into more events.
			if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
				return problem(Unsupported, line, "Ambiguous timeline event separator")
			}
			var event string
			event, rest, more = strings.Cut(rest, ":")
			event = strings.TrimSpace(event)
			if event == "" {
				return problem(Invalid, line, "Missing timeline event")
			}
			if utf8.RuneCountInString(event) > 512 {
				return problem(Limit, line, "Timeline event too long")
			}
			t.events[index] = append(t.events[index], columnLabel{event, line})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	parsed, err := timeline.Parse(code)
	if err != nil || parsed.Vertical || parsed.Title != t.title.text || len(parsed.Sections) != len(t.sections) || len(parsed.Tasks) != len(t.columns) {
		return nil, problem(Unsupported, t.header, "Could not match timeline declarations")
	}
	// The bundled renderer groups periods by section text. Repeated
	// sections would replay both groups under each heading.
	seen := make(map[string]bool)
	for i, section := range t.sections {
		if parsed.Sections[i] != section.text || seen[section.text] {
			return nil, problem(Unsupported, section.line, "Could not match timeline section")
		}
		seen[section.text] = true
	}
	for i, task := range parsed.Tasks {
		if !t.matches(i, task.Period, task.Section) || len(task.Events) != len(t.events[i]) {
			return nil, problem(Unsupported, t.columns[i].line, "Could not match timeline period")
		}
		for j, e := range t.events[i] {
			if task.Events[j] != e.text {
				return nil, problem(Unsupported, e.line, "Could not match timeline event")
			}
		}
	}
	return t, nil
}

func (t *timelineModel) Layout(width float32, m Measure) (*Scene, error) {
	l := t.measure(width, m, "period:")
	cards := make([][]graphBox, len(t.columns))
	count := 1 + 2*len(t.columns) // axis, stems and period markers
	for i, events := range t.events {
		p := &l.cards[i]
		for j, event := range events {
			node := graphNode{id: p.id + ":event:" + strconv.Itoa(j), text: event.text, line: event.line,
				fill: Surface, stroke: p.stroke, radius: 6}
			b := node.measure(l.wrap, m)
			count += 1 + len(b.lines)
			if count > MaxItems {
				return nil, problem(Limit, event.line, "Too many timeline drawing items")
			}
			cards[i] = append(cards[i], b)
			p.w = max(p.w, b.w)
		}
	}
	if err := l.place(&t.columnChart, m, count); err != nil {
		return nil, err
	}
	s := &l.scene
	axis := l.y + 19
	s.Add(Item{Shape: Polyline, Points: []Point{{columnPad, axis}, {s.Width - columnPad, axis}}, Arrow: true, Stroke: Muted, StrokeWidth: 1.6})
	for i, period := range l.cards {
		x := l.centers[i]
		s.Add(Item{Shape: Polyline, Points: []Point{{x, l.y}, {x, axis}}, Stroke: period.stroke, StrokeWidth: 1.5,
			ID: period.id, Line: period.line, Tip: period.text},
			Item{Shape: Ellipse, Bounds: Rect{x - 5, axis - 5, 10, 10}, Fill: period.stroke, Stroke: Background, StrokeWidth: 1.5,
				ID: period.id, Line: period.line, Tip: period.text})
	}
	s.pinHeader(axis + 10)
	s.Height = axis + columnPad
	for i, column := range cards {
		y := axis + 19
		for _, event := range column {
			event.w = l.cards[i].w
			event.draw(s, Point{l.centers[i], y + event.h/2})
			y += event.h + 10
			s.Height = max(s.Height, y-10+columnPad)
		}
	}
	return s, nil
}
