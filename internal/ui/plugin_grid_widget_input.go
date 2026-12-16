package ui

import "github.com/egoist/mygo/ui"

const (
	gridCellWidth    = 144
	gridCellHeight   = 29
	gridHeaderHeight = 31
	gridGutter       = 64
)

func gridReveal(offset, extent, size float32, index int) float32 {
	start := float32(index) * size
	return min(start, max(offset, start+size-extent))
}

func (w *nativeGridWidget) move(at gridPoint, extend bool) {
	at = w.clamp(at)
	if !extend {
		w.anchor = at
	}
	w.cursor = at
	w.scroll.X = gridReveal(w.scroll.X, w.width, gridCellWidth, at.col)
	w.scroll.Y = gridReveal(w.scroll.Y, w.height, gridCellHeight, at.row)
}

func (w *nativeGridWidget) pointer(e ui.InputEvent) bool {
	switch e.Kind {
	case ui.InputPointerUp:
		w.dragging = false
		return false
	case ui.InputPointerMove:
		if !w.dragging {
			return false
		}
	case ui.InputPointerDown:
		if e.Button > 1 || !w.ready || w.rows == 0 || w.cols == 0 {
			return false
		}
	default:
		return false
	}
	at := gridPoint{int((e.Y + w.scroll.Y) / gridCellHeight), int((e.X + w.scroll.X) / gridCellWidth)}
	if e.Kind == ui.InputPointerMove {
		w.move(at, true)
		return true
	}
	if w.clamp(at) != at {
		return false
	}
	if e.Button == 1 {
		first, last := w.selected()
		if at.row < first.row || at.row > last.row || at.col < first.col || at.col > last.col {
			w.move(at, false)
		}
		return false // MyGo will open the context menu.
	}
	w.move(at, e.Mods&ui.Shift != 0)
	if e.Clicks == 2 && w.begin(false) {
		return true
	}
	w.dragging = true
	return true
}

func gridHistoryKey(mods ui.Modifiers, key ui.Key) string {
	switch {
	case mods == ui.Cmd && key == ui.KeyZ:
		return "undo"
	case mods == ui.Cmd|ui.Shift && key == ui.KeyZ, mods == ui.Cmd && key == ui.KeyY:
		return "redo"
	}
	return ""
}

func (w *nativeGridWidget) command(command string, services ui.Services) bool {
	if command == "undo" || command == "redo" {
		if w.available() && !w.readOnly && !w.node.Props.ReadOnly {
			w.history = command
		}
		return true
	}
	if !w.ready || w.rows == 0 || w.cols == 0 || w.draft != nil {
		return false
	}
	first, last := w.selected()
	h, b := last.row-first.row+1, last.col-first.col+1
	switch command {
	case "selectAll":
		w.anchor, w.cursor = gridPoint{}, gridPoint{w.rows - 1, w.cols - 1}
	case "copy":
		w.problem = w.source.Copy(first.row, first.col, h, b)
	case "paste", "pasteAndMatchStyle", "delete":
		if !w.available() || !w.allowed("grid.edit") {
			return true
		}
		if _, cell, ok := w.active(); !ok || cell.ReadOnly {
			return true
		}
		if command == "delete" {
			w.problem = w.source.Clear(first.row, first.col, h, b)
		} else if text := services.ReadClipboard(); text != "" {
			w.problem = w.source.Paste(first.row, first.col, text)
		}
	default:
		return false
	}
	return true
}

