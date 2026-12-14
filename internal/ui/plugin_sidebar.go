package ui

import (
	"fmt"
	"strings"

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

		// Search box
		ui.Row(c).Padding(6, 8, 4, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			placeholder := a.tr("搜索工单号、关键词或 JQL...", "Search key, keyword, or JQL...")
			if st.Result != nil && st.Result.SearchPlaceholder != "" {
				placeholder = st.Result.SearchPlaceholder
			}
			sf := ui.SearchField(c.Key("psb-search:"+pluginID), &st.Query).Grow(1).MinWidth(0).
				Placeholder(placeholder)
			if sf.Submitted() {
				a.queryPluginSidebar(pluginID, viewID, true)
			}
		})

		// Fall back to a single menu when equal-width chips would obscure filters.
		if st.Result != nil && len(st.Result.Filters) > 0 {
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

		// Loading / error bar
		if st.Loading {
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
		if st.Result != nil && len(st.Result.Items) > 0 {
			ui.Scroll(c.Key("psb-scroll:" + pluginID + ":" + st.Tab)).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
				ui.Column(c).Padding(2, 6, 12, 6).Gap(2).FillWidth().Children(func() {
					for _, item := range st.Result.Items {
						a.renderPluginTreeItem(c, p, st, item, 0)
					}
				})
			})
		}
	})
}

func (a *App) renderPluginTreeItem(c *ui.Context, p theme.Palette, st *pluginSidebarViewState, item godeplugin.ViewItem, depth int) {
	padL := float32(8 + depth*14)
	isActive := item.DocumentURI != "" && a.plugins.activeTabKey == "pdoc:"+item.DocumentURI
	row := ui.Row(c.Key(fmt.Sprintf("psb-item:%s:%s:%d", st.PluginID, item.ID, depth))).
		FillWidth().Padding(5, 8, 5, padL).Gap(6).AlignItems(ui.Center).
		Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if isActive {
		row.Background(p.Selected)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}

	row.Children(func() {
		if item.HasChildren {
			chev := theme.IconChevR
			if st.Expanded[item.ID] {
				chev = theme.IconChevD
			}
			theme.DrawIcon(c, chev, 10, p.TextDim)
		}
		iconColor := p.TextMuted
		if item.BadgeTone != "" {
			_, iconColor = pluginToneColors(p, item.BadgeTone)
		}
		if item.Icon == "status" {
			scheduleStatus(c, p, item.BadgeTone)
		} else {
			theme.DrawIcon(c, mapPluginIcon(item.Icon), 13, iconColor)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			titleCol := p.Text
			if isActive {
				titleCol = p.Accent
			}
			ui.Text(c, item.Title).FontSize(11.5).TextColor(titleCol).SingleLine().Ellipsis("…")
			if item.Subtitle != "" {
				ui.Text(c, item.Subtitle).FontSize(10).TextColor(p.TextDim).SingleLine().Ellipsis("…")
			}
		})
		if item.Badge != "" {
			bg, fg := pluginToneColors(p, item.BadgeTone)
			ui.Row(c).Height(16).Padding(0, 5).Shrink(0).Center().Radius(4).Background(bg).Children(func() {
				ui.Text(c, item.Badge).FontSize(9.5).Bold().TextColor(fg).SingleLine()
			})
		}
	})

	if len(item.ContextActions) > 0 {
		row.ContextMenu(func(m *ui.Menu) {
			for _, act := range item.ContextActions {
				actCopy := act
				if m.Item(actCopy.Label).Chosen() {
					if actCopy.ID == "open_browser" && strings.TrimSpace(actCopy.Payload) != "" {
						c.Services().OpenURL(actCopy.Payload)
					} else {
						a.executePluginAction(st.PluginID, godeplugin.ActionExecuteParams{
							ActionID:    actCopy.ID,
							DocumentURI: item.DocumentURI,
							ItemID:      item.ID,
							Payload:     actCopy.Payload,
						})
					}
				}
			}
		})
	}

	if row.Clicked() {
		if item.HasChildren && item.DocumentURI == "" {
			a.togglePluginTreeNode(st, item)
		} else if item.DocumentURI != "" {
			a.openPluginDocument(item.DocumentURI, false)
			if item.HasChildren {
				a.togglePluginTreeNode(st, item)
			}
		}
	}

	if item.HasChildren && st.Expanded[item.ID] {
		if st.ChildLoad[item.ID] {
			ui.Row(c).Padding(2, 8, 2, padL+18).Children(func() {
				ui.Text(c, a.tr("加载子页面...", "Loading...")).FontSize(10.5).TextColor(p.TextDim)
			})
		} else {
			for _, ch := range st.Children[item.ID] {
				a.renderPluginTreeItem(c, p, st, ch, depth+1)
			}
		}
	}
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
	st.Query = ""
	a.queryPluginSidebar(st.PluginID, st.ViewID, false)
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

func (a *App) pluginViewHeader(c *ui.Context, p theme.Palette, st *pluginSidebarViewState) {
	t, ok := a.resolveTool(toolRef{PluginID: st.PluginID, ViewID: st.ViewID})
	if !ok {
		t.name = st.PluginID
	}
	ui.Row(c).Height(34).FillWidth().Shrink(0).Padding(0, 7).Gap(2).AlignItems(ui.Center).Children(func() {
		ui.Text(c, t.name).FontSize(12).Bold().TextColor(p.Text).SingleLine().Grow(1).MinWidth(0).Ellipsis("…").Tooltip(t.name)
		if ok {
			a.toolPinButton(c, p, t)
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
	chosen := tabs[0]
	need := float32(50)
	for _, tab := range tabs {
		if tab.ID == st.Tab || (st.Tab == "" && tab.ID == st.Result.ActiveTab) {
			chosen = tab
		}
		need += max(35, pluginLabelWidth(tab.Label)+12)
	}
	ui.Row(c).Height(32).FillWidth().Shrink(0).Padding(0, 7).Gap(4).AlignItems(ui.Center).Children(func() {
		if a.sidebarWidth < max(220, need) {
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
		a.toolPinButton(c, p, pluginTool{ref: toolRef{PluginID: st.PluginID, ViewID: st.ViewID, TabID: chosen.ID}, name: chosen.Label})
	})
}
