package ui

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"gode/internal/theme"
	gp "gode/pkg/godeplugin"
)

func (w *nativeGridWidget) Render(c *ui.Context, p theme.Palette, n *gp.Node, source nativeGridSource, readOnly, busy bool, emit nativeSurfaceEmitter) {
	w.node, w.source, w.readOnly, w.busy = n, source, readOnly, busy
	if n == nil || source == nil {
		return
	}
	w.rows, w.cols, w.ready = source.Size()
	if w.ready {
		w.cursor, w.anchor = w.clamp(w.cursor), w.clamp(w.anchor)
	}
	if w.appliedFilter != n.Props.Filter {
		w.appliedFilter, w.filter = n.Props.Filter, n.Props.Filter
	}
	ui.Column(c.Key(w)).Bind(&w.root).FillWidth().Grow(1).MinHeight(0).Clip().Background(p.CardBg).Children(func() {
		w.toolbar(c, p, emit)
		w.notice(c, p)
		w.body(c, p, emit)
	})
}

func (w *nativeGridWidget) toolbar(c *ui.Context, p theme.Palette, emit nativeSurfaceEmitter) {
	ui.Row(c.Key("toolbar")).FillWidth().Wrap().AlignItems(ui.Center).Gap(7).Padding(5, 7).Shrink(0).Children(func() {
		ui.Row(c.Key("edit")).Basis(182).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(7).Children(func() {
			first, last := w.selected()
			label := "—"
			if w.ready && w.rows > 0 && w.cols > 0 {
				label = first.name()
				if first != last {
					label += ":" + last.name()
				}
			}
			if w.draft != nil {
				label = w.draft.at.name()
				if w.draft.event == "grid.renameColumn" {
					label = gridLetter(w.draft.at.col)
				}
			}
			ui.Text(c, label+"  ›").TextColor(p.Accent).FontSize(12).FontWeight(600).MinWidth(42).MaxWidthPercent(42).SingleLine().Ellipsis("…").Tooltip(label)
			w.editor(c, p, emit)
		})
		filter := w.allowed("grid.filter")
		tools := ui.Row(c.Key("actions")).AlignItems(ui.Center).Gap(7).MinWidth(0)
		if filter {
			tools.Basis(192)
		}
		tools.Children(func() {
			if filter {
				name := tr("筛选", "Filter")
				input := ui.TextInput(c.Key("filter"), &w.filter).Label(name).Placeholder(name).Grow(1).MinWidth(0).ReadOnly(!w.available())
				if !input.Composing() {
					if input.Shortcut(0, ui.KeyEscape) {
						w.filter = w.appliedFilter
						w.scroll.Focus()
					}
					if input.Submitted() && w.filter != w.appliedFilter && w.available() && w.draft == nil {
						w.problem = w.send(emit, "grid.filter", gp.GridFilter{Query: w.filter})
					}
				}
			}
			name := tr("表格操作", "Grid actions")
			ui.Button(c.Key("actions"), "⋯").Label(name).Tooltip(name).Padding(4, 8).Shrink(0).
				Menu(func(m *ui.Menu) { w.menu(m, c.Services(), emit) }).Disabled(!w.available() || w.draft != nil)
		})
	})
}

