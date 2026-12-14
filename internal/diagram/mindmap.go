package diagram

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/diagrams/mindmap"
)

type mindNode struct {
	graphNode
	children []int
}

type mindModel []mindNode

func parseMindmap(src string) (Model, error) {
	for n, s := range strings.Split(src, "\n") {
		if graphMarkup.MatchString(s) {
			return nil, problem(Unsupported, n+1, "Mind map styles, markup and icons require compatibility preview")
		}
	}
	// ParseOutline is the same parser as mindmap.Parse, before it discards
	// source positions. Build the tree with a depth-bounded indentation stack.
	entries, err := mindmap.ParseOutline(src, "mindmap", false)
	if err != nil {
		var line int
		fmt.Sscanf(err.Error(), "line %d:", &line)
		return nil, problem(Invalid, line, "Invalid mind map outline")
	}
	if len(entries) == 0 {
		return nil, problem(Invalid, 1, "Empty mind map")
	}
	if len(entries) > MaxNodes {
		return nil, problem(Limit, entries[MaxNodes].Line, "Too many mind map nodes")
	}
	m := make(mindModel, len(entries))
	var parents []int
	for i, e := range entries {
		if strings.TrimSpace(e.Descr) == "" || e.Icon != "" || e.Class != "" {
			return nil, problem(Unsupported, e.Line, "Unsupported or empty mind map node")
		}
		if utf8.RuneCountInString(e.Descr) > 512 {
			return nil, problem(Limit, e.Line, "Mind map label too long")
		}
		for len(parents) > 0 && entries[parents[len(parents)-1]].Indent >= e.Indent {
			parents = parents[:len(parents)-1]
		}
		if len(parents) >= MaxDepth {
			return nil, problem(Limit, e.Line, "Mind map exceeds the nesting limit")
		}
		b := graphNode{id: "mind-" + strconv.Itoa(i), text: e.Descr, line: e.Line, radius: 8, bold: len(parents) < 2}
		switch e.Type {
		case mindmap.Default, mindmap.RoundedRect:
		case mindmap.Rect:
			b.radius = 3
		case mindmap.Circle:
			b.shape = Ellipse
		case mindmap.Hexagon:
			b.shape = Polygon
		default:
			return nil, problem(Unsupported, e.Line, "Unsupported mind map shape")
		}
		if i == 0 {
			b.fill, b.stroke = Accent, Accent
		} else {
			if len(parents) == 0 {
				return nil, problem(Invalid, e.Line, "Expected a single mind map root")
			}
			p := &m[parents[len(parents)-1]]
			if len(p.children) > 0 && entries[p.children[0]].Indent != e.Indent {
				return nil, problem(Unsupported, e.Line, "Ambiguous sibling indentation")
			}
			if len(parents) == 1 {
				palette := [...][2]Tone{{PurpleSoft, Purple}, {SuccessSoft, Success}, {AccentSoft, Accent}, {WarningSoft, Warning}}
				pair := palette[len(p.children)%len(palette)]
				b.fill, b.stroke = pair[0], pair[1]
			} else {
				b.fill, b.stroke = Surface, p.stroke
			}
			p.children = append(p.children, i)
		}
		m[i].graphNode = b
		parents = append(parents, i)
	}
	return m, nil
}

// Layout allocates non-overlapping bands bottom-up. Splitting contiguous
// branches at the most balanced boundary keeps the sibling order stable.
func (m mindModel) Layout(width float32, measure Measure) (*Scene, error) {
	const gapY, margin = float32(14), float32(16)
	gapX := max(float32(28), min(48, width*.06))
	boxes := make([]graphBox, len(m))
	subW, subH := make([]float32, len(m)), make([]float32, len(m))
	childH := make([]float32, len(m))
	for i := len(m) - 1; i >= 0; i-- {
		b := m[i].measure(max(90, min(185, width/5)), measure)
		boxes[i] = b
		subW[i] = b.w
		for _, kid := range m[i].children {
			subW[i] = max(subW[i], b.w+gapX+subW[kid])
			childH[i] += subH[kid] + gapY
		}
		childH[i] = max(0, childH[i]-gapY)
		subH[i] = max(b.h, childH[i])
	}
	kids := m[0].children
	split := 0
	if len(kids) > 1 {
		best := childH[0]
		sum := float32(0)
		for i, k := range kids[:len(kids)-1] {
			sum += subH[k] + gapY
			h := max(sum-gapY, childH[0]-sum)
			if h < best {
				split, best = i+1, h
			}
		}
	}
	sides := [2][]int{kids[:split], kids[split:]}
	var widths, heights [2]float32
	for side, roots := range sides {
		for _, k := range roots {
			widths[side] = max(widths[side], subW[k]+gapX)
			heights[side] += subH[k] + gapY
		}
		heights[side] = max(0, heights[side]-gapY)
	}
	s := &Scene{Width: 2*margin + widths[0] + boxes[0].w + widths[1], Height: 2*margin + max(boxes[0].h, heights[0], heights[1])}
	centers := make([]Point, len(m))
	centers[0] = Point{margin + widths[0] + boxes[0].w/2, s.Height / 2}
	var place func(int, []int, float32, float32)
	place = func(parent int, children []int, sign, top float32) {
		a := centers[parent]
		start := Point{a.X + sign*boxes[parent].w/2, a.Y}
		for _, k := range children {
			end := Point{start.X + sign*gapX, top + subH[k]/2}
			centers[k] = Point{end.X + sign*boxes[k].w/2, end.Y}
			s.Add(Item{Shape: Polyline, Points: mindConnector(start, end), Stroke: m[k].stroke, StrokeWidth: 1.8, ID: m[k].id, Tip: m[k].text, Line: m[k].line})
			place(k, m[k].children, sign, top+(subH[k]-childH[k])/2)
			top += subH[k] + gapY
		}
	}
	for i, roots := range sides {
		place(0, roots, float32(i*2-1), (s.Height-heights[i])/2)
	}
	for i, b := range boxes {
		b.draw(s, centers[i])
	}
	return s, nil
}

// Ease into each node horizontally at both ends of the branch.
func mindConnector(a, b Point) []Point {
	if a.Y == b.Y {
		return []Point{a, b}
	}
	points := make([]Point, 17)
	for i := range points {
		t := float32(i) / 16
		points[i] = Point{a.X + (b.X-a.X)*t, a.Y + (b.Y-a.Y)*t*t*(3-2*t)}
	}
	return points
}
