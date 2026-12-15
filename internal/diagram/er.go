package diagram

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/f1sherb0y/mermaid-go/diagrams/er"
	"github.com/f1sherb0y/mermaid-go/render"
)

const erID = `[\pL_][\pL\pN_.-]*`

var (
	erDecl      = regexp.MustCompile(`^(` + erID + `)(?:\s*\[\s*("[^"]+"|` + erID + `)\s*\])?\s*(\{.*)?$`)
	erRelation  = regexp.MustCompile(`^(` + erID + `)\s*(\|\||\|o|\}o|\}\|)(--|\.\.)(\|\||o\||o\{|\|\{)\s*(` + erID + `)\s*:\s*("[^"]*"|` + erID + `)$`)
	erAttribute = regexp.MustCompile(`(?i)^([\pL_][\pL\pN_.\[\](),-]*\??)\s+(` + erID + `)(?:\s+((?:PK|FK|UK)(?:\s*,\s*(?:PK|FK|UK))*))?(?:\s+"([^"]+)")?$`)
)

func parseER(src string) (Model, error) {
	return parseRelations(src, "erDiagram", "erBox", (*relationSource).erStatement, er.Parse, verifyEntity)
}

func (r *relationSource) erStatement(s string, line int) error {
	if strings.Count(s, "\"")%2 != 0 {
		return problem(Invalid, line, "Unclosed ER quote")
	}
	if r.block != nil {
		if s == "}" {
			r.block = nil
			return nil
		}
		return r.block.addAttribute(s, line)
	}
	if e := erRelation.FindStringSubmatch(s); e != nil {
		return r.edge(e[1], e[5], erCardinality(e[2]), erCardinality(e[4]), strings.Trim(e[6], "\""), e[3] == "..", line)
	}
	if d := erDecl.FindStringSubmatch(s); d != nil {
		i := r.node(d[1], line)
		n := &r.nodes[i]
		alias := strings.Trim(d[2], "\"")
		if alias != "" {
			if strings.ContainsAny(alias, "<>*") || strings.Contains(alias, "__") {
				return problem(Unsupported, line, "Formatted entity alias")
			}
			if n.label != n.name && n.label != alias {
				return problem(Unsupported, line, "Conflicting entity aliases")
			}
			n.label = alias
		}
		n.line = line
		switch {
		case d[3] == "{":
			r.block = n
		case strings.HasSuffix(d[3], "}"):
			if body := strings.TrimSpace(d[3][1 : len(d[3])-1]); body != "" {
				return n.addAttribute(body, line)
			}
		case d[3] != "":
			return problem(Unsupported, line, "Unsupported inline entity body")
		}
		return nil
	}
	if strings.HasSuffix(s, ":") {
		return problem(Invalid, line, "Missing ER relationship label")
	}
	return problem(Unsupported, line, "Unsupported entity or relationship")
}

func erCardinality(symbol string) string {
	switch symbol {
	case "||":
		return "only_one"
	case "|o", "o|":
		return "zero_or_one"
	case "}|", "|{":
		return "one_or_more"
	case "}o", "o{":
		return "zero_or_more"
	}
	return ""
}

func (n *relationNode) addAttribute(s string, line int) error {
	a := erAttribute.FindStringSubmatch(s)
	if a == nil {
		return problem(Unsupported, line, "Unsupported entity attribute")
	}
	keys := strings.Split(a[3], ",")
	for i, key := range keys {
		keys[i] = strings.TrimSpace(key)
	}
	n.rows = append(n.rows, relationRow{line: line, cells: [4]string{a[1], a[2], strings.Join(keys, ", "), a[4]}})
	return nil
}

func verifyEntity(n *relationNode, node *render.Node) bool {
	var alias string
	var attrs []struct {
		Type, Name, Comment string
		Keys                []string
	}
	if node.Label != n.name || node.CSSClasses != "default" || json.Unmarshal(node.Extra["alias"], &alias) != nil ||
		json.Unmarshal(node.Extra["attributes"], &attrs) != nil || len(attrs) != len(n.rows) {
		return false
	}
	if alias == "" {
		alias = node.Label
	}
	if n.label != alias {
		return false
	}
	for i, a := range attrs {
		if n.rows[i].cells != [4]string{a.Type, a.Name, strings.Join(a.Keys, ", "), a.Comment} {
			return false
		}
	}
	return true
}
