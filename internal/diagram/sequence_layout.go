package diagram

import (
	"strconv"

	seq "github.com/f1sherb0y/mermaid-go/diagrams/sequence"
)

const (
	seqLabelSize = 12.5
	seqActorSize = 13
	seqNest      = 8
	seqMinCard   = 84
	seqColumnGap = 24
)

type seqColumn struct {
	x, header, left, right float32
}

// Reserve space for every label before placing any lifelines. A note outside
// an edge column needs a margin on that side only. A long call can increase
// the gap between two columns without stretching the rest of the diagram.
func (m *sequenceModel) columns(width float32, measure Measure) ([]seqColumn, []float32, float32) {
	cols := make([]seqColumn, len(m.actors))
	for i, a := range m.actors {
		w := measure(a.name, seqActorSize, true) + 26
		if a.person {
			w += 20
		}
		w = max(seqMinCard, w)
		cols[i] = seqColumn{header: w, left: w / 2, right: w / 2}
	}
	pad := float32(20 + m.depth*seqNest)
	minWidth := measure(m.title, 16, true) + 2*pad
	textWidth := make([]float32, len(m.events))
	active := make([]int, len(cols))
	for i, e := range m.events {
		w := measure(e.label, seqLabelSize, false)
		textWidth[i] = w
		from, to := &cols[e.from], &cols[e.to]
		switch e.kind {
		case seq.Note:
			noteWidth := max(96, w+26)
			switch e.placement {
			case seq.LeftOf:
				from.left = max(from.left, noteWidth+16)
			case seq.RightOf:
				from.right = max(from.right, noteWidth+16)
			case seq.Over:
				left, right := min(e.from, e.to), max(e.from, e.to)
				// A spanning note can use the entire interval between its
				// lifelines. Reserve just the overhang on either side.
				span := float32(right-left) * (seqMinCard + seqColumnGap)
				overhang := (noteWidth - span) / 2
				cols[left].left = max(cols[left].left, overhang)
				cols[right].right = max(cols[right].right, overhang)
			}
		case seq.AltStart, seq.AltElse, seq.LoopStart, seq.OptStart:
			minWidth = max(minWidth, 2*pad+86+w)
		case seq.ActiveStart:
			active[e.from]++
			from.right = max(from.right, float32(active[e.from])*6+12)
		case seq.ActiveEnd:
			active[e.from]--
		default:
			if !e.kind.IsSignal() {
				continue
			}
			extra := float32(max(active[e.from], active[e.to])) * 6
			if from == to {
				from.right = max(from.right, extra+w+40)
			} else {
				if e.from > e.to {
					from, to = to, from
				}
				from.right = max(from.right, w/2+extra+10)
				to.left = max(to.left, w/2+10)
			}
		}
	}
	total := pad*2 + float32(len(cols)-1)*seqColumnGap
	for _, c := range cols {
		total += c.left + c.right
	}
	width = max(total, minWidth, min(width, float32(len(cols))*260))
	x := pad
	gap := float32(seqColumnGap)
	if len(cols) == 1 {
		x += (width - total) / 2
	} else {
		gap += (width - total) / float32(len(cols)-1)
	}
	for i := range cols {
		cols[i].x = x + cols[i].left
		x = cols[i].x + cols[i].right + gap
	}
	return cols, textWidth, width
}

