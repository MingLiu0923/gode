package ui

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"gode/internal/theme"
	"gode/pkg/godeplugin"
)

type sidebarDialog struct {
	open                  bool
	focusName             bool
	mode                  string
	options               godeplugin.ViewOptions
	filter, name, message string
	input                 map[string]string
	start, end            string
	dateField             string
}

func sidebarLabel(list []godeplugin.ViewFilter, id string) string {
	for _, opt := range list {
		if opt.ID == id {
			return opt.Label
		}
	}
	return id
}

func (st *pluginSidebarViewState) showDialog(mode string) {
	options := cloneViewOptions(st.Options)
	if options.Facets == nil {
		options.Facets = make(map[string][]string)
	}
	st.dialog = sidebarDialog{open: true, mode: mode, focusName: mode == "save", filter: st.FilterID, options: options, input: make(map[string]string)}
	for _, field := range st.Result.Controls.Fields {
		if field.DateRange {
			for _, v := range options.Facets[field.ID] {
				if start, end, ok := strings.Cut(v, ".."); ok {
					st.dialog.start = start
					st.dialog.end = end
					st.dialog.dateField = field.ID
				}
			}
		}
	}
}

func (a *App) sidebarViewMenu(c *ui.Context, p theme.Palette, st *pluginSidebarViewState) {
	res := st.Result
	ctrl := res.Controls
	label := sidebarLabel(res.Filters, st.FilterID)
	ui.Row(c).Height(32).FillWidth().Padding(3, 8, 0, 8).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
		theme.DrawIcon(c, theme.IconCheck, 14, p.Accent)
		ui.MenuButton(c.Key("psb-views"), label, func(m *ui.Menu) {
			for _, f := range res.Filters {
				if m.Item(f.Label).Checked(st.FilterID == f.ID).Chosen() {
					a.selectPluginFilter(st, f.ID)
				}
			}
			if len(ctrl.Saved) > 0 {
				m.Separator()
				for _, preset := range ctrl.Saved {
					if m.Item(preset.Name).Chosen() {
						st.Query, st.FilterID, st.Options = preset.Query, preset.FilterID, cloneViewOptions(preset.Options)
						a.submitPluginQuery(st)
					}
				}
				if ctrl.DeleteAction != "" {
					m.Submenu(a.tr("移除已保存视图", "Remove Saved View"), func(sub *ui.Menu) {
						for _, preset := range ctrl.Saved {
							if sub.Item(preset.Name).Chosen() {
								a.executePluginAction(st.PluginID, godeplugin.ActionExecuteParams{ActionID: ctrl.DeleteAction, Payload: preset.Name})
							}
						}
					})
				}
			}
			if ctrl.SaveAction != "" {
				m.Separator()
				if m.Item(a.tr("保存当前视图…", "Save Current View…")).Chosen() {
					st.showDialog("save")
				}
			}
		}).Label(a.tr("切换视图", "Switch View")).Tooltip(label).Grow(1).MinWidth(0)
	})
}

func (a *App) sidebarSort(c *ui.Context, st *pluginSidebarViewState, ctrl *godeplugin.ViewControls) {
	if len(ctrl.Sorts) == 0 {
		return
	}
	current := ctrl.Sorts[0]
	for _, s := range ctrl.Sorts {
		if s.ID == st.Options.Sort {
			current = s
			break
		}
	}
	dir := cmp.Or(st.Options.Direction, current.Direction)
	label := current.Label
	if current.Direction != "" {
		if dir == "asc" {
			label = "↑ " + label
		} else {
			label = "↓ " + label
		}
	}
	ui.MenuButton(c.Key("psb-sort"), label, func(m *ui.Menu) {
		for _, s := range ctrl.Sorts {
			opt := m.Item(s.Label).Checked(current.ID == s.ID)
			if s.Hint != "" {
				opt.Tooltip(s.Hint)
			}
			if opt.Chosen() {
				st.Options.Sort, st.Options.Direction = s.ID, s.Direction
				a.submitPluginQuery(st)
			}
		}
		if current.Direction != "" {
			m.Separator()
			for _, d := range []struct{ id, label string }{{"asc", a.tr("升序", "Ascending")}, {"desc", a.tr("降序", "Descending")}} {
				if m.Item(d.label).Checked(dir == d.id).Chosen() {
					st.Options.Sort, st.Options.Direction = current.ID, d.id
					a.submitPluginQuery(st)
				}
			}
		}
	}).Label(a.tr("排序", "Sort")).Tooltip(cmp.Or(current.Hint, label)).MinWidth(0).Grow(1)
}

