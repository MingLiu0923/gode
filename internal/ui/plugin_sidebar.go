package ui

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
	"gode/pkg/godeplugin"
)

// pluginSidebarBody renders a declarative plugin sidebar view (sub-tabs, search,
// filter chips, lazy-expanding tree/list rows, right-click context actions, and empty state).
func (a *App) pluginSidebarBody(c *ui.Context, p theme.Palette, pluginID, viewID string) {
	st := a.ensurePluginSidebarState(pluginID, viewID)
	if !st.LoadedOnce && !st.Loading {
		a.queryPluginSidebar(pluginID, viewID, false)
	}

	ui.Column(c.Key("plugin-sb:" + pluginID + ":" + viewID)).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {

		a.pluginViewHeader(c, p, st)
		if st.Result != nil && len(st.Result.Tabs) > 0 {
			a.pluginViewTabs(c, p, st)
		}

		if st.Result != nil && st.Result.Controls != nil && st.Result.Controls.Menu {
			a.sidebarViewMenu(c, p, st)
		}
		// Search box
		ui.Row(c).Padding(6, 8, 4, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			placeholder := a.tr("搜索工单号、关键词或 JQL...", "Search key, keyword, or JQL...")
			if st.Result != nil && st.Result.SearchPlaceholder != "" {
				placeholder = st.Result.SearchPlaceholder
			}
			before := st.Query
			sf := ui.SearchField(c.Key("psb-search:"+pluginID+":"+viewID+":"+st.Tab), &st.Query).Grow(1).MinWidth(0).
				Placeholder(placeholder)
			if sf.Submitted() || before != "" && st.Query == "" {
				a.submitPluginQuery(st)
			} else if before != st.Query && st.Result != nil && st.Result.CacheSeconds > 0 {
				if st.searchTimer != nil {
					st.searchTimer.Stop()
				}
				q := st.Query
				st.searchTimer = time.AfterFunc(380*time.Millisecond, func() {
					a.postUI(func() {
						if st.searchTimer == nil || st.Query != q {
							return
						}
						if a.plugins.sidebars[pluginID+":"+viewID] == st {
							a.submitPluginQuery(st)
						} else {
							st.LoadedOnce = false
						}
					})
				})
			}
		})

		// Fall back to a single menu when equal-width chips would obscure filters.
		if st.Result != nil && len(st.Result.Filters) > 0 && (st.Result.Controls == nil || !st.Result.Controls.Menu && strings.TrimSpace(st.Query) == "") {
			ui.Row(c).Padding(2, 8, 6, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				filters := st.Result.Filters
				widest := float32(0)
				label := a.tr("筛选", "Filter")
				for _, filter := range filters {
					widest = max(widest, pluginLabelWidth(filter.Label)+16)
					if st.FilterID == filter.ID || st.FilterID == "" && filter.ID == st.Result.ActiveFilt {
						label = filter.Label
					}
				}
				if widest*float32(len(filters)) > a.sidebarWidth-18 {
					ui.MenuButton(c.Key("plugin-filter-menu"), label, func(m *ui.Menu) {
						for _, filter := range filters {
							on := st.FilterID == filter.ID || st.FilterID == "" && filter.ID == st.Result.ActiveFilt
							if m.Item(filter.Label).Checked(on).Chosen() {
								a.selectPluginFilter(st, filter.ID)
							}
						}
					}).Label(a.tr("切换筛选条件", "Switch Filter")).Tooltip(label).Grow(1).MinWidth(0)
					return
				}
				for _, f := range filters {
					flt := f
					active := st.FilterID == flt.ID || (st.FilterID == "" && flt.ID == st.Result.ActiveFilt)
					chip := ui.Row(c.Key("psb-flt-"+flt.ID)).Grow(1).MinWidth(0).Height(22).Padding(0, 6).
						Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
					fg := p.TextMuted
					if active {
						chip.Background(p.AccentFill)
						fg = p.OnAccent
					} else {
						chip.Background(p.Hover).BorderWidth(1).BorderColor(p.Border)
						if chip.Hovered() {
							chip.Background(p.CurrentFile)
							fg = p.Text
						}
					}
					chip.Children(func() {
						txt := ui.Text(c, flt.Label).FontSize(10.5).TextColor(fg).SingleLine().Ellipsis("…")
						if active {
							txt.Bold()
						}
					})
					if chip.Clicked() {
						a.selectPluginFilter(st, flt.ID)
					}
				}
			})
		}

		if st.Result != nil && st.Result.Controls != nil {
			a.sidebarControls(c, p, st)
		}
		// A background refresh must not shift the list under the pointer.
		if st.Loading && (st.Result == nil || len(st.Result.Items) == 0) {
			ui.Row(c).Padding(6, 10).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, a.tr("正在加载...", "Loading...")).FontSize(11).TextColor(p.TextMuted)
			})
		}
		if st.Err != "" {
			ui.Column(c).Padding(8, 10).Gap(6).Shrink(0).Children(func() {
				ui.Text(c, st.Err).FontSize(11).TextColor(p.Error).Wrap()
				if wincPillBtn(c, p, "psb-retry", a.tr("重试", "Retry"), false) {
					a.queryPluginSidebar(pluginID, viewID, true)
				}
			})
		}

		// Empty state card
		if !st.Loading && st.Result != nil && len(st.Result.Items) == 0 && st.Result.EmptyState != nil {
			es := st.Result.EmptyState
			ui.Column(c).Padding(16, 12).Gap(8).FillWidth().Children(func() {
				ui.Column(c).Padding(12, 12).Gap(6).FillWidth().Radius(theme.RadiusCard).
					Background(p.GroupBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Text(c, es.Title).FontSize(12).Bold().TextColor(p.Text).Wrap()
					if es.Description != "" {
						ui.Text(c, es.Description).FontSize(11).TextColor(p.TextMuted).Wrap()
					}
					if ctrl := st.Result.Controls; ctrl != nil && len(ctrl.Scopes) > 0 && st.Options.Scope != "all" && ctrl.DefaultScope != "all" {
						if wincPillBtn(c, p, "psb-wide-empty", a.tr("搜索全部空间", "Search All Spaces"), false) {
							st.Options.Scope = "all"
							a.submitPluginQuery(st)
						}
					}
					if es.ActionID != "" && es.ActionLabel != "" {
						if wincPillBtn(c, p, "psb-empty-act", es.ActionLabel, true) {
							a.executePluginAction(pluginID, godeplugin.ActionExecuteParams{ActionID: es.ActionID})
						}
					}
				})
			})
			return
		}

		// Scrollable item tree/list
		if st.Result != nil && (len(st.Result.Items) > 0 || st.Result.NextCursor != "") {
			ui.Scroll(c.Key("psb-scroll:" + pluginID + ":" + viewID + ":" + st.Tab)).TrackScroll(&st.scroll).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
				ui.Column(c).Padding(2, 6, 12, 6).Gap(2).FillWidth().Children(func() {
					for _, item := range st.Result.Items {
						a.renderPluginTreeItem(c, p, st, item, 0, "")
					}
					if st.Result.NextCursor != "" && !st.Loading && wincPillBtn(c, p, "psb-next", a.tr("加载更多", "Load More"), false) {
						a.fetchPluginItems(st, st.Result.NextCursor, false)
					}
					if ctrl := st.Result.Controls; ctrl != nil && len(ctrl.Scopes) > 0 && st.Query != "" && ((st.Options.Scope == "" && ctrl.DefaultScope != "all") || st.Options.Scope != "" && st.Options.Scope != "all") {
						if sidebarChip(c, p, "psb-all-spaces", a.tr("搜索全部空间", "Search All Spaces"), false) {
							st.Options.Scope = "all"
							a.submitPluginQuery(st)
						}
					}
				})
			})
		}
	})
	a.sidebarDialog(c, p, st)
}

