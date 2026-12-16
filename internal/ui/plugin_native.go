package ui

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
	"gode/pkg/godeplugin"
)

type nativeSurfaceEmitter = func(nodeID, typ string, payload json.RawMessage)

// Local to one view. The plugin owns acknowledged values and the document's
// history. MyGo edits the stable fields below, never the plugin's node tree.
type nativeSurfaceView struct {
	grids        map[string]*nativeGridBinding
	gridOrder    []string
	pager        *gridPager
	gridRoot     ui.Handle
	gridEmit     nativeSurfaceEmitter
	history      string
	scroll       ui.ScrollState
	root         *godeplugin.Node
	readOnly     bool
	fields       map[string]*nativeField
	order        []*nativeField
	unavailable  []*nativeField
	pending      *nativeInteraction
	action       *nativeInteraction
	composition  *nativeComposition
	focusID      string
	requestFocus bool
}

// A MyGo composition belongs to the exact widget path under its parents.
// Keep that layout alive until the input method commits or cancels. Sync
// still uses the latest authorized tree for all values and permissions.
type nativeComposition struct {
	field  *nativeField
	layout godeplugin.Node
}

type nativeField struct {
	inputQueued                  bool
	menuHistory                  bool
	id, kind, label              string
	text                         string
	on                           bool
	base                         any
	visible, editable, disabled  bool
	composing, queued, accepted  bool
	conflict                     bool
	problem                      string
	focusedControl               uint64
	selectionStart, selectionEnd int
}

func (f *nativeField) value() any {
	switch f.kind {
	case "toggle":
		return f.on
	case "input", "select":
		return f.text
	}
	return nil
}

func (f *nativeField) restore(value any) {
	f.text, _ = value.(string)
	f.on, _ = value.(bool)
	f.queued, f.composing, f.conflict, f.problem = false, false, false, ""
}

func (f *nativeField) dirty() bool { return f.composing || f.value() != f.base }

// Escape and a second edit affect only what has not yet been submitted.
// In particular, toggling twice before the first response queues a reversal.
func (v *nativeSurfaceView) submitted(f *nativeField) any {
	if ev := v.pending; ev != nil && ev.id == f.id && ev.typ == "change" {
		return ev.value
	}
	return f.base
}

type nativeInteraction struct {
	id, typ string
	value   any
}

func (v *nativeSurfaceView) Dirty() bool {
	for _, grid := range v.grids {
		if grid.widget.Dirty() {
			return true
		}
	}
	if v.pending != nil && v.pending.typ != "select" || v.action != nil && v.action.typ == "activate" {
		return true
	}
	for _, f := range v.fields {
		if f.inputQueued || f.dirty() {
			return true
		}
	}
	return false
}

func (v *nativeSurfaceView) Focused(c *ui.Context) bool {
	return v.scroll.FocusWithin(c) || len(v.gridOrder) > 0 && v.gridRoot.FocusWithin(c)
}

func (v *nativeSurfaceView) Focus(nodeID string) {
	v.focusID, v.requestFocus = nodeID, true
}

// Flush starts at most one operation. The caller waits for Resolve and
// refreshes the tree with Sync before continuing the save.
func (v *nativeSurfaceView) Flush(emit nativeSurfaceEmitter) (bool, error) {
	if v.pending != nil {
		return true, nil
	}
	if len(v.unavailable) > 0 {
		return false, fmt.Errorf(tr("字段 %s 不再可编辑，请先处理草稿", "Field %s is no longer editable. Resolve the draft before saving"), v.unavailable[0].label)
	}
	for _, b := range v.grids {
		if (!b.visible || b.readOnly || b.disabled) && b.widget.Dirty() {
			return false, errors.New(tr("请先处理已无法编辑的表格草稿。", "Resolve the unavailable grid draft before saving."))
		}
	}
	for _, id := range v.gridOrder {
		if b := v.grids[id]; b != nil && b.widget.Dirty() {
			if pending, err := b.widget.Flush(emit); pending || err != nil {
				return pending, err
			}
		}
	}
	for _, f := range v.order {
		if f.inputQueued {
			return false, errors.New(tr("正在接收输入，请稍后保存。", "Input is still being processed. Try saving again."))
		}
		if f.composing {
			return false, errors.New(tr("请先完成输入法选词", "Finish composing text before saving"))
		}
		if f.conflict {
			v.Focus(f.id)
			return false, fmt.Errorf("%s · %s", f.label, f.problem)
		}
	}
	return v.dispatch(emit, true)
}

