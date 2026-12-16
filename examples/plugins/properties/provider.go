// Package properties demonstrates a native editor implemented entirely with
// the plugin SDK. Values are spliced into the original byte ranges on save.
package properties

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	gp "gode/pkg/godeplugin"
)

type Provider struct{}

type field struct {
	key, original, value, group string
	start, end                  int
	bare                        bool
	choices                     []gp.Option
}

type change struct {
	index         int
	before, after string
	id            string
}

type tabState struct {
	selected string
	version  uint64
}

type document struct {
	src      string
	fields   []field
	groups   []gp.Option
	views    map[string]tabState
	revision uint64
	history  []change
	frontier string
	cursor   int
	readOnly bool
}

func unsupported(line int) error {
	return &gp.RPCError{Code: gp.CodeUnsupported, Message: fmt.Sprintf("Use the source editor for this properties syntax (line %d)", line)}
}

func (Provider) Open(ctx context.Context, req gp.OpenRequest, src gp.Snapshot) (gp.Session, gp.State, error) {
	if src == nil || src.Size() > gp.MaxViewBytes {
		return nil, gp.State{}, &gp.RPCError{Code: gp.CodeUnsupported, Message: "This form supports files up to 1 MiB"}
	}
	data, err := io.ReadAll(io.NewSectionReader(src, 0, src.Size()))
	if err != nil {
		return nil, gp.State{}, err
	}
	d := &document{src: string(data), readOnly: req.Mode == "read", views: map[string]tabState{}, frontier: "initial"}
	if err := d.parse(ctx); err != nil {
		return nil, gp.State{}, err
	}
	return d, d.state(), nil
}

// Reject multiline values rather than flattening continuations. Keep comments,
// separators, key escapes, BOM, mixed line endings and duplicate keys intact.
func (d *document) parse(ctx context.Context) error {
	if !utf8.ValidString(d.src) || strings.IndexByte(d.src, 0) >= 0 {
		return unsupported(1)
	}
	pos := 0
	if strings.HasPrefix(d.src, "\ufeff") {
		pos = 3
	}
	groups := map[string]string{}
	var choices []gp.Option
	for line := 1; pos < len(d.src); line++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		start, end := pos, len(d.src)
		if j := strings.IndexAny(d.src[pos:], "\r\n"); j >= 0 {
			end = pos + j
		}
		pos = end
		if pos < len(d.src) && d.src[pos] == '\r' {
			pos++
		}
		if pos < len(d.src) && d.src[pos] == '\n' {
			pos++
		}
		s := strings.TrimLeft(d.src[start:end], " \t\f")
		options := choices
		choices = nil
		if s == "" || s[0] == '#' || s[0] == '!' {
			if spec, ok := strings.CutPrefix(s, "# @choices "); ok {
				for _, opt := range strings.Split(spec, "|") {
					id := strings.TrimSpace(opt)
					choices = append(choices, gp.Option{ID: id, Title: id})
				}
			}
			continue
		}
		i := 0
		for i < len(s) && !strings.ContainsRune(" \t\f:=", rune(s[i])) {
			if s[i] == '\\' {
				i++
				if i == len(s) {
					return unsupported(line)
				}
			}
			i++
		}
		key, ok := unescape(s[:i])
		if !ok || key == "" {
			return unsupported(line)
		}
		rest := strings.TrimLeft(s[i:], " \t\f")
		if len(rest) > 0 && (rest[0] == '=' || rest[0] == ':') {
			rest = strings.TrimLeft(rest[1:], " \t\f")
		}
		val, ok := unescape(rest)
		if !ok {
			return unsupported(line)
		}
		if len(d.fields) >= 400 {
			return &gp.RPCError{Code: gp.CodeUnsupported, Message: "Use the source editor for more than 400 properties"}
		}
		group, _, hasPrefix := strings.Cut(key, ".")
		if !hasPrefix || group == "" {
			group = "General"
		}
		if _, exists := groups[group]; !exists {
			id := "g" + strconv.Itoa(len(groups)+1)
			groups[group] = id
			d.groups = append(d.groups, gp.Option{ID: id, Title: group})
		}
		d.fields = append(d.fields, field{key: key, original: val, value: val, group: groups[group], start: end - len(rest), end: end, bare: i == len(s), choices: options})
	}
	return nil
}

