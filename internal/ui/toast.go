package ui

import (
	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
)

func (a *App) toastDetailDialog(c *ui.Context, p theme.Palette) {
	t := a.toastDetail
	w, h := a.viewportSize(c)
	open := true
	wincDialog(c, p, &open, min(560, w-40), 0, true, func() {
		ui.Column(c.Key("toast-detail")).FillWidth().Padding(16).Gap(14).Children(func() {
			ui.Scroll(c.Key("toast-detail-scroll")).FillWidth().MaxHeight(min(460, h-120)).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Selectable().Children(func() {
					if t.Title != "" {
						ui.Text(c, t.Title).FillWidth().Wrap().FontSize(14).Bold().TextColor(p.Text)
					}
					if t.Description != "" {
						ui.Text(c, t.Description).FillWidth().Wrap().FontSize(12).TextColor(p.Text)
					}
				})
			})
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if wincPillBtn(c, p, "toast-copy", a.tr("复制全部", "Copy All"), false) {
					text := t.Title
					if t.Title != "" && t.Description != "" {
						text += "\n"
					}
					c.WriteClipboard(text + t.Description)
				}
				ui.Box(c).Grow(1)
				if t.Action != "" && t.OnAction != nil && wincPillBtn(c, p, "toast-action", t.Action, false) {
					open = false
					t.OnAction()
				}
				if wincPillBtn(c, p, "toast-close", a.tr("关闭", "Close"), true) {
					open = false
				}
			})
		})
	})
	if !open {
		a.toastDetail = nil
	}
}
