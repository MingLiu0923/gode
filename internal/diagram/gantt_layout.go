package diagram

import (
	"strconv"
	"strings"
	"time"
)

// Dates use fixed calendar-day columns, including excluded days. Short
// timelines use a continuous minute scale with room at both ends for labels.
type ganttAxis struct {
	start        time.Time
	unit         time.Duration
	origin, step float32
	layout       string
}

func (a ganttAxis) x(t time.Time) float32 {
	return a.origin + a.step*float32(float64(t.Sub(a.start))/float64(a.unit))
}

func (g *ganttPlan) drawAxis(scene *Scene, left, right, top, bottom float32, measure Measure) ganttAxis {
	span := g.end.Sub(g.start)
	hours := g.hourAxis()
	a := ganttAxis{start: g.start.Truncate(ganttDay), unit: ganttDay, origin: left, layout: g.axis}
	if a.layout == "" {
		a.layout = "01/02"
		if hours {
			a.layout = "15:04"
		}
	}
	labelW := measure(a.start.Format(a.layout), 11, true) + 12
	count := int(g.end.Sub(a.start)/ganttDay) + 1
	a.step = (right - left) / float32(count)
	if hours {
		a.start = g.start
		a.origin = left + labelW/2
		maxTicks := max(1, int((right-left)/labelW)-1)
		for _, minutes := range []int{1, 5, 10, 15, 30, 60, 120, 180, 240, 360, 720, 1440} {
			a.unit = time.Duration(minutes) * time.Minute
			if span <= time.Duration(maxTicks)*a.unit {
				break
			}
		}
		count = int(span/a.unit) + 1
		a.step = (right - left - labelW) * float32(a.unit) / float32(max(span, a.unit))
		if span == 0 {
			a.origin = (left + right) / 2
		}
	}
	lastLabel := left
	for i := range count {
		d := a.start.Add(time.Duration(i) * a.unit)
		x := a.x(d)
		center := x
		if !hours {
			if g.excluded[d.Format(time.DateOnly)] || g.weekends && (d.Weekday() == time.Saturday || d.Weekday() == time.Sunday) {
				scene.Add(Item{Shape: Box, Bounds: Rect{x, top, max(0, min(a.step, right-x)), bottom - top}, Fill: Subtle})
			}
			center += a.step / 2
		}
		// Skip a tick rather than displacing its label into a different day.
		if center-labelW/2 < lastLabel-.1 || center+labelW/2 > right+.1 {
			continue
		}
		lastLabel = center + labelW/2
		scene.Add(Item{Shape: Label, Bounds: Rect{center - labelW/2, top, labelW, 32}, Text: d.Format(a.layout), FontSize: 11, Bold: true, Fill: Muted})
		if x > left && x < right-1 {
			scene.Add(Item{Shape: Box, Bounds: Rect{x, top, 1, bottom - top}, Fill: Border})
		}
	}
	return a
}