func unescape(raw string) (string, bool) {
	var dst strings.Builder
	for len(raw) > 0 {
		head, tail, found := strings.Cut(raw, "\\")
		dst.WriteString(head)
		if !found {
			break
		}
		if tail == "" {
			return "", false
		}
		raw = tail[1:]
		switch tail[0] {
		case 'n', 'r':
			return "", false // not representable by a single-line input
		case 'f':
			dst.WriteByte('\f')
		case 't':
			dst.WriteByte('\t')
		case 'u':
			if len(raw) < 4 {
				return "", false
			}
			v, err := strconv.ParseUint(raw[:4], 16, 16)
			if err != nil {
				return "", false
			}
			r := rune(v)
			raw = raw[4:]
			if utf16.IsSurrogate(r) {
				if len(raw) < 6 || raw[:2] != "\\u" {
					return "", false
				}
				lo, e := strconv.ParseUint(raw[2:6], 16, 16)
				r = utf16.DecodeRune(r, rune(lo))
				if e != nil || r == utf8.RuneError {
					return "", false
				}
				raw = raw[6:]
			}
			if r == 0 || r == '\r' || r == '\n' {
				return "", false
			}
			dst.WriteRune(r)
		default:
			dst.WriteByte(tail[0])
		}
	}
	return dst.String(), true
}

func (d *document) state() gp.State {
	id := d.frontier
	if d.cursor > 0 {
		id = d.history[d.cursor-1].id
	}
	return gp.State{StateID: id, Revision: d.revision, CanUndo: d.cursor > 0, CanRedo: d.cursor < len(d.history)}
}

func (d *document) View(ctx context.Context, req gp.ViewRequest) (gp.ViewResult, error) {
	view := d.views[req.ViewID]
	if view.version == 0 {
		view = tabState{"all", 1}
		d.views[req.ViewID] = view
	}
	return d.form(view), ctx.Err()
}

func (d *document) form(view tabState) gp.ViewResult {
	root := &gp.Node{Type: "column", ID: "form", Props: gp.NodeProps{Padding: 16, Gap: 12}}
	if len(d.fields) == 0 {
		root.Children = append(root.Children, gp.Node{ID: "empty", Type: "text", Props: gp.NodeProps{Text: "No properties yet. Open the source editor to add a key.", Tone: "muted"}})
	}
	if len(d.groups) > 1 && len(d.groups) <= 8 {
		root.Children = append(root.Children, gp.Node{ID: "groups", Type: "tabs", Props: gp.NodeProps{Items: append([]gp.Option{{ID: "all", Title: "All"}}, d.groups...), Selected: view.selected}, Events: []string{"select"}})
	}
	for i, f := range d.fields {
		if view.selected != "all" && f.group != view.selected {
			continue
		}
		id := strconv.Itoa(i)
		n := gp.Node{Type: "input", ID: "field-" + id, Props: gp.NodeProps{Label: f.key, Value: f.value, Grow: 1, ReadOnly: d.readOnly}, Events: []string{"change"}}
		if len(f.choices) != 0 {
			n.Type = "select"
			n.Props.Options = f.choices
		} else if f.original == "true" || f.original == "false" {
			n.Type = "toggle"
			n.Props.Value = f.value == "true"
		}
		row := gp.Node{ID: "row-" + id, Type: "row", Props: gp.NodeProps{Gap: 8}, Children: []gp.Node{n}}
		if !d.readOnly {
			row.Children = append(row.Children, gp.Node{Type: "button", ID: "reset-" + id, Props: gp.NodeProps{Text: "Reset", Disabled: f.original == f.value}, Events: []string{"activate"}})
		}
		root.Children = append(root.Children, row)
	}
	return gp.ViewResult{Revision: d.revision, ViewVersion: view.version, Root: root}
}