func (w *nativeGridWidget) editor(c *ui.Context, p theme.Palette, emit nativeSurfaceEmitter) {
	d := w.draft
	label := tr("单元格值", "Cell value")
	if d == nil || d.preedit != "" {
		_, cell, ok := w.active()
		value := cell.Value
		if d != nil {
			value = d.preedit
		}
		b := ui.ButtonBase(c.Key("value")).Label(label).Grow(1).MinWidth(0).Height(31).Padding(4, 8).Clip().
			Border(1, p.Border).Radius(theme.RadiusRow).Justify(ui.Start).AlignItems(ui.Center).Disabled(!ok || cell.ReadOnly || !w.allowed("grid.edit") || !w.available())
		b.Children(func() { ui.Text(c, gridPreview(value)).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0) })
		if b.Clicked() && w.begin(false) {
			c.Invalidate()
		}
		return
	}
	if d.event == "grid.renameColumn" {
		label = tr("重命名列", "Rename column")
	}
	before := d.value
	stale := w.stale()
	in := ui.TextArea(c.Key(d), &d.value).Label(label).Grow(1).MinWidth(0).MinHeight(0).Height(31).Padding(5, 8).NoWrap().
		ReadOnly((stale || w.busy || w.pending != "") && !d.composing).OnTextKey(w.editKey).ObserveInput(w.observeEdit)
	if d.menuHistory {
		// Native Edit-menu commands also queued a local undo on TextArea.
		d.value, d.menuHistory = before, false
	}
	d.inputQueued, d.composing = false, in.Composing()
	if d.focus {
		in.Focus()
		if d.selectAll {
			in.SetTextSelection(0, utf8.RuneCountInString(d.value))
		}
		d.focus, d.selectAll = false, false
	}
	d.focused = in.Focused()
	if in.Changed() && before != d.value {
		w.problem = nil
	}
	if d.composing || w.pending != "" {
		return
	}
	if d.cancel || in.Shortcut(0, ui.KeyEscape) {
		w.draft, w.problem = nil, nil
		w.scroll.Focus()
		return
	}
	if !w.busy && !stale && (d.commit || in.FocusLeft() && w.problem == nil) {
		if d.commit {
			w.scroll.Focus()
		}
		d.commit = false
		if _, err := w.Flush(emit); err != nil {
			w.problem = err
		}
		c.Invalidate()
	}
}

func (w *nativeGridWidget) notice(c *ui.Context, p theme.Palette) {
	problem := w.source.Problem()
	if problem == nil && w.problem == nil && !w.stale() {
		return
	}
	ui.Row(c.Key("notice")).FillWidth().Padding(4, 8).AlignItems(ui.Center).Gap(6).Background(p.Warning.Alpha(.08)).Shrink(0).Children(func() {
		var label string
		switch {
		case w.stale():
			label = tr("表格已更改，请复制草稿后再放弃。", "Grid changed. Copy your draft before discarding it.")
		case w.problem != nil:
			label = w.problem.Error()
		default:
			label = problem.Error()
		}
		ui.Text(c, label).Role(ui.RoleAlert).TextColor(p.Warning).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(label)
		if problem != nil && ui.Button(c, tr("重试", "Retry")).Disabled(w.busy).Clicked() {
			w.source.Retry()
		}
		if w.draft != nil && ui.Button(c, tr("放弃草稿", "Discard draft")).Disabled(w.pending != "").Clicked() {
			w.draft, w.problem = nil, nil
			w.scroll.Focus()
		}
	})
}

