package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/theme"
)

// --- LSP Symbol Rename (⇧F6 / F2) ---

func (a *App) openRenameSymbol(doc *engine.Document, offset int) {
	if doc == nil {
		return
	}
	a.renameOpen = true
	a.renameDoc = doc
	a.renameOffset = offset
	a.renameLoading = true
	a.renameErr = ""
	a.renameOldName = ""
	a.renameNewName = ""

	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		name, err := a.eng.PrepareRenameAtOffset(ctx, doc, offset)
		a.renameLoading = false
		if err != nil {
			a.renameErr = err.Error()
		} else {
			a.renameOldName = name
			a.renameNewName = name
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		name, err := a.eng.PrepareRenameAtOffset(ctx, doc, offset)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			a.renameLoading = false
			if err != nil {
				a.renameErr = err.Error()
				return
			}
			a.renameOldName = name
			a.renameNewName = name
		})
	}()
}

func (a *App) commitRenameSymbol() {
	if a.renameDoc == nil {
		a.renameOpen = false
		return
	}
	newName := strings.TrimSpace(a.renameNewName)
	if newName == "" {
		a.renameErr = "请输入新的符号名称"
		return
	}
	if newName == a.renameOldName {
		a.renameOpen = false
		return
	}

	doc := a.renameDoc
	offset := a.renameOffset
	oldName := a.renameOldName
	a.renameLoading = true
	a.renameErr = ""

	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		files, err := a.eng.RenameAtOffset(ctx, doc, offset, newName)
		a.renameLoading = false
		if err != nil {
			a.renameErr = err.Error()
			return
		}
		a.renameOpen = false
		a.refreshFiles()
		a.refreshGit()
		a.statusMsg = fmt.Sprintf("已将 %s 重命名为 %s（更新 %d 个文件）", oldName, newName, len(files))
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		files, err := a.eng.RenameAtOffset(ctx, doc, offset, newName)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			a.renameLoading = false
			if err != nil {
				a.renameErr = err.Error()
				return
			}
			a.renameOpen = false
			a.refreshFiles()
			a.refreshGit()
			a.statusMsg = fmt.Sprintf("已将 %s 重命名为 %s（更新 %d 个文件）", oldName, newName, len(files))
		})
	}()
}

func (a *App) renameModal(c *ui.Context, p theme.Palette) {
	if !a.renameOpen {
		return
	}
	wincFloatingCard(c, p, &a.renameOpen, 440, func() {
		var submitted bool
		ui.Column(c).FillWidth().Padding(12, 14).Gap(10).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				theme.DrawIcon(c, theme.IconCode, 13.5, p.Accent)
				title := "跨文件重命名符号"
				if a.renameOldName != "" {
					title = fmt.Sprintf("重命名 %s", a.renameOldName)
				}
				ui.Text(c, title).FontSize(12.5).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, "gopls").FontSize(10.5).TextColor(p.TextDim)
			})

			if a.renameLoading && a.renameNewName == "" {
				ui.Text(c, "正在向 gopls 查询符号信息...").FontSize(11.5).TextColor(p.TextMuted)
			} else {
				inp := ui.TextInput(c, &a.renameNewName).FillWidth().AutoFocus().Placeholder("输入新符号名...")
				if inp.Submitted() {
					submitted = true
				}
			}

			if a.renameErr != "" {
				ui.Text(c, "⚠ "+a.renameErr).FontSize(11).TextColor(p.Error)
			}

			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Enter 应用 · Esc 取消").FontSize(10.5).TextColor(p.TextDim).Grow(1)
				if wincPillBtn(c, p, "ren-cancel", "取消", false) {
					a.renameOpen = false
				}
				if wincPillBtn(c, p, "ren-ok", "重命名", true) && !a.renameLoading {
					submitted = true
				}
			})
		})
		if submitted && !a.renameLoading {
			a.commitRenameSymbol()
		}
	})
}

// --- LSP Quick Fix & Auto-Import (⌥Enter / ⌘.) ---

func (a *App) openQuickFix(doc *engine.Document, offset int) {
	a.openQuickFixRange(doc, offset, offset)
}

func (a *App) openQuickFixRange(doc *engine.Document, startOffset, endOffset int) {
	if doc == nil {
		return
	}
	a.quickFixOpen = true
	a.quickFixLoading = true
	a.quickFixErr = ""
	a.quickFixItems = nil
	a.quickFixSelIdx = 0

	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		items, err := a.eng.CodeActionsForRange(ctx, doc, startOffset, endOffset)
		a.quickFixLoading = false
		if err != nil {
			a.quickFixErr = err.Error()
		} else {
			a.quickFixItems = items
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		items, err := a.eng.CodeActionsForRange(ctx, doc, startOffset, endOffset)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			a.quickFixLoading = false
			if err != nil {
				a.quickFixErr = err.Error()
				return
			}
			a.quickFixItems = items
			a.quickFixSelIdx = 0
		})
	}()
}

