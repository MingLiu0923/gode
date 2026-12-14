package diagram

import (
	"math"
	"strings"
	"unicode"
)

// Flowcharts and mind maps use the same measured nodes. Keep semantic
// identity and the source line independent of the displayed (wrapped) label.
type graphNode struct {
	id, text     string
	line         int
	shape        Shape
	detail       string // extra geometry for compound shapes
	radius       float32
	fill, stroke Tone
	bold         bool
}

type graphBox struct {
	graphNode
	w, h  float32
	lines []string
}

const (
	graphFont       = 13
	graphLineHeight = 19
)

func graphLines(text string, limit, size float32, bold bool, m Measure) (lines []string, textWidth float32) {
	// Break long labels at spaces when possible and between runes for CJK.
	for _, part := range strings.Split(text, "\n") {
		s := []rune(part)
		for len(s) > 0 {
			end := len(s)
			if m(string(s), size, bold) > limit {
				lo, hi := 1, len(s)
				for lo+1 < hi {
					mid := (lo + hi) / 2
					if m(string(s[:mid]), size, bold) <= limit {
						lo = mid
					} else {
						hi = mid
					}
				}
				end = lo
				for i := lo - 1; i > lo/2; i-- {
					if unicode.IsSpace(s[i]) {
						end = i + 1
						break
					}
				}
			}
			line := strings.TrimSpace(string(s[:end]))
			s = s[end:]
			if line != "" {
				lines = append(lines, line)
				textWidth = max(textWidth, m(line, size, bold))
			}
		}
	}
	return lines, textWidth
}

func (n graphNode) measure(limit float32, m Measure) graphBox {
	lines, textWidth := graphLines(n.text, limit, graphFont, n.bold, m)
	b := graphBox{graphNode: n, lines: lines}
	th := float32(len(b.lines)) * graphLineHeight
	b.w, b.h = max(70, textWidth+28), max(40, th+18)
	switch n.shape {
	case Diamond:
		b.h = max(72, th*2+26)
		b.w = max(98, (textWidth+16)/(1-th/b.h))
	case Ellipse:
		d := max(60, float32(math.Hypot(float64(textWidth), float64(th)))+24)
		b.w, b.h = d, d
	case Polygon:
		b.w += 16
	}
	switch b.detail {
	case "cylinder":
		b.h += 14
	case "subroutine":
		b.w += 10
	}
	if b.radius < 0 {
		b.radius = b.h / 2
	}
	return b
}

func (b graphBox) draw(scene *Scene, center Point) {
	frame := Rect{center.X - b.w/2, center.Y - b.h/2, b.w, b.h}
	outline := Item{Shape: b.shape, Bounds: frame, Radius: b.radius, Fill: b.fill, Stroke: b.stroke, StrokeWidth: 1.35, Line: b.line, ID: b.id, Tip: b.text}
	x, y0 := frame.X, frame.Y
	if b.shape == Polygon {
		outline.Points = []Point{{x, center.Y}, {x + 12, y0}, {x + b.w - 12, y0}, {x + b.w, center.Y}, {x + b.w - 12, y0 + b.h}, {x + 12, y0 + b.h}}
	}
	y := center.Y - float32(len(b.lines))*graphLineHeight/2
	switch b.detail {
	case "cylinder":
		// A front wall with a rounded lower edge and a separate top cap.
		wall := outline
		wall.Shape = Polygon
		wall.Points = []Point{{x, y0 + 6}, {x + b.w, y0 + 6}}
		for i := range 21 {
			a := float64(i) * math.Pi / 20
			wall.Points = append(wall.Points, Point{center.X + b.w/2*float32(math.Cos(a)), y0 + b.h - 6 + 6*float32(math.Sin(a))})
		}
		outline.Shape, outline.Bounds.H = Ellipse, 12
		scene.Add(wall, outline)
		y += 4
	case "doublecircle":
		scene.Add(outline)
		outline.Bounds = Rect{x + 4, y0 + 4, b.w - 8, b.h - 8}
		outline.Fill = None
		scene.Add(outline)
	case "subroutine":
		scene.Add(outline)
		for _, xx := range []float32{x + 8, x + b.w - 8} {
			scene.Add(Item{Shape: Polyline, Points: []Point{{xx, y0}, {xx, y0 + b.h}}, Stroke: b.stroke, StrokeWidth: 1.2})
		}
	default:
		scene.Add(outline)
	}
	color := Ink
	if b.fill == Accent {
		color = OnAccent
	}
	for _, line := range b.lines {
		scene.Add(Item{Shape: Label, Bounds: Rect{frame.X, y, b.w, graphLineHeight}, Fill: color, FontSize: graphFont, Bold: b.bold, Text: line, Line: b.line, ID: b.id, Tip: b.text})
		y += graphLineHeight
	}
}

// port places the end of an edge on the outline instead of the bounding
// rectangle. In particular, a diagonal arrow must touch its decision node.
func (b graphBox) port(center, toward Point) Point {
	dx, dy := toward.X-center.X, toward.Y-center.Y
	x, y := math.Abs(float64(dx*2/b.w)), math.Abs(float64(dy*2/b.h))
	scale := max(x, y)
	switch b.shape {
	case Diamond:
		scale = x + y
	case Ellipse:
		scale = math.Hypot(x, y)
	case Polygon:
		scale = max(y, x+24*y/float64(b.w))
	}
	if scale == 0 {
		return center
	}
	return Point{center.X + dx/float32(scale), center.Y + dy/float32(scale)}
}