func (a *App) sidebarControls(c *ui.Context, p theme.Palette, st *pluginSidebarViewState) {
	res := st.Result
	ctrl := res.Controls
	count := 0
	for _, vals := range st.Options.Facets {
		count += len(vals)
	}
	scope := cmp.Or(st.Options.Scope, ctrl.DefaultScope)
	if len(ctrl.Scopes) > 0 || len(ctrl.Fields) > 0 || len(ctrl.Sorts) > 0 {
		ui.Row(c).Height(30).Shrink(0).FillWidth().Gap(5).AlignItems(ui.Center).Padding(0, 8).Children(func() {
			if len(ctrl.Scopes) > 0 {
				label := sidebarLabel(ctrl.Scopes, scope)
				ui.MenuButton(c.Key("psb-scope"), label, func(m *ui.Menu) {
					for _, f := range ctrl.Scopes {
						if m.Item(f.Label).Checked(scope == f.ID).Chosen() {
							st.Options.Scope = f.ID
							a.submitPluginQuery(st)
						}
					}
				}).Label(a.tr("搜索范围", "Scope")).Tooltip(label).Grow(1).MinWidth(0)
			}
			if len(ctrl.Fields) > 0 {
				name := a.tr("筛选", "Filter")
				b := ui.Row(c.Key("psb-filter")).Height(24).AlignItems(ui.Center).Padding(0, 5).Gap(4).Shrink(0).Radius(5).Label(name).Tooltip(name).Cursor(ui.CursorPointer)
				color := p.TextMuted
				if count > 0 {
					color = p.Accent
					b.Background(p.Accent.Alpha(.14))
				} else if b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() {
					theme.DrawIcon(c, theme.IconSliders, 13, color)
					ui.Text(c, name).FontSize(11.5).TextColor(color).SingleLine()
					if count > 0 {
						ui.Textf(c, "%d", count).FontSize(11).TextColor(color)
					}
				})
				if b.Clicked() {
					st.showDialog("filters")
				}
			}
			if len(ctrl.Scopes) == 0 {
				a.sidebarSort(c, st, ctrl)
			}
		})
	}
	if count > 0 {
		ui.ScrollHorizontal(c.Key("psb-values:" + st.Tab)).Height(27).Shrink(0).FillWidth().Clip().Children(func() {
			ui.Row(c).Gap(5).Padding(1, 8).AlignItems(ui.Center).Children(func() {
				for _, field := range ctrl.Fields {
					for _, value := range st.Options.Facets[field.ID] {
						label := sidebarLabel(field.Options, value)
						if sidebarChip(c, p, "remove:"+field.ID+":"+value, label+" ×", true) {
							st.Options.Facets[field.ID] = withoutString(st.Options.Facets[field.ID], value)
							a.submitPluginQuery(st)
						}
					}
				}
			})
		})
	}
	if ctrl.ScopeHint != "" {
		ui.Text(c, ctrl.ScopeHint).FillWidth().Padding(2, 10).FontSize(10.5).SingleLine().Ellipsis("…").TextColor(p.TextDim).Tooltip(ctrl.ScopeHint)
	}
	ui.Row(c).FillWidth().Height(29).Padding(1, 8).AlignItems(ui.Center).Gap(5).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		label := fmt.Sprintf("%d", len(res.Items))
		if res.NextCursor != "" {
			label += "+"
		}
		if !st.Loading || len(res.Items) > 0 {
			ui.Text(c, fmt.Sprintf(a.tr("%s 项", "%s items"), label)).TextColor(p.TextDim).FontSize(11).SingleLine().Shrink(0)
		}
		if count > 0 && wincIconBtn(c, p, "psb-clear", theme.IconClear, 20, false, false, a.tr("清空筛选", "Clear Filters")) {
			st.Options.Facets = nil
			a.submitPluginQuery(st)
		}
		if len(ctrl.Scopes) > 0 && len(ctrl.Sorts) > 0 {
			a.sidebarSort(c, st, ctrl)
		} else {
			ui.Box(c).Grow(1)
		}
		if ctrl.SaveAction != "" {
			if sidebarChip(c, p, "psb-save", a.tr("保存视图", "Save View"), false) {
				st.showDialog("save")
			}
		}
	})
}

func withoutString(a []string, v string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(el string) bool { return el == v })
}

