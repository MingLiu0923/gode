package ui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/diagram"
	"gode/internal/theme"
)

type diagramOrigin struct {
	path             string
	buffer           *editor.Buffer
	version          uint64
	block, fenceLine int
	paneHeight       float32 // available height for standalone files
}

type diagramFence struct {
	source string
	line   int
}

func (a *App) localDiagram(block, fenceLine int) diagramOrigin {
	ms := a.mediaState()
	return diagramOrigin{path: ms.mdPath, buffer: ms.mdDoc.buffer.Value(), version: ms.mdDoc.version, block: block, fenceLine: fenceLine}
}

func (a *App) jumpToDiagram(o diagramOrigin, line int) bool {
	tab := a.tabs[o.path]
	if o.path == "" || a.activeAbs != o.path || tab == nil || tab.doc == nil || tab.editor == nil ||
		o.buffer == nil || tab.doc.Buffer != o.buffer || o.buffer.Version() != o.version || line < 1 {
		return false
	}
	row := o.fenceLine + line - 1
	if row >= o.buffer.LineCount() {
		return false
	}
	tab.editor.GoTo(editor.Pos{Line: row})
	if a.mdPreviewMode == 1 {
		a.mdPreviewMode = 2
	}
	return true
}

// Plugin and AI views have no local editor target, even when an editor tab
// is active behind them.
func (a *App) enableMermaid(opts *markdown.Options, p theme.Palette) {
	a.bindMermaid(opts, p, false)
}

