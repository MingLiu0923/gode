package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/theme"
)

func (a *App) openLogsPanel(filter string) {
	a.showBottom = true
	a.bottomTab = bottomLogs
	if filter != "" {
		a.logsFilter = filter
	}
	if a.eng != nil {
		a.eng.MarkLogsRead()
	}
}

func (a *App) logsPanelView(c *ui.Context, p theme.Palette) {
	if a.eng == nil {
		return
	}
	a.eng.MarkLogsRead()

	filter := a.logsFilter
	if filter == "" {
		filter = "all"
	}

	allLogs := a.eng.Logs()
	errCount := 0
	lspCount := 0
	for _, entry := range allLogs {
		if entry.Level == "error" || entry.Level == "warn" {
			errCount++
		}
		if strings.HasPrefix(strings.ToUpper(entry.Source), "LSP") || strings.EqualFold(entry.Source, "Navigation") {
			lspCount++
		}
	}

	filtered := make([]engine.LogEntry, 0, len(allLogs))
	for _, entry := range allLogs {
		switch filter {
		case "errors":
			if entry.Level != "error" && entry.Level != "warn" {
				continue
			}
		case "lsp":
			if !strings.HasPrefix(strings.ToUpper(entry.Source), "LSP") && !strings.EqualFold(entry.Source, "Navigation") {
				continue
			}
		}
		filtered = append(filtered, entry)
	}

	// Compact filter & action toolbar
	ui.Row(c.Key("logs-toolbar")).Height(30).FillWidth().Padding(0, 10).Gap(6).
		AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		pill := func(id, label string, count int, badgeCol ui.Color) {
			active := filter == id
			btn := ui.Row(c.Key("logs-f:"+id)).Height(22).Padding(0, 8).Gap(5).AlignItems(ui.Center).
				Radius(5).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
			if active {
				btn.Background(p.CurrentFile)
			} else if btn.Hovered() {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				fg := p.TextMuted
				if active {
					fg = p.Text
				}
				t := ui.Text(c, label).FontSize(11).TextColor(fg).SingleLine()
				if active {
					t.Bold()
				}
				if count > 0 {
					ui.Textf(c, "%d", count).FontSize(10).Bold().TextColor(badgeCol).FontFeatures("tnum").SingleLine()
				}
			})
			if btn.Clicked() {
				a.logsFilter = id
			}
		}

		pill("all", a.tr("全部", "All"), len(allLogs), p.TextDim)
		pill("errors", a.tr("错误/警告", "Errors"), errCount, p.Error)
		pill("lsp", a.tr("LSP / 跳转", "LSP / Nav"), lspCount, p.Accent)
		pill("stderr", a.tr("LSP 原始输出", "LSP Stderr"), 0, p.TextDim)

		ui.Box(c).Grow(1)

		if wincPillBtn(c, p, "logs-copy-all", a.tr("复制全部", "Copy All"), false) {
			var sb strings.Builder
			if filter == "stderr" {
				for _, s := range a.eng.LSPStderrSnapshots() {
					fmt.Fprintf(&sb, "=== %s (%s) [%s] ===\n%s\n\n", s.ServerName, s.RootDir, s.Status, s.Stderr)
				}
			} else {
				for _, e := range filtered {
					fmt.Fprintf(&sb, "[%s] [%s] [%s] %s", e.Time.Format("15:04:05"), strings.ToUpper(e.Level), e.Source, e.Title)
					if e.FilePath != "" {
						if e.Line > 0 {
							fmt.Fprintf(&sb, " (%s:%d)", e.FilePath, e.Line)
						} else {
							fmt.Fprintf(&sb, " (%s)", e.FilePath)
						}
					}
					sb.WriteByte('\n')
					if e.Detail != "" {
						sb.WriteString("  ")
						sb.WriteString(strings.ReplaceAll(e.Detail, "\n", "\n  "))
						sb.WriteByte('\n')
					}
				}
			}
			if txt := strings.TrimSpace(sb.String()); txt != "" {
				c.WriteClipboard(txt)
				a.statusMsg = a.tr("已复制日志到剪贴板", "Copied logs to clipboard")
			}
		}
		if filter != "stderr" && len(allLogs) > 0 {
			if wincPillBtn(c, p, "logs-clear", a.tr("清空", "Clear"), false) {
				a.eng.ClearLogs()
			}
		}
	})

	if filter == "stderr" {
		a.lspStderrView(c, p)
		return
	}

	if len(filtered) == 0 {
		ui.Column(c).Grow(1).FillWidth().Center().Gap(6).Children(func() {
			theme.DrawIcon(c, theme.IconInfo, 18, p.TextDim)
			ui.Text(c, a.tr("暂无日志记录", "No log entries yet")).FontSize(12.5).Bold().TextColor(p.TextMuted)
			ui.Text(c, a.tr("LSP 错误、跳转失败、Git 与格式化报错都会自动汇总在这里。", "LSP errors, navigation failures, Git and formatter errors appear here automatically.")).
				FontSize(11).TextColor(p.TextDim)
		})
		return
	}

	ui.Scroll(c.Key("logs-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(6, 10).Gap(6).Children(func() {
			for _, entry := range filtered {
				e := entry
				lvlBg := p.Hover
				lvlFg := p.TextMuted
				lvlTag := "INFO"
				borderCol := p.Border
				switch e.Level {
				case "error":
					lvlBg = p.Error.Alpha(0.16)
					lvlFg = p.Error
					lvlTag = "ERR"
					borderCol = p.Error.Alpha(0.35)
				case "warn":
					lvlBg = p.Warning.Alpha(0.16)
					lvlFg = p.Warning
					lvlTag = "WARN"
					borderCol = p.Warning.Alpha(0.35)
				}

				ui.Column(c.Key(fmt.Sprintf("log-row:%d", e.ID))).FillWidth().Padding(7, 10).Gap(4).
					Radius(6).Background(p.GroupBg).BorderWidth(1).BorderColor(borderCol).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, e.Time.Format("15:04:05")).FontSize(10.5).TextColor(p.TextDim).FontFeatures("tnum").Shrink(0).SingleLine()

						ui.Row(c).Padding(1, 5).Radius(3).Background(lvlBg).Shrink(0).Children(func() {
							ui.Text(c, lvlTag).FontSize(9.5).Bold().TextColor(lvlFg).SingleLine()
						})

						ui.Row(c).Padding(1, 6).Radius(3).Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).Shrink(0).Children(func() {
							ui.Text(c, e.Source).FontSize(10).TextColor(p.TextMuted).SingleLine()
						})

						ui.Text(c, e.Title).FontSize(11.5).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

						if e.FilePath != "" {
							locLabel := filepath.Base(e.FilePath)
							if e.Line > 0 {
								locLabel = fmt.Sprintf("%s:%d", locLabel, e.Line)
							}
							locBtn := ui.Row(c.Key(fmt.Sprintf("log-loc:%d", e.ID))).Height(20).Padding(0, 6).AlignItems(ui.Center).
								Radius(4).Cursor(ui.CursorPointer).Tooltip(e.FilePath)
							if locBtn.Hovered() {
								locBtn.Background(p.Hover)
							}
							locBtn.Children(func() {
								ui.Text(c, locLabel).FontSize(10.5).TextColor(p.Accent).FontFeatures("tnum").SingleLine()
							})
							if locBtn.Clicked() {
								ln := e.Line
								if ln < 1 {
									ln = 1
								}
								a.navigateTo(e.FilePath, ln, 1)
							}
						}

						if wincIconBtn(c, p, fmt.Sprintf("log-cp:%d", e.ID), theme.IconCopy, 20, false, false, a.tr("复制此条日志", "Copy log entry")) {
							full := e.Title
							if e.Detail != "" {
								full += "\n" + e.Detail
							}
							c.WriteClipboard(full)
							a.statusMsg = a.tr("已复制日志内容", "Copied log entry")
						}
					})

					if e.Detail != "" {
						ui.Text(c, e.Detail).Font(a.cfg.FontFamily).FontSize(11.5).TextColor(p.TextMuted).FillWidth()
					}
				})
			}
		})
	})
}