func sidebarChip(c *ui.Context, p theme.Palette, key, label string, selected bool) bool {
	b := ui.Row(c.Key(key)).Height(23).MaxWidth(195).Padding(0, 7).Gap(3).Center().Label(label).Tooltip(label).
		BorderWidth(1).BorderColor(p.Border).Radius(5).Cursor(ui.CursorPointer)
	fg := p.TextMuted
	if selected {
		fg = p.Accent
		b.Background(p.Accent.Alpha(.14)).BorderColor(p.Accent.Alpha(.45))
	} else if b.Hovered() {
		b.Background(p.Hover)
		fg = p.Text
	}
	b.Children(func() { ui.Text(c, label).FontSize(11.5).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0) })
	return b.Clicked()
}

func (d *sidebarDialog) toggle(field godeplugin.ViewField, value string) {
	if value == "" {
		return
	}
	selected := d.options.Facets[field.ID]
	switch {
	case slices.Contains(selected, value):
		selected = withoutString(selected, value)
	case field.Single:
		selected = []string{value}
	default:
		selected = append(selected, value)
	}
	d.options.Facets[field.ID] = selected
}

func (d *sidebarDialog) renderField(c *ui.Context, p theme.Palette, f godeplugin.ViewField) {
	ui.Column(c.Key("psb-field:" + f.ID)).FillWidth().Gap(5).Children(func() {
		ui.Text(c, f.Label).FontSize(11.5).Bold().TextColor(p.TextMuted)
		ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
			for _, opt := range f.Options {
				if sidebarChip(c, p, f.ID+":"+opt.ID, opt.Label, slices.Contains(d.options.Facets[f.ID], opt.ID)) {
					d.toggle(f, opt.ID)
				}
			}
			for _, v := range d.options.Facets[f.ID] {
				if !slices.ContainsFunc(f.Options, func(o godeplugin.ViewFilter) bool { return o.ID == v }) && !f.DateRange {
					if sidebarChip(c, p, f.ID+":"+v, v+" ×", true) {
						d.toggle(f, v)
					}
				}
			}
			if f.DateRange {
				if sidebarChip(c, p, f.ID+"-range", tr("自定义", "Custom"), d.dateField == f.ID) {
					if d.dateField == f.ID {
						d.dateField = ""
						d.start, d.end = "", ""
					} else {
						d.dateField = f.ID
					}
				}
			}
			if f.Placeholder != "" {
				value := d.input[f.ID]
				input := ui.TextInput(c.Key("psb-value:"+f.ID), &value).Width(145).Height(23).Placeholder(f.Placeholder)
				add := wincIconBtn(c, p, "psb-add:"+f.ID, theme.IconPlus, 22, false, value == "", tr("添加", "Add")+" · "+f.Label)
				if input.Submitted() || add {
					v := strings.TrimSpace(value)
					if !slices.Contains(d.options.Facets[f.ID], v) {
						d.toggle(f, v)
					}
					value = ""
				}
				d.input[f.ID] = value
			}
		})
		if f.DateRange && d.dateField == f.ID {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c.Key("psb-from"), &d.start).MinWidth(0).Grow(1).Placeholder("YYYY-MM-DD")
				ui.Text(c, "–").TextColor(p.TextDim)
				ui.TextInput(c.Key("psb-to"), &d.end).MinWidth(0).Grow(1).Placeholder("YYYY-MM-DD")
			})
		}
	})
}