func (a *App) bindMermaid(opts *markdown.Options, p theme.Palette, local bool) {
	if opts.Code == nil {
		opts.Code = make(map[string]func(*ui.Context, *markdown.CodeBlockView))
	}
	opts.Code["mermaid"] = func(c *ui.Context, b *markdown.CodeBlockView) {
		if b.Open {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		if !local {
			a.diagramPanel(c, p, b.Code(), diagramOrigin{}, b)
			return
		}
		// A CodeBlockView belongs to a single build. Keep just the source
		// and line on the current document snapshot, never the view itself.
		doc := &a.mediaState().mdDoc
		f, ok := doc.diagrams[b.Index]
		if !ok {
			if doc.diagrams == nil {
				doc.diagrams = make(map[int]diagramFence)
			}
			f = diagramFence{source: b.Code(), line: b.SourceLine()}
			doc.diagrams[b.Index] = f
		}
		a.diagramPanel(c, p, f.source, a.localDiagram(b.Index, f.line), b)
	}
}

// The user's choice is separate from the renderer serving this revision.
// A compatibility fallback must never become a persistent WebView override.
type diagramMode uint8

const (
	diagramAuto diagramMode = iota
	diagramWebOnly
	diagramNativeOnly
)

func (mode diagramMode) useWebView(err error) bool {
	if mode != diagramAuto {
		return mode == diagramWebOnly
	}
	var diagnostic *diagram.Diagnostic
	return errors.As(err, &diagnostic) && diagnostic.Kind == diagram.Unsupported
}

type diagramPanelState struct {
	mode       diagramMode
	source     bool
	line       int
	copied     time.Time
	web        *diagramPreview
	request    diagramRequest
	viewport   diagramViewport
	height     float32
	lastSource string
	expanded   bool
	viewerOpen bool
}

func (d *diagramPanelState) Close() error {
	d.request.stop()
	d.viewport = diagramViewport{}
	d.web = nil
	return nil
}

func diagramButton(c *ui.Context, p theme.Palette, key, text string, accent bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(24).MinWidth(24).Padding(0, 7).Radius(5).
		Label(text).Cursor(ui.CursorPointer)
	fg := p.Text
	if accent {
		btn.Background(p.Accent.Alpha(.12))
		fg = p.Accent
	}
	if btn.Hovered() {
		btn.Background(p.Selected)
	}
	btn.Children(func() { ui.Text(c, text).FontSize(11.5).TextColor(fg).SingleLine() })
	return btn.Clicked()
}

func (a *App) diagramPanel(c *ui.Context, p theme.Palette, src string, origin diagramOrigin, block *markdown.CodeBlockView) {
	type panelKey struct{ block, line int }
	box := ui.Column(c.Key(panelKey{origin.block, origin.fenceLine})).FillWidth().MinWidth(0).BorderWidth(1).BorderColor(p.Border).Radius(theme.RadiusRow).Clip()
	ms := a.mediaState()
	d := ui.Local(box, "diagram", func() diagramPanelState {
		state := diagramPanelState{height: 240}
		if origin.path != "" {
			state.mode = ms.mdDoc.diagramModes[origin.block]
		}
		return state
	})
	width := int(box.LayoutBounds().W) - 2
	visible := box.InViewMargin(480, 0) || d.viewerOpen
	oversize := len(src) > diagram.MaxSourceBytes
	if d.lastSource != src {
		if d.lastSource != "" {
			d.mode = diagramAuto
			d.expanded = false
		}
		d.lastSource, d.line = src, 0
		d.viewerOpen = false
	}
	// Discard stale work even if the new input cannot be rendered. An
	// offscreen panel retains its size, not a second unbounded scene cache.
	if !visible || oversize || d.source {
		d.request.stop()
		d.viewport = diagramViewport{}
		d.web = nil
	} else if d.mode != diagramWebOnly && width > 0 {
		var post func(func())
		if a.win != nil || a.testPostUIHook != nil {
			post = a.postUI
		}
		d.request.start(post, &ms.diagrams, diagramKey{source: src, width: width, font: c.Theme().Font})
	}
	native := !d.mode.useWebView(d.request.err)
	if !native {
		d.expanded = false
		d.viewport = diagramViewport{}
	}
	box.Children(func() {
		bar := ui.Row(c).FillWidth().Wrap().Padding(5, 8).Gap(4).Background(p.GroupBg).
			AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border)
		if d.expanded && native && !d.source {
			bar.Sticky().Top(0).ZIndex(2)
		}
		_, windowHeight := c.Size()
		limit := min(float32(640), max(144, windowHeight*.65))
		if origin.paneHeight > 0 {
			limit = max(80, origin.paneHeight-max(35, bar.LayoutBounds().H)-2)
		}
		bar.Shrink(0).Children(func() {
			ui.Text(c, "Mermaid").Bold().FontSize(11.5).TextColor(p.TextMuted).Padding(0, 5)
			badge, toggle, next := tr("原生", "Native"), tr("兼容预览", "Compatible"), diagramWebOnly
			switch {
			case d.mode == diagramWebOnly:
				badge, toggle, next = tr("兼容", "WebView"), tr("恢复自动", "Auto"), diagramAuto
			case d.mode == diagramNativeOnly:
				badge, toggle, next = tr("仅原生", "Native only"), tr("恢复自动", "Auto"), diagramAuto
			case !native:
				badge, toggle, next = tr("自动兼容", "Auto fallback"), tr("仅原生", "Native only"), diagramNativeOnly
			}
			status := ui.Text(c, badge).FontSize(10.5).Bold().TextColor(p.Accent).Background(p.Accent.Alpha(.1)).Radius(4).Padding(3, 6)
			if !native && d.mode == diagramAuto {
				status.Tooltip(tr("原生渲染暂不支持，已切换到离线 WebView。", "Using the offline WebView for unsupported syntax.") + "\n" + d.request.err.Error())
			}
			if diagramButton(c, p, "renderer", toggle, false) {
				d.mode = next
				native = !d.mode.useWebView(d.request.err)
				d.source, d.line = false, 0
				if d.expanded {
					d.expanded = false
					box.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
				}
				c.Invalidate()
			}
			ui.Box(c).Grow(1)
			if native && !d.source && d.request.scene != nil && block != nil &&
				(d.expanded || d.request.scene.Height*max(d.viewport.scale, .8) > limit) {
				label := tr("展开长图", "Expand")
				if d.expanded {
					label = tr("收起长图", "Collapse")
				}
				if diagramButton(c, p, "expand", label, true) {
					d.expanded = !d.expanded
					if !d.expanded {
						box.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
					}
					c.Invalidate()
				}
			}
			if !d.source && native && d.request.scene != nil {
				if diagramButton(c, p, "viewer", tr("查看大图", "Open viewer"), false) {
					d.viewerOpen = true
				}
				d.viewport.zoomControls(c, p, false)
			} else if !d.source && !native && d.web != nil && d.web.ready && !d.web.closed && !d.web.failed {
				for _, v := range []struct {
					label, js string
				}{
					{"−", "0.8"}, {tr("适应", "Fit"), "0"}, {"+", "1.25"},
				} {
					if diagramButton(c, p, "zoom-"+v.js, v.label, false) {
						go d.web.view.Page().Eval("window.zoomDiagram(" + v.js + ")")
					}
				}
			}
			label := tr("图表源码", "Diagram source")
			if d.source {
				label = tr("返回图表", "Show diagram")
			}
			if diagramButton(c, p, "diagram-toggle", label, d.source) {
				d.source = !d.source
				d.line = 0
				if d.expanded {
					box.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
				}
				c.Invalidate()
			}
			copyLabel := tr("复制", "Copy")
			if c.Now().Before(d.copied) {
				copyLabel = tr("已复制", "Copied")
				c.After(d.copied.Sub(c.Now()))
			}
			if diagramButton(c, p, "copy", copyLabel, false) {
				c.Services().WriteClipboard(src)
				d.copied = c.Now().Add(1200 * time.Millisecond)
				c.Invalidate()
			}
		})
		source := func() {
			if block != nil && d.line == 0 {
				block.Body(c)
				return
			}
			diagramSource(c, p, src, d.line)
		}
		if origin.path != "" {
			if d.mode != diagramAuto {
				if ms.mdDoc.diagramModes == nil {
					ms.mdDoc.diagramModes = make(map[int]diagramMode)
				}
				ms.mdDoc.diagramModes[origin.block] = d.mode
			} else {
				delete(ms.mdDoc.diagramModes, origin.block)
			}
		}
		// Keep the unsupported diagnostic while the automatic WebView is
		// mounted. Clearing it would retry the same source on every frame.
		if (d.mode == diagramWebOnly || d.source) && d.request.key.width != 0 {
			d.request.stop()
			d.viewport = diagramViewport{}
		}
		if native || d.source {
			d.web = nil
		}
		if d.source {
			source()
			return
		}
		if oversize {
			ui.Text(c, tr("图表超过 256 KiB，显示源码。", "Diagram exceeds 256 KiB. Showing source.")).TextColor(p.Warning).Padding(8)
			source()
			return
		}
		if !visible {
			ui.Box(c).FillWidth().Height(d.height).Shrink(0)
			return
		}
		if native {
			if d.request.err != nil {
				diagramError(c, p, d.request.err)
				source()
			} else if d.request.scene != nil {
				d.viewport.inline, d.viewport.expanded, d.viewport.limit = block != nil, d.expanded, limit
				d.viewport.toolbarBottom = bar.Bounds().Y + bar.Bounds().H
				jump := func(line int) {
					d.viewerOpen = false
					if !a.jumpToDiagram(origin, line) {
						d.source, d.line = true, line
					}
				}
				d.viewport.canvas(c, p, d.request.scene, jump)
				d.height = d.viewport.h
				if d.viewerOpen {
					d.viewer(c, p, jump)
				}
			} else {
				if width <= 0 {
					c.Invalidate()
				}
				ui.Column(c).FillWidth().Height(d.height).Center().Children(func() {
					ui.Text(c, tr("正在绘制图表…", "Drawing diagram…")).FontSize(12).TextColor(p.TextMuted)
				})
			}
			return
		}
		if a.win == nil {
			ui.Text(c, tr("系统 WebView 不可用，显示源码。", "System WebView unavailable. Showing source.")).FontSize(11).TextColor(p.Warning).Padding(8)
			source()
			return
		}
		// The WebView has a separate element lifetime. Switching renderers,
		// hiding the block or closing the tab unmounts it and stops its timer.
		host := ui.Column(c.Key("compat")).FillWidth().MinWidth(0)
		web := ui.Local(host, "web", func() diagramPreview { return diagramPreview{height: d.height} })
		d.web = web
		if web.failed {
			_ = web.Close()
			ui.Text(c, tr("系统 WebView 不可用，显示源码。", "System WebView unavailable. Showing source.")).FontSize(11).TextColor(p.Warning)
			source()
			return
		}
		web.update(a.win, src, p.Dark)
		d.height = web.height
		host.Children(func() {
			if web.view == nil {
				ui.Text(c, tr("正在加载图表…", "Loading diagram…")).FontSize(12).TextColor(p.TextMuted)
			} else {
				ui.WebView(c, web.view).Height(web.height).Shrink(0).FillWidth()
			}
		})
	})
}

