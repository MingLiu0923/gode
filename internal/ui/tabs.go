package ui

import (
	"context"
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/theme"
)

// editorTopBarView renders Winc's unified 38px Editor Island top bar:
// seamless header (no divider line in Code mode), horizontally scrollable floating
// pill tabs with Git status tinting & duplicate-dir suffixes, and a restrained
// right-side action cluster free of visual clutter.
func (a *App) editorTopBarView(c *ui.Context, p theme.Palette, tab *editorTab) {
	dbg, _ := a.eng.DebugState(context.Background())
	isDebugging := dbg != nil && (dbg.State == "running" || dbg.State == "paused")

	// When the sidebar is collapsed, leave room on the left for macOS traffic lights + sidebar toggle.
	leftPad := float32(8)
	if !a.showSidebar {
		leftPad = theme.TrafficLightPad
	}

	// Detect duplicate basenames across open tabs (Winc top_bar.rs behavior).
	nameCounts := make(map[string]int, len(a.openOrder))
	for _, abs := range a.openOrder {
		if t, ok := a.tabs[abs]; ok {
			nameCounts[filepath.Base(t.doc.RelPath)]++
		}
	}

	// Index Git status for tab filename tinting (exact Winc top_bar.rs behavior).
	tabGit := make(map[string]string, len(a.gitStatus.Conflicts)+len(a.gitStatus.Staged)+len(a.gitStatus.Unstaged))
	for _, s := range a.gitStatus.Unstaged {
		tabGit[filepath.ToSlash(s.RelPath)] = mapGitStatusToTreeCode(s)
	}
	for _, s := range a.gitStatus.Staged {
		tabGit[filepath.ToSlash(s.RelPath)] = mapGitStatusToTreeCode(s)
	}
	for _, s := range a.gitStatus.Conflicts {
		tabGit[filepath.ToSlash(s.RelPath)] = "C"
	}

	bar := ui.Row(c).Height(theme.TopBarHeight).Padding(0, 8, 0, leftPad).Gap(6).
		AlignItems(ui.Center).DragWindow()
	if a.page == 1 {
		// Subtle separator only in Diff mode where a dedicated diff toolbar sits below.
		bar.BorderWidth(0, 0, 1, 0).BorderColor(p.Border)
	}

	bar.Children(func() {
		// Left: Horizontally scrollable floating pill tabs + Quick Open "+"
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).FillHeight().Gap(3).AlignItems(ui.Center).Children(func() {
			for idx, abs := range a.openOrder {
				t, ok := a.tabs[abs]
				if !ok {
					continue
				}
				active := abs == a.activeAbs
				prevActive := idx > 0 && a.openOrder[idx-1] == a.activeAbs
				if idx > 0 && !active && !prevActive {
					ui.Box(c).Width(1).Height(theme.TabDividerHeight).Background(p.TabDivider)
				}

				relSlash := filepath.ToSlash(t.doc.RelPath)
				base := filepath.Base(relSlash)
				parentDir := ""
				if nameCounts[base] > 1 {
					dir := filepath.ToSlash(filepath.Dir(relSlash))
					if dir != "." && dir != "" {
						parentDir = filepath.Base(dir)
					}
				}

				pill := ui.Row(c.Key("tab:"+abs)).Height(theme.TabHeight).Shrink(0).Padding(0, 6, 0, 9).Gap(5).
					AlignItems(ui.Center).Radius(theme.RadiusTab)
				hovered := pill.Hovered()
				if active {
					pill.Background(p.TabFill).BorderWidth(1).BorderColor(p.TabEdge)
				} else if hovered {
					pill.Background(p.Hover)
				}

				var closed bool
				gitCode := tabGit[relSlash]
				pill.Children(func() {
					theme.DrawFileIcon(c, base, p)
					nameCol := p.TextMuted
					if active {
						nameCol = p.Text
					}
					if gitCode != "" {
						nameCol = a.treeGitColor(p, gitCode, false)
					}
					nameLbl := ui.Text(c, base).FontSize(12).TextColor(nameCol)
					if active {
						nameLbl.Bold()
					}
					if abs == a.provisionalAbs {
						nameLbl.Italic()
					}
					if parentDir != "" {
						ui.Text(c, parentDir).FontSize(10.5).TextColor(p.TextDim)
					}

					// Right slot: modified dot when dirty & unhovered, close × on hover or active
					dirty := t.doc.Buffer.Modified()
					closeBox := ui.Row(c.Key("tab-close:"+abs)).Width(16).Height(16).Center().Radius(4)
					if closeBox.Hovered() {
						closeBox.Background(p.Hover)
					}
					closeBox.Children(func() {
						if dirty && !hovered && !closeBox.Hovered() {
							ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Accent)
						} else if active || hovered || closeBox.Hovered() {
							col := p.TextDim
							if active || hovered {
								col = p.TextMuted
							}
							if closeBox.Hovered() {
								col = p.Text
							}
							theme.DrawIcon(c, theme.IconClose, 9.5, col)
						}
					})
					if closeBox.Clicked() {
						closed = true
					}
				})

				pill.ContextMenu(func(m *ui.Menu) {
					if m.Item("关闭标签").Trailing("⌘W").Chosen() {
						closed = true
					}
					if m.Item("关闭其他标签").Disabled(len(a.openOrder) <= 1).Chosen() {
						a.closeOtherTabs(abs)
					}
					if m.Item("关闭右侧所有标签").Disabled(idx >= len(a.openOrder)-1).Chosen() {
						a.closeTabsToRight(abs)
					}
					if m.Item("关闭左侧所有标签").Disabled(idx <= 0).Chosen() {
						a.closeTabsToLeft(abs)
					}
					if m.Item("关闭未修改的标签").Chosen() {
						a.closeUnmodifiedTabs()
					}
					if m.Item("关闭全部标签").Chosen() {
						a.closeAllTabs()
					}
					m.Separator()
					if m.Item("在文件树中定位").Chosen() {
						a.showSidebar = true
						a.sidebarTab = 0
						a.revealFileInTree(relSlash)
					}
					if m.Item("审阅文件 Diff").Chosen() {
						a.activeAbs = abs
						a.page = 1
						if a.gitStatus.IsRepo {
							a.loadGitDiff(relSlash, false)
						}
					}
					if m.Item("在右侧分屏打开").Trailing("⌘\\").Chosen() {
						a.openInSplit(abs)
					}
					if m.Item("向左移动标签").Trailing("⇧⌘[").Disabled(idx <= 0).Chosen() {
						a.moveTab(abs, -1)
					}
					if m.Item("向右移动标签").Trailing("⇧⌘]").Disabled(idx >= len(a.openOrder)-1).Chosen() {
						a.moveTab(abs, 1)
					}
					m.Separator()
					if m.Item("复制相对路径").Chosen() {
						c.WriteClipboard(relSlash)
						a.statusMsg = "已复制 " + relSlash
					}
					if m.Item("复制绝对路径").Chosen() {
						c.WriteClipboard(abs)
						a.statusMsg = "已复制绝对路径"
					}
					if m.Item("复制文件名").Chosen() {
						c.WriteClipboard(base)
						a.statusMsg = "已复制 " + base
					}
					if m.Item("在访达中显示").Chosen() {
						revealInOSFileManager(abs)
					}
				})

				if closed {
					a.requestCloseTab(abs)
					return
				}
				if pill.Clicked() {
					if a.activeAbs == abs && a.provisionalAbs == abs {
						a.provisionalAbs = ""
					}
					a.activeAbs = abs
					a.recordTabVisit(abs)
					if a.cfg.AutoFollowTree {
						a.revealFileInTree(t.doc.RelPath)
					}
					if a.page == 1 && a.gitStatus.IsRepo {
						a.loadGitDiff(relSlash, false)
					}
				}
			}

			if wincIconBtn(c, p, "tab-new", theme.IconPlus, 24, false, false, "快速打开文件 (⌘P)") {
				a.openQuickOpen()
			}
		})

		// Right: Restrained, airy borderless icon action cluster
		ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
			// Live Passenger Agent Pill appears in the top bar ONLY when active or awaiting approval!
			if a.eng.CurrentAgentTool() != "" || a.eng.PendingPermission() != nil {
				a.agentTopBarPill(c, p)
			}
			// Multi-File AI Edit Review Queue Pill appears whenever any file has unreviewed AI edits!
			if aiFiles := a.eng.AgentEditedFiles(); len(aiFiles) > 0 {
				btn := ui.Row(c.Key("top-ai-queue")).Height(24).Padding(0, 8).Gap(5).AlignItems(ui.Center).
					Radius(theme.RadiusTab).Background(p.AIViolet.Alpha(0.14)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.32))
				if btn.Hovered() {
					btn.Background(p.AIViolet.Alpha(0.22))
				}
				btn.Children(func() {
					theme.DrawIcon(c, theme.IconAI, 11.5, p.AIViolet)
					ui.Textf(c, "AI 改动 (%d)", len(aiFiles)).FontSize(11).Bold().TextColor(p.AIViolet)
				})
				if btn.Clicked() {
					a.aiReviewOpen = true
				}
			}

			// Contextual Delve Debug controls
			if isDebugging {
				if dbg.State == "paused" {
					if wincColoredIconBtn(c, p, "dbg-cont", theme.IconPlay, 24, p.Success, "继续运行") {
						a.controlDebug("continue")
					}
					if wincColoredIconBtn(c, p, "dbg-over", theme.IconStepOvr, 24, p.Warning, "单步跳过 (Step Over)") {
						a.controlDebug("step_over")
					}
					if wincIconBtn(c, p, "dbg-in", theme.IconStepIn, 24, false, false, "步入 (Step In)") {
						a.controlDebug("step_in")
					}
					if wincColoredIconBtn(c, p, "dbg-smart-in", theme.IconSmartStep, 24, p.AIViolet, "智能步入 (⇧F7)") {
						a.triggerSmartStepInto()
					}
				}
				if wincColoredIconBtn(c, p, "dbg-stop", theme.IconStop, 24, p.Error, "停止调试") {
					a.controlDebug("stop")
				}
				wincSep(c, p)
			} else if tab != nil && filepath.Ext(tab.doc.RelPath) == ".go" {
				rc := a.activeRunConfig()
				cfgLabel := "运行配置"
				if rc != nil && rc.Name != "" {
					cfgLabel = rc.Name
				}
				cfgBtn := ui.Row(c.Key("top-run-cfg")).Height(24).Padding(0, 7).Gap(4).AlignItems(ui.Center).
					Radius(theme.RadiusRow).Cursor(ui.CursorPointer)
				if a.runConfigOpen {
					cfgBtn.Background(p.CurrentFile)
				} else if cfgBtn.Hovered() {
					cfgBtn.Background(p.Hover)
				}
				cfgBtn.Children(func() {
					ui.Text(c, cfgLabel).FontSize(11).TextColor(p.TextMuted).MaxWidth(116).SingleLine().Ellipsis("…")
					theme.DrawIcon(c, theme.IconChevD, 8, p.TextDim)
				})
				if cfgBtn.Clicked() {
					a.openRunConfigModal(nil)
				}

				if rc != nil {
					if wincColoredIconBtn(c, p, "run-cfg-go", theme.IconPlay, 24, p.Success, "运行配置: "+rc.Name) {
						a.runConfigInTerminal(*rc)
					}
					if wincColoredIconBtn(c, p, "dbg-cfg-go", theme.IconDebug, 24, p.Accent, "调试配置: "+rc.Name) {
						a.debugRunConfig(*rc)
					}
				} else if isPackageMainFile(tab) {
					if wincColoredIconBtn(c, p, "run-main", theme.IconPlay, 24, p.Success, "在终端运行当前 main 程序 (go run)") {
						pkg := "."
						if dir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(tab.doc.RelPath))); dir != "." && dir != "" {
							pkg = "./" + dir
						}
						a.runMainInTerminal(pkg)
					}
					if wincColoredIconBtn(c, p, "dbg-main", theme.IconDebug, 24, p.Accent, "使用 Delve 调试当前 main 程序") {
						a.launchDebugCurrentPkg("debug")
					}
				} else {
					if wincColoredIconBtn(c, p, "dbg-start", theme.IconPlay, 24, p.Success, "启动 Delve 调试当前包测试") {
						a.launchDebugCurrentPkg("test")
					}
				}
			}

			prevPage := a.page
			wincModeSeg(c, p, "ed-mode-seg", &a.page, "代码", "差异")
			if a.page == 1 && prevPage == 0 && tab != nil && a.gitStatus.IsRepo {
				a.loadGitDiff(filepath.ToSlash(tab.doc.RelPath), false)
			}

			if wincIconBtn(c, p, "btn-split", theme.IconDockR, 24, a.splitOpen, false, "左右分屏编辑器 (⌘\\)") {
				a.toggleSplitPane()
			}
			if wincIconBtn(c, p, "btn-quick", theme.IconSearch, 24, a.searchDialogOpen, false, "悬浮全局搜索 (⌘⇧F)") {
				a.openSearchDialog("")
			}
			if wincIconBtn(c, p, "btn-cmd", theme.IconCommand, 24, a.cmdPaletteOpen, false, "命令面板 (⇧⌘P)") {
				a.openCommandPalette()
			}
			if wincIconBtn(c, p, "btn-panel", theme.IconPanel, 24, a.showBottom, false, "切换底部面板 (⌘J)") {
				a.showBottom = !a.showBottom
			}
			if wincIconBtn(c, p, "btn-settings", theme.IconGear, 24, a.settingsOpen, false, "设置与快捷键 (⌘,)") {
				a.openSettings("general")
			}
		})
	})
}

