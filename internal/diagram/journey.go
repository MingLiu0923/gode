package diagram

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/diagrams/journey"
)

type journeyTask struct {
	score  int
	people []string
}

type journeyModel struct {
	columnChart
	tasks  []journeyTask
	actors []columnLabel
}

func (j *journeyModel) EstimatedBytes() int {
	n := 136 + 32*(cap(j.columns)+cap(j.sections)+cap(j.tasks)) + 24*cap(j.actors)
	for _, task := range j.tasks {
		n += 16 * cap(task.people)
	}
	return n
}

func parseJourney(src string) (Model, error) {
	j := &journeyModel{}
	first := make(map[string]columnLabel)
	markers := 0
	code, err := j.read(src, "journey", func(s string, line int) error {
		name, data, ok := strings.Cut(s, ":")
		if !ok {
			return problem(Unsupported, line, "Unsupported journey statement")
		}
		if err := j.add(strings.TrimSpace(name), line); err != nil {
			return err
		}
		score, people, hasPeople := strings.Cut(data, ":")
		score = strings.TrimSpace(score)
		if strings.Contains(people, ":") || strings.Contains(score, ",") {
			return problem(Unsupported, line, "Ambiguous journey task separators")
		}
		// The parser accepts NaN and converts missing scores to zero.
		v, err := strconv.ParseFloat(score, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return problem(Invalid, line, "Expected a numeric journey score")
		}
		if len(score) != 1 || v < 1 || v > 5 {
			return problem(Unsupported, line, "Expected an integer journey score from 1 to 5")
		}
		task := journeyTask{score: int(v)}
		if hasPeople {
			markers += 1 + strings.Count(people, ",")
			if 2*markers > MaxItems {
				return problem(Limit, line, "Too many journey participants")
			}
			for raw := range strings.SplitSeq(people, ",") {
				person := strings.TrimSpace(raw)
				if person == "" {
					return problem(Unsupported, line, "Empty journey participant")
				}
				if first[person].line == 0 {
					if len(first) >= MaxNodes || utf8.RuneCountInString(person) > 512 {
						return problem(Limit, line, "Too many journey participants or name too long")
					}
					first[person] = columnLabel{person, line}
				}
				task.people = append(task.people, person)
			}
		}
		j.tasks = append(j.tasks, task)
		return nil
	})
	if err != nil {
		return nil, err
	}
	parsed, err := journey.Parse(code)
	if err != nil || parsed.Title != j.title.text || len(parsed.Tasks) != len(j.tasks) {
		return nil, problem(Unsupported, j.header, "Could not match journey declarations")
	}
	for i, task := range parsed.Tasks {
		row := j.tasks[i]
		if !j.matches(i, task.Name, task.Section) || task.Score != float64(row.score) || !slices.Equal(task.People, row.people) {
			return nil, problem(Unsupported, j.columns[i].line, "Could not match journey task")
		}
	}
	for _, name := range parsed.Actors() {
		j.actors = append(j.actors, first[name])
	}
	return j, nil
}

type journeyActor struct {
	name string
	w    float32
	tone Tone
}

// A name next to each marker keeps participants unambiguous even when
// there are more people than distinct theme colors.
func (a journeyActor) draw(s *Scene, x, y float32, id string, line int, tip string) {
	s.Add(Item{Shape: Ellipse, Bounds: Rect{x, y + 5, 10, 10}, Fill: a.tone, ID: id, Line: line, Tip: tip},
		Item{Shape: Label, Bounds: Rect{x + 15, y, a.w - 15, 20}, Text: a.name, Align: Left, FontSize: 12,
			Fill: Ink, ID: id, Line: line, Tip: tip})
}

func (j *journeyModel) Layout(width float32, m Measure) (*Scene, error) {
	l := j.measure(width, m, "task:")
	s := &l.scene
	actors := make(map[string]journeyActor, len(j.actors))
	tones := [...]Tone{Accent, Purple, Success, Warning, Danger, Muted}
	x := columnPad
	for i, person := range j.actors {
		a := journeyActor{person.text, m(person.text, 12, false) + 16, tones[i%len(tones)]}
		actors[a.name] = a
		if x > columnPad && x+a.w+columnPad > width {
			l.y += 23
			x = columnPad
		}
		a.draw(s, x, l.y, "actor:"+strconv.Itoa(i), person.line, person.text)
		x += a.w + columnPad
		s.Width = max(s.Width, x)
	}
	if len(actors) > 0 {
		l.y += 31
	}
	rows := make([]float32, len(j.tasks))
	diameter := float32(28)
	count := 5 + 3*len(j.tasks) // grid lines, stems, score circles and labels
	for i, task := range j.tasks {
		card := &l.cards[i]
		score := strconv.Itoa(task.score)
		diameter = max(diameter, m(score, 13, true)+12)
		card.text += " · " + score + "/5"
		if len(task.people) > 0 {
			count += 2 * len(task.people)
			card.text += "\n" + strings.Join(task.people, ", ")
			for _, name := range task.people {
				rows[i] += actors[name].w + 12
			}
			rows[i] -= 12
		}
	}
	for i := range l.cards {
		l.cards[i].w = max(l.cards[i].w, rows[i]+20, diameter+12)
	}
	if err := l.place(&j.columnChart, m, count); err != nil {
		return nil, err
	}
	r, step := diameter/2, diameter+6
	top := l.y + r + 14
	if len(actors) > 0 {
		top += 29
	}
	s.Height = top + 4*step + r + columnPad
	if !(s.Height < MaxDimension) {
		return nil, problem(Limit, j.header, "Journey exceeds the drawing height")
	}
	for i := range 5 {
		y := top + float32(i)*step
		s.Add(Item{Shape: Polyline, Points: []Point{{columnPad, y}, {s.Width - columnPad, y}}, Stroke: Border, StrokeWidth: 1})
	}
	for i, task := range j.tasks {
		b, cx := l.cards[i], l.centers[i]
		x := cx - rows[i]/2
		for _, name := range task.people {
			a := actors[name]
			a.draw(s, x, l.y+5, b.id, b.line, b.text)
			x += a.w + 12
		}
		cy := top + float32(5-task.score)*step
		stroke, fill := Success, SuccessSoft
		if task.score < 3 {
			stroke, fill = Danger, DangerSoft
		} else if task.score == 3 {
			stroke, fill = Warning, WarningSoft
		}
		circle := Rect{cx - r, cy - r, diameter, diameter}
		s.Add(Item{Shape: Polyline, Points: []Point{{cx, top - r - 12}, {cx, cy - r}}, Dashed: true,
			Stroke: Muted, StrokeWidth: 1, ID: b.id, Line: b.line, Tip: b.text},
			Item{Shape: Ellipse, Bounds: circle, Stroke: stroke, StrokeWidth: 1.5, Fill: fill,
				ID: b.id, Line: b.line, Tip: b.text},
			Item{Shape: Label, Bounds: circle, Text: strconv.Itoa(task.score), FontSize: 13, Bold: true,
				Fill: Ink, ID: b.id, Line: b.line, Tip: b.text})
	}
	return s, nil
}