func (m *sequenceModel) Layout(width float32, measure Measure) (*Scene, error) {
	cols, widths, width := m.columns(width, measure)
	scene := &Scene{Width: width}
	y := float32(16)
	if m.title != "" {
		scene.Add(Item{Shape: Label, Bounds: Rect{12, y, width - 24, 24}, Text: m.title, Fill: Ink, FontSize: 16, Bold: true, ID: "title", Tip: m.title, Line: m.titleLine})
		y += 38
	}
	for i, a := range m.actors {
		c := cols[i]
		r := Rect{c.x - c.header/2, y, c.header, 36}
		fill, tone := AccentSoft, Accent
		if a.person {
			fill, tone = PurpleSoft, Purple
		}
		id := "actor-" + strconv.Itoa(i)
		scene.Add(Item{Shape: Box, Bounds: r, Radius: 8, Fill: fill, Stroke: tone, StrokeWidth: 1, ID: id, Tip: a.name, Line: a.line})
		if a.person {
			x := r.X + 17
			scene.Add(Item{Shape: Ellipse, Bounds: Rect{x - 3.5, y + 10, 7, 7}, Fill: tone},
				Item{Shape: Box, Bounds: Rect{x - 6, y + 19, 12, 6}, Radius: 3, Fill: tone})
			r.X += 20
			r.W -= 20
		}
		scene.Add(Item{Shape: Label, Bounds: r, Text: a.name, Fill: Ink, FontSize: seqActorSize, Bold: true, ID: id, Tip: a.name, Line: a.line})
	}

	// Keep lifelines and activations behind the notes and message labels.
	top := y + 36
	scene.pinHeader(top + 4)
	y = top + 12
	var bars, body Scene
	var groups []int
	active := make([][]int, len(cols))
	lastSignal := y
	for i, e := range m.events {
		x1, x2 := cols[e.from].x, cols[e.to].x
		w := widths[i]
		id := "event-" + strconv.Itoa(i)
		start := len(body.Items)
		tip := e.label
		switch e.kind {
		case seq.ActiveStart, seq.ActiveEnd:
			stack := active[e.from]
			at := y
			if i > 0 && m.events[i-1].kind.IsSignal() {
				at = lastSignal
			}
			if e.kind == seq.ActiveStart {
				active[e.from] = append(stack, len(bars.Items))
				r := Rect{x1 + 6*float32(len(stack)) - 5, at, 10, 0}
				bars.Add(Item{Shape: Box, Bounds: r, Fill: AccentSoft, Stroke: Accent, StrokeWidth: 1.25, Radius: 2, ID: id, Tip: m.actors[e.from].name, Line: e.line})
			} else {
				r := &bars.Items[stack[len(stack)-1]].Bounds
				r.H = max(8, at-r.Y)
				active[e.from] = stack[:len(stack)-1]
			}
		case seq.LoopStart, seq.AltStart, seq.OptStart, seq.AltElse:
			isElse := e.kind == seq.AltElse
			depth := len(groups)
			if isElse {
				depth--
			}
			x := float32(10 + depth*seqNest)
			keyword := map[seq.Kind]string{seq.LoopStart: "loop", seq.AltStart: "alt", seq.OptStart: "opt", seq.AltElse: "else"}[e.kind]
			tip = keyword + " " + e.label
			if isElse {
				body.Add(Item{Shape: Polyline, Points: []Point{{x, y}, {width - x, y}}, Stroke: Muted, StrokeWidth: 1, Dashed: true})
			} else {
				groups = append(groups, len(body.Items))
				body.Add(Item{Shape: Box, Bounds: Rect{x, y, width - 2*x, 0}, Stroke: Border, StrokeWidth: 1.5, Radius: 8})
			}
			tag := Rect{x + 8, y + 6, 52, 22}
			body.Add(Item{Shape: Box, Bounds: tag, Fill: PurpleSoft, Radius: 5},
				Item{Shape: Label, Bounds: tag, Text: keyword, Fill: Purple, FontSize: 11.5, Bold: true})
			if e.label != "" {
				r := Rect{x + 66, y + 6, w + 12, 22}
				body.Add(Item{Shape: Box, Bounds: r, Fill: Background}, Item{Shape: Label, Bounds: r, Text: e.label, Fill: Ink, FontSize: seqLabelSize})
			}
			y += 38
		case seq.AltEnd, seq.LoopEnd, seq.OptEnd:
			frame := &body.Items[groups[len(groups)-1]].Bounds
			frame.H = y - frame.Y
			groups = groups[:len(groups)-1]
			y += 10
		case seq.Note:
			nw := max(96, w+26)
			x := x1 + 16
			if e.placement == seq.LeftOf {
				x = x1 - nw - 16
			} else if e.placement == seq.Over {
				nw = max(nw, max(x1, x2)-min(x1, x2)+44)
				x = (x1 + x2 - nw) / 2
			}
			r := Rect{x, y + 4, nw, 32}
			body.Add(Item{Shape: Box, Bounds: r, Radius: 6, Fill: WarningSoft, Stroke: Warning, StrokeWidth: 1},
				Item{Shape: Label, Bounds: r, Text: e.label, FontSize: seqLabelSize, Fill: Ink})
			y += 46
		default:
			tip = m.actors[e.from].name + " → " + m.actors[e.to].name + "  " + e.label
			n1, n2 := len(active[e.from]), len(active[e.to])
			if i+1 < len(m.events) && m.events[i+1].kind == seq.ActiveStart && m.events[i+1].from == e.to {
				n2++
			}
			direction := float32(1)
			if x1 > x2 {
				direction = -1
			}
			if n1 > 0 {
				x1 += float32(n1-1)*6 + direction*5
			}
			if n2 > 0 {
				side := -direction
				if e.from == e.to {
					side = 1
				}
				x2 += float32(n2-1)*6 + side*5
			}
			lastSignal = y + 31
			textX := (x1 + x2 - w) / 2
			path := []Point{{x1, lastSignal}, {x2, lastSignal}}
			if e.from == e.to {
				textX = x1 + 12
				right := max(x1, x2) + 34
				path = []Point{{x1, lastSignal}, {right, lastSignal}, {right, lastSignal + 18}, {x2, lastSignal + 18}}
				lastSignal += 18
			}
			if e.label != "" {
				r := Rect{textX - 5, y + 2, w + 10, 23}
				body.Add(Item{Shape: Box, Bounds: r, Fill: Background, Radius: 3}, Item{Shape: Label, Bounds: r, Text: e.label, Fill: Ink, FontSize: seqLabelSize})
			}
			seqDrawArrow(&body, e.kind, path)
			y = lastSignal + 15
		}
		for k := start; k < len(body.Items); k++ {
			item := &body.Items[k]
			if item.Shape == Box && item.Fill == None {
				continue
			}
			item.ID, item.Tip, item.Line = id, tip, e.line
		}
	}
	for _, c := range cols {
		scene.Add(Item{Shape: Polyline, Points: []Point{{c.x, top}, {c.x, y}}, Dashed: true, Stroke: Border, StrokeWidth: 1.5},
			Item{Shape: Ellipse, Bounds: Rect{c.x - 3, y - 3, 6, 6}, Fill: Muted})
	}
	scene.Add(bars.Items...)
	scene.Add(body.Items...)
	scene.Height = y + 16
	return scene, nil
}

