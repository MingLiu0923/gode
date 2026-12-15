package diagram

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/dagre"
	"github.com/f1sherb0y/mermaid-go/diagrams/flowchart"
	"github.com/f1sherb0y/mermaid-go/graph"
)

type flowModel struct {
	direction string
	nodes     []graphNode
	edges     []flowEdge
}

type flowEdge struct {
	from, to                         int
	line, minLen                     int
	label                            string
	dashed, thick, arrow, startArrow bool
}

// The upstream parser drops some of these directives. Detect them before
// parsing so a partially rendered chart is never presented as complete.
var flowDirectives = regexp.MustCompile(`(?i)(^|;)\s*(subgraph|direction|accTitle|accDescr|style|classDef|class|linkStyle|click|callback|href|link)\b`)
var graphMarkup = regexp.MustCompile("(?i)<[!/?a-z]|&(?:#\\d+|[a-z]+);|[\x60]|::(:|icon)|@\\s*\\{")

func parseFlowchart(src string) (Model, error) {
	model := &flowModel{}
	indices := make(map[string]int)
	header := ""
	// Native support is limited to independent, single-line statements.
	// Parsing each with the same header preserves the line of each edge,
	// even for duplicate labels, chains, and semicolon-separated statements.
	for n, raw := range strings.Split(src, "\n") {
		line := n + 1
		stmt := strings.TrimSpace(raw)
		if stmt == "" || strings.HasPrefix(stmt, "%%") {
			continue
		}
		if header == "" {
			header, stmt, _ = strings.Cut(stmt, ";")
			d, err := flowchart.Parse(header+"\n", nil)
			if err != nil {
				return nil, problem(Invalid, line, "Invalid flowchart direction")
			}
			model.direction = d.Direction
			if strings.TrimSpace(stmt) == "" {
				continue
			}
		}
		if flowDirectives.MatchString(stmt) || graphMarkup.MatchString(stmt) || strings.Contains(stmt, "[|") {
			return nil, problem(Unsupported, line, "Unsupported flowchart directive, markup or style")
		}
		// Chained '&' groups expand into a Cartesian product in the parser.
		if len(stmt) > 8192 || strings.Count(stmt, "&") > 32 {
			return nil, problem(Limit, line, "Flowchart statement too large")
		}
		data, err := flowchart.Parse(header+"\n"+stmt+"\n", nil)
		if err != nil {
			return nil, problem(Invalid, line, "Invalid flowchart statement")
		}
		for _, node := range data.Nodes {
			if node.IsGroup || node.ParentID != "" || node.LabelType == "markdown" || node.Icon != "" || node.Img != "" || strings.TrimSpace(node.CSSClasses) != "default" {
				return nil, problem(Unsupported, line, "Unsupported flowchart node")
			}
			if node.Label == "" || utf8.RuneCountInString(node.Label) > 512 {
				return nil, problem(Limit, line, "Empty or oversized flowchart label")
			}
			b := graphNode{id: node.ID, text: node.Label, line: line, fill: AccentSoft, stroke: Accent}
			switch node.Shape {
			case "squareRect":
				b.radius = 4
			case "roundedRect":
				b.radius = 9
			case "stadium":
				b.radius = -1
			case "circle", "doublecircle":
				b.shape, b.detail = Ellipse, node.Shape
			case "hexagon":
				b.shape = Polygon
			case "cylinder", "subroutine":
				b.detail = node.Shape
			case "diamond":
				b.shape, b.fill, b.stroke, b.bold = Diamond, PurpleSoft, Purple, true
			default:
				return nil, problem(Unsupported, line, "Unsupported flowchart shape %q", node.Shape)
			}
			if i, exists := indices[b.id]; exists {
				// An unadorned use of an ID is a reference, not a declaration.
				if node.Shape != "squareRect" || node.Label != node.ID || strings.Contains(stmt, b.id+"["+b.id+"]") {
					model.nodes[i] = b
				}
				continue
			}
			indices[b.id] = len(model.nodes)
			model.nodes = append(model.nodes, b)
		}
		for _, edge := range data.Edges {
			from, ok1 := indices[edge.Start]
			to, ok2 := indices[edge.End]
			if !ok1 || !ok2 {
				return nil, problem(Invalid, line, "Missing flowchart endpoint")
			}
			if (edge.Type != "arrow_point" && edge.Type != "arrow_open" && edge.Type != "double_arrow_point") ||
				edge.Thickness == "invisible" || edge.IsUserDefinedID || edge.LabelType == "markdown" || len(edge.Style) > 0 {
				return nil, problem(Unsupported, line, "Unsupported flowchart edge")
			}
			if utf8.RuneCountInString(edge.Label) > 128 {
				return nil, problem(Limit, line, "Flowchart edge label too long")
			}
			model.edges = append(model.edges, flowEdge{from: from, to: to, line: line, minLen: max(1, edge.Minlen), label: edge.Label,
				arrow: edge.Type != "arrow_open", startArrow: edge.Type == "double_arrow_point", dashed: edge.Thickness == "dotted", thick: edge.Thickness == "thick"})
		}
		if len(model.nodes) > MaxNodes || len(model.edges) > MaxEdges {
			return nil, problem(Limit, line, "Flowchart too large")
		}
	}
	if len(model.nodes) == 0 {
		return nil, problem(Invalid, 1, "Empty flowchart")
	}
	if err := model.validate(); err != nil {
		return nil, err
	}
	return model, nil
}