// Only the extent has the dimensions of the full sheet. Headers have their
// own clipped strips so they stay pinned as either axis scrolls.
func (w *nativeGridWidget) body(c *ui.Context, p theme.Palette, emit nativeSurfaceEmitter) {
	sheet := ui.Column(c.Key("sheet")).FillWidth().Grow(1).MinHeight(0).Clip().Role(ui.RoleGrid).Label(cmp.Or(w.node.Props.Label, w.node.ID))
	rect := sheet.Bounds()
	w.width, w.height = max(1, rect.W-gridGutter), max(1, rect.H-gridHeaderHeight)
	// The previous dimensions remain available while a refreshed page
	// loads. Keep both the offset and the request at the user's position.
	first := w.clamp(gridPoint{int(w.scroll.Y / gridCellHeight), int(w.scroll.X / gridCellWidth)})
	rows := min(gp.MaxGridRows, int(math.Ceil(float64(w.height/gridCellHeight)))+1)
	cols := min(gp.MaxGridCols, int(math.Ceil(float64(w.width/gridCellWidth)))+1)
	if w.ready {
		rows, cols = min(rows, w.rows-first.row), min(cols, w.cols-first.col)
		sheet.RowCount(w.rows + 1).ColumnCount(w.cols + 1)
	}
	w.source.Viewport(first.row, first.col, max(1, rows), max(1, cols))
	if !w.ready {
		rows, cols = 0, 0
	}
	sheet.Children(func() {
		ui.Row(c.Key("headers")).AlignItems(ui.Stretch).Role(ui.RoleRow).Height(gridHeaderHeight).FillWidth().Shrink(0).Background(p.GroupBg).Children(func() {
			corner := ui.ButtonBase(c).Label(tr("选择全部", "Select all")).Width(gridGutter).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Disabled(!w.available())
			corner.Children(func() { ui.Text(c, "#").TextColor(p.TextMuted).FontSize(12) })
			if corner.Clicked() {
				w.command("selectAll", c.Services())
				w.scroll.Focus()
			}
			ui.Box(c).Grow(1).MinWidth(0).Clip().Children(func() {
				for col := first.col; col < first.col+cols; col++ {
					w.columnHeader(c, p, col, emit)
				}
			})
		})
		ui.Row(c.Key("rows")).AlignItems(ui.Stretch).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Box(c.Key("gutter")).Width(gridGutter).Shrink(0).Clip().Background(p.GroupBg).Children(func() {
				for row := first.row; row < first.row+rows; row++ {
					w.rowHeader(c, p, row)
				}
			})
			body := ui.ScrollBoth(c.Key("body")).Grow(1).MinWidth(0).Clip().Focusable().FocusRing(false).TrackScroll(&w.scroll).Disabled(w.node.Props.Disabled)
			services := c.Services()
			body.HandleInput(func(e ui.InputEvent) bool { return w.input(e, services) }).
				ContextMenu(func(m *ui.Menu) { w.menu(m, services, emit) })
			if _, cell, ok := w.active(); ok && !cell.ReadOnly && w.available() && w.allowed("grid.edit") {
				body.TextCaret(ui.Rect{X: max(0, min(w.width-2, float32(w.cursor.col)*gridCellWidth-w.scroll.X+7)), Y: max(0, min(w.height-gridCellHeight, float32(w.cursor.row)*gridCellHeight-w.scroll.Y)), W: 1, H: gridCellHeight})
			}
			body.Children(func() {
				ui.Box(c).Size(max(w.width, float32(w.cols)*gridCellWidth), max(w.height, float32(w.rows)*gridCellHeight)).Shrink(0).Children(func() {
					if !w.ready || w.rows == 0 || w.cols == 0 {
						message := tr("空表格", "Empty grid")
						if !w.ready {
							message = tr("正在加载…", "Loading…")
						}
						ui.Text(c, message).Absolute().Top(w.scroll.Y + 10).Left(w.scroll.X + 10).TextColor(p.TextMuted)
						return
					}
					paint := w.cellPaint(&p)
					// The scroller already maps the pointer to a cell. Keep the
					// hit target stable when virtual rows enter under a resting
					// pointer, otherwise rehover asks for a second frame.
					for row := first.row; row < first.row+rows; row++ {
						ui.Box(c.Key(row)).PassThrough().Absolute().Top(float32(row)*gridCellHeight).Left(float32(first.col)*gridCellWidth).
							Size(float32(cols)*gridCellWidth, gridCellHeight).Role(ui.RoleRow).RowIndex(row + 2).Children(func() {
							for col := first.col; col < first.col+cols; col++ {
								w.cell(c, &paint, gridPoint{row, col}, col-first.col)
							}
						})
					}
				})
			})
		})
	})
}

func (w *nativeGridWidget) rowHeader(c *ui.Context, p theme.Palette, row int) {
	label := strconv.Itoa(row + 1)
	item := ui.ButtonBase(c.Key(row)).Absolute().Top(float32(row)*gridCellHeight-w.scroll.Y).Size(gridGutter, gridCellHeight).
		Role(ui.RoleRowHeader).Label(label).Justify(ui.Center).AlignItems(ui.Center).Disabled(w.node.Props.Disabled)
	first, last := w.selected()
	if first.row <= row && row <= last.row {
		item.Background(p.Accent.Alpha(.13))
	}
	item.Children(func() { ui.Text(c, label).FontSize(12).TextColor(p.TextMuted) })
	if item.Clicked() && w.cols > 0 && w.draft == nil {
		w.anchor, w.cursor = gridPoint{row, 0}, gridPoint{row, w.cols - 1}
		w.scroll.Focus()
	}
}

