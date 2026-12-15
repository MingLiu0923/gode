package diagram

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/f1sherb0y/mermaid-go/diagrams/class"
	"github.com/f1sherb0y/mermaid-go/render"
)

var (
	classDecl     = regexp.MustCompile(`^class\s+(` + relationID + `)\s*(\{.*)?$`)
	classOutside  = regexp.MustCompile(`^(` + relationID + `)\s*:\s*(.+)$`)
	classRelation = regexp.MustCompile(`^(` + relationID + `)\s*(<\||<)?(--|\.\.)(\|>|>)?\s*(` + relationID + `)(?:\s*:\s*([^:]+))?$`)
	classField    = regexp.MustCompile(`^[+#~-]?\s*[\pL\pN_][\pL\pN_ .:\[\]]*$`)
	classMethod   = regexp.MustCompile(`^([+#~-]?\s*[\pL\pN_ .]+)\(([\pL\pN_ .,:\[\]]*)\)(?:\s+([\pL\pN_ .\[\]]+))?$`)
)

func parseClass(src string) (Model, error) {
	return parseRelations(src, "classDiagram", "classBox", (*relationSource).classStatement, class.Parse, verifyClass)
}

func (r *relationSource) classStatement(s string, line int) error {
	if r.block != nil {
		if s == "}" {
			r.block = nil
			return nil
		}
		return r.block.addMember(s, line)
	}
	if d := classDecl.FindStringSubmatch(s); d != nil {
		i := r.node(d[1], line)
		n := &r.nodes[i]
		n.line = line
		switch {
		case d[2] == "{":
			r.block = n
		case strings.HasSuffix(d[2], "}"):
			if body := strings.TrimSpace(d[2][1 : len(d[2])-1]); body != "" {
				return n.addMember(body, line)
			}
		case d[2] != "":
			return problem(Unsupported, line, "Unsupported inline class body")
		}
		return nil
	}
	if m := classOutside.FindStringSubmatch(s); m != nil {
		i := r.node(m[1], line)
		return r.nodes[i].addMember(m[2], line)
	}
	if e := classRelation.FindStringSubmatch(s); e != nil && (e[2] == "" || e[4] == "") {
		marker := func(symbol string) string {
			switch symbol {
			case "<|", "|>":
				return "extension"
			case "<", ">":
				return "dependency"
			default:
				return "none"
			}
		}
		return r.edge(e[1], e[5], marker(e[2]), marker(e[4]), strings.TrimSpace(e[6]), e[3] == "..", line)
	}
	if strings.HasSuffix(s, "-->") || strings.HasSuffix(s, "<|--") {
		return problem(Invalid, line, "Missing relationship endpoint")
	}
	return problem(Unsupported, line, "Unsupported class declaration or relationship")
}

func (n *relationNode) addMember(s string, line int) error {
	row := relationRow{line: line}
	switch {
	case classField.MatchString(s):
		row.cells[0] = s
	case classMethod.MatchString(s):
		m := classMethod.FindStringSubmatch(s)
		row.method = true
		row.cells[0] = m[1] + "(" + strings.TrimSpace(m[2]) + ")"
		if m[3] != "" {
			row.cells[0] += " : " + m[3]
		}
	default:
		return problem(Unsupported, line, "Unsupported class member")
	}
	n.rows = append(n.rows, row)
	return nil
}

func verifyClass(n *relationNode, node *render.Node) bool {
	if node.ID != n.name || node.Label != n.label || node.CSSClasses != "default" {
		return false
	}
	// mermaid-go escapes the visibility prefix for Markdown and partitions
	// the two lists. Match each occurrence within its own list in order.
	rows := make([]relationRow, 0, len(n.rows))
	for _, key := range []string{"members", "methods"} {
		var members []struct{ Text, Classifier string }
		if json.Unmarshal(node.Extra[key], &members) != nil {
			return false
		}
		i := 0
		for _, row := range n.rows {
			if row.method != (key == "methods") {
				continue
			}
			if i >= len(members) || members[i].Classifier != "" || strings.TrimPrefix(members[i].Text, "\\") != row.cells[0] {
				return false
			}
			rows = append(rows, row)
			i++
		}
		if i != len(members) {
			return false
		}
	}
	n.rows = rows
	return true
}