func (m *flowModel) validate() error {
	sinks, err := validateRanks(len(m.nodes), m.edges)
	for _, i := range sinks {
		if m.nodes[i].shape != Diamond {
			m.nodes[i].fill, m.nodes[i].stroke = SuccessSoft, Success
		}
	}
	return err
}

func validateRanks(n int, edges []flowEdge) (sinks []int, err error) {
	// Check acyclicity before layout. Also cap the number of intermediate
	// ranks spanned by edges: Dagre materializes a dummy node per rank.
	// Dagre's longest-path ranker works backwards, with all sinks at 0.
	out := make([]int, n)
	in := make([][]flowEdge, n)
	for _, e := range edges {
		out[e.from]++
		in[e.to] = append(in[e.to], e)
	}
	queue := []int{}
	ranks := make([]int, n)
	for i, d := range out {
		if d == 0 {
			queue = append(queue, i)
		}
		if d == 0 && len(in[i]) != 0 {
			sinks = append(sinks, i)
		}
	}
	for i := 0; i < len(queue); i++ {
		v := queue[i]
		for _, e := range in[v] {
			ranks[e.from] = max(ranks[e.from], ranks[v]+e.minLen)
			out[e.from]--
			if out[e.from] == 0 {
				queue = append(queue, e.from)
			}
		}
	}
	span := 0
	for _, e := range edges {
		if out[e.to] > 0 {
			return nil, problem(Unsupported, e.line, "Use compatibility preview for flowcharts with loops")
		}
		span += ranks[e.from] - ranks[e.to]
		if span > 4096 {
			return nil, problem(Limit, e.line, "Flowchart has too many edge crossings between ranks")
		}
	}
	return sinks, nil
}

type placedGraph struct {
	scene    *Scene
	nodes    []*dagre.Node
	edges    []*dagre.Edge
	edgeText [][]string
}