func (a *App) moveTab(absPath string, delta int) {
	idx := -1
	for i, p := range a.openOrder {
		if p == absPath {
			idx = i
			break
		}
	}
	target := idx + delta
	if idx < 0 || target < 0 || target >= len(a.openOrder) {
		return
	}
	a.openOrder[idx], a.openOrder[target] = a.openOrder[target], a.openOrder[idx]
}

func (a *App) closeOtherTabs(keepAbs string) {
	if _, ok := a.tabs[keepAbs]; !ok {
		return
	}
	a.openOrder = []string{keepAbs}
	a.activeAbs = keepAbs
	a.tabMRU = []string{keepAbs}
}

func (a *App) closeTabsToRight(anchorAbs string) {
	for i, p := range a.openOrder {
		if p == anchorAbs {
			a.openOrder = a.openOrder[:i+1]
			if !containsString(a.openOrder, a.activeAbs) {
				a.activeAbs = anchorAbs
			}
			return
		}
	}
}

func (a *App) closeTabsToLeft(anchorAbs string) {
	for i, p := range a.openOrder {
		if p == anchorAbs {
			a.openOrder = append([]string(nil), a.openOrder[i:]...)
			if !containsString(a.openOrder, a.activeAbs) {
				a.activeAbs = anchorAbs
			}
			return
		}
	}
}