func (a *App) applyQuickFixItem(act engine.CodeActionInfo) {
	a.quickFixOpen = false
	a.statusMsg = "正在应用: " + act.Title
	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := a.eng.ApplyCodeAction(ctx, act); err != nil {
			a.statusMsg = "修复失败: " + err.Error()
		} else {
			a.statusMsg = "已应用: " + act.Title
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := a.eng.ApplyCodeAction(ctx, act)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "修复失败: " + err.Error()
			} else {
				a.refreshFiles()
				a.refreshGit()
				a.statusMsg = "已应用: " + act.Title
			}
		})
	}()
}

func (a *App) quickFixModal(c *ui.Context, p theme.Palette) {
	if !a.quickFixOpen {
		return
	}
	if len(a.quickFixItems) > 0 {
		if a.quickFixSelIdx >= len(a.quickFixItems) {
			a.quickFixSelIdx = 0
		} else if a.quickFixSelIdx < 0 {
			a.quickFixSelIdx = len(a.quickFixItems) - 1
		}
	}

	wincFloatingCard(c, p, &a.quickFixOpen, 480, func() {
		ui.Column(c).FillWidth().MaxHeight(340).Children(func() {
			ui.Row(c).Height(34).Padding(0, 12).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconAI, 13, p.Warning)
				ui.Text(c, "快速修复与自动导包 (Quick Fix)").FontSize(12).Bold().TextColor(p.Text).Grow(1)
				ui.Text(c, "Enter 应用 · Esc").FontSize(10).TextColor(p.TextDim)
			})

			if len(a.quickFixItems) > 0 {
				if c.Shortcut(0, ui.KeyDown) {
					a.quickFixSelIdx = (a.quickFixSelIdx + 1) % len(a.quickFixItems)
				}
				if c.Shortcut(0, ui.KeyUp) {
					a.quickFixSelIdx = (a.quickFixSelIdx - 1 + len(a.quickFixItems)) % len(a.quickFixItems)
				}
				if c.Shortcut(0, ui.KeyEnter) {
					a.applyQuickFixItem(a.quickFixItems[a.quickFixSelIdx])
					return
				}
			}

			ui.Scroll(c).Grow(1).FillWidth().MaxHeight(300).Children(func() {
				ui.Column(c).Padding(6).Gap(2).Children(func() {
					if a.quickFixLoading {
						ui.Text(c, "正在向 gopls 查询可用修复...").FontSize(12).TextColor(p.TextMuted).Padding(10)
						return
					}
					if a.quickFixErr != "" {
						ui.Text(c, "⚠ "+a.quickFixErr).FontSize(11.5).TextColor(p.Error).Padding(10)
						return
					}
					if len(a.quickFixItems) == 0 {
						ui.Text(c, "当前位置暂无可用的快速修复或导包建议").FontSize(12).TextColor(p.TextMuted).Padding(10)
						return
					}
					for i, act := range a.quickFixItems {
						idx := i
						item := act
						sel := idx == a.quickFixSelIdx
						row := ui.Row(c.Key(fmt.Sprintf("qf-%d-%s", idx, item.Title))).
							Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if sel {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							tag := "修复"
							tagCol := p.Warning
							if strings.Contains(item.Kind, "organizeImports") {
								tag = "导包"
								tagCol = p.Success
							} else if strings.HasPrefix(item.Kind, "refactor") {
								tag = "重构"
								tagCol = p.Accent
							}
							ui.Row(c).Height(18).Padding(0, 6).Center().Radius(4).
								Background(tagCol.Alpha(0.16)).Children(func() {
								ui.Text(c, tag).FontSize(9.5).Bold().TextColor(tagCol)
							})
							lbl := ui.Text(c, item.Title).FontSize(12).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if sel {
								lbl.Bold().TextColor(p.Text)
							} else {
								lbl.TextColor(p.TextMuted)
							}
						})
						if row.Clicked() {
							a.applyQuickFixItem(item)
						}
					}
				})
			})
		})
	})
}

// --- Winc Project Switcher & Native Folder Picker ---

func (a *App) openProjectPicker() {
	a.projectPickerOpen = true
}

func (a *App) pickFolderAndSwitch() {
	a.projectPickerOpen = false
	if a.win == nil {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       "打开项目文件夹",
			ButtonLabel: "打开",
			Directory:   true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		target := filepath.Clean(paths[0])
		a.win.Update(func() {
			a.switchWorkspace(target)
		})
	}()
}