func (d *document) Event(ctx context.Context, req gp.EventRequest) (gp.EventResult, error) {
	if ctx.Err() != nil {
		return gp.EventResult{}, ctx.Err()
	}
	reject := func() (gp.EventResult, error) {
		return gp.EventResult{}, &gp.RPCError{Code: gp.CodeValidation, Message: "Invalid property change"}
	}
	view := d.views[req.ViewID]
	result := func() gp.EventResult {
		return gp.EventResult{State: d.state(), OpID: req.OpID, ViewVersion: view.version, Refresh: "view"}
	}
	if req.Type == "select" {
		var arg struct{ ID string }
		if json.Unmarshal(req.Payload, &arg) != nil {
			return reject()
		}
		found := arg.ID == "all"
		for _, g := range d.groups {
			found = found || g.ID == arg.ID
		}
		if !found {
			return reject()
		}
		view.version++
		view.selected = arg.ID
		d.views[req.ViewID] = view
		return result(), nil
	}
	if d.readOnly {
		return gp.EventResult{}, &gp.RPCError{Code: gp.CodeForbidden, Message: "Read-only properties"}
	}
	switch req.Type {
	case "undo":
		if d.cursor == 0 {
			return reject()
		}
		d.cursor--
		ch := d.history[d.cursor]
		d.fields[ch.index].value = ch.before
	case "redo":
		if d.cursor == len(d.history) {
			return reject()
		}
		ch := d.history[d.cursor]
		d.fields[ch.index].value = ch.after
		d.cursor++
	case "activate", "change":
		prefix, key, ok := strings.Cut(req.NodeID, "-")
		idx, err := strconv.Atoi(key)
		if !ok || err != nil || idx < 0 || idx >= len(d.fields) {
			return reject()
		}
		f := &d.fields[idx]
		val := f.original
		if req.Type == "change" {
			var arg struct{ Value any }
			if prefix != "field" || json.Unmarshal(req.Payload, &arg) != nil {
				return reject()
			}
			switch v := arg.Value.(type) {
			case bool:
				val = strconv.FormatBool(v)
			case string:
				val = v
			default:
				return reject()
			}
			if strings.ContainsAny(val, "\r\n\x00") {
				return reject()
			}
			if len(f.choices) > 0 {
				allowed := false
				for _, o := range f.choices {
					allowed = allowed || o.ID == val
				}
				if !allowed {
					return reject()
				}
			}
		} else if prefix != "reset" {
			return reject()
		}
		if val == f.value {
			return result(), nil
		}
		before := f.value
		f.value = val
		if err := d.validateChange(ctx); err != nil {
			f.value = before
			return gp.EventResult{}, err
		}
		d.record(change{index: idx, before: before, after: val, id: strconv.FormatUint(d.revision+1, 10)})
	default:
		return reject()
	}
	d.revision++
	return result(), nil
}

// Reject a change before acknowledging it if the resulting full form (even
// behind a filter) or its lossless serialization could no longer be opened.
func (d *document) validateChange(ctx context.Context) error {
	v := d.form(tabState{selected: "all", version: 1})
	v.Revision++
	if err := gp.ValidateView(v); err != nil {
		return err
	}
	size := len(d.src)
	for _, f := range d.fields {
		if f.value != f.original {
			size += len(f.encoded()) - (f.end - f.start)
		}
	}
	if size > gp.MaxViewBytes {
		return &gp.RPCError{Code: gp.CodeLimit, Message: "Result exceeds the 1 MiB properties limit"}
	}
	return ctx.Err()
}

func (d *document) record(c change) {
	clear(d.history[d.cursor:])
	d.history = append(d.history[:d.cursor], c)
	// Keep the state immediately before the oldest retained edit. Undo
	// must not conflate that point with the originally opened file.
	keep, bytes := 0, 0
	for i := len(d.history) - 1; i >= 0; i-- {
		bytes += len(d.history[i].before) + len(d.history[i].after)
		if keep >= 256 || bytes > 8<<20 {
			break
		}
		keep++
	}
	if drop := len(d.history) - keep; drop > 0 {
		d.frontier = d.history[drop-1].id
		clear(d.history[:drop])
		d.history = d.history[drop:]
	}
	d.cursor = len(d.history)
}

var valueEscapes = strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\f", "\\f")

func (f field) encoded() string {
	value := valueEscapes.Replace(f.value)
	// With a whitespace-only key separator, Properties parsers consume
	// an unescaped leading ':' or '=' as another part of the separator.
	if len(value) > 0 && strings.ContainsRune(" :=", rune(value[0])) {
		value = "\\" + value
	}
	if f.bare {
		value = "=" + value
	}
	return value
}

func (d *document) Serialize(ctx context.Context, revision uint64, out io.Writer) error {
	if revision != d.revision {
		return &gp.RPCError{Code: gp.CodeStale, Message: "Stale revision"}
	}
	pos := 0
	for _, f := range d.fields {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.value == f.original {
			continue
		}
		if _, err := io.WriteString(out, d.src[pos:f.start]); err != nil {
			return err
		}
		if _, err := io.WriteString(out, f.encoded()); err != nil {
			return err
		}
		pos = f.end
	}
	_, err := io.WriteString(out, d.src[pos:])
	return err
}

func (d *document) Detach(_ context.Context, req gp.DetachRequest) error {
	delete(d.views, req.ViewID)
	return nil
}

func (d *document) Close(context.Context) error { return nil }
