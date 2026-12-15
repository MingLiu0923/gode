package diagram

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/config"
	"github.com/f1sherb0y/mermaid-go/render"
)

// The source pass records declaration order and physical lines before the
// upstream parsers merge declarations, split member lists and rename nodes.
// Keep just the fields verified against render.Data in the immutable model.
type relationModel struct {
	direction string
	nodes     []relationNode
	edges     []relationEdge
}

type relationNode struct {
	name, label, shape string
	line               int
	rows               []relationRow
}

type relationRow struct {
	cells  [4]string // class member, or ER type/name/keys/comment
	line   int
	method bool
}

type relationEdge struct {
	flowEdge
	start, end string
	statement  string
	reverse    bool // swap the Dagre route back to the source direction
}

func (m *relationModel) EstimatedBytes() int {
	n := 96*cap(m.nodes) + 112*cap(m.edges)
	for _, node := range m.nodes {
		n += 80*cap(node.rows) + len(node.name) + len(node.label)
		for _, row := range node.rows {
			for _, cell := range row.cells {
				n += len(cell)
			}
		}
	}
	for _, e := range m.edges {
		n += len(e.label)
	}
	return n
}

type relationSource struct {
	*relationModel
	index map[string]int
	shape string
	block *relationNode
}

const relationID = `[\pL_][\pL\pN_]*`

var (
	relationDir       = regexp.MustCompile(`^direction\s+(TB|BT|RL|LR)$`)
	relationErrorLine = regexp.MustCompile(`line (\d+)`)
)

func parseRelations(src, header, shape string,
	read func(*relationSource, string, int) error,
	parse func(string, *config.Config) (*render.Data, error),
	verify func(*relationNode, *render.Node) bool,
) (Model, error) {
	m := &relationModel{direction: "TB"}
	r := &relationSource{relationModel: m, shape: shape, index: map[string]int{}}
	lines := strings.Split(src, "\n")
	first, depth := 0, 0
	var unsupported error
	for i, raw := range lines {
		line, s := i+1, strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if first == 0 {
			if !strings.EqualFold(s, header) {
				return nil, problem(Unsupported, line, "Unsupported %s header", header)
			}
			first, lines[i] = line, header
			continue
		}
		// Bound unsupported composite diagrams as well. An ER crow's foot
		// within a relationship is not an opening brace.
		if strings.HasSuffix(s, "{") || strings.HasPrefix(s, "subgraph ") {
			depth++
			if depth > MaxDepth {
				return nil, problem(Limit, line, "Diagram nesting too deep")
			}
		} else if s == "}" || s == "end" {
			depth = max(0, depth-1)
		}
		if unsupported != nil {
			continue
		}
		if strings.ContainsAny(s, ";\r") || strings.Contains(s, "%%") || graphMarkup.MatchString(s) {
			unsupported = problem(Unsupported, line, "Unsupported %s markup or statement", header)
			continue
		}
		if r.block == nil {
			if d := relationDir.FindStringSubmatch(s); d != nil {
				m.direction = d[1]
				continue
			}
		}
		numEdges := len(m.edges)
		if err := read(r, s, line); err != nil {
			if d, ok := err.(*Diagnostic); ok && d.Kind == Unsupported {
				unsupported = err
				continue
			}
			return nil, err
		}
		if len(m.edges) > numEdges {
			m.edges[numEdges].statement = s
		}
		if len(m.nodes) > MaxNodes || len(m.edges) > MaxEdges {
			return nil, problem(Limit, line, "%s exceeds node or relationship limit", header)
		}
	}
	if unsupported != nil {
		return nil, unsupported
	}
	if r.block != nil {
		return nil, problem(Invalid, r.block.line, "Unclosed %s block", header)
	}
	if len(m.nodes) == 0 {
		return nil, problem(Invalid, first, "Empty %s", header)
	}
	for _, n := range m.nodes {
		if utf8.RuneCountInString(n.label) > 512 {
			return nil, problem(Limit, n.line, "Node label too long")
		}
		for _, row := range n.rows {
			for _, cell := range row.cells {
				if utf8.RuneCountInString(cell) > 512 {
					return nil, problem(Limit, row.line, "Member or attribute too long")
				}
			}
		}
	}
	if shape == "erBox" {
		aliases := make(map[string]int)
		for _, n := range m.nodes {
			if n.name == n.label {
				continue
			}
			if i, ok := r.index[n.label]; ok {
				return nil, problem(Unsupported, max(n.line, m.nodes[i].line), "Entity alias conflicts with another entity")
			}
			if prev, ok := aliases[n.label]; ok {
				return nil, problem(Unsupported, max(prev, n.line), "Conflicting entity aliases")
			}
			aliases[n.label] = n.line
		}
	}
	if err := m.orient(); err != nil {
		return nil, err
	}
	data, err := parse(strings.Join(lines[first-1:], "\n")+"\n", config.Defaults())
	if err != nil {
		line := first
		if match := relationErrorLine.FindStringSubmatch(err.Error()); match != nil {
			n, _ := strconv.Atoi(match[1])
			line = min(len(lines), first+n-1)
		}
		return nil, problem(Unsupported, line, "Use compatibility preview for this %s syntax", header)
	}
	if len(m.nodes) != len(data.Nodes) || len(m.edges) != len(data.Edges) || data.Direction != m.direction {
		return nil, problem(Unsupported, first, "Could not match all %s statements", header)
	}
	for i, node := range data.Nodes {
		n := &m.nodes[i]
		if node.IsGroup || node.ParentID != "" || node.Shape != n.shape || len(node.CSSStyles) != 0 || !verify(n, node) {
			return nil, problem(Unsupported, n.line, "Could not match %s declaration", header)
		}
	}
	for i, e := range data.Edges {
		want := m.edges[i]
		if e.Start != data.Nodes[want.from].ID || e.End != data.Nodes[want.to].ID || e.Label != want.label ||
			e.ArrowTypeStart != want.start || e.ArrowTypeEnd != want.end || (e.Pattern == "dashed") != want.dashed {
			return nil, problem(Unsupported, want.line, "Could not match %s relationship", header)
		}
	}
	return m, nil
}

