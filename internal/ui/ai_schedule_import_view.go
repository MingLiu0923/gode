package ui

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"gode/internal/ai"
	"gode/internal/theme"
)

// scheduleImportView previews local agent tasks. Importing a card is explicit,
// including when its saved workspace differs from the currently open project.
func (a *App) scheduleImportView(c *ui.Context, p theme.Palette) {
	imp := &a.scheduleImport
	if c.Shortcut(0, ui.KeyEscape) {
		a.ai.popover = "schedules"
	}
	ui.Column(c.Key("schedule-import")).Fill().Radius(theme.RadiusIsland).Background(p.CardBg).
		BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		ui.Row(c).FillWidth().Height(theme.TopBarHeight).Padding(0, 8+c.TitleBar().Right, 0, 8).Gap(7).
			AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			if wincPillBtn(c, p, "schedule-import-back", a.tr("返回", "Back"), false) {
				a.ai.popover = "schedules"
			}
			ui.Text(c, a.tr("导入定时任务", "Import scheduled tasks")).Grow(1).MinWidth(0).
				SingleLine().Ellipsis("…").FontSize(13).Bold().TextColor(p.Text)
			if !imp.loading && wincPillBtn(c, p, "schedule-import-refresh", a.tr("刷新", "Refresh"), false) {
				a.openScheduleImport()
			}
		})
		ui.Column(c.Key("schedule-import-filters")).FillWidth().Padding(6, 10).Gap(5).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				a.scheduleImportFilter(c, p, "source", &imp.sourceFilter, "", a.tr("全部来源", "All sources"))
				a.scheduleImportFilter(c, p, "source", &imp.sourceFilter, ai.ExternalSourceClaude, "Claude Code")
				a.scheduleImportFilter(c, p, "source", &imp.sourceFilter, ai.ExternalSourceCodex, "Codex")
			})
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				a.scheduleImportFilter(c, p, "status", &imp.statusFilter, "", a.tr("全部状态", "All statuses"))
				a.scheduleImportFilter(c, p, "status", &imp.statusFilter, "new", a.tr("未导入", "Not imported"))
				a.scheduleImportFilter(c, p, "status", &imp.statusFilter, "imported", a.tr("已导入", "Imported"))
			})
		})
		ui.Scroll(c.Key("schedule-import-items")).Grow(1).MinHeight(0).FillWidth().TrackScroll(&imp.scroll).Children(func() {
			ui.Column(c).FillWidth().Padding(10).Gap(8).Children(func() {
				ui.Text(c, a.tr("从本机 Claude Code 和 Codex 导入到当前工作区。Gode 默认暂停调度，来源应用继续按自己的设置执行。", "Import local Claude Code and Codex tasks into this workspace. Gode starts paused. The source app keeps its own schedule.")).
					FillWidth().Wrap().FontSize(11.5).TextColor(p.TextMuted)
				if imp.err != "" {
					ui.Text(c, imp.err).FillWidth().Wrap().TextColor(p.Error).FontSize(11)
				}
				if imp.loading {
					ui.Text(c, a.tr("正在读取本地任务…", "Reading local tasks…")).FontSize(11).TextColor(p.TextMuted)
				} else if len(imp.items) == 0 && imp.err == "" {
					ui.Text(c, a.tr("没有找到可导入的定时任务。", "No local scheduled tasks found.")).Wrap().FontSize(12).TextColor(p.Text)
				}
				type identity struct{ source, id string }
				saved := make(map[identity]bool, len(a.ai.schedules.tasks))
				for _, task := range a.ai.schedules.tasks {
					saved[identity{task.Source, task.ExternalID}] = true
				}
				shown := 0
				for _, item := range imp.items {
					imported := saved[identity{item.Task.Source, item.Task.ExternalID}]
					if imp.sourceFilter != "" && item.Task.Source != imp.sourceFilter {
						continue
					}
					if (imp.statusFilter == "new" && imported) || (imp.statusFilter == "imported" && !imported) {
						continue
					}
					shown++
					a.scheduleImportRow(c, p, item, imported)
				}
				if shown == 0 && len(imp.items) > 0 && !imp.loading {
					ui.Text(c, a.tr("没有符合当前筛选条件的任务。", "No tasks match these filters.")).Wrap().FontSize(12).TextColor(p.TextMuted)
					ui.Row(c).Children(func() {
						if wincPillBtn(c, p, "schedule-import-clear-filters", a.tr("清除筛选", "Clear filters"), false) {
							imp.sourceFilter, imp.statusFilter = "", ""
							imp.scroll.Y = 0
						}
					})
				}
			})
		})
	})
}

func (a *App) scheduleImportFilter(c *ui.Context, p theme.Palette, group string, selected *string, value, label string) {
	if wincPillBtn(c, p, "schedule-import-filter-"+group+"-"+value, label, *selected == value) && *selected != value {
		*selected = value
		a.scheduleImport.scroll.Y = 0
	}
}

func scheduleSourceLabel(source string) string {
	switch strings.ToLower(source) {
	case "", "gode":
		return tr("Gode 本地", "Gode (local)")
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	}
	return source
}

func scheduleSourceChip(c *ui.Context, p theme.Palette, role, source string) {
	accent := p.Success
	switch source {
	case ai.ExternalSourceClaude:
		accent = p.AIViolet
	case ai.ExternalSourceCodex:
		accent = p.Accent
	}
	ui.Row(c).Height(21).Shrink(0).Padding(0, 7).Center().Radius(6).
		Background(accent.Alpha(0.14)).BorderWidth(1).BorderColor(accent.Alpha(0.35)).Children(func() {
		ui.Text(c, role+" · "+scheduleSourceLabel(source)).SingleLine().Bold().FontSize(10.5).TextColor(p.Text)
	})
}

func (a *App) scheduleImportRow(c *ui.Context, p theme.Palette, item ai.ExternalSchedule, imported bool) {
	task := item.Task
	active := 0
	for _, run := range item.Runs {
		if run.Status == ai.RunRunning {
			active++
		}
	}
	key := "schedule-import-" + task.Source + "-" + task.ExternalID
	ui.Column(c.Key(key)).FillWidth().Padding(8).Gap(5).Radius(theme.RadiusRow).Background(p.GroupBg).Children(func() {
		ui.Text(c, task.Name).FillWidth().Wrap().FontSize(12).Bold().TextColor(p.Text)
		ui.Row(c).FillWidth().Wrap().Children(func() {
			scheduleSourceChip(c, p, a.tr("任务来源", "Task source"), task.Source)
		})
		workspace := task.SourceWorkspace
		if workspace == "" {
			workspace = a.tr("未记录项目", "Workspace not recorded")
		}
		ui.Text(c, workspace).FillWidth().Wrap().FontSize(11).TextColor(p.TextMuted)
		if task.SourceSchedule != "" {
			ui.Text(c, task.SourceSchedule).FillWidth().Wrap().FontSize(11).TextColor(p.Text)
		}
		ui.Textf(c, a.tr("%d 条执行记录 · %d 个运行中", "%d run records · %d running"), len(item.Runs), active).
			FillWidth().Wrap().FontSize(11).TextColor(p.TextMuted)
		label := a.tr("导入任务", "Import task")
		if imported {
			label = a.tr("更新历史", "Update history")
		}
		ui.Row(c).Children(func() {
			if wincPillBtn(c, p, key+"-apply", label, !imported) {
				a.importSelectedSchedule(item)
			}
		})
	})
}
