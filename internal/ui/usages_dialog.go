package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/theme"
)

// findUsages queries gopls textDocument/references off the UI thread and opens
// Winc's lightweight floating Places/Usages peek card (view/editor/places.rs).
func (a *App) findUsages(doc *engine.Document, offset int) {
	if doc == nil {
		return
	}
	a.usagesSeq++
	seq := a.usagesSeq
	if a.usagesCancel != nil {
		a.usagesCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), lspUsagesTimeout)
	a.usagesCancel = cancel

	a.usagesOpen = true
	a.usagesLoading = true
	a.usagesErr = ""
	a.usagesSelIdx = 0
	a.usagesFilter = "all"
	a.statusMsg = a.tr("正在通过语言服务器查找用法...", "Finding usages via LSP...")

	go func() {
		defer cancel()
		res, err := a.eng.ReferencesAtOffset(ctx, doc, offset, true)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if seq != a.usagesSeq {
				return
			}
			a.usagesCancel = nil
			a.usagesLoading = false
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				msg := a.formatNavError(doc, err)
				a.usagesErr = msg
				a.usagesItems = nil
				a.statusMsg = "Find Usages 失败: " + msg
				return
			}
			a.usagesSymbol = res.Symbol
			a.usagesItems = res.Items
			a.usagesSelIdx = 0
			if len(res.Items) == 0 {
				a.statusMsg = fmt.Sprintf("未找到 %s 的其他引用", res.Symbol)
			} else {
				a.statusMsg = fmt.Sprintf("找到 %s 的 %d 处用法", res.Symbol, len(res.Items))
			}
		})
	}()
}

func (a *App) filteredUsages() []engine.UsageItem {
	if a.usagesFilter == "" || a.usagesFilter == "all" {
		return a.usagesItems
	}
	out := make([]engine.UsageItem, 0, len(a.usagesItems))
	for _, it := range a.usagesItems {
		if a.usagesFilter == "call" && it.Kind == "call" {
			out = append(out, it)
		} else if a.usagesFilter == "test" && it.Kind == "test" {
			out = append(out, it)
		}
	}
	return out
}

func usageCounts(items []engine.UsageItem) (calls, tests, decls int) {
	for _, it := range items {
		switch it.Kind {
		case "call":
			calls++
		case "test":
			tests++
		case "decl":
			decls++
		}
	}
	return
}

func usageKindStyle(kind string, p theme.Palette) (label string, col ui.Color) {
	switch kind {
	case "call":
		return "CALL", p.Accent
	case "test":
		return "TEST", p.Warning
	default:
		return "DECL", p.TextDim
	}
}