func (a *App) pickFolderAndOpenNewWindow() {
	a.projectPickerOpen = false
	if a.win == nil {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       "在新窗口中打开项目文件夹",
			ButtonLabel: "新窗口打开",
			Directory:   true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		target := filepath.Clean(paths[0])
		a.win.Update(func() {
			a.openWorkspaceInNewWindow(target)
		})
	}()
}

func (a *App) openWorkspaceInNewWindow(dir string) {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" {
		return
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		a.statusMsg = "无法打开目录: " + dir
		return
	}
	a.projectPickerOpen = false
	config.RecordRecentWorkspace(&a.cfg, dir)
	a.persistSettings()
	if a.onOpenNewWindow != nil {
		a.onOpenNewWindow(dir)
		a.statusMsg = "已在新窗口打开项目: " + filepath.Base(dir)
		return
	}
	// Fallback when running standalone/headless without multi-window launcher
	a.switchWorkspace(dir)
}

// switchWorkspace hot-switches the live window to a new project directory:
// stops old gopls/watcher/terminals, creates a new Engine, rebinds IPC socket,
// refreshes file tree & Git, and persists the project into RecentWorkspaces.
func (a *App) switchWorkspace(dir string) {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" {
		return
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		a.statusMsg = "无法打开目录: " + dir
		return
	}
	if dir == filepath.Clean(a.eng.RootDir()) {
		a.projectPickerOpen = false
		return
	}

	newEng, err := engine.New(dir, "gui")
	if err != nil {
		a.statusMsg = "切换项目失败: " + err.Error()
		return
	}

	oldEng := a.eng
	a.closeAllTerminals()

	a.eng = newEng
	newEng.SetGUIAttached(true)
	newEng.SetMCPPolicy(a.cfg.MCPMode, false)
	a.bindEngineHooks(newEng)

	// Reset workspace UI state cleanly
	a.tabs = make(map[string]*editorTab)
	a.openOrder = nil
	a.tabMRU = nil
	a.activeAbs = ""
	a.expandedDirs = make(map[string]bool)
	a.treeSelectedDir = ""
	a.treeSelected = make(map[string]bool)
	a.treeAnchorRel = ""
	a.treeFocusedRel = ""
	a.pendingTreeReveal = ""
	a.pendingTreeFocusScroll = ""
	a.treeDeleteConfirm = false
	a.treeDeleteTargets = nil
	a.treeFilter = ""
	a.treeEditMode = ""
	a.navBack = nil
	a.navForward = nil
	a.navChoices = nil
	a.searchResults = nil
	a.usagesItems = nil
	a.findBarOpen = false
	a.renameOpen = false
	a.quickFixOpen = false
	a.projectPickerOpen = false
	a.page = 0

	a.gitRepo = git.NewRepo(dir)
	a.gitDiffResult = nil
	a.gitBlameByFile = make(map[string][]git.BlameLine)
	a.gitBlameLoading = make(map[string]bool)

	config.RecordRecentWorkspace(&a.cfg, dir)
	a.persistSettings()

	a.refreshFiles()
	a.refreshGit()
	if initial := pickInitialFile(a.files); initial != "" {
		a.openFileTab(initial)
	}

	if a.win != nil {
		a.win.SetTitle(fmt.Sprintf("Gode — %s", filepath.Base(dir)))
	}
	if a.onWorkspaceSwitch != nil {
		a.onWorkspaceSwitch(newEng)
	}

	// Configure multi-language LSPs (lazy on-demand start!) & FS watcher for the new
	// workspace asynchronously; close old engine cleanly and release unused OS pages.
	lspConfigs := a.cfg.BuildLSPConfigs()
	newEng.ConfigureLSPs(lspConfigs)
	a.applyFormatterConfig(newEng)
	newEng.SetAutoStartLSP(true)
	if activeTab := a.currentTab(); activeTab != nil && activeTab.doc != nil && !activeTab.doc.LargeFile && !activeTab.doc.BinaryFile {
		newEng.EnsureLSPForDoc(activeTab.doc)
	}
	go func() {
		if oldEng != nil {
			_ = oldEng.Close()
			debug.FreeOSMemory()
		}
		newEng.StartWatcher(1200 * time.Millisecond)
	}()

	a.statusMsg = "已切换项目: " + filepath.Base(dir)
}

