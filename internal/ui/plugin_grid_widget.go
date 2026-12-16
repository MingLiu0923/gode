package ui

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	gp "gode/pkg/godeplugin"
)

// A selection is just two corners, even for Select All. Positions are local
// to this view; only IDs captured from a validated page leave the widget.
type gridPoint struct{ row, col int }

func gridLetter(col int) string {
	var buf [16]byte
	i := len(buf)
	for col >= 0 {
		i--
		buf[i] = byte('A' + col%26)
		col = col/26 - 1
	}
	return string(buf[i:])
}

func (p gridPoint) name() string { return gridLetter(p.col) + strconv.Itoa(p.row+1) }

type gridDraft struct {
	focused                             bool
	at                                  gridPoint
	revision, view                      uint64
	nodeID, event                       string
	rowID, columnID, kind               string
	original, value                     string
	preedit                             string
	typed                               bool
	composing, inputQueued, menuHistory bool
	focus, selectAll, commit, cancel    bool
	next                                gridPoint
}

func (d *gridDraft) dirty() bool {
	return d != nil && (d.inputQueued || d.composing || d.preedit != "" || d.value != d.original)
}

type nativeGridWidget struct {
	root                  ui.Handle
	scroll                ui.ScrollState
	source                nativeGridSource
	node                  *gp.Node
	rows, cols            int
	ready, readOnly, busy bool
	width, height         float32
	anchor, cursor        gridPoint
	dragging              bool

	draft                       *gridDraft
	pending, submitted, history string
	filter, appliedFilter       string
	problem                     error
}

func (w *nativeGridWidget) Focus() {
	if w.draft != nil && w.draft.preedit == "" {
		w.draft.focus = true
	} else {
		w.scroll.Focus()
	}
}
func (w *nativeGridWidget) Focused(c *ui.Context) bool { return w.root.FocusWithin(c) }
func (w *nativeGridWidget) Dirty() bool {
	return w.draft.dirty() || w.pending != "" && w.pending != "grid.sort" && w.pending != "grid.filter"
}
func (w *nativeGridWidget) Reset() {
	*w = nativeGridWidget{root: w.root, scroll: w.scroll}
}
func (w *nativeGridWidget) TakeHistory() string {
	h := w.history
	w.history = ""
	return h
}

func (w *nativeGridWidget) allowed(event string) bool {
	n := w.node
	if n == nil || n.Props.Disabled || !slices.Contains(n.Events, event) {
		return false
	}
	return event == "grid.sort" || event == "grid.filter" || n.Props.Editable && !n.Props.ReadOnly && !w.readOnly
}

func (w *nativeGridWidget) available() bool {
	return !w.busy && w.pending == "" && w.ready && !w.node.Props.Disabled
}

func (w *nativeGridWidget) selected() (first, last gridPoint) {
	a, b := w.anchor, w.cursor
	return gridPoint{min(a.row, b.row), min(a.col, b.col)}, gridPoint{max(a.row, b.row), max(a.col, b.col)}
}

func (w *nativeGridWidget) clamp(at gridPoint) gridPoint {
	return gridPoint{max(0, min(at.row, w.rows-1)), max(0, min(at.col, w.cols-1))}
}

func (w *nativeGridWidget) active() (string, gp.GridCell, bool) {
	if !w.ready || w.rows == 0 || w.cols == 0 {
		return "", gp.GridCell{}, false
	}
	return w.source.Cell(w.cursor.row, w.cursor.col)
}

// The editor stays outside the virtual region. Scrolling its page out of
// cache cannot destroy an IME composition, the draft, or its identity.
func (w *nativeGridWidget) begin(rename bool) bool {
	if w.draft != nil || !w.available() {
		return false
	}
	d := &gridDraft{nodeID: w.node.ID, at: w.cursor, next: w.cursor, focus: true}
	d.revision, d.view = w.source.Version()
	if rename {
		col, ok := w.source.Column(w.cursor.col)
		if !ok || !w.allowed("grid.renameColumn") {
			return false
		}
		d.event, d.columnID, d.original, d.selectAll = "grid.renameColumn", col.ID, col.Title, true
	} else {
		id, cell, ok := w.active()
		if !ok || cell.ReadOnly || !w.allowed("grid.edit") {
			return false
		}
		d.event, d.rowID, d.columnID, d.kind, d.original = "grid.edit", id, cell.ColumnID, cell.Kind, cell.Value
	}
	w.draft, w.problem = d, nil
	d.value = d.original
	return true
}

func (w *nativeGridWidget) stale() bool {
	d := w.draft
	if d == nil {
		return false
	}
	if !w.allowed(d.event) || w.node.ID != d.nodeID || w.source == nil {
		return true
	}
	rev, view := w.source.Version()
	return rev != d.revision || view != d.view
}

func (w *nativeGridWidget) send(emit nativeSurfaceEmitter, event string, payload any) error {
	if emit == nil || w.pending != "" || !w.allowed(event) {
		return errors.New(tr("表格操作不可用。", "Grid action unavailable."))
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	w.pending, w.problem = event, nil
	emit(w.node.ID, event, raw)
	return nil
}

// Save and Enter share one submission path. The editor owns the draft until
// the provider accepts that particular value; a rejection can be retried.
func (w *nativeGridWidget) Flush(emit nativeSurfaceEmitter) (bool, error) {
	if w.pending != "" {
		return true, nil
	}
	d := w.draft
	if d == nil {
		return false, nil
	}
	if d.composing || d.inputQueued || d.preedit != "" {
		return false, errors.New(tr("请先完成单元格输入。", "Finish composing text before saving."))
	}
	if d.value == d.original {
		w.finish(d)
		return false, nil
	}
	if w.stale() {
		return false, errors.New(tr("表格已更改，请复制草稿后按 Esc 取消。", "Grid changed. Copy your draft and press Esc to discard it."))
	}
	var payload any
	if d.event == "grid.renameColumn" {
		payload = gp.GridStructure{ColumnID: d.columnID, Title: d.value}
	} else {
		kind := d.kind
		if kind == "blank" && d.value != "" {
			kind = "text"
		}
		payload = gp.GridEditPayload{Edits: []gp.GridEdit{{RowID: d.rowID, ColumnID: d.columnID, Kind: kind, Value: d.value}}}
	}
	w.submitted = d.value
	if err := w.send(emit, d.event, payload); err != nil {
		return false, err
	}
	return true, nil
}

func (w *nativeGridWidget) finish(d *gridDraft) {
	w.draft, w.problem = nil, nil
	if d.focused {
		// A keyboard save removes the raw editor. Return the keys to the
		// grid only if the user hasn't already moved into another control.
		w.scroll.Focus()
	}
	if d.next != d.at {
		w.move(d.next, false)
	}
}

func (w *nativeGridWidget) Resolve(err error) {
	event := w.pending
	if event == "" {
		return
	}
	w.pending, w.problem = "", err
	d := w.draft
	if d == nil || d.event != event {
		return
	}
	if err != nil {
		d.next, d.focus = d.at, true
		w.move(d.at, false)
	} else if d.value == w.submitted && !d.composing && !d.inputQueued {
		w.finish(d)
	} else {
		d.original = w.submitted
	}
}