// usagesModal renders Winc's exact lightweight floating Places/Usages card (view/editor/places.rs):
// - Zero heavy dark scrim, zero double border, auto-hugging height (no giant empty space!)
// - Compact header (symbol name + count + subtle filter + Dock to Panel icon)
// - Scannable 28px rows: file icon + filename:line + amber-highlighted symbol in code line
// - Single click or Enter jumps straight to the target; clean 24px full-path footer.
func (a *App) usagesModal(c *ui.Context, p theme.Palette) {
	if !a.usagesOpen {
		return
	}
	items := a.filteredUsages()
	if a.usagesSelIdx >= len(items) {
		a.usagesSelIdx = 0
	}
	calls, tests, _ := usageCounts(a.usagesItems)

	wincFloatingCard(c, p, &a.usagesOpen, 700, func() {
		// Compact 34px Winc header row
		ui.Row(c).Height(34).Padding(0, 10, 0, 12).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			sym := a.usagesSymbol
			if sym == "" {
				sym = "Usages"
			}
			ui.Text(c, sym).FontSize(12.5).Bold().TextColor(p.Text).MinWidth(0).SingleLine().Ellipsis("…")
			if a.usagesLoading {
				ui.Text(c, "查询中...").FontSize(11).TextColor(p.TextDim).Shrink(0).SingleLine()
			} else {
				ui.Textf(c, "%d 处用法", len(a.usagesItems)).FontSize(11).TextColor(p.TextMuted).Shrink(0).SingleLine()
			}
			ui.Box(c).Grow(1)

			// Subtle filter pills only when both production and test usages exist
			if calls > 0 && tests > 0 {
				if searchOptChip(c, p, "uf-all", "全部", a.usagesFilter == "all" || a.usagesFilter == "", "显示全部引用") {
					a.usagesFilter = "all"
					a.usagesSelIdx = 0
				}
				if searchOptChip(c, p, "uf-call", fmt.Sprintf("生产 %d", calls), a.usagesFilter == "call", "仅生产调用") {
					a.usagesFilter = "call"
					a.usagesSelIdx = 0
				}
				if searchOptChip(c, p, "uf-test", fmt.Sprintf("测试 %d", tests), a.usagesFilter == "test", "仅测试引用") {
					a.usagesFilter = "test"
					a.usagesSelIdx = 0
				}
			}

			if wincIconBtn(c, p, "uf-dock", theme.IconPanel, 22, false, false, "在底部面板中固定并预览上下文") {
				a.usagesOpen = false
				a.showBottom = true
				a.bottomTab = bottomUsages
			}
			if wincIconBtn(c, p, "uf-close", theme.IconClose, 20, false, false, "关闭 (Esc)") {
				a.usagesOpen = false
			}
		})

		// Keyboard navigation (↑/↓ select, Enter jump immediately)
		if len(items) > 0 {
			if c.Shortcut(0, ui.KeyDown) {
				a.usagesSelIdx = (a.usagesSelIdx + 1) % len(items)
			}
			if c.Shortcut(0, ui.KeyUp) {
				a.usagesSelIdx = (a.usagesSelIdx - 1 + len(items)) % len(items)
			}
			if c.Shortcut(0, ui.KeyEnter) {
				loc := items[a.usagesSelIdx].Location
				a.pushHistory()
				a.navigateTo(loc.Path, loc.Line, loc.Col)
				a.usagesOpen = false
				return
			}
		}

		// Auto-hugging list height (up to 9 rows max, zero wasted blank area!)
		visibleRows := len(items)
		if visibleRows < 1 {
			visibleRows = 1
		}
		if visibleRows > 9 {
			visibleRows = 9
		}
		listH := float32(visibleRows)*28 + 8

		ui.Scroll(c).Height(listH).FillWidth().Children(func() {
			ui.Column(c).Padding(4, 5).Gap(1).FillWidth().Children(func() {
				if a.usagesLoading {
					ui.Text(c, "正在通过 gopls 检索跨包引用...").FontSize(11.5).TextColor(p.TextDim).Padding(5, 8)
					return
				}
				if a.usagesErr != "" {
					ui.Text(c, "⚠ "+a.usagesErr).FontSize(11.5).TextColor(p.Error).Padding(5, 8)
					return
				}
				if len(items) == 0 {
					ui.Text(c, "未找到其他用法").FontSize(11.5).TextColor(p.TextDim).Padding(5, 8)
					return
				}
				for i, it := range items {
					sel := i == a.usagesSelIdx
					loc := it.Location
					row := ui.Row(c.Key(fmt.Sprintf("usg:%s:%d:%d", loc.RelPath, loc.Line, i))).
						Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow).
						Clip().Cursor(ui.CursorPointer).Tooltip(strings.TrimSpace(loc.Preview))
					if sel {
						row.Background(p.Selected)
					} else if row.Hovered() {
						row.Background(p.Hover)
						a.usagesSelIdx = i
					}
					row.Children(func() {
						// Left column: file icon + filename:line + subtle TEST/DECL badge
						ui.Row(c).Width(220).Shrink(0).FillHeight().Gap(5).AlignItems(ui.Center).Clip().Children(func() {
							theme.DrawFileIcon(c, filepath.Base(loc.RelPath), p)
							ui.Text(c, filepath.Base(loc.RelPath)).FontSize(12).TextColor(p.Text).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Textf(c, ":%d", loc.Line).FontSize(11).TextColor(p.TextDim).Shrink(0).SingleLine().FontFeatures("tnum")
							if it.Kind == "test" || it.Kind == "decl" {
								kLbl, kCol := usageKindStyle(it.Kind, p)
								ui.Text(c, kLbl).FontSize(9.5).Bold().TextColor(kCol).Shrink(0).SingleLine()
							}
						})
						// Right column: Winc places.rs amber-highlighted symbol inside single-line clipped code snippet!
						renderAmberSymbolSnippet(c, p, loc.Preview, a.usagesSymbol, sel)
					})
					if row.Clicked() {
						a.pushHistory()
						a.navigateTo(loc.Path, loc.Line, loc.Col)
						a.usagesOpen = false
						return
					}
				}
			})
		})

		// Compact 24px Winc footer showing selected item's full relative path & line
		if len(items) > 0 && a.usagesSelIdx < len(items) {
			cur := items[a.usagesSelIdx].Location
			ui.Row(c).Height(25).Padding(0, 12).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "%s:%d", cur.RelPath, cur.Line).FontSize(10.5).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, "点击或 Enter 跳转").FontSize(10).TextColor(p.TextDim).Shrink(0).SingleLine()
			})
		}
	})
}

