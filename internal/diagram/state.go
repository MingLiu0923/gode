package diagram

import (
	"regexp"
	"strings"

	"github.com/f1sherb0y/mermaid-go/diagrams/state"
	"github.com/f1sherb0y/mermaid-go/render"
)

const stateEndpoint = `(\[\*\]|` + relationID + `)`

var (
	stateTransition = regexp.MustCompile(`^` + stateEndpoint + `\s*-->\s*` + stateEndpoint + `(?:\s*:\s*(.+))?$`)
	stateDecl       = regexp.MustCompile(`^(` + relationID + `)(?:\s*:\s*([^:]+))?$`)
	stateAlias      = regexp.MustCompile(`^state\s+"([^"]+)"\s+as\s+(` + relationID + `)$`)
)

func parseState(src string) (Model, error) {
	return parseRelations(src, "stateDiagram-v2", "rect", (*relationSource).stateStatement, state.Parse, verifyState)
}

func reservedStateID(name string) bool {
	return name == "root" || name == "root_start" || name == "root_end"
}

func (r *relationSource) stateStatement(s string, line int) error {
	if e := stateTransition.FindStringSubmatch(s); e != nil {
		if reservedStateID(e[1]) || reservedStateID(e[2]) {
			return problem(Unsupported, line, "Reserved state identifier")
		}
		// [*] has different identities at either end of a transition.
		if e[1] == "[*]" {
			e[1] = "root_start"
			i := r.node(e[1], line)
			r.nodes[i].shape = "stateStart"
		}
		if e[2] == "[*]" {
			e[2] = "root_end"
			// Preserve first-mention order even for "A --> [*]".
			r.node(e[1], line)
			i := r.node(e[2], line)
			r.nodes[i].shape = "stateEnd"
		}
		return r.edge(e[1], e[2], "", "arrow_barb", strings.TrimSpace(e[3]), false, line)
	}
	name, label := "", ""
	switch {
	case stateAlias.MatchString(s):
		a := stateAlias.FindStringSubmatch(s)
		name, label = a[2], a[1]
	case stateDecl.MatchString(s):
		d := stateDecl.FindStringSubmatch(s)
		name, label = d[1], strings.TrimSpace(d[2])
	case strings.HasSuffix(s, "-->") || strings.HasSuffix(s, ":"):
		return problem(Invalid, line, "Missing transition target or label")
	case strings.HasPrefix(s, "state \"") && strings.Count(s, "\"") == 1:
		return problem(Invalid, line, "Unclosed state quote")
	default:
		return problem(Unsupported, line, "Unsupported state or transition")
	}
	if reservedStateID(name) {
		return problem(Unsupported, line, "Reserved state identifier")
	}
	i := r.node(name, line)
	n := &r.nodes[i]
	if label != "" {
		if strings.ContainsAny(label, "<>*") || n.label != name {
			return problem(Unsupported, line, "Unsupported state description")
		}
		n.label = label
	}
	n.line = line
	return nil
}

func verifyState(n *relationNode, node *render.Node) bool {
	return n.name == node.ID && n.label == node.Label && len(node.Description) == 0 &&
		strings.TrimSpace(node.CSSClasses) == "statediagram-state"
}