func diagramError(c *ui.Context, p theme.Palette, err error) {
	label := tr("图表语法错误", "Invalid diagram")
	var diag *diagram.Diagnostic
	if errors.As(err, &diag) {
		switch diag.Kind {
		case diagram.Unsupported:
			label = tr("原生预览暂不支持", "Unsupported in native preview")
		case diagram.Limit:
			label = tr("图表超过限制", "Diagram limit exceeded")
		}
		if diag.Line > 0 {
			label += fmt.Sprintf(tr(" · 第 %d 行", " · Line %d"), diag.Line)
		}
	}
	ui.Text(c, label+"  "+err.Error()).FontSize(12).TextColor(p.Warning).Wrap().Padding(10, 12)
}

func diagramSource(c *ui.Context, p theme.Palette, src string, line int) {
	ui.ScrollHorizontal(c.Key("diagram-source")).FillWidth().Shrink(0).Clip().Children(func() {
		ui.Column(c).Padding(12).Selectable().Children(func() {
			text := func(s string) ui.Element {
				return ui.Text(c, s).Font("monospace").FontSize(12).TextColor(p.Text).NoWrap()
			}
			if line <= 0 {
				text(src)
				return
			}
			lines := strings.Split(src, "\n")
			if line > len(lines) {
				text(src)
				return
			}
			if line > 1 {
				text(strings.Join(lines[:line-1], "\n"))
			}
			mark := text(lines[line-1]).Background(p.Selected)
			if mark.Bounds().H == 0 {
				mark.ScrollIntoView()
			}
			if line < len(lines) {
				text(strings.Join(lines[line:], "\n"))
			}
		})
	})
}