// Losing focus and clicking a button can belong to one gesture. Submit
// the change first and validate the button against the refreshed view.
func (v *nativeSurfaceView) dispatch(emit nativeSurfaceEmitter, save bool) (bool, error) {
	ev := v.action
	for _, f := range v.order {
		if (save || f.queued) && f.dirty() && !f.composing && !f.conflict && f.editable {
			f.queued = false
			ev = &nativeInteraction{f.id, "change", f.value()}
			break
		}
	}
	if ev == nil {
		return false, nil
	}
	if ev == v.action {
		v.action = nil
	}
	req := godeplugin.EventRequest{Type: ev.typ, NodeID: ev.id}
	if ev.typ != "activate" {
		key := "value"
		if ev.typ == "select" {
			key = "id"
		}
		// The only values are strings and booleans.
		req.Payload, _ = json.Marshal(map[string]any{key: ev.value})
	}
	v.pending = ev
	err := godeplugin.ValidateEvent(v.root, req, v.readOnly)
	if emit == nil {
		err = errors.New(tr("编辑器不可用", "Editor unavailable"))
	}
	if err != nil {
		v.Resolve(ev.id, err)
		return false, err
	}
	emit(req.NodeID, req.Type, req.Payload)
	return true, nil
}

func (v *nativeSurfaceView) Resolve(nodeID string, err error) {
	if b := v.grids[nodeID]; b != nil {
		b.widget.Resolve(err)
	}
	ev := v.pending
	if ev == nil || ev.id != nodeID {
		return
	}
	v.pending = nil
	if err != nil {
		v.action = nil
		for _, f := range v.fields {
			f.queued = false
		}
		if f := v.fields[nodeID]; f != nil {
			f.problem = err.Error()
		}
		return
	}
	if f := v.fields[nodeID]; f != nil {
		f.problem = ""
		if ev.typ == "change" {
			f.base, f.accepted = ev.value, true
		}
	}
}

func (v *nativeSurfaceView) Reset() {
	v.pager.close()
	*v = nativeSurfaceView{scroll: v.scroll}
}

// Sync merges the authoritative values without clobbering an edit typed
// while its predecessor was in flight. Missing dirty controls block save.
func (v *nativeSurfaceView) Sync(root *godeplugin.Node, readOnly bool) {
	v.root, v.readOnly = root, readOnly
	if v.fields == nil {
		v.fields = make(map[string]*nativeField)
	}
	for _, f := range v.fields {
		f.visible = false
	}
	v.order = v.order[:0]
	v.gridOrder = v.gridOrder[:0]
	for _, b := range v.grids {
		b.visible = false
	}
	v.unavailable = v.unavailable[:0]
	if root != nil {
		v.syncNode(root, false, false)
	}
	v.pruneGrids()
	for id, f := range v.fields {
		if !f.visible {
			f.queued = false
			f.focusedControl = 0
			if !f.dirty() && (v.pending == nil || v.pending.id != id) {
				delete(v.fields, id)
			}
		}
		if (!f.visible || !f.editable) && f.dirty() {
			v.unavailable = append(v.unavailable, f)
		}
	}
	slices.SortFunc(v.unavailable, func(a, b *nativeField) int { return cmp.Compare(a.id, b.id) })
}

func (v *nativeSurfaceView) syncNode(n *godeplugin.Node, disabled, locked bool) {
	disabled = disabled || n.Props.Disabled
	locked = locked || disabled || n.Props.ReadOnly
	switch n.Type {
	case "grid":
		v.syncGrid(n, disabled, locked)
	case "row", "column":
		for i := range n.Children {
			v.syncNode(&n.Children[i], disabled, locked)
		}
	case "input", "toggle", "select", "button", "tabs":
		f := v.fields[n.ID]
		pending := v.pending != nil && v.pending.id == n.ID
		if f != nil && f.kind != n.Type && (f.dirty() || pending) {
			return
		}
		if f == nil || f.kind != n.Type {
			f = &nativeField{id: n.ID, kind: n.Type, base: n.Props.Value}
			f.restore(f.base)
			v.fields[n.ID] = f
		}
		f.label, f.visible, f.disabled = cmp.Or(n.Props.Label, n.Props.Text, n.ID), true, disabled
		event := "change"
		switch n.Type {
		case "button":
			event = "activate"
		case "tabs":
			event = "select"
		}
		f.editable = !locked && (!v.readOnly || event == "select") && slices.Contains(n.Events, event)
		if event != "change" {
			return
		}
		preserve := f.dirty() || pending
		if !f.editable {
			f.queued = false
		}
		if !pending && !f.accepted && f.base != n.Props.Value && f.dirty() && f.value() != n.Props.Value {
			f.conflict = true
			f.queued = false
			f.problem = tr("其他视图已更改此值。按 Esc 使用最新值，或重新编辑。", "Another view changed this value. Press Esc to use the latest value or edit again.")
		}
		f.base, f.accepted = n.Props.Value, false
		if !preserve {
			f.restore(f.base)
		}
		v.order = append(v.order, f)
	}
}