func seqDrawArrow(s *Scene, kind seq.Kind, path []Point) {
	dashed := kind == seq.Dotted || kind == seq.DottedOpen || kind == seq.DottedCross || kind == seq.DottedPoint || kind == seq.BidirectionalDotted
	tone := Accent
	if dashed {
		tone = Muted
	}
	both := kind == seq.BidirectionalSolid || kind == seq.BidirectionalDotted
	s.Add(Item{Shape: Polyline, Points: path, Stroke: tone, StrokeWidth: 1.6, Dashed: dashed, Arrow: both || kind == seq.Solid || kind == seq.Dotted, StartArrow: both})
	p := path[len(path)-1]
	switch kind {
	case seq.SolidCross, seq.DottedCross:
		for _, dy := range []float32{-4, 4} {
			s.Add(Item{Shape: Polyline, Points: []Point{{p.X - 4, p.Y - dy}, {p.X + 4, p.Y + dy}}, Stroke: tone, StrokeWidth: 1.6})
		}
	case seq.SolidPoint, seq.DottedPoint:
		dx := float32(-7)
		if p.X < path[len(path)-2].X {
			dx = -dx
		}
		s.Add(Item{Shape: Polyline, Points: []Point{{p.X + dx, p.Y - 4}, p, {p.X + dx, p.Y + 4}}, Stroke: tone, StrokeWidth: 1.6})
	}
}