func (g *ganttPlan) Layout(width float32, measure Measure) (*Scene, error) {
	const pad, rowHeight, sectionHeight = float32(12), float32(39), float32(27)
	width = max(width, 400)
	top := pad
	if g.title != "" {
		top += 33
	}
	left := float32(112)
	section := 0
	bottom := top + 32 + rowHeight*float32(len(g.rows))
	for _, row := range g.rows {
		left = max(left, measure(row.name, 12, false)+45)
		if row.sectionLine != section {
			bottom += sectionHeight
			section = row.sectionLine
		}
	}
	left = min(left, min(width*.38, 280))
	right := width - pad
	sc := &Scene{Width: width, Height: bottom + pad}
	dateFmt := g.dateFmt
	if dateFmt == time.DateOnly && g.hourAxis() {
		dateFmt = "2006-01-02 15:04"
	}
	last := g.end.Format(dateFmt)
	if dateFmt != time.DateOnly && g.start.YearDay() == g.end.YearDay() && g.start.Year() == g.end.Year() {
		last = g.end.Format("15:04")
	}
	rangeLabel := g.start.Format(dateFmt) + " – " + last
	if g.title != "" {
		rangeW := measure(rangeLabel, 11, false)
		label := ganttEllipsis(g.title, right-pad-rangeW-12, 16, true, measure)
		sc.Add(Item{Shape: Label, Bounds: Rect{pad, 6, right - pad - rangeW - 12, 33}, Text: label, FontSize: 16, Bold: true, Fill: Ink, Align: Left, Line: g.titleLine, ID: "title", Tip: g.title},
			Item{Shape: Label, Bounds: Rect{right - rangeW, 6, rangeW, 33}, Text: rangeLabel, FontSize: 11, Align: Right, Fill: Muted})
	}
	sc.Add(Item{Shape: Box, Bounds: Rect{pad, top, right - pad, 32}, Fill: Surface, Radius: 5})
	stamp := g.start.Format("2006")
	if g.dateFmt == "15:04" {
		stamp = "HH:mm"
	} else if g.start.Year() != g.end.Year() {
		stamp += " – " + g.end.Format("2006")
	}
	sc.Add(Item{Shape: Label, Bounds: Rect{pad + 12, top, left - pad - 18, 32}, Text: stamp, FontSize: 11, Fill: Muted, Bold: true, Align: Left})
	axis := g.drawAxis(sc, left, right, top, bottom, measure)
	sc.Add(Item{Shape: Box, Bounds: Rect{left, top, 1, bottom - top}, Fill: Border})
	y := top + 32
	sc.pinHeader(y)
	section = 0
	for _, r := range g.rows {
		if r.sectionLine != section {
			section = r.sectionLine
			sc.Add(Item{Shape: Box, Bounds: Rect{pad, y, right - pad, sectionHeight}, Fill: Subtle},
				Item{Shape: Label, Bounds: Rect{pad + 12, y, right - pad - 24, sectionHeight}, Text: ganttEllipsis(r.section, right-pad-24, 11, true, measure), FontSize: 11, Bold: true, Align: Left, Fill: Muted, ID: "section:" + strconv.Itoa(section), Tip: r.section, Line: section})
			y += sectionHeight
		}
		cy := y + rowHeight/2
		tip := r.name + "  ·  " + r.id
		if r.status != "" {
			tip += "  ·  " + r.status
		}
		tip += "\n" + r.start.Format(dateFmt)
		if !r.milestone {
			tip += " – " + r.barEnd.Format(dateFmt)
		}
		if r.duration != "" && !r.milestone {
			tip += "  ·  " + r.duration
		}
		if len(r.after) > 0 {
			tip += "\nafter " + strings.Join(r.after, ", ")
		}
		add := func(item Item) {
			item.Line, item.ID, item.Tip = r.line, r.id, tip
			sc.Add(item)
		}
		sc.Add(Item{Shape: Box, Bounds: Rect{pad, y, right - pad, 1}, Fill: Border})
		indicator := Item{Shape: Ellipse, Bounds: Rect{pad + 9, cy - 4, 8, 8}, Fill: r.tone}
		switch r.tone {
		case Muted:
			indicator.Fill, indicator.Stroke, indicator.StrokeWidth = None, Muted, 1
		case Danger:
			indicator.Shape = Box
			indicator.Radius = 1
		case Purple:
			indicator.Shape = Diamond
		}
		add(indicator)
		nameW := left - pad - 31
		add(Item{Shape: Label, Bounds: Rect{pad + 23, y, nameW, rowHeight}, Text: ganttEllipsis(r.name, nameW, 12, false, measure), Align: Left, FontSize: 12, Fill: Ink})
		x := axis.x(r.start)
		if r.milestone {
			if !g.hourAxis() && g.dateFmt == time.DateOnly && r.start == r.start.Truncate(ganttDay) {
				x += axis.step / 2
			}
			x = max(left+8, min(right-8, x))
			add(Item{Shape: Diamond, Bounds: Rect{x - 7, cy - 7, 14, 14}, Fill: r.tone})
			value := r.start.Format(axis.layout)
			tw := measure(value, 11, true) + 2
			labelX := x + 13
			if labelX+tw > right {
				labelX = x - 13 - tw
			}
			if labelX > left {
				add(Item{Shape: Label, Bounds: Rect{labelX, y, tw, rowHeight}, Text: value, FontSize: 11, Bold: true, Fill: r.tone})
			}
		} else {
			bw := max(3, axis.x(r.barEnd)-x-4)
			x = min(right-bw, x+2)
			add(Item{Shape: Box, Bounds: Rect{x, cy - 11, bw, 22}, Fill: r.soft, Stroke: r.tone, StrokeWidth: 1, Radius: 4})
			if r.duration != "" && measure(r.duration, 11, true)+8 < bw {
				add(Item{Shape: Label, Bounds: Rect{x, cy - 11, bw, 22}, Text: r.duration, FontSize: 11, Bold: true, Fill: r.tone})
			}
		}
		y += rowHeight
	}
	sc.Add(Item{Shape: Box, Bounds: Rect{pad, top, right - pad, bottom - top}, Stroke: Border, StrokeWidth: 1, Radius: 6})
	return sc, nil
}

func ganttEllipsis(s string, w, size float32, bold bool, measure Measure) string {
	if measure(s, size, bold) <= w {
		return s
	}
	runes := []rune(s)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if measure(string(runes[:mid])+"…", size, bold) <= w {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(runes[:lo]) + "…"
}
