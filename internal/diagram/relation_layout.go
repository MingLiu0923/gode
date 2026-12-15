package diagram

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/f1sherb0y/mermaid-go/dagre"
)

const (
	relationTitleHeight = 38
	relationRowHeight   = 27
	relationFont        = 12
)

// Class fields and signatures stay intact. An ER column is as wide as its
// widest attribute. Wide tables scroll along with the rest of the canvas.
func (n *relationNode) measure(id string, width float32, measure Measure) (graphBox, [4]float32) {
	node := graphNode{id: id, text: n.label, line: n.line, fill: AccentSoft, stroke: Accent, bold: true}
	var columns [4]float32
	switch n.shape {
	case "stateStart", "stateEnd":
		node.shape, node.text = Ellipse, "[*]"
		return graphBox{graphNode: node, w: 22, h: 22}, columns
	case "rect":
		node.radius = 9
		return node.measure(max(100, min(200, width/3)), measure), columns
	}
	box := graphBox{graphNode: node, w: max(94, measure(n.label, graphFont, true)+28), h: relationTitleHeight + float32(len(n.rows))*relationRowHeight}
	for _, row := range n.rows {
		for i, text := range row.cells {
			if text != "" {
				columns[i] = max(columns[i], measure(text, relationFont, false)+20)
			}
		}
	}
	box.w = max(box.w, columns[0]+columns[1]+columns[2]+columns[3])
	return box, columns
}

func (n *relationNode) draw(s *Scene, c Point, b graphBox, columns [4]float32) {
	frame := Rect{c.X - b.w/2, c.Y - b.h/2, b.w, b.h}
	switch n.shape {
	case "rect":
		b.draw(s, c)
		return
	case "stateStart", "stateEnd":
		it := Item{Shape: Ellipse, Bounds: frame, ID: b.id, Line: n.line, Tip: b.text, Stroke: Ink, StrokeWidth: 2, Fill: Ink}
		if n.shape == "stateEnd" {
			it.Fill = Background
			s.Add(it)
			it.Bounds = Rect{c.X - 6, c.Y - 6, 12, 12}
			it.Fill = Ink
		}
		s.Add(it)
		return
	}
	color, fill := Accent, AccentSoft
	if n.shape == "erBox" {
		color, fill = Purple, PurpleSoft
	}
	s.Add(Item{Shape: Box, Bounds: frame, Fill: fill, Stroke: color, StrokeWidth: 1.4, ID: b.id, Line: n.line, Tip: b.text},
		Item{Shape: Label, Bounds: Rect{frame.X, frame.Y, b.w, relationTitleHeight}, FontSize: graphFont, Bold: true, Fill: Ink, Text: b.text, ID: b.id, Tip: b.text, Line: n.line})
	y := frame.Y + relationTitleHeight
	for j, row := range n.rows {
		id := b.id + "/" + strconv.Itoa(j)
		tip := strings.TrimSpace(strings.Join(row.cells[:], " "))
		r := Rect{frame.X + 1, y, b.w - 2, relationRowHeight - 1}
		s.Add(Item{Shape: Box, Bounds: r, Fill: Background, ID: id, Line: row.line, Tip: tip})
		stroke := Border
		if j == 0 || row.method != n.rows[j-1].method {
			stroke = color
		}
		s.Add(Item{Shape: Polyline, Points: []Point{{frame.X, y}, {frame.X + b.w, y}}, Stroke: stroke, StrokeWidth: 1})
		x := frame.X
		for i, text := range row.cells {
			if text != "" {
				s.Add(Item{Shape: Label, Bounds: Rect{x + 10, y, columns[i] - 20, relationRowHeight}, FontSize: relationFont, Fill: Ink, Align: Left, Text: text, ID: id, Line: row.line, Tip: tip})
			}
			x += columns[i]
		}
		y += relationRowHeight
	}
}

