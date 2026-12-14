package ui

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
)

func (v *diagramViewport) zoomControls(c *ui.Context, p theme.Palette, viewer bool) {
	ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
		if diagramButton(c, p, "zoom-out", "−", false) {
			v.zoom(.8, v.w/2, v.h/2)
		}
		if viewer {
			ui.Text(c, fmt.Sprintf("%.0f%%", 100*v.scale)).FontFeatures("tnum").FontSize(11.5).TextColor(p.TextMuted).SingleLine()
		} else if diagramButton(c, p, "fit", tr("适应", "Fit"), false) {
			v.zoom(0, 0, 0)
		}
		if diagramButton(c, p, "zoom-in", "+", false) {
			v.zoom(1.25, v.w/2, v.h/2)
		}
	})
	if viewer {
		if diagramButton(c, p, "width", tr("适宽", "Fit width"), false) {
			v.zoom(0, 0, 0)
		}
		if diagramButton(c, p, "actual", tr("原始大小", "Actual size"), false) {
			v.zoom(1/v.scale, v.w/2, v.h/2)
		}
	}
	if viewer || !v.inline {
		if diagramButton(c, p, "overview", tr("全图", "Fit all"), false) {
			v.fitAll()
		}
	}
}

// The viewer borrows immutable geometry, but its scroll and zoom never
// move the document or change the embedded preview's reading position.
func (d *diagramPanelState) viewer(c *ui.Context, p theme.Palette, jump func(int)) {
	w, h := c.Size()
	w, h = max(1, w-48), max(1, h-48)
	ui.DialogBase(c.Key("diagram-viewer"), &d.viewerOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, .46))
		panel.Width(w).Height(h).Radius(theme.RadiusIsland).Clip().Background(p.CardBg).
			BorderWidth(1).BorderColor(p.PopupBorder).Shadow(0, 10, 32, 0, ui.RGBA(0, 0, 0, .22))
		view := ui.Local(panel, "viewport", func() diagramViewport { return diagramViewport{viewer: true, scale: 1} })
		bar := ui.Row(c).FillWidth().Shrink(0).Wrap().Padding(8, 12).Gap(5).
			Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).AlignItems(ui.Center)
		bar.Children(func() {
			ui.Text(c, "Mermaid").FontSize(13).Bold().TextColor(p.Text)
			ui.Box(c).Grow(1)
			view.zoomControls(c, p, true)
			if diagramButton(c, p, "close-viewer", tr("关闭", "Close"), true) {
				d.viewerOpen = false
				c.Invalidate()
			}
		})
		view.limit = max(1, h-max(41, bar.LayoutBounds().H)-2)
		view.canvas(c, p, d.request.scene, jump)
	})
}