func normalizeSingleLineSnippet(line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(line))
	prevSpace := false
	for _, r := range line {
		if r == '\r' || r == '\n' || r == '\t' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = r == ' '
		b.WriteRune(r)
	}
	return b.String()
}

func trimSnippetPrefix(before string, maxRunes int) string {
	rs := []rune(before)
	if len(rs) <= maxRunes {
		return before
	}
	return "…" + string(rs[len(rs)-maxRunes:])
}

// renderAmberSymbolSnippet renders a code line with Winc's signature warm amber
// highlight behind the matched symbol name (view/editor/places.rs), strictly
// single-line and clipped so long calls never wrap or collide with sibling rows.
func renderAmberSymbolSnippet(c *ui.Context, p theme.Palette, line, sym string, selected bool) {
	codeCol := p.TextMuted
	if selected {
		codeCol = p.Text
	}
	amberBg := p.Warning.Alpha(0.24)
	clean := normalizeSingleLineSnippet(line)
	ui.Row(c).Grow(1).MinWidth(0).FillHeight().AlignItems(ui.Center).Clip().Children(func() {
		if sym == "" {
			ui.Text(c, clean).FontSize(11.5).TextColor(codeCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			return
		}
		idx := strings.Index(clean, sym)
		if idx < 0 {
			ui.Text(c, clean).FontSize(11.5).TextColor(codeCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			return
		}
		if idx > 0 {
			before := trimSnippetPrefix(clean[:idx], 26)
			ui.Text(c, before).FontSize(11.5).TextColor(codeCol).Shrink(0).SingleLine()
		}
		ui.Text(c, clean[idx:idx+len(sym)]).FontSize(11.5).Bold().TextColor(p.Text).Background(amberBg).Radius(2).Shrink(0).SingleLine()
		if idx+len(sym) < len(clean) {
			ui.Text(c, clean[idx+len(sym):]).FontSize(11.5).TextColor(codeCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		}
	})
}

// usagesPanelView renders the docked Usages tab inside the Bottom/Right Panel Island
// (with full side-by-side code context preview for deep multi-callsite auditing).
func (a *App) usagesPanelView(c *ui.Context, p theme.Palette) {
	items := a.filteredUsages()
	if a.usagesSelIdx >= len(items) {
		a.usagesSelIdx = 0
	}
	calls, tests, _ := usageCounts(a.usagesItems)

	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
			ui.Row(c).Height(28).Padding(0, 10).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				lbl := "Usages"
				if a.usagesSymbol != "" {
					lbl = fmt.Sprintf("Usages of %s (%d)", a.usagesSymbol, len(a.usagesItems))
				}
				ui.Text(c, lbl).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
				if searchOptChip(c, p, "up-all", "全部", a.usagesFilter == "all" || a.usagesFilter == "", "全部") {
					a.usagesFilter = "all"
					a.usagesSelIdx = 0
				}
				if searchOptChip(c, p, "up-call", fmt.Sprintf("生产 %d", calls), a.usagesFilter == "call", "生产调用") {
					a.usagesFilter = "call"
					a.usagesSelIdx = 0
				}
				if searchOptChip(c, p, "up-test", fmt.Sprintf("测试 %d", tests), a.usagesFilter == "test", "测试") {
					a.usagesFilter = "test"
					a.usagesSelIdx = 0
				}
			})
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(4, 6).Gap(2).Children(func() {
					for i, it := range items {
						sel := i == a.usagesSelIdx
						loc := it.Location
						row := ui.Row(c.Key(fmt.Sprintf("up:%s:%d:%d", loc.RelPath, loc.Line, i))).
							Height(26).Padding(0, 8).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow).Clip().
							Cursor(ui.CursorPointer).Tooltip(strings.TrimSpace(loc.Preview))
						if sel {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							kLbl, kCol := usageKindStyle(it.Kind, p)
							ui.Text(c, kLbl).FontSize(9.5).Bold().TextColor(kCol).Shrink(0).SingleLine()
							theme.DrawFileIcon(c, filepath.Base(loc.RelPath), p)
							ui.Textf(c, "%s:%d", loc.RelPath, loc.Line).FontSize(11).TextColor(p.TextMuted).Shrink(0).SingleLine()
							renderAmberSymbolSnippet(c, p, loc.Preview, a.usagesSymbol, sel)
						})
						if row.Clicked() {
							a.usagesSelIdx = i
							a.pushHistory()
							a.navigateTo(loc.Path, loc.Line, loc.Col)
						}
					}
				})
			})
		})

		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			a.usagePreviewPane(c, p, items)
		})
	})
}

