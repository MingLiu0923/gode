package ui

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/theme"
)

// The editor attaches this overlay to the symbol, but only limits it to
// the window. Keep long documentation in the originating editor pane.
func (a *App) renderEditorHover(c *ui.Context, panel ui.Element, st *editor.State, h *editor.HoverCard, path string) {
	p := a.activePalette(c)
	pane := a.lastEditorRect
	if st == a.splitEditor {
		pane = a.lastSplitEditorRect
	}
	winW, winH := a.viewportSize(c)
	if pane.W <= 0 || pane.H <= 0 {
		pane.W, pane.H = winW, winH
	}
	font := h.Font()
	size := max(float32(12), font.Size)
	text := h.Text()
	width := min(580, min(pane.W, winW)-12)
	if len(text) < 256 && text != "" && len(h.Diagnostics()) == 0 {
		w, _ := c.MeasureText(0, ui.Span{Text: text, Size: size, Font: font.Family})
		minWidth := float32(96)
		if strings.Contains(text, "\n") {
			minWidth = 200 // room for the language label and Copy button
		}
		width = min(width, max(minWidth, w+40))
	}
	height := min(360, min(pane.H, winH)*0.5)
	start, end := h.Range()
	if pos, ok := st.Rect(start); ok {
		x := max(6, min(pos.X, pane.W-width-6))
		above, below := pos.Y, pane.H-pos.Y-pos.H
		if below > above {
			panel.Attach(ui.AnchorBottomLeft, ui.AnchorTopLeft).Margin(4, pos.X-x, 0, 0)
		} else {
			panel.Margin(0, pos.X-x, 4, 0)
		}
		height = min(height, max(above, below)-8)
	}
	panel.Label(a.tr("悬浮文档", "Hover documentation")).Width(max(1, width)).MaxHeight(max(1, height)).
		Background(p.PopupBg).Border(1, p.PopupBorder).Radius(theme.RadiusPopup).
		Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.2)).Clip()
	panel.Children(func() {
		ui.Scroll(c.Key([2]int{start, end})).FillWidth().MinHeight(0).Shrink(1).Clip().Children(func() {
			ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Selectable().Children(func() {
				for _, d := range h.Diagnostics() {
					ui.Row(c).FillWidth().Gap(6).Children(func() {
						ui.Box(c).Width(3).Shrink(0).Radius(1.5).Background(h.Theme().SeverityColor(d.Severity)).AlignSelf(ui.Stretch)
						msg := d.Message
						if d.Source != "" {
							msg += " (" + d.Source + ")"
						}
						ui.Text(c, msg).Grow(1).MinWidth(0).FontSize(size).TextColor(p.Text).Wrap()
					})
				}
				if text != "" {
					opts := hoverMarkdownOptions(panel, p, font.Family, size)
					opts.OnLink = func(url string) {
						a.handleMarkdownLink(c.Services(), filepath.Dir(path), opts, url)
					}
					markdown.View(c, text, opts).FillWidth()
				}
				h.Content()
			})
		})
	})
}

// Retain the Markdown theme while scrolling. Hovering a symbol must not
// start image downloads or enable editing the document's task lists.
func hoverMarkdownOptions(panel ui.Element, p theme.Palette, family string, size float32) *markdown.Options {
	type style struct {
		id     theme.ID
		dark   bool
		family string
		size   float32
	}
	return ui.Local(panel, style{p.ID, p.Dark, family, size}, func() markdown.Options {
		th := buildMarkdownTheme(p, size)
		th.CodeFont, th.CodeSize, th.CodeBlockPadding = family, 1, 0.6
		return markdown.Options{Theme: th, WrapCode: true, ShareSelection: true}
	})
}