func (a *App) closeAllTabs() {
	a.openOrder = nil
	a.tabMRU = nil
	a.activeAbs = ""
}

func (a *App) closeUnmodifiedTabs() {
	var keep []string
	for _, p := range a.openOrder {
		if t, ok := a.tabs[p]; ok && t.doc.Buffer.Modified() {
			keep = append(keep, p)
		}
	}
	a.openOrder = keep
	if !containsString(a.openOrder, a.activeAbs) {
		if len(a.openOrder) > 0 {
			a.activeAbs = a.openOrder[len(a.openOrder)-1]
		} else {
			a.activeAbs = ""
		}
	}
}

// requestCloseTab closes absPath immediately if unmodified, or prompts with a
// Winc-style unsaved changes confirmation modal when the buffer is dirty.
func (a *App) requestCloseTab(absPath string) {
	t, ok := a.tabs[absPath]
	if ok && t.doc != nil && t.doc.Buffer.Modified() {
		a.dirtyCloseAbs = absPath
		a.dirtyCloseOpen = true
		return
	}
	a.closeTab(absPath)
}

func (a *App) dirtyCloseModal(c *ui.Context, p theme.Palette) {
	if !a.dirtyCloseOpen {
		return
	}
	t := a.tabs[a.dirtyCloseAbs]
	name := filepath.Base(a.dirtyCloseAbs)
	if t != nil && t.doc != nil {
		name = t.doc.RelPath
	}
	wincFloatingCard(c, p, &a.dirtyCloseOpen, 420, func() {
		ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Children(func() {
			ui.Text(c, "保存对文件的修改？").FontSize(13.5).Bold().TextColor(p.Text)
			ui.Textf(c, "%s 有尚未保存的改动，关闭前要保存吗？", name).FontSize(12).TextColor(p.TextMuted)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if wincDangerBtn(c, p, "dirty-discard", "放弃修改") {
					abs := a.dirtyCloseAbs
					a.dirtyCloseOpen = false
					a.dirtyCloseAbs = ""
					if t != nil && t.doc != nil {
						t.doc.Buffer.EditRemote(editor.Edit{Start: 0, End: t.doc.Buffer.Len(), Text: t.doc.Original.String()})
						t.doc.Buffer.MarkSaved()
					}
					a.closeTab(abs)
				}
				ui.Box(c).Grow(1)
				if wincPillBtn(c, p, "dirty-cancel", "取消", false) {
					a.dirtyCloseOpen = false
					a.dirtyCloseAbs = ""
				}
				if wincPillBtn(c, p, "dirty-save", "保存并关闭", true) {
					abs := a.dirtyCloseAbs
					a.dirtyCloseOpen = false
					a.dirtyCloseAbs = ""
					if err := a.eng.SaveFile(context.Background(), abs); err == nil {
						a.refreshFiles()
					}
					a.closeTab(abs)
				}
			})
		})
	})
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// tabSwitcherModal renders Winc's centered ⌃Tab recent tab switcher card.
func (a *App) tabSwitcherModal(c *ui.Context, p theme.Palette) {
	if !a.tabSwitcherOpen || len(a.openOrder) == 0 {
		return
	}
	order := a.recentTabOrder()
	if a.tabSwitchIdx >= len(order) {
		a.tabSwitchIdx = 0
	}

	wincFloatingCard(c, p, &a.tabSwitcherOpen, 440, func() {
		ui.Column(c).FillWidth().Padding(8).Gap(3).Children(func() {
			ui.Row(c).Padding(2, 8, 6, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "最近访问标签 (⌃Tab)").FontSize(11).Bold().TextColor(p.TextDim).Grow(1)
				ui.Text(c, "Enter 切换 · Esc 关闭").FontSize(10.5).TextColor(p.TextDim)
			})

			if c.Shortcut(0, ui.KeyDown) && len(order) > 0 {
				a.tabSwitchIdx = (a.tabSwitchIdx + 1) % len(order)
			}
			if c.Shortcut(0, ui.KeyUp) && len(order) > 0 {
				a.tabSwitchIdx = (a.tabSwitchIdx - 1 + len(order)) % len(order)
			}
			if c.Shortcut(0, ui.KeyEnter) && a.tabSwitchIdx < len(order) {
				a.activeAbs = order[a.tabSwitchIdx]
				a.recordTabVisit(a.activeAbs)
				if t, ok := a.tabs[a.activeAbs]; ok && a.cfg.AutoFollowTree {
					a.revealFileInTree(t.doc.RelPath)
				}
				a.tabSwitcherOpen = false
				return
			}

			for i, abs := range order {
				t, ok := a.tabs[abs]
				if !ok {
					continue
				}
				base := filepath.Base(t.doc.RelPath)
				dir := filepath.ToSlash(filepath.Dir(t.doc.RelPath))
				row := ui.Row(c.Key("tsw:"+abs)).Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
				if i == a.tabSwitchIdx {
					row.Background(p.AccentFill)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					fg := p.Text
					sub := p.TextMuted
					if i == a.tabSwitchIdx {
						fg = p.OnAccent
						sub = p.OnAccent.Alpha(0.8)
					}
					theme.DrawFileIcon(c, base, p)
					ui.Text(c, base).FontSize(12).Bold().TextColor(fg)
					ui.Text(c, dir).FontSize(11).TextColor(sub).Grow(1)
				})
				if row.Clicked() {
					a.activeAbs = abs
					a.recordTabVisit(abs)
					if a.cfg.AutoFollowTree {
						a.revealFileInTree(t.doc.RelPath)
					}
					a.tabSwitcherOpen = false
				}
			}
		})
	})
}

func (a *App) recordTabVisit(abs string) {
	out := make([]string, 0, len(a.tabMRU)+1)
	out = append(out, abs)
	for _, x := range a.tabMRU {
		if x != abs {
			out = append(out, x)
		}
	}
	a.tabMRU = out

	rec := make([]string, 0, len(a.recentFiles)+1)
	rec = append(rec, abs)
	for _, x := range a.recentFiles {
		if x != abs && len(rec) < 30 {
			rec = append(rec, x)
		}
	}
	a.recentFiles = rec
}

func (a *App) recentTabOrder() []string {
	seen := make(map[string]bool, len(a.openOrder))
	out := make([]string, 0, len(a.openOrder))
	for _, abs := range a.tabMRU {
		if _, ok := a.tabs[abs]; ok && !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	for _, abs := range a.openOrder {
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	return out
}

func fileIconColor(name string, p theme.Palette) ui.Color {
	if len(name) > 8 && name[len(name)-8:] == "_test.go" {
		return p.GitAdd
	}
	switch filepath.Ext(name) {
	case ".go":
		return p.SynFunc
	case ".mod", ".sum":
		return p.Warning
	case ".json", ".yaml", ".yml", ".toml":
		return p.AIViolet
	default:
		return p.TextMuted
	}
}