func (a *App) projectPickerModal(c *ui.Context, p theme.Palette) {
	if !a.projectPickerOpen {
		return
	}
	curRoot := filepath.Clean(a.eng.RootDir())
	recents := a.cfg.RecentWorkspaces
	if len(recents) == 0 {
		recents = []string{curRoot}
	}

	wincFloatingCard(c, p, &a.projectPickerOpen, 460, func() {
		ui.Column(c).FillWidth().MaxHeight(440).Children(func() {
			// Header
			ui.Row(c).Height(42).Padding(0, 12).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, "项目与多窗口工作区").FontSize(12).Bold().TextColor(p.Text).Grow(1)
				if wincPillBtn(c, p, "proj-new-win", "新窗口打开...", false) {
					a.pickFolderAndOpenNewWindow()
				}
				if wincPillBtn(c, p, "proj-open-dir", "打开目录...", true) {
					a.pickFolderAndSwitch()
				}
			})

			// Recent Workspaces List
			ui.Scroll(c).Grow(1).FillWidth().MaxHeight(260).Children(func() {
				ui.Column(c).Padding(6).Gap(2).Children(func() {
					badgeBg := ui.Hex("#B8C1D1")
					badgeFg := ui.Hex("#181A1E")
					if !p.Dark {
						badgeBg = ui.Hex("#D5DBE7")
						badgeFg = ui.Hex("#1F2329")
					}
					for _, dir := range recents {
						target := filepath.Clean(dir)
						name := filepath.Base(target)
						active := target == curRoot
						row := ui.Row(c.Key("recproj:"+target)).Height(36).Padding(0, 10).Gap(10).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Transition(theme.HoverTransition())
						hovered := row.Hovered()
						if active {
							row.Background(p.CurrentFile)
						} else if hovered {
							row.Background(p.Hover)
						}
						var openedNewWin bool
						row.Children(func() {
							ui.Row(c).Width(22).Height(22).Center().Radius(5).Background(badgeBg).Children(func() {
								ui.Text(c, projectMonogram(name)).FontSize(9.5).Bold().TextColor(badgeFg)
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								lbl := ui.Text(c, name).FontSize(12).SingleLine().Ellipsis("…")
								if active {
									lbl.Bold().TextColor(p.Text)
								} else {
									lbl.TextColor(p.Text)
								}
								ui.Text(c, target).FontSize(10).TextColor(p.TextDim).SingleLine().Ellipsis("…")
							})
							if hovered {
								if wincIconBtn(c, p, "recproj-nw:"+target, theme.IconOpenExternal, 22, false, false, "在新窗口中打开此项目") {
									openedNewWin = true
									a.openWorkspaceInNewWindow(target)
								}
							} else if active {
								ui.Text(c, "✓ 当前").FontSize(10.5).Bold().TextColor(p.Accent)
							}
						})
						row.ContextMenu(func(m *ui.Menu) {
							if m.Item("在当前窗口打开").Disabled(active).Chosen() {
								a.switchWorkspace(target)
							}
							if m.Item("在新窗口中打开").Chosen() {
								a.openWorkspaceInNewWindow(target)
							}
							m.Separator()
							if m.Item("在访达中显示").Chosen() {
								revealInOSFileManager(target)
							}
							if m.Item("复制路径").Chosen() {
								c.WriteClipboard(target)
								a.statusMsg = "已复制 " + target
							}
						})
						if row.Clicked() && !openedNewWin {
							if active {
								a.projectPickerOpen = false
							} else {
								a.switchWorkspace(target)
							}
						}
					}
				})
			})

			// Workspace Quick Controls Footer
			ui.Column(c).FillWidth().Padding(6).Gap(2).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				quickItem := func(key, label, right string, fn func()) {
					r := ui.Row(c.Key(key)).Height(28).Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
					if r.Hovered() {
						r.Background(p.Hover)
					}
					r.Children(func() {
						ui.Text(c, label).FontSize(11.5).TextColor(p.TextMuted).Grow(1)
						if right != "" {
							ui.Text(c, right).FontSize(10.5).TextColor(p.TextDim)
						}
					})
					if r.Clicked() {
						a.projectPickerOpen = false
						fn()
					}
				}
				followRight := "已关闭"
				if a.cfg.AutoFollowTree {
					followRight = "已开启"
				}
				quickItem("pp-autofollow", "切换文件树自动跟随当前文件", followRight, func() {
					a.cfg.AutoFollowTree = !a.cfg.AutoFollowTree
					a.persistSettings()
				})
				filterRight := "隐藏"
				if a.treeFilterOpen {
					filterRight = "显示中"
				}
				quickItem("pp-filter", "切换侧栏文件名过滤条", filterRight, func() {
					a.treeFilterOpen = !a.treeFilterOpen
					if !a.treeFilterOpen {
						a.treeFilter = ""
					}
				})
				quickItem("pp-copy-path", "复制当前工作区路径", "", func() {
					c.WriteClipboard(curRoot)
					a.statusMsg = "已复制工作区路径"
				})
				quickItem("pp-reveal", "在访达中显示当前工作区", "", func() {
					revealInOSFileManager(curRoot)
				})
			})
		})
	})
}