func (m *relationModel) Layout(width float32, measure Measure) (*Scene, error) {
	boxes := make([]graphBox, len(m.nodes))
	cols := make([][4]float32, len(m.nodes))
	nodeItems := 0
	for i, n := range m.nodes {
		boxes[i], cols[i] = n.measure("relation/node/"+strconv.Itoa(i), width, measure)
		if b := boxes[i]; !(b.w > 0 && b.w < MaxDimension && b.h > 0 && b.h < MaxDimension) {
			return nil, problem(Limit, n.line, "Relationship node too large")
		}
		// State labels may wrap to one item per rune. Stop before
		// accumulating unbounded line arrays or invoking Dagre.
		nodeItems += 1 + len(boxes[i].lines)
		if nodeItems > MaxItems {
			return nil, problem(Limit, n.line, "Too many relationship drawing items")
		}
	}
	opt := dagre.DefaultOptions()
	opt.RankDir, opt.Ranker = m.direction, "longest-path"
	opt.MarginX, opt.MarginY = 18, 18
	opt.NodeSep, opt.RankSep, opt.EdgeSep = 36, 88, 36
	edges := m.layoutEdges()
	horizontal := m.direction == "RL" || m.direction == "LR"
	ports, err := relationPorts(boxes, edges, horizontal)
	if err != nil {
		return nil, err
	}
	g, err := placeGraph(boxes, edges, width, measure, opt)
	if err != nil {
		if d, ok := err.(*Diagnostic); ok && d.Kind == Limit {
			return nil, err
		}
		return nil, problem(Unsupported, m.nodes[0].line, "Could not place relationship nodes")
	}
	s := g.scene
	if !(s.Width < MaxDimension && s.Height < MaxDimension) {
		return nil, problem(Limit, m.nodes[0].line, "Relationship diagram too large")
	}
	routes, err := g.relationRoutes(ports, edges, boxes, m.direction, horizontal)
	if err != nil {
		return nil, err
	}
	var labels []Item
	for i, e := range m.edges {
		pts := routes[i]
		if e.reverse {
			slices.Reverse(pts)
		}
		id := "relation/edge/" + strconv.Itoa(i)
		tip := e.label
		if tip == "" {
			tip = e.statement
		}
		it := Item{Shape: Polyline, Points: pts, Stroke: Muted, StrokeWidth: 1.6, Dashed: e.dashed, ID: id, Line: e.line, Tip: tip}
		s.Add(it)
		last := len(pts) - 1
		if !drawRelationMarker(s, it, e.start, &pts[0], pts[1]) || !drawRelationMarker(s, it, e.end, &pts[last], pts[last-1]) {
			return nil, problem(Unsupported, e.line, "Could not place relationship marker")
		}
		items, err := g.labels(i, e.flowEdge, id)
		if err != nil {
			return nil, err
		}
		if len(items) > 0 {
			items[0].ID, items[0].Line, items[0].Tip = id, e.line, tip
			labels = append(labels, items...)
		}
		if len(s.Items)+len(labels) > MaxItems {
			return nil, problem(Limit, e.line, "Too many relationship drawing items")
		}
	}
	s.Add(labels...)
	for i, n := range m.nodes {
		n.draw(s, g.center(i), boxes[i], cols[i])
		if len(s.Items) > MaxItems {
			return nil, problem(Limit, n.line, "Too many relationship drawing items")
		}
	}
	return s, nil
}

// Reserve room on the two rank-facing sides of each box before handing
// a crowded multigraph to Dagre. The widest ER and UML marks are 14px.
func relationPorts(boxes []graphBox, edges []flowEdge, horizontal bool) ([][]int, error) {
	ports := make([][]int, 2*len(boxes))
	for i, e := range edges {
		for _, side := range [2]int{2 * e.from, 2*e.to + 1} {
			b := boxes[side/2]
			length, gap := b.w, float32(18)
			if horizontal {
				length = b.h
			}
			if b.radius > 0 {
				gap = 11
			}
			capacity := 1 + int((length-18)/gap)
			if b.shape == Ellipse {
				capacity = 3 // one central and two radial ports on a state endpoint
			}
			if len(ports[side]) >= capacity {
				return nil, problem(Unsupported, e.line, "Too many relationships on a node side")
			}
			ports[side] = append(ports[side], i)
		}
	}
	return ports, nil
}