// Both flowcharts and relationship diagrams reserve space for measured
// node boxes and wrapped edge labels before asking Dagre for routes.
func placeGraph(boxes []graphBox, links []flowEdge, width float32, measure Measure, opt dagre.Options) (*placedGraph, error) {
	g := graph.New[*dagre.Node, *dagre.Edge](graph.Options{Multigraph: true})
	nodes := make([]*dagre.Node, len(boxes))
	for i, b := range boxes {
		nodes[i] = &dagre.Node{Width: float64(b.w), Height: float64(b.h)}
		// Synthetic keys avoid collisions with Dagre's private rank nodes.
		g.SetNode(strconv.Itoa(i), nodes[i])
	}
	edges := make([]*dagre.Edge, len(links))
	edgeText := make([][]string, len(links))
	wrappedLabels := 0
	for i, e := range links {
		l := dagre.NewEdge()
		l.MinLen, l.LabelPos = e.minLen, "c"
		if e.label != "" {
			lines, w := graphLines(e.label, max(90, min(160, width/4)), 12, false, measure)
			wrappedLabels += len(lines)
			if wrappedLabels > MaxItems || !(w >= 0 && w+16 < MaxDimension) {
				return nil, problem(Limit, e.line, "Graph edge label exceeds layout limits")
			}
			edgeText[i] = lines
			l.Width, l.Height = float64(w+16), float64(len(lines)*18+4)
		}
		edges[i] = l
		g.SetEdge(graph.Edge{V: strconv.Itoa(e.from), W: strconv.Itoa(e.to), Name: strconv.Itoa(i)}, l)
	}
	w, h, err := dagre.Layout(g, opt)
	if err != nil || !(w > 0 && h > 0) || math.IsInf(w+h, 0) {
		return nil, problem(Unsupported, 0, "Could not place flowchart nodes")
	}
	return &placedGraph{scene: &Scene{Width: float32(w), Height: float32(h)}, nodes: nodes, edges: edges, edgeText: edgeText}, nil
}

func (g *placedGraph) center(i int) Point {
	return Point{float32(g.nodes[i].X), float32(g.nodes[i].Y)}
}

func (g *placedGraph) route(i int, e flowEdge, boxes []graphBox) ([]Point, error) {
	l := g.edges[i]
	if len(l.Points) < 2 {
		return nil, problem(Unsupported, e.line, "Could not route flowchart edge")
	}
	pts := make([]Point, len(l.Points))
	for j, p := range l.Points {
		pts[j] = Point{float32(p.X), float32(p.Y)}
	}
	pts[0] = boxes[e.from].port(g.center(e.from), pts[1])
	pts[len(pts)-1] = boxes[e.to].port(g.center(e.to), pts[len(pts)-2])
	return pts, nil
}

func (g *placedGraph) labels(i int, e flowEdge, id string) ([]Item, error) {
	var labels []Item
	l := g.edges[i]
	if e.label != "" {
		if !l.HasXY {
			return nil, problem(Unsupported, e.line, "Could not place flowchart edge label")
		}
		r := Rect{float32(l.X - l.Width/2), float32(l.Y - l.Height/2), float32(l.Width), float32(l.Height)}
		labels = append(labels, Item{Shape: Box, Bounds: r, Fill: Background, Radius: 5})
		r.Y += 2
		r.H = 18
		for _, line := range g.edgeText[i] {
			labels = append(labels, Item{Shape: Label, Bounds: r, Fill: Ink, Text: line, FontSize: 12, ID: id, Line: e.line, Tip: e.label})
			r.Y += r.H
		}
	}

	return labels, nil
}

func (m *flowModel) Layout(width float32, measure Measure) (*Scene, error) {
	opt := dagre.DefaultOptions()
	opt.RankDir, opt.Ranker = m.direction, "longest-path"
	opt.MarginX, opt.MarginY = 16, 16
	opt.NodeSep, opt.RankSep = 28, 40
	if width < 600 {
		opt.RankSep = 28
	}
	boxes := make([]graphBox, len(m.nodes))
	for i, node := range m.nodes {
		boxes[i] = node.measure(max(110, min(190, width/4)), measure)
	}
	g, err := placeGraph(boxes, m.edges, width, measure, opt)
	if err != nil {
		return nil, err
	}
	s := g.scene
	var labels []Item
	for i, e := range m.edges {
		pts, err := g.route(i, e, boxes)
		if err != nil {
			return nil, err
		}
		id := "flow/edge/" + strconv.Itoa(i)
		stroke := float32(1.6)
		if e.thick {
			stroke = 3
		}
		s.Add(Item{Shape: Polyline, Points: pts, Stroke: Muted, StrokeWidth: stroke, Arrow: e.arrow, StartArrow: e.startArrow, Dashed: e.dashed, ID: id, Line: e.line, Tip: e.label})
		items, err := g.labels(i, e, id)
		if err != nil {
			return nil, err
		}
		labels = append(labels, items...)
	}
	s.Add(labels...)
	for i, b := range boxes {
		b.draw(s, g.center(i))
	}
	return s, nil
}