func (a *App) applySidebarDialog(st *pluginSidebarViewState) {
	d, ctrl := &st.dialog, st.Result.Controls
	if d.mode == "save" {
		name := strings.TrimSpace(d.name)
		if name == "" || len([]rune(name)) > 40 {
			d.message = a.tr("名称应为 1 到 40 个字符", "Enter a name of 1 to 40 characters")
			return
		}
		if slices.ContainsFunc(ctrl.Saved, func(o godeplugin.ViewPreset) bool { return o.Name == name }) {
			d.message = a.tr("同名视图已存在", "Name already in use")
			return
		}
		payload, _ := json.Marshal(godeplugin.ViewPreset{Name: name, FilterID: st.FilterID, Query: st.Query, Options: st.Options})
		d.open = false
		a.executePluginAction(st.PluginID, godeplugin.ActionExecuteParams{ActionID: ctrl.SaveAction, Payload: string(payload)})
		return
	}
	if d.dateField != "" {
		for _, v := range []string{d.start, d.end} {
			if _, err := time.Parse(time.DateOnly, v); v != "" && err != nil {
				d.message = a.tr("请输入 YYYY-MM-DD 格式日期", "Use YYYY-MM-DD")
				return
			}
		}
		if d.start == "" && d.end == "" || d.end != "" && d.start > d.end {
			d.message = a.tr("请检查日期范围", "Check the date range")
			return
		}
	}
	for _, field := range ctrl.Fields {
		id := field.ID
		if field.DateRange {
			vals := slices.DeleteFunc(d.options.Facets[id], func(item string) bool { return strings.Contains(item, "..") })
			if d.dateField == id {
				vals = append(vals, d.start+".."+d.end)
			}
			d.options.Facets[id] = vals
		}
		if v := strings.TrimSpace(d.input[id]); v != "" && !slices.Contains(d.options.Facets[id], v) {
			d.toggle(field, v)
		}
		if len(d.options.Facets[id]) == 0 {
			delete(d.options.Facets, id)
		}
	}
	st.Options, st.FilterID = d.options, d.filter
	d.open = false
	a.submitPluginQuery(st)
}

func (a *App) sidebarDialog(c *ui.Context, p theme.Palette, st *pluginSidebarViewState) {
	d := &st.dialog
	if !d.open || st.Result == nil || st.Result.Controls == nil {
		return
	}
	ctrl := st.Result.Controls
	title, apply := a.tr("筛选", "Filter"), a.tr("应用", "Apply")
	size := float32(585)
	if len(ctrl.Fields) < 3 {
		size = 345
	}
	if d.mode == "save" {
		title = a.tr("保存视图", "Save View")
		apply = a.tr("保存", "Save")
		size = 194
	}
	ww, wh := c.Size()
	size = min(size, max(155, wh-90))
	anchor := popupAnchor{X: a.sidebarWidth + 85, TopY: 120, BottomY: 120, Valid: true}
	wincAnchoredFloatingCard(c, p, "psb-dialog", &d.open, 430, size, anchor, ww, wh, func(width float32) {
		ui.Column(c.Key("psb-form")).FillWidth().Height(size).Padding(13, 15).Gap(10).Children(func() {
			ui.Row(c).FillWidth().Gap(10).Shrink(0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).Grow(1).Bold().FontSize(14).TextColor(p.Text)
				if d.mode != "save" && sidebarChip(c, p, "psb-reset", a.tr("重置", "Reset"), false) {
					d.options.Facets = map[string][]string{}
					d.input = map[string]string{}
					d.dateField, d.start, d.end, d.message = "", "", "", ""
				}
				if wincIconBtn(c, p, "psb-dlg-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					d.open = false
				}
			})
			ui.Scroll(c.Key("psb-form-scroll:" + d.mode)).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
				ui.Column(c).FillWidth().Padding(1, 3, 5, 1).Gap(12).Children(func() {
					if d.mode == "save" {
						label := a.tr("视图名称", "View name")
						input := ui.TextInput(c.Key("psb-name"), &d.name).FillWidth().Placeholder(label).Label(label)
						if d.focusName {
							input.Focus()
							d.focusName = false
						}
						ui.Text(c, a.tr("保存当前搜索、筛选和排序到本机。", "Save the current search, filters and sort locally.")).FontSize(11.5).TextColor(p.TextMuted).Wrap()
						if input.Submitted() {
							a.applySidebarDialog(st)
						}
						return
					}
					if ctrl.Menu && len(st.Result.Filters) > 0 && !ctrl.QueryOverridesFilter {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, a.tr("筛选范围", "Scope")).TextColor(p.TextMuted).FontSize(11.5)
							ui.MenuButton(c.Key("psb-range"), sidebarLabel(st.Result.Filters, d.filter), func(m *ui.Menu) {
								for _, f := range st.Result.Filters {
									if m.Item(f.Label).Checked(f.ID == d.filter).Chosen() {
										d.filter = f.ID
									}
								}
							}).MinWidth(0).Grow(1)
						})
					}
					for _, field := range ctrl.Fields {
						d.renderField(c, p, field)
					}
				})
			})
			ui.Row(c).FillWidth().Shrink(0).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(c, d.message).TextColor(p.Error).FontSize(11.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if wincPillBtn(c, p, "psb-cancel", a.tr("取消", "Cancel"), false) {
					d.open = false
				}
				if wincPillBtn(c, p, "psb-apply", apply, true) {
					a.applySidebarDialog(st)
				}
			})
		})
	})
}
