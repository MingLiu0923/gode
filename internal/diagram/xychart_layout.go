package diagram

import (
	"fmt"
	"math"
	"strconv"
)

var xyPalette = [...][2]Tone{
	{Accent, AccentSoft}, {Purple, PurpleSoft}, {Success, SuccessSoft},
	{Warning, WarningSoft}, {Danger, DangerSoft},
}

func (m *xyModel) Layout(width float32, measure Measure) (*Scene, error) {
	const margin = float32(16)
	const intervals = 5
	var ticks [intervals + 1]string
	var tickWidth float32
	span := m.Y.Max - m.Y.Min
	for i := range ticks {
		value := m.Y.Min + span*(float64(i)/intervals)
		if i == intervals {
			value = m.Y.Max
		} else if i > 0 && math.Abs(value) < span*1e-12 {
			value = 0
		}
		// Suppress binary rounding noise, but never merge adjacent ticks.
		ticks[i] = strconv.FormatFloat(value, 'g', 12, 64)
		if i > 0 && ticks[i] == ticks[i-1] {
			return nil, problem(Unsupported, m.yLine, "XY chart ticks are too close to distinguish")
		}
		tickWidth = max(tickWidth, measure(ticks[i], 12, false))
	}
	left := margin + tickWidth + 12
	colWidth := float32(54)
	for _, cat := range m.X.Categories {
		colWidth = max(colWidth, measure(cat, 12, false)+16)
	}
	plotWidth := max(width-left-margin, measure(m.Title, 17, true),
		measure(m.X.Title, 13, true), measure(m.Y.Title, 13, true))
	bars := 0
	for _, p := range m.Plots {
		if p.Bar {
			bars++
		}
		if p.Title != "" {
			plotWidth = max(plotWidth, measure(p.Title, 12, false)+28)
		}
	}
	colWidth = max(colWidth, 24*float32(bars))
	cols := float32(len(m.X.Categories))
	plotWidth = max(plotWidth, cols*colWidth)
	s := &Scene{Width: left + plotWidth + margin}
	if !(s.Width > 0 && s.Width < MaxDimension) {
		return nil, problem(Limit, m.xLine, "XY chart exceeds the drawing width")
	}
	y := margin
	if m.Title != "" {
		s.Add(Item{Shape: Label, Bounds: Rect{margin, y, s.Width - 2*margin, 24}, Text: m.Title, FontSize: 17,
			Bold: true, Fill: Ink, ID: "xy-title", Tip: m.Title, Line: m.titleLine})
		y += 34
	}
	y = m.legend(s, measure, left, y)
	if m.Y.Title != "" {
		s.Add(Item{Shape: Label, Bounds: Rect{margin, y, plotWidth, 20}, Text: m.Y.Title, FontSize: 13,
			Bold: true, Align: Left, Fill: Ink, ID: "xy-y", Tip: m.Y.Title, Line: m.yLine})
		y += 26
	}
	plot := Rect{left, y + 10, plotWidth, max(210, min(320, width*.42))}
	bottom := plot.Y + plot.H
	for i, tick := range ticks {
		yy := bottom - float32(i)*plot.H/intervals
		s.Add(Item{Shape: Label, Bounds: Rect{margin, yy - 10, tickWidth, 20}, Text: tick, FontSize: 12, Align: Right,
			Fill: Muted, ID: "xy-y", Tip: tick, Line: m.yLine})
		if i > 0 {
			s.Add(Item{Shape: Polyline, Points: []Point{{left, yy}, {left + plotWidth, yy}}, Stroke: Border, StrokeWidth: 1})
		}
	}
	s.Add(Item{Shape: Polyline, Points: []Point{{left, plot.Y}, {left, bottom}, {left + plotWidth, bottom}}, Stroke: Muted, StrokeWidth: 1.2})
	step := plotWidth / cols
	for i, cat := range m.X.Categories {
		x := left + float32(i)*step
		s.Add(Item{Shape: Label, Bounds: Rect{x + 4, bottom + 8, step - 8, 20}, Text: cat, FontSize: 12,
			Fill: Ink, ID: "xy-x-" + strconv.Itoa(i), Tip: cat, Line: m.xLine})
	}
	y = bottom + 32
	if m.X.Title != "" {
		s.Add(Item{Shape: Label, Bounds: Rect{left, y, plotWidth, 20}, Text: m.X.Title, FontSize: 13,
			Bold: true, Fill: Ink, ID: "xy-x", Tip: m.X.Title, Line: m.xLine})
		y += 20
	}
	s.Height = y + margin
	m.drawPlots(s, plot, step, bars)
	return s, nil
}