func (w *nativeGridWidget) columnHeader(c *ui.Context, p theme.Palette, col int, emit nativeSurfaceEmitter) {
	field, ok := w.source.Column(col)
	name := cmp.Or(field.Title, gridLetter(col))
	item := ui.ButtonBase(c.Key(col)).Absolute().Left(float32(col)*gridCellWidth-w.scroll.X).Size(gridCellWidth, gridHeaderHeight).
		Role(ui.RoleColumnHeader).Label(name).Padding(0, 8).AlignItems(ui.Center).Gap(5).Clip().ColumnIndex(col+2).
		BorderColor(p.Border).BorderWidth(0, 1, 1, 0).Disabled(!ok || !w.available() || w.draft != nil)
	first, last := w.selected()
	if item.Hovered() {
		item.Background(p.Hover)
	} else if first.col <= col && col <= last.col {
		item.Background(p.Accent.Alpha(.13))
	}
	direction := w.node.Props.SortDirection
	if field.ID != w.node.Props.SortColumn {
		direction = ""
	}
	item.Children(func() {
		if name != gridLetter(col) {
			ui.Text(c, gridLetter(col)).TextColor(p.TextMuted).FontSize(11).Shrink(0)
		}
		ui.Text(c, gridPreview(name)).FontSize(12).FontWeight(600).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
		if direction == "asc" || direction == "desc" {
			symbol := "↑"
			if direction == "desc" {
				symbol = "↓"
			}
			ui.Text(c, symbol).TextColor(p.Accent).Shrink(0)
		}
	})
	if item.Clicked() && w.allowed("grid.sort") {
		next := "asc"
		if direction == "asc" {
			next = "desc"
		} else if direction == "desc" {
			next = "none"
		}
		w.problem = w.send(emit, "grid.sort", gp.GridSort{ColumnID: field.ID, Direction: next})
		w.scroll.Focus()
	}
	item.ContextMenu(func(m *ui.Menu) {
		if w.draft == nil {
			w.cursor.col = col
			w.anchor = w.cursor
		}
		w.menu(m, c.Services(), emit)
	})
}

type gridCellPaint struct {
	palette           *theme.Palette
	first, last       gridPoint
	stripe, selection ui.Color
}

func (w *nativeGridWidget) cellPaint(p *theme.Palette) gridCellPaint {
	first, last := w.selected()
	stripe, selection := p.Text.Alpha(.025), p.Accent.Alpha(.14)
	// The grid paints CardBg under the whole sheet. Resolve the two
	// overlays once, so scrolling can use opaque fills for long spans.
	// A translucent card still needs the actual background underneath.
	if p.CardBg.A == 255 {
		stripe, selection = stripe.Over(p.CardBg), selection.Over(p.CardBg)
	}
	return gridCellPaint{palette: p, first: first, last: last, stripe: stripe, selection: selection}
}

func (w *nativeGridWidget) cell(c *ui.Context, paint *gridCellPaint, at gridPoint, offset int) {
	p := paint.palette
	_, cell, ok := w.source.Cell(at.row, at.col)
	chosen := paint.first.row <= at.row && at.row <= paint.last.row && paint.first.col <= at.col && at.col <= paint.last.col
	box := ui.Row(c.Key(at.col)).Absolute().Left(float32(offset)*gridCellWidth).Size(gridCellWidth, gridCellHeight).
		Role(ui.RoleCell).ColumnIndex(at.col+2).Label(at.name()).
		BorderColor(p.Border).BorderWidth(0, 1, 1, 0)
	if chosen {
		box.Selected(true).Background(paint.selection).TextColor(p.Text)
		if at == w.cursor {
			box.Border(2, p.Accent)
		}
	} else if at.row%2 == 1 {
		box.Background(paint.stripe)
	}
	value := cmp.Or(cell.Display, cell.Value)
	if !ok {
		value = "…"
		cell.Tone = "muted"
	}
	if d := w.draft; d != nil && at == d.at && d.event == "grid.edit" && !w.stale() {
		value = cmp.Or(d.preedit, d.value)
	}
	if cell.ReadOnly && cell.Tone == "" {
		cell.Tone = "muted"
	}
	if cell.Tip != "" {
		box.Tooltip(gridPreview(cell.Tip))
	} else {
		box.PassThrough()
	}
	// Keep the accessible cell and its borders, but avoid building and
	// shaping an empty Text element for every blank in a sparse grid.
	if value == "" {
		return
	}
	box.Padding(0, 8).AlignItems(ui.Center).Clip().Children(func() {
		txt := ui.Text(c, gridPreview(value)).PassThrough().TextColor(nativeTone(*p, cell.Tone)).FontSize(13).SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
		if cell.Kind == "number" {
			txt.TextAlign(ui.End)
		}
	})
}