func (a *App) lspStderrView(c *ui.Context, p theme.Palette) {
	snaps := a.eng.LSPStderrSnapshots()
	if len(snaps) == 0 {
		ui.Column(c).Grow(1).FillWidth().Center().Gap(6).Children(func() {
			ui.Text(c, a.tr("当前没有运行中的语言服务器", "No language servers active")).FontSize(12.5).Bold().TextColor(p.TextMuted)
		})
		return
	}
	ui.Scroll(c.Key("logs-stderr-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(8, 10).Gap(8).Children(func() {
			for i, snap := range snaps {
				s := snap
				ui.Column(c.Key(fmt.Sprintf("lsp-err:%d:%s", i, s.ServerName))).FillWidth().Padding(8, 10).Gap(5).
					Radius(6).Background(p.GroupBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, s.ServerName).FontSize(12).Bold().TextColor(p.Text).SingleLine()
						ui.Text(c, s.Status).FontSize(11).TextColor(p.Accent).SingleLine()
						ui.Text(c, s.RootDir).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if s.Stderr != "" {
							if wincIconBtn(c, p, fmt.Sprintf("lsp-err-cp:%d", i), theme.IconCopy, 20, false, false, a.tr("复制原始 stderr", "Copy raw stderr")) {
								c.WriteClipboard(s.Stderr)
								a.statusMsg = a.tr("已复制 LSP 输出", "Copied LSP stderr")
							}
						}
					})
					if s.Stderr == "" {
						ui.Text(c, a.tr("（无 stderr 错误输出）", "(no stderr output)")).FontSize(11).TextColor(p.TextDim)
					} else {
						ui.Text(c, s.Stderr).Font(a.cfg.FontFamily).FontSize(11).TextColor(p.TextMuted).FillWidth()
					}
				})
			}
		})
	})
}