// Named series share a wrapping legend. Its swatch and label navigate to
// the same plot even when two declarations have identical names.
func (m *xyModel) legend(s *Scene, measure Measure, left, top float32) float32 {
	x, y := left, top
	for i, p := range m.Plots {
		if p.Title == "" {
			continue
		}
		w := measure(p.Title, 12, false)
		if x+24+w > s.Width-16 {
			x, y = left, y+24
		}
		id := "xy-plot-" + strconv.Itoa(i)
		tone := xyPalette[i%len(xyPalette)]
		mark := Item{Stroke: tone[0], StrokeWidth: 2, ID: id, Tip: p.Title, Line: m.plotLines[i]}
		if p.Bar {
			mark.Shape, mark.Bounds, mark.Fill = Box, Rect{x + 2, y + 5, 12, 10}, tone[1]
		} else {
			mark.Shape, mark.Points = Polyline, []Point{{x, y + 10}, {x + 16, y + 10}}
		}
		s.Add(mark, Item{Shape: Label, Bounds: Rect{x + 22, y, w, 20}, Text: p.Title, FontSize: 12,
			Fill: Ink, ID: id, Tip: p.Title, Line: m.plotLines[i]})
		x += w + 40
	}
	if x == left {
		return top
	}
	return y + 28
}

func (m *xyModel) drawPlots(s *Scene, area Rect, step float32, bars int) {
	bottom := area.Y + area.H
	slot := min(66, step*.7/float32(max(1, bars)))
	// Keep the strokes and their hit targets above all the bars, regardless
	// of source order. Colors and IDs still use the declaration index.
	barIndex := 0
	for _, bar := range []bool{true, false} {
		for i, p := range m.Plots {
			if p.Bar != bar {
				continue
			}
			name := p.Title
			if name == "" {
				name = "line "
				if bar {
					name = "bar "
				}
				name += strconv.Itoa(i + 1)
			}
			id, line := "xy-plot-"+strconv.Itoa(i), m.plotLines[i]
			tone := xyPalette[i%len(xyPalette)]
			pts := make([]Point, len(p.Points))
			for j, pt := range p.Points {
				x := area.X + (float32(j)+.5)*step
				y := bottom - float32((pt.Y-m.Y.Min)/(m.Y.Max-m.Y.Min))*area.H
				pts[j] = Point{x, y}
			}
			if !bar && len(pts) > 1 {
				s.Add(Item{Shape: Polyline, Points: pts, Stroke: tone[0], StrokeWidth: 2.5, ID: id, Tip: name, Line: line})
			}
			for j, pt := range pts {
				d := p.Points[j]
				it := Item{ID: id + "-" + strconv.Itoa(j), Line: line,
					Tip: fmt.Sprintf("%s · %s · %s", name, d.X, strconv.FormatFloat(d.Y, 'g', -1, 64))}
				if bar {
					x := pt.X + (float32(barIndex)-float32(bars-1)/2)*slot
					h := max(1.5, bottom-pt.Y)
					it.Shape, it.Bounds = Box, Rect{x - slot/2 + 2, bottom - h, slot - 4, h}
					it.Fill, it.Stroke, it.StrokeWidth, it.Radius = tone[1], tone[0], 1.5, min(3, h/2)
				} else {
					it.Shape, it.Bounds = Ellipse, Rect{pt.X - 5, pt.Y - 5, 10, 10}
					it.Fill, it.Stroke, it.StrokeWidth = tone[0], Background, 1.5
				}
				s.Add(it)
			}
			if bar {
				barIndex++
			}
		}
	}
}