// Bound shaping work for very long values. Editing and copying always use
// the complete original strings.
func gridPreview(v string) string {
	if len(v) <= 512 {
		return v
	}
	i := 512
	for !utf8.RuneStart(v[i]) {
		i--
	}
	return v[:i] + "…"
}

func (w *nativeGridWidget) menu(m *ui.Menu, services ui.Services, emit nativeSurfaceEmitter) {
	if w.node.Props.Disabled || w.draft != nil {
		return
	}
	can := w.available()
	rowID, cell, hasCell := w.active()
	var col gp.GridColumn
	var hasCol bool
	if w.cols > 0 {
		col, hasCol = w.source.Column(w.cursor.col)
	}
	if m.Item(tr("复制", "Copy")).Disabled(!hasCell).Chosen() {
		w.command("copy", services)
	}
	if w.allowed("grid.edit") {
		blocked := !can || !hasCell || cell.ReadOnly
		if m.Item(tr("粘贴", "Paste")).Disabled(blocked).Chosen() {
			w.command("paste", services)
		}
		if m.Item(tr("清空内容", "Clear contents")).Disabled(blocked).Chosen() {
			w.command("delete", services)
		}
	}
	action := func(label, event string, target gp.GridStructure, valid bool) {
		if !w.allowed(event) {
			return
		}
		key := fmt.Sprintf("%s/%s/%s/%s", event, target.Position, target.RowID, target.ColumnID)
		item := m.Item(label).ID(key).Disabled(!can || !valid)
		if event == "grid.deleteColumn" || event == "grid.deleteRow" {
			item.Danger()
		}
		if !item.Chosen() {
			return
		}
		w.scroll.Focus()
		if event == "grid.renameColumn" {
			w.begin(true)
			return
		}
		w.problem = w.send(emit, event, target)
	}
	if w.allowed("grid.insertRow") || w.allowed("grid.deleteRow") {
		m.Separator()
	}
	action(tr("在上方插入行", "Insert row above"), "grid.insertRow", gp.GridStructure{RowID: rowID, Position: "before"}, hasCell)
	action(tr("在下方插入行", "Insert row below"), "grid.insertRow", gp.GridStructure{RowID: rowID, Position: "after"}, hasCell || w.rows == 0)
	action(tr("删除行", "Delete row"), "grid.deleteRow", gp.GridStructure{RowID: rowID}, hasCell)
	if w.allowed("grid.insertColumn") || w.allowed("grid.deleteColumn") || w.allowed("grid.renameColumn") {
		m.Separator()
	}
	action(tr("在左侧插入列", "Insert column left"), "grid.insertColumn", gp.GridStructure{ColumnID: col.ID, Position: "before"}, hasCol)
	action(tr("在右侧插入列", "Insert column right"), "grid.insertColumn", gp.GridStructure{ColumnID: col.ID, Position: "after"}, hasCol || w.cols == 0)
	action(tr("重命名列", "Rename column"), "grid.renameColumn", gp.GridStructure{ColumnID: col.ID}, hasCol)
	action(tr("删除列", "Delete column"), "grid.deleteColumn", gp.GridStructure{ColumnID: col.ID}, hasCol)
}