func (a *App) usagePreviewPane(c *ui.Context, p theme.Palette, items []engine.UsageItem) {
	ui.Column(c).Grow(1).FillWidth().Background(p.CardBg).Children(func() {
		if len(items) == 0 || a.usagesSelIdx >= len(items) {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, "选中任意调用点预览上下文代码").FontSize(12).TextColor(p.TextDim)
			})
			return
		}
		cur := items[a.usagesSelIdx]
		loc := cur.Location
		ui.Row(c).Height(28).Padding(0, 12).AlignItems(ui.Center).Background(p.GroupBg).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Textf(c, "%s · 第 %d 行", loc.RelPath, loc.Line).FontSize(11).TextColor(p.TextMuted).Grow(1)
		})
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).Padding(6, 0).FillWidth().Children(func() {
				for _, pl := range cur.Preview {
					lrow := ui.Row(c.Key(fmt.Sprintf("uprev:%d", pl.Line))).Height(22).Padding(0, 12, 0, 0).AlignItems(ui.Center).Clip()
					if pl.IsHit {
						lrow.Background(p.CurrentLine).BorderWidth(0, 0, 0, 2).BorderColor(p.Accent)
					}
					lrow.Children(func() {
						numCol := p.Gutter
						txtCol := p.SynText
						if pl.IsHit {
							numCol = p.Accent
							txtCol = p.Text
						}
						ui.Row(c).Width(42).Shrink(0).Padding(0, 8, 0, 0).Justify(ui.End).Children(func() {
							ui.Textf(c, "%d", pl.Line).FontSize(11).TextColor(numCol).SingleLine().FontFeatures("tnum")
						})
						txt := ui.Text(c, pl.Text).FontSize(a.cfg.FontSize - 0.5).TextColor(txtCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if pl.IsHit {
							txt.Bold()
						}
					})
				}
			})
		})
	})
}
