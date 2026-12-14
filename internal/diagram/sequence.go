package diagram

import (
	"fmt"
	"regexp"
	"strings"

	seq "github.com/f1sherb0y/mermaid-go/diagrams/sequence"
)

type sequenceModel struct {
	title            string
	titleLine, depth int
	actors           []seqActor
	events           []seqEvent
}

type seqActor struct {
	name   string
	line   int
	person bool
}

type seqEvent struct {
	kind           seq.Kind
	from, to, line int
	label          string
	placement      seq.Placement
}

type seqSource struct {
	titleLine, depth int
	actors           map[string]int
	events           []int
}

// A signal with + or - becomes two events in sequence.Parse. Index the
// original statement once for each event, without searching by label.
var seqArrow = regexp.MustCompile(`(?:<<)?--?(?:>>?|[xX)])\s*([+-]?)`)

func indexSequence(src string) (*seqSource, error) {
	index := &seqSource{actors: make(map[string]int)}
	var stack []int
	// The parser reports an unmatched deactivation without a line number.
	// Keep its source position while validating explicit and inline pairs.
	active := make(map[string][]int)
	for i, raw := range strings.Split(src, "\n") {
		line := i + 1
		s := strings.TrimSpace(raw)
		if s == "" || (strings.HasPrefix(s, "%%") && !strings.HasPrefix(s, "%%{")) || strings.HasPrefix(s, "#") || strings.EqualFold(s, "sequenceDiagram") {
			continue
		}
		if strings.ContainsAny(s, ";#") || strings.Contains(s, "@{") || strings.HasPrefix(s, "%%{") {
			return nil, problem(Unsupported, line, "Use one sequence statement per line without directives, metadata or entities")
		}
		fields := strings.Fields(s)
		word := strings.ToLower(fields[0])
		var id, op string
		switch word {
		case "title", "title:":
			index.titleLine = line
			continue
		case "actor", "participant":
			if len(fields) < 2 {
				return nil, problem(Invalid, line, "Missing participant ID")
			}
			if len(fields) > 2 && !strings.EqualFold(fields[2], "as") {
				return nil, problem(Unsupported, line, "Use a participant ID and an alias")
			}
			index.actors[fields[1]] = line
			if len(index.actors) > MaxNodes {
				return nil, problem(Limit, line, "Too many participants")
			}
			continue
		case "loop", "alt", "opt":
			stack = append(stack, line)
			if len(stack) > MaxDepth {
				return nil, problem(Limit, line, "Sequence groups are nested too deeply")
			}
			index.depth = max(index.depth, len(stack))
		case "end":
			if len(stack) == 0 || len(fields) != 1 {
				return nil, problem(Invalid, line, "Unexpected end of sequence group")
			}
			stack = stack[:len(stack)-1]
		case "autonumber":
			if len(fields) != 1 && !(len(fields) == 2 && strings.EqualFold(fields[1], "off")) {
				return nil, problem(Unsupported, line, "Custom sequence numbering requires compatibility preview")
			}
		case "activate", "deactivate":
			id, op = strings.TrimSpace(s[len(word):]), word
		case "else", "note":
		default:
			head, _, ok := strings.Cut(s, ":")
			a := seqArrow.FindStringSubmatchIndex(head)
			if !ok || a == nil || strings.Contains(head, "()") {
				return nil, problem(Unsupported, line, "Unsupported sequence statement or arrow")
			}
			switch head[a[2]:a[3]] {
			case "+":
				op, id = "activate", strings.TrimSpace(head[a[1]:])
			case "-":
				op, id = "deactivate", strings.TrimSpace(head[:a[0]])
			}
			if op != "" {
				index.events = append(index.events, line)
			}
		}
		switch op {
		case "activate":
			active[id] = append(active[id], line)
			if len(active[id]) > MaxDepth {
				return nil, problem(Limit, line, "Too many nested activations")
			}
		case "deactivate":
			if len(active[id]) == 0 {
				return nil, problem(Invalid, line, "Participant %s is not active", id)
			}
			active[id] = active[id][:len(active[id])-1]
		}
		index.events = append(index.events, line)
		if len(index.events) > MaxEdges {
			return nil, problem(Limit, line, "Sequence is too large")
		}
	}
	if len(stack) > 0 {
		return nil, problem(Invalid, stack[len(stack)-1], "Unclosed sequence group")
	}
	var missing *Diagnostic
	for id, starts := range active {
		if len(starts) > 0 && (missing == nil || starts[0] < missing.Line) {
			missing = &Diagnostic{Kind: Invalid, Line: starts[0], Message: "Missing deactivation for " + id}
		}
	}
	if missing != nil {
		return nil, missing
	}
	return index, nil
}

func parseSequence(src string) (Model, error) {
	index, err := indexSequence(src)
	if err != nil {
		return nil, err
	}
	d, err := seq.Parse(src, false)
	if err != nil {
		line := 1
		if n, _ := fmt.Sscanf(err.Error(), "sequence: parse error on line %d:", &line); n != 1 {
			_, _ = fmt.Sscanf(err.Error(), "sequence: lexical error on line %d:", &line)
		}
		return nil, problem(Invalid, line, "%v", err)
	}
	if len(d.Actors) == 0 {
		return nil, problem(Invalid, 1, "Sequence has no participants")
	}
	if len(d.Actors) > MaxNodes {
		return nil, problem(Limit, 1, "Too many participants")
	}
	if len(index.events) != len(d.Messages) {
		return nil, problem(Unsupported, 1, "Cannot map sequence events back to source")
	}
	m := &sequenceModel{title: d.Title, titleLine: index.titleLine, depth: index.depth}
	actorIndex := make(map[string]int, len(d.Actors))
	for i, a := range d.Actors {
		if a.Wrap {
			return nil, problem(Unsupported, index.actors[a.ID], "Wrapped participant labels require compatibility preview")
		}
		actorIndex[a.ID] = i
		m.actors = append(m.actors, seqActor{a.Description, index.actors[a.ID], a.Type == seq.TypeActor})
	}
	numbering, number := false, 0
	for i, event := range d.Messages {
		line := index.events[i]
		if event.Wrap {
			return nil, problem(Unsupported, line, "Wrapped messages require compatibility preview")
		}
		if event.Kind == seq.Autonumber {
			numbering = event.Visible
			continue
		}
		e := seqEvent{event.Kind, actorIndex[event.From], actorIndex[event.To], line, event.Text, event.Placement}
		for _, id := range []string{event.From, event.To} {
			if id == "" {
				continue
			}
			a := &m.actors[actorIndex[id]]
			if a.line == 0 {
				a.line = line
			}
		}
		switch e.kind {
		case seq.ActiveStart, seq.ActiveEnd, seq.LoopStart, seq.LoopEnd, seq.AltStart, seq.AltElse, seq.AltEnd, seq.OptStart, seq.OptEnd, seq.Note:
		case seq.Solid, seq.Dotted, seq.SolidOpen, seq.DottedOpen, seq.SolidCross, seq.DottedCross, seq.SolidPoint, seq.DottedPoint, seq.BidirectionalSolid, seq.BidirectionalDotted:
			if numbering {
				number++
				e.label = fmt.Sprintf("%d · %s", number, e.label)
			}
		default:
			return nil, problem(Unsupported, line, "Unsupported sequence event")
		}
		m.events = append(m.events, e)
	}
	return m, nil
}