func (w *nativeGridWidget) input(e ui.InputEvent, services ui.Services) bool {
	if w.node == nil || w.node.Props.Disabled {
		return false
	}
	switch e.Kind {
	case ui.InputPointerDown, ui.InputPointerMove, ui.InputPointerUp:
		return w.pointer(e)
	case ui.InputCommand:
		return w.command(e.Text, services)
	case ui.InputCompose, ui.InputText:
		// Keep focus on the same IME target for the whole initial
		// composition. Move it to the raw editor only on commit.
		if w.draft == nil && !w.begin(false) {
			return false
		}
		d := w.draft
		if e.Kind == ui.InputCompose {
			d.focus, d.preedit = false, e.Text
			if e.Text == "" && !d.dirty() {
				w.draft = nil
			}
		} else if d.preedit != "" || d.focus {
			// More than one text event can arrive before the next build
			// transfers focus to the native editor. Only the first one
			// replaces the selected cell.
			if !d.typed {
				d.value = ""
			}
			d.value += e.Text
			d.focus, d.preedit, d.typed = true, "", true
		}
		return true
	case ui.InputKeyDown:
	default:
		return false
	}
	if cmd := gridHistoryKey(e.Mods, e.Key); cmd != "" {
		return w.command(cmd, services)
	}
	if e.Mods == ui.Cmd {
		switch e.Key {
		case ui.KeyA:
			return w.command("selectAll", services)
		case ui.KeyC:
			return w.command("copy", services)
		case ui.KeyV:
			return w.command("paste", services)
		}
	}
	if w.draft != nil || !w.ready || w.cols == 0 || w.rows == 0 || e.Mods & ^(ui.Shift|ui.Cmd) != 0 {
		return false
	}
	at := w.cursor
	extend := e.Mods&ui.Shift != 0
	edge := e.Mods&ui.Cmd != 0
	switch e.Key {
	case ui.KeyDelete, ui.KeyBackspace:
		return w.command("delete", services)
	case ui.KeyF2:
		return w.begin(false)
	case ui.KeyLeft:
		at.col--
		if edge {
			at.col = 0
		}
	case ui.KeyRight:
		at.col++
		if edge {
			at.col = w.cols - 1
		}
	case ui.KeyUp:
		at.row--
		if edge {
			at.row = 0
		}
	case ui.KeyDown:
		at.row++
		if edge {
			at.row = w.rows - 1
		}
	case ui.KeyPageUp:
		at.row -= max(1, int(w.height/gridCellHeight))
	case ui.KeyPageDown:
		at.row += max(1, int(w.height/gridCellHeight))
	case ui.KeyHome:
		at.col = 0
		if edge {
			at.row = 0
		}
	case ui.KeyEnd:
		at.col = w.cols - 1
		if edge {
			at.row = w.rows - 1
		}
	case ui.KeyTab, ui.KeyEnter:
		at = w.advance(at, e.Key, extend)
		extend = false
	case ui.KeyEscape:
		extend = false
		w.problem = nil
	default:
		return false
	}
	w.move(at, extend)
	return true
}

func (w *nativeGridWidget) advance(at gridPoint, key ui.Key, back bool) gridPoint {
	step := 1
	if back {
		step = -1
	}
	if key == ui.KeyEnter {
		at.row += step
	} else {
		at.col += step
		if at.col < 0 && at.row > 0 {
			at.row--
			at.col = w.cols - 1
		}
		if at.col >= w.cols && at.row < w.rows-1 {
			at.row++
			at.col = 0
		}
	}
	return w.clamp(at)
}

func (w *nativeGridWidget) editKey(k ui.TextKey) bool {
	d := w.draft
	if d == nil || d.composing || w.pending != "" {
		return false
	}
	if name := gridHistoryKey(k.Mods, k.Key); name != "" {
		w.history = name
		return true
	}
	if k.Mods != 0 && k.Mods != ui.Shift {
		return false
	}
	switch k.Key {
	case ui.KeyEscape:
		d.cancel = true
	case ui.KeyTab, ui.KeyEnter:
		d.commit = true
		if d.event == "grid.edit" {
			d.next = w.advance(d.at, k.Key, k.Mods == ui.Shift)
		}
	default:
		return false
	}
	return true
}

func (w *nativeGridWidget) observeEdit(e ui.InputEvent) {
	d := w.draft
	if d == nil {
		return
	}
	switch e.Kind {
	case ui.InputText, ui.InputCompose:
		d.inputQueued = true
	case ui.InputKeyDown:
		if e.Key == ui.KeyBackspace || e.Key == ui.KeyDelete {
			d.inputQueued = true
		}
	case ui.InputCommand:
		switch e.Text {
		case "paste", "pasteAndMatchStyle", "cut", "delete":
			d.inputQueued = true
		case "undo", "redo":
			if !d.composing {
				w.history, d.menuHistory = e.Text, true
			}
		}
	}
}