func pluginToneColors(p theme.Palette, tone string) (bg, fg ui.Color) {
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "ok", "success":
		return p.Success.Alpha(0.16), p.Success
	case "warn", "warning":
		return p.Warning.Alpha(0.18), p.Warning
	case "error":
		return p.Error.Alpha(0.16), p.Error
	case "accent":
		return p.Accent.Alpha(0.16), p.Accent
	default:
		return p.Hover, p.TextMuted
	}
}

func (a *App) selectPluginFilter(st *pluginSidebarViewState, id string) {
	st.FilterID = id
	if st.Result == nil || st.Result.Controls == nil || !st.Result.Controls.Menu {
		st.Query = ""
		st.Options = godeplugin.ViewOptions{}
	} else if st.Result.Controls.QueryOverridesFilter {
		st.Query = ""
	}
	a.submitPluginQuery(st)
}

// Allow enough space for CJK glyphs before switching to the menu presentation.
func pluginLabelWidth(label string) float32 {
	var width float32
	for _, r := range label {
		if r < 128 {
			width += 7
		} else {
			width += 12
		}
	}
	return width
}

func activePluginViewTab(st *pluginSidebarViewState) (godeplugin.ViewTab, bool) {
	if st == nil || st.Result == nil || len(st.Result.Tabs) == 0 {
		return godeplugin.ViewTab{}, false
	}
	chosen := st.Result.Tabs[0]
	for _, tab := range st.Result.Tabs {
		if tab.ID == st.Tab || (st.Tab == "" && tab.ID == st.Result.ActiveTab) {
			return tab, true
		}
	}
	return chosen, true
}