// Route the last stretch perpendicular to each rectangular node. Using
// Dagre's diagonal directly can hide half of a crow's foot behind the box.
// Sorting by the next bend preserves the channel order of parallel edges.
func (g *placedGraph) relationRoutes(ports [][]int, edges []flowEdge, boxes []graphBox, dir string, horizontal bool) ([][]Point, error) {
	routes := make([][]Point, len(edges))
	for i, e := range edges {
		p, err := g.route(i, e, boxes)
		if err != nil {
			return nil, err
		}
		routes[i] = p
	}
	for side, ids := range ports {
		b := boxes[side/2]
		if len(ids) == 0 {
			continue
		}
		start := side%2 == 0
		sign := float32(1)
		if dir == "BT" || dir == "RL" {
			sign = -1
		}
		if !start {
			sign = -sign
		}
		c := g.center(side / 2)
		across := func(i int) float32 {
			p := routes[i]
			point := p[1]
			if !start {
				point = p[len(p)-2]
			}
			if horizontal {
				return point.Y
			}
			return point.X
		}
		sort.SliceStable(ids, func(i, j int) bool { return across(ids[i]) < across(ids[j]) })
		length := b.w
		if horizontal {
			length = b.h
		}
		gap := min(32, (length-18)/float32(max(1, len(ids)-1)))
		for k, i := range ids {
			slot := float32(k) - float32(len(ids)-1)/2
			at := func(d float32) Point {
				along, offset := b.h/2+d, gap*slot
				if horizontal {
					along = b.w/2 + d
				}
				if b.shape == Ellipse {
					// Keep arrow tips on the perimeter when several
					// transitions lead into the same final state.
					sin, cos := math.Sincos(float64(slot) * math.Pi / 4)
					along, offset = along*float32(cos), along*float32(sin)
				}
				if horizontal {
					return Point{c.X + sign*along, c.Y + offset}
				}
				return Point{c.X + offset, c.Y + sign*along}
			}
			p := routes[i]
			if start {
				p[0] = at(26)
				routes[i] = append([]Point{at(0)}, p...)
			} else {
				p[len(p)-1] = at(26)
				routes[i] = append(p, at(0))
			}
		}
	}
	return routes, nil
}

// The local x axis points from the node toward the edge interior. Markers
// follow the endpoint tangent even on a reversed route. Move the shaft back
// so that dashed lines don't show through an open marker.
func drawRelationMarker(s *Scene, it Item, kind string, port *Point, inside Point) bool {
	if kind == "" || kind == "none" {
		return true
	}
	dx, dy := inside.X-port.X, inside.Y-port.Y
	length := float32(math.Hypot(float64(dx), float64(dy)))
	if !(length > 24) {
		return false
	}
	dx, dy = dx/length, dy/length
	at := func(x, y float32) Point {
		return Point{port.X + x*dx - y*dy, port.Y + x*dy + y*dx}
	}
	it.Dashed = false
	line := func(points ...Point) {
		it.Points = points
		s.Add(it)
	}
	switch kind {
	case "extension", "arrow_barb":
		size := float32(10)
		it.Shape, it.Fill = Polygon, Muted
		if kind == "extension" {
			size, it.Fill = 14, Background
		}
		line(*port, at(size, size/2), at(size, -size/2))
		*port = at(size, 0)
	case "dependency":
		line(at(10, -5), *port, at(10, 5))
		line(*port, at(10, 0))
		*port = at(10, 0)
	case "only_one", "one_or_more", "zero_or_one", "zero_or_more":
		// The inner symbol describes the maximum (one or many), the
		// outer symbol the minimum (zero or one).
		if kind == "one_or_more" || kind == "zero_or_more" {
			line(at(2, -7), at(12, 0), at(2, 7))
		} else {
			line(at(6, -7), at(6, 7))
		}
		if kind == "zero_or_one" || kind == "zero_or_more" {
			line(*port, at(13, 0))
			c := at(18, 0)
			it.Shape, it.Bounds, it.Points, it.Fill = Ellipse, Rect{c.X - 5, c.Y - 5, 10, 10}, nil, Background
			s.Add(it)
			*port = at(23, 0)
		} else {
			line(at(17, -7), at(17, 7))
			line(*port, at(17, 0))
			*port = at(17, 0)
		}
	default:
		return false
	}
	return true
}
