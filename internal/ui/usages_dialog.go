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
// Winc's lightweight floating Places/Usages peek card anchored beside the mouse
// (or editor caret when invoked via keyboard shortcuts via findUsagesAnchored).
func (a *App) findUsages(doc *engine.Document, offset int) {
	a.findUsagesAnchored(doc, offset, a.capturePointerAnchor(doc, offset))
}

func (a *App) findUsagesAnchored(doc *engine.Document, offset int, anchor popupAnchor) {
	if doc == nil {
		return
	}
	a.closeNavChoices()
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
	a.usagesQuery = ""
	a.usagesAnchor = anchor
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

func matchesLocationQuery(relPath, preview, query string) bool {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return true
	}
	hay := strings.ToLower(relPath + " " + preview)
	for _, tok := range tokens {
		if !strings.Contains(hay, tok) {
			return false
		}
	}
	return true
}

func cycleFilterKey(current string, keys []string, delta int) string {
	if len(keys) <= 1 {
		return current
	}
	idx := 0
	for i, k := range keys {
		if k == current || (k == "all" && current == "") {
			idx = i
			break
		}
	}
	next := (idx + delta%len(keys) + len(keys)) % len(keys)
	return keys[next]
}

func (a *App) filteredUsages() []engine.UsageItem {
	filter := a.usagesFilter
	query := strings.TrimSpace(a.usagesQuery)
	if (filter == "" || filter == "all") && query == "" {
		return a.usagesItems
	}
	out := make([]engine.UsageItem, 0, len(a.usagesItems))
	for _, it := range a.usagesItems {
		if filter == "call" && it.Kind != "call" {
			continue
		}
		if filter == "test" && it.Kind != "test" {
			continue
		}
		if query != "" && !matchesLocationQuery(it.Location.RelPath, it.Location.Preview, query) {
			continue
		}
		out = append(out, it)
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
	var filterKeys []string
	if calls > 0 && tests > 0 {
		filterKeys = []string{"all", "call", "test"}
	}
	cycleUsageTab := func(delta int) {
		if len(filterKeys) < 2 {
			return
		}
		a.usagesFilter = cycleFilterKey(a.usagesFilter, filterKeys, delta)
		a.usagesSelIdx = 0
	}

	// Auto-hugging list height (up to 9 rows max, bounded by viewport height so it never clips!)
	winW, winH := a.viewportSize(c)
	visibleRows := len(items)
	if visibleRows < 1 {
		visibleRows = 1
	}
	if visibleRows > 9 {
		visibleRows = 9
	}
	listH := float32(visibleRows)*29 + 8
	availH := winH - max(float32(12), c.TitleBar().Height+6) - float32(theme.StatusBarHeight+8)
	if maxList := availH - 98; maxList > 56 && listH > maxList {
		listH = maxList
	}
	estH := 35 + 30 + listH + 26 + 4

	wincAnchoredFloatingCard(c, p, "usages", &a.usagesOpen, 700, estH, a.usagesAnchor, winW, winH, func(cardW float32) {
		leftColW := min(float32(220), cardW*0.44)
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
			} else if strings.TrimSpace(a.usagesQuery) != "" {
				ui.Textf(c, "%d/%d 处用法", len(items), len(a.usagesItems)).FontSize(11).TextColor(p.Accent).Shrink(0).SingleLine()
			} else {
				ui.Textf(c, "%d 处用法", len(a.usagesItems)).FontSize(11).TextColor(p.TextMuted).Shrink(0).SingleLine()
			}
			ui.Box(c).Grow(1)

			// Subtle filter pills only when both production and test usages exist
			if calls > 0 && tests > 0 {
				if searchOptChip(c, p, "uf-all", "全部", a.usagesFilter == "all" || a.usagesFilter == "", "显示全部引用 (Tab 切换)") {
					a.usagesFilter = "all"
					a.usagesSelIdx = 0
				}
				if searchOptChip(c, p, "uf-call", fmt.Sprintf("生产 %d", calls), a.usagesFilter == "call", "仅生产调用 (Tab 切换)") {
					a.usagesFilter = "call"
					a.usagesSelIdx = 0
				}
				if searchOptChip(c, p, "uf-test", fmt.Sprintf("测试 %d", tests), a.usagesFilter == "test", "仅测试引用 (Tab 切换)") {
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

		// Slim 30px auto-focused instant keyword filter bar (type directly to filter; Tab cycles pills!)
		handledKey := false
		prevQuery := a.usagesQuery
		prevFilter := a.usagesFilter
		ui.Row(c).Height(30).Padding(0, 10, 0, 11).Gap(6).AlignItems(ui.Center).
			Background(p.GroupBg.Alpha(0.55)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			theme.DrawIcon(c, theme.IconSearch, 11.5, p.TextDim)
			ph := a.tr("输入关键字过滤文件或代码…", "Type to filter files or code…")
			if len(filterKeys) >= 2 {
				ph = a.tr("输入关键字过滤文件或代码… (Tab 切换分类)", "Type to filter… (Tab to switch category)")
			}
			ui.TextInput(c.Key("usages-filter-input"), &a.usagesQuery).Grow(1).AutoFocus().
				Background(ui.Transparent).BorderWidth(0).Placeholder(ph).
				OnTextKey(func(k ui.TextKey) bool {
					switch {
					case k.Key == ui.KeyEscape && k.Mods == 0:
						handledKey = true
						a.usagesOpen = false
						return true
					case k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift):
						handledKey = true
						if len(filterKeys) >= 2 {
							if k.Mods == ui.Shift {
								cycleUsageTab(-1)
							} else {
								cycleUsageTab(1)
							}
						}
						return true
					case k.Key == ui.KeyDown && k.Mods == 0:
						handledKey = true
						if len(items) > 0 {
							a.usagesSelIdx = (a.usagesSelIdx + 1) % len(items)
						}
						return true
					case k.Key == ui.KeyUp && k.Mods == 0:
						handledKey = true
						if len(items) > 0 {
							a.usagesSelIdx = (a.usagesSelIdx - 1 + len(items)) % len(items)
						}
						return true
					case k.Key == ui.KeyEnter && k.Mods == 0:
						handledKey = true
						if len(items) > 0 {
							idx := min(a.usagesSelIdx, len(items)-1)
							loc := items[idx].Location
							a.pushHistory()
							a.navigateTo(loc.Path, loc.Line, loc.Col)
							a.usagesOpen = false
						}
						return true
					}
					return false
				})
			if a.usagesQuery != "" {
				if wincIconBtn(c, p, "uf-clear-q", theme.IconClose, 18, false, false, a.tr("清除筛选", "Clear filter")) {
					a.usagesQuery = ""
					a.usagesSelIdx = 0
				}
			}
		})
		if a.usagesQuery != prevQuery || a.usagesFilter != prevFilter {
			a.usagesSelIdx = 0
			items = a.filteredUsages()
		}

		// Fallback keyboard navigation when focus is outside the search input
		if !handledKey {
			if len(filterKeys) >= 2 {
				if c.Shortcut(ui.Shift, ui.KeyTab) {
					cycleUsageTab(-1)
					items = a.filteredUsages()
				} else if c.Shortcut(0, ui.KeyTab) {
					cycleUsageTab(1)
					items = a.filteredUsages()
				}
			}
			if len(items) > 0 {
				if c.Shortcut(0, ui.KeyDown) {
					a.usagesSelIdx = (a.usagesSelIdx + 1) % len(items)
				}
				if c.Shortcut(0, ui.KeyUp) {
					a.usagesSelIdx = (a.usagesSelIdx - 1 + len(items)) % len(items)
				}
				if c.Shortcut(0, ui.KeyEnter) {
					idx := min(a.usagesSelIdx, len(items)-1)
					loc := items[idx].Location
					a.pushHistory()
					a.navigateTo(loc.Path, loc.Line, loc.Col)
					a.usagesOpen = false
					return
				}
			}
		}

		ui.Scroll(c.Key("usages-scroll")).Height(listH).FillWidth().TrackScroll(&a.usagesScroll).Children(func() {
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
					emptyMsg := "未找到其他用法"
					if strings.TrimSpace(a.usagesQuery) != "" {
						emptyMsg = "无匹配筛选结果"
					}
					ui.Text(c, emptyMsg).FontSize(11.5).TextColor(p.TextDim).Padding(5, 8)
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
						ui.Row(c).Width(leftColW).Shrink(0).FillHeight().Gap(5).AlignItems(ui.Center).Clip().Children(func() {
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

func (a *App) filteredNavChoices() []engine.NavChoice {
	filter := a.navChoicesFilter
	query := strings.TrimSpace(a.navChoicesQuery)
	if (filter == "" || filter == "all") && query == "" {
		return a.navChoices
	}
	out := make([]engine.NavChoice, 0, len(a.navChoices))
	for _, ch := range a.navChoices {
		if filter != "" && filter != "all" && ch.Kind != filter {
			continue
		}
		if query != "" && !matchesLocationQuery(ch.Location.RelPath, ch.Location.Preview, query) {
			continue
		}
		out = append(out, ch)
	}
	return out
}

func navChoiceCounts(items []engine.NavChoice) (impls, tests, ifaces int) {
	for _, ch := range items {
		switch ch.Kind {
		case "test":
			tests++
		case "interface":
			ifaces++
		default:
			impls++
		}
	}
	return
}

func navChoiceKindStyle(kind string, p theme.Palette) (label string, col ui.Color) {
	switch kind {
	case "test":
		return "TEST", p.Warning
	case "interface":
		return "IFACE", p.Accent
	default:
		return "IMPL", p.GitAdd
	}
}

// navChoicesModal renders Implementations / Parent Interfaces using the exact same
// Winc mouse-following Liquid Glass floating peek card as usagesModal (replacing
// the legacy bottom-docked navChoicesPane strip).
func (a *App) navChoicesModal(c *ui.Context, p theme.Palette) {
	if !a.navChoicesOpen || len(a.navChoices) == 0 {
		a.closeNavChoices()
		return
	}

	items := a.filteredNavChoices()
	if a.navChoicesSelIdx >= len(items) {
		a.navChoicesSelIdx = 0
	}
	impls, tests, ifaces := navChoiceCounts(a.navChoices)
	var filterKeys []string
	kindBuckets := 0
	if impls > 0 {
		kindBuckets++
	}
	if tests > 0 {
		kindBuckets++
	}
	if ifaces > 0 {
		kindBuckets++
	}
	if kindBuckets >= 2 {
		filterKeys = append(filterKeys, "all")
		if impls > 0 {
			filterKeys = append(filterKeys, "impl")
		}
		if tests > 0 {
			filterKeys = append(filterKeys, "test")
		}
		if ifaces > 0 {
			filterKeys = append(filterKeys, "interface")
		}
	}
	cycleNavTab := func(delta int) {
		if len(filterKeys) < 2 {
			return
		}
		a.navChoicesFilter = cycleFilterKey(a.navChoicesFilter, filterKeys, delta)
		a.navChoicesSelIdx = 0
	}

	winW, winH := a.viewportSize(c)
	visibleRows := len(items)
	if visibleRows < 1 {
		visibleRows = 1
	}
	if visibleRows > 9 {
		visibleRows = 9
	}
	listH := float32(visibleRows)*29 + 8
	availH := winH - max(float32(12), c.TitleBar().Height+6) - float32(theme.StatusBarHeight+8)
	if maxList := availH - 98; maxList > 56 && listH > maxList {
		listH = maxList
	}
	estH := 35 + 30 + listH + 26 + 4

	wincAnchoredFloatingCard(c, p, "nav-choices", &a.navChoicesOpen, 700, estH, a.navChoicesAnchor, winW, winH, func(cardW float32) {
		leftColW := min(float32(220), cardW*0.44)
		// Compact 34px Winc header row
		ui.Row(c).Height(34).Padding(0, 10, 0, 12).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			sym := a.navChoicesSymbol
			if sym == "" {
				if a.navChoicesParent {
					sym = a.tr("父级接口", "Parent Interfaces")
				} else {
					sym = a.tr("接口实现", "Implementations")
				}
			}
			ui.Text(c, sym).FontSize(12.5).Bold().TextColor(p.Text).MinWidth(0).SingleLine().Ellipsis("…")
			suffix := "个接口实现"
			if a.navChoicesParent {
				suffix = "个父级接口"
			}
			if strings.TrimSpace(a.navChoicesQuery) != "" {
				ui.Textf(c, "%d/%d %s", len(items), len(a.navChoices), suffix).FontSize(11).TextColor(p.Accent).Shrink(0).SingleLine()
			} else {
				ui.Textf(c, "%d %s", len(a.navChoices), suffix).FontSize(11).TextColor(p.TextMuted).Shrink(0).SingleLine()
			}
			ui.Box(c).Grow(1)

			// Show filter pills only when multiple categories (impl / test / interface) exist
			if kindBuckets >= 2 {
				if searchOptChip(c, p, "ncf-all", "全部", a.navChoicesFilter == "all" || a.navChoicesFilter == "", "显示全部结果 (Tab 切换)") {
					a.navChoicesFilter = "all"
					a.navChoicesSelIdx = 0
				}
				if impls > 0 {
					if searchOptChip(c, p, "ncf-impl", fmt.Sprintf("生产 %d", impls), a.navChoicesFilter == "impl", "仅生产实现 (Tab 切换)") {
						a.navChoicesFilter = "impl"
						a.navChoicesSelIdx = 0
					}
				}
				if tests > 0 {
					if searchOptChip(c, p, "ncf-test", fmt.Sprintf("测试 %d", tests), a.navChoicesFilter == "test", "仅测试/Mock 实现 (Tab 切换)") {
						a.navChoicesFilter = "test"
						a.navChoicesSelIdx = 0
					}
				}
				if ifaces > 0 {
					if searchOptChip(c, p, "ncf-iface", fmt.Sprintf("接口 %d", ifaces), a.navChoicesFilter == "interface", "仅接口声明 (Tab 切换)") {
						a.navChoicesFilter = "interface"
						a.navChoicesSelIdx = 0
					}
				}
			}

			if wincIconBtn(c, p, "ncf-close", theme.IconClose, 20, false, false, "关闭 (Esc)") {
				a.closeNavChoices()
			}
		})

		// Slim 30px auto-focused instant keyword filter bar (type directly to filter; Tab cycles pills!)
		handledKey := false
		prevQuery := a.navChoicesQuery
		prevFilter := a.navChoicesFilter
		ui.Row(c).Height(30).Padding(0, 10, 0, 11).Gap(6).AlignItems(ui.Center).
			Background(p.GroupBg.Alpha(0.55)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			theme.DrawIcon(c, theme.IconSearch, 11.5, p.TextDim)
			ph := a.tr("输入关键字过滤文件或代码…", "Type to filter files or code…")
			if len(filterKeys) >= 2 {
				ph = a.tr("输入关键字过滤文件或代码… (Tab 切换分类)", "Type to filter… (Tab to switch category)")
			}
			ui.TextInput(c.Key("nav-choices-filter-input"), &a.navChoicesQuery).Grow(1).AutoFocus().
				Background(ui.Transparent).BorderWidth(0).Placeholder(ph).
				OnTextKey(func(k ui.TextKey) bool {
					switch {
					case k.Key == ui.KeyEscape && k.Mods == 0:
						handledKey = true
						a.closeNavChoices()
						return true
					case k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift):
						handledKey = true
						if len(filterKeys) >= 2 {
							if k.Mods == ui.Shift {
								cycleNavTab(-1)
							} else {
								cycleNavTab(1)
							}
						}
						return true
					case k.Key == ui.KeyDown && k.Mods == 0:
						handledKey = true
						if len(items) > 0 {
							a.navChoicesSelIdx = (a.navChoicesSelIdx + 1) % len(items)
						}
						return true
					case k.Key == ui.KeyUp && k.Mods == 0:
						handledKey = true
						if len(items) > 0 {
							a.navChoicesSelIdx = (a.navChoicesSelIdx - 1 + len(items)) % len(items)
						}
						return true
					case k.Key == ui.KeyEnter && k.Mods == 0:
						handledKey = true
						if len(items) > 0 {
							idx := min(a.navChoicesSelIdx, len(items)-1)
							ch := items[idx]
							a.pushHistory()
							a.navigateTo(ch.Location.Path, ch.Location.Line, ch.Location.Col)
							a.statusMsg = fmt.Sprintf("跳转到 %s:%d", ch.Location.RelPath, ch.Location.Line)
							a.closeNavChoices()
						}
						return true
					}
					return false
				})
			if a.navChoicesQuery != "" {
				if wincIconBtn(c, p, "ncf-clear-q", theme.IconClose, 18, false, false, a.tr("清除筛选", "Clear filter")) {
					a.navChoicesQuery = ""
					a.navChoicesSelIdx = 0
				}
			}
		})
		if a.navChoicesQuery != prevQuery || a.navChoicesFilter != prevFilter {
			a.navChoicesSelIdx = 0
			items = a.filteredNavChoices()
		}

		// Fallback keyboard navigation when focus is outside the search input
		if !handledKey {
			if len(filterKeys) >= 2 {
				if c.Shortcut(ui.Shift, ui.KeyTab) {
					cycleNavTab(-1)
					items = a.filteredNavChoices()
				} else if c.Shortcut(0, ui.KeyTab) {
					cycleNavTab(1)
					items = a.filteredNavChoices()
				}
			}
			if len(items) > 0 {
				if c.Shortcut(0, ui.KeyDown) {
					a.navChoicesSelIdx = (a.navChoicesSelIdx + 1) % len(items)
				}
				if c.Shortcut(0, ui.KeyUp) {
					a.navChoicesSelIdx = (a.navChoicesSelIdx - 1 + len(items)) % len(items)
				}
				if c.Shortcut(0, ui.KeyEnter) {
					idx := min(a.navChoicesSelIdx, len(items)-1)
					ch := items[idx]
					a.pushHistory()
					a.navigateTo(ch.Location.Path, ch.Location.Line, ch.Location.Col)
					a.statusMsg = fmt.Sprintf("跳转到 %s:%d", ch.Location.RelPath, ch.Location.Line)
					a.closeNavChoices()
					return
				}
			}
		}

		ui.Scroll(c.Key("nav-choices-scroll")).Height(listH).FillWidth().TrackScroll(&a.navChoicesScroll).Children(func() {
			ui.Column(c).Padding(4, 5).Gap(1).FillWidth().Children(func() {
				if len(items) == 0 {
					ui.Text(c, "当前筛选下无匹配结果").FontSize(11.5).TextColor(p.TextDim).Padding(5, 8)
					return
				}
				for i, ch := range items {
					sel := i == a.navChoicesSelIdx
					loc := ch.Location
					row := ui.Row(c.Key(fmt.Sprintf("navc:%s:%d:%d", loc.RelPath, loc.Line, i))).
						Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow).
						Clip().Cursor(ui.CursorPointer).Tooltip(strings.TrimSpace(loc.Preview))
					if sel {
						row.Background(p.Selected)
					} else if row.Hovered() {
						row.Background(p.Hover)
						a.navChoicesSelIdx = i
					}
					row.Children(func() {
						// Left column: file icon + filename:line + subtle TEST / IFACE badge
						ui.Row(c).Width(leftColW).Shrink(0).FillHeight().Gap(5).AlignItems(ui.Center).Clip().Children(func() {
							theme.DrawFileIcon(c, filepath.Base(loc.RelPath), p)
							ui.Text(c, filepath.Base(loc.RelPath)).FontSize(12).TextColor(p.Text).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Textf(c, ":%d", loc.Line).FontSize(11).TextColor(p.TextDim).Shrink(0).SingleLine().FontFeatures("tnum")
							if ch.Kind == "test" || ch.Kind == "interface" {
								kLbl, kCol := navChoiceKindStyle(ch.Kind, p)
								ui.Text(c, kLbl).FontSize(9.5).Bold().TextColor(kCol).Shrink(0).SingleLine()
							}
						})
						// Right column: warm amber highlighted symbol inside single-line clipped code snippet
						renderAmberSymbolSnippet(c, p, loc.Preview, a.navChoicesSymbol, sel)
					})
					if row.Clicked() {
						a.pushHistory()
						a.navigateTo(loc.Path, loc.Line, loc.Col)
						a.statusMsg = fmt.Sprintf("跳转到 %s:%d", loc.RelPath, loc.Line)
						a.closeNavChoices()
						return
					}
				}
			})
		})

		// Compact 25px Winc footer showing selected item's full relative path & line
		if len(items) > 0 && a.navChoicesSelIdx < len(items) {
			cur := items[a.navChoicesSelIdx].Location
			ui.Row(c).Height(25).Padding(0, 12).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "%s:%d", cur.RelPath, cur.Line).FontSize(10.5).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, "点击或 Enter 跳转").FontSize(10).TextColor(p.TextDim).Shrink(0).SingleLine()
			})
		}
	})
	if !a.navChoicesOpen && len(a.navChoices) > 0 {
		a.closeNavChoices()
	}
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
