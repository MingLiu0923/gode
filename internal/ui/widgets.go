package ui

import (
	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
)

// wincIconBtn renders Winc's signature borderless icon button: transparent at
// rest, soft rounded Hover background, tinted active state, zero boxy border.
func wincIconBtn(c *ui.Context, p theme.Palette, key string, ic theme.IconSpec, size float32, active, disabled bool, tip string) bool {
	btn := ui.Row(c.Key(key)).Width(size).Height(size).Center().Radius(theme.RadiusRow)
	if tip != "" {
		btn.Label(tip)
	}
	fg := p.TextMuted
	if disabled {
		fg = p.TextDim
	} else if active {
		btn.Background(p.CurrentFile)
		fg = p.Accent
	} else if btn.Hovered() {
		btn.Background(p.Hover)
		fg = p.Text
	}
	btn.Children(func() {
		theme.DrawIcon(c, ic, 13.5, fg)
	})
	if disabled {
		return false
	}
	return btn.Clicked()
}

// wincColoredIconBtn renders a borderless icon button with a semantic accent tint.
func wincColoredIconBtn(c *ui.Context, p theme.Palette, key string, ic theme.IconSpec, size float32, tint ui.Color, tip string) bool {
	btn := ui.Row(c.Key(key)).Width(size).Height(size).Center().Radius(theme.RadiusRow)
	if tip != "" {
		btn.Label(tip)
	}
	if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		theme.DrawIcon(c, ic, 13, tint)
	})
	return btn.Clicked()
}

// wincPillBtn renders a compact Winc/IDEA-style rounded action button.
func wincPillBtn(c *ui.Context, p theme.Palette, key, label string, primary bool) bool {
	btn := ui.Row(c.Key(key)).Height(24).Padding(0, 10).Gap(5).Center().Radius(theme.RadiusRow)
	fg := p.Text
	if primary {
		btn.Background(p.AccentFill)
		if btn.Hovered() {
			btn.Background(p.Accent)
		}
		fg = p.OnAccent
	} else {
		btn.Background(p.Hover).BorderWidth(1).BorderColor(p.Border)
		if btn.Hovered() {
			btn.Background(p.CurrentFile)
		}
	}
	btn.Children(func() {
		txt := ui.Text(c, label).FontSize(11.5).TextColor(fg)
		if primary {
			txt.Bold()
		}
	})
	return btn.Clicked()
}

// wincModeSeg renders Winc's compact 2-option segmented toggle (e.g. 代码 | 差异).
func wincModeSeg(c *ui.Context, p theme.Palette, key string, selected *int, optA, optB string) {
	ui.Row(c.Key(key)).Height(26).Padding(2).Gap(2).Radius(theme.RadiusTab).Background(p.Hover).AlignItems(ui.Center).Children(func() {
		drawOpt := func(idx int, label string) {
			el := ui.Row(c.Key(label)).Height(22).Padding(0, 10).Center().Radius(theme.RadiusRow)
			if *selected == idx {
				el.Background(p.CurrentFile)
			} else if el.Hovered() {
				el.Background(p.Hover)
			}
			el.Children(func() {
				txt := ui.Text(c, label).FontSize(11.5)
				if *selected == idx {
					txt.Bold().TextColor(p.Text)
				} else {
					txt.TextColor(p.TextMuted)
				}
			})
			if el.Clicked() {
				*selected = idx
			}
		}
		drawOpt(0, optA)
		drawOpt(1, optB)
	})
}

// wincSep renders a subtle 14px vertical separator inside toolbars.
func wincSep(c *ui.Context, p theme.Palette) {
	ui.Box(c).Width(1).Height(14).Background(p.Border)
}

// wincDialog wraps MyGo's ui.DialogBase with Winc's exact single-frame card
// chrome (no double-boxed padding around dialogs!), crisp 1px border, soft shadow,
// and optional light dim scrim.
func wincDialog(c *ui.Context, p theme.Palette, open *bool, width, height float32, dimBackdrop bool, body func()) {
	ui.DialogBase(c, open, func(backdrop, panel ui.Element) {
		if dimBackdrop {
			backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		} else {
			backdrop.Background(ui.Transparent)
		}
		shadowAlpha := float32(0.44)
		if !p.Dark {
			shadowAlpha = 0.16
		}
		panel.Padding(0).Radius(theme.RadiusIsland).Background(p.PopupBg).
			BorderWidth(1).BorderColor(p.PopupBorder).Clip().
			Shadow(0, 14, 38, 0, ui.RGBA(0, 0, 0, shadowAlpha)).
			Transition(theme.DialogTransition())
		if width > 0 {
			panel.Width(width)
		}
		if height > 0 {
			panel.Height(height)
		}
		body()
	})
}

// wincFloatingCard renders a lightweight Winc peek/picker floating card (places.rs,
// tab_switch.rs, picker.rs): zero dark backdrop dimming, auto-hugging height,
// RADIUS_BAR (8px), crisp 1px border, and soft elevation shadow.
func wincFloatingCard(c *ui.Context, p theme.Palette, open *bool, width float32, body func()) {
	ui.DialogBase(c, open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.Transparent)
		shadowAlpha := float32(0.42)
		if !p.Dark {
			shadowAlpha = 0.14
		}
		panel.Padding(0).Radius(theme.RadiusBar).Background(p.PopupBg).
			BorderWidth(1).BorderColor(p.PopupBorder).Clip().
			Shadow(0, 10, 30, 0, ui.RGBA(0, 0, 0, shadowAlpha)).
			Transition(theme.PopupTransition())
		if width > 0 {
			panel.Width(width)
		}
		body()
	})
}

// wincDangerBtn renders a compact destructive/deny pill button in Winc style.
func wincDangerBtn(c *ui.Context, p theme.Palette, key, label string) bool {
	b := ui.Row(c.Key(key)).Height(26).Padding(0, 11).AlignItems(ui.Center).
		Radius(theme.RadiusRow).BorderWidth(1).BorderColor(p.Error.Alpha(0.45))
	if b.Hovered() {
		b.Background(p.Error.Alpha(0.24))
	} else {
		b.Background(p.Error.Alpha(0.14))
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(11.5).Bold().TextColor(p.Error)
	})
	return b.Clicked()
}