func (r *relationSource) node(name string, line int) int {
	if i, ok := r.index[name]; ok {
		return i
	}
	i := len(r.nodes)
	r.index[name] = i
	r.nodes = append(r.nodes, relationNode{name: name, label: name, line: line, shape: r.shape})
	return i
}

func (r *relationSource) edge(from, to, start, end, label string, dashed bool, line int) error {
	if utf8.RuneCountInString(label) > 128 {
		return problem(Limit, line, "Relationship label too long")
	}
	if strings.ContainsAny(label, "<>*`") || strings.Contains(label, "__") {
		return problem(Unsupported, line, "Formatted relationship label")
	}
	e := flowEdge{from: r.node(from, line), to: r.node(to, line), line: line, minLen: 1, label: label, dashed: dashed}
	r.edges = append(r.edges, relationEdge{flowEdge: e, start: start, end: end})
	return nil
}

// Reverse only DFS back edges in the layout graph. A reciprocal transition
// then occupies its own named parallel edge with its own measured label.
// The original endpoint order stays intact for validation and rendering.
func (m *relationModel) orient() error {
	out := make([][]int, len(m.nodes))
	for i, e := range m.edges {
		if e.from == e.to {
			return problem(Unsupported, e.line, "Self-loop needs compatibility preview")
		}
		out[e.from] = append(out[e.from], i)
	}
	status := make([]byte, len(m.nodes))
	var visit func(int) error
	visit = func(v int) error {
		status[v] = 1
		for _, i := range out[v] {
			e := &m.edges[i]
			switch status[e.to] {
			case 0:
				if err := visit(e.to); err != nil {
					return err
				}
			case 1:
				if e.end != "arrow_barb" {
					return problem(Unsupported, e.line, "Cyclic relationship needs compatibility preview")
				}
				e.reverse = true
			}
		}
		status[v] = 2
		return nil
	}
	for i := range m.nodes {
		if status[i] == 0 {
			if err := visit(i); err != nil {
				return err
			}
		}
	}
	_, err := validateRanks(len(m.nodes), m.layoutEdges())
	return err
}

func (m *relationModel) layoutEdges() []flowEdge {
	edges := make([]flowEdge, len(m.edges))
	for i, e := range m.edges {
		edges[i] = e.flowEdge
		if e.reverse {
			edges[i].from, edges[i].to = e.to, e.from
		}
	}
	return edges
}