func (a *App) pluginViewPinMenuButton(c *ui.Context, p theme.Palette, t pluginTool, tab godeplugin.ViewTab) {
	n := &a.navigation
	viewRef := t.ref
	tabRef := toolRef{PluginID: viewRef.PluginID, ViewID: viewRef.ViewID, TabID: tab.ID}
	viewPinned := slices.Contains(n.pins, viewRef)
	tabPinned := slices.Contains(n.pins, tabRef)
	anyPinned := viewPinned || tabPinned

	pic := theme.IconPin
	fg := p.TextMuted
	if anyPinned {
		pic = theme.IconPinFill
		fg = p.Accent
	}
	tip := a.tr("固定到竖栏 · ", "Pin to Rail · ") + t.name
	btn := ui.Row(c.Key("pin-menu:" + toolKey(viewRef))).Width(23).Height(23).Shrink(0).Center().
		Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
		Label(tip).Tooltip(tip).Transition(theme.HoverTransition())
	if anyPinned {
		btn.Background(p.CurrentFile)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
		fg = p.Text
	}
	btn.Children(func() {
		theme.DrawIcon(c, pic, 12.5, fg)
	})
	btn.Menu(func(m *ui.Menu) {
		if m.Item(a.tr("固定到竖栏 · ", "Pin to Rail · ") + t.name).Checked(viewPinned).Chosen() {
			n.togglePin(viewRef)
		}
		if m.Item(a.tr("固定到竖栏 · ", "Pin to Rail · ") + tab.Label).Checked(tabPinned).Chosen() {
			n.togglePin(tabRef)
		}
	})
}

func (a *App) pluginViewHeader(c *ui.Context, p theme.Palette, st *pluginSidebarViewState) {
	t, ok := a.resolveTool(toolRef{PluginID: st.PluginID, ViewID: st.ViewID})
	if !ok {
		t.name = st.PluginID
	}
	ui.Row(c).Height(36).FillWidth().Shrink(0).Padding(0, 8, 0, 10).Gap(2).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Text(c, t.name).FontSize(12).Bold().TextColor(p.Text).SingleLine().Grow(1).MinWidth(0).Ellipsis("…").Tooltip(t.name)
		if ok {
			if tab, hasTab := activePluginViewTab(st); hasTab {
				a.pluginViewPinMenuButton(c, p, t, tab)
			} else {
				a.toolPinButton(c, p, t)
			}
		}
		if wincIconBtn(c, p, "psb-refresh", theme.IconRefresh, 22, false, st.Loading, a.tr("刷新", "Refresh")) {
			a.queryPluginSidebar(st.PluginID, st.ViewID, true)
		}
		if wincIconBtn(c, p, "psb-cfg", theme.IconSliders, 22, false, false, a.tr("插件配置", "Plugin Settings")) {
			a.openPluginSettings(st.PluginID)
		}
	})
}

func (a *App) pluginViewTabs(c *ui.Context, p theme.Palette, st *pluginSidebarViewState) {
	tabs := st.Result.Tabs
	chosen, _ := activePluginViewTab(st)
	need := float32(24)
	for _, tab := range tabs {
		need += max(35, pluginLabelWidth(tab.Label)+12)
	}
	ui.Row(c).Height(34).FillWidth().Shrink(0).Padding(4, 8, 2, 8).Gap(4).AlignItems(ui.Center).Children(func() {
		if a.sidebarWidth < max(200, need) {
			ui.MenuButton(c.Key("plugin-tab-menu"), chosen.Label, func(m *ui.Menu) {
				for _, tab := range tabs {
					if m.Item(tab.Label).Checked(chosen.ID == tab.ID).Chosen() && tab.ID != st.Tab {
						a.switchPluginTab(st, tab.ID)
					}
				}
			}).Label(a.tr("切换插件标签", "Switch Plugin Tab")).Tooltip(chosen.Label).Grow(1).MinWidth(0)
		} else {
			ui.Row(c.Key("psb-tabs-seg")).Grow(1).MinWidth(0).Height(24).Padding(2).Gap(2).
				Radius(theme.RadiusRow).Background(p.Hover).BorderWidth(1).BorderColor(p.Border.Alpha(0.65)).
				AlignItems(ui.Center).Children(func() {
				for _, tab := range st.Result.Tabs {
					t := tab
					active := st.Tab == t.ID || (st.Tab == "" && t.ID == st.Result.ActiveTab)
					btn := ui.Row(c.Key("psb-tab-"+t.ID)).Grow(1).Basis(pluginLabelWidth(t.Label)).MinWidth(0).Height(20).Padding(0, 3).
						Center().Radius(theme.RadiusRow - 1).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
					fg := p.TextMuted
					if active {
						btn.Background(p.AccentFill)
						fg = p.OnAccent
					} else if btn.Hovered() {
						btn.Background(p.CurrentFile)
						fg = p.Text
					}
					btn.Children(func() {
						txt := ui.Text(c, t.Label).FontSize(11).TextColor(fg).SingleLine().Ellipsis("…")
						if active {
							txt.Bold()
						}
					})
					if btn.Clicked() {
						a.switchPluginTab(st, t.ID)
					}
				}
			})
		}
	})
}
