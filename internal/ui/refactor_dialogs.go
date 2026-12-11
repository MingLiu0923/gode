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

	"gode/internal/ai"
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
		ctx, cancel := context.WithTimeout(context.Background(), lspPrepareTimeout)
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
		ctx, cancel := context.WithTimeout(context.Background(), lspPrepareTimeout)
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
		ctx, cancel := context.WithTimeout(context.Background(), lspRefactorTimeout)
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
		ctx, cancel := context.WithTimeout(context.Background(), lspRefactorTimeout)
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
		ctx, cancel := context.WithTimeout(context.Background(), lspPrepareTimeout)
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
		ctx, cancel := context.WithTimeout(context.Background(), lspPrepareTimeout)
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
		ctx, cancel := context.WithTimeout(context.Background(), lspRefactorTimeout)
		defer cancel()
		if _, err := a.eng.ApplyCodeAction(ctx, act); err != nil {
			a.statusMsg = "修复失败: " + err.Error()
		} else {
			a.statusMsg = "已应用: " + act.Title
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), lspRefactorTimeout)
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
						ui.Text(c, "当前位置暂无 gopls 内置修复建议").FontSize(11.5).TextColor(p.TextMuted).Padding(8, 10, 4, 10)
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
					// Gode-native AI Quick Fix entry (Reviewer: ⌥↵ / ⌘. on gopls diagnostics -> AI Fix!)
					if tab := a.currentTab(); tab != nil && tab.doc != nil {
						curLine1 := tab.editor.CursorPos().Line + 1
						var lineDiags []engine.DiagnosticInfo
						if allDiags, err := a.eng.Diagnostics(context.Background(), tab.doc.AbsPath); err == nil {
							for _, d := range allDiags {
								if d.Line == curLine1 {
									lineDiags = append(lineDiags, d)
								}
							}
						}
						aiTitle := a.tr("使用 AI 修复当前位置代码", "Fix at Cursor with AI")
						if len(lineDiags) > 0 {
							aiTitle = fmt.Sprintf(a.tr("使用 AI 修复诊断：%s", "Fix Diagnostic with AI: %s"), lineDiags[0].Message)
						}
						aiRow := ui.Row(c.Key("qf-ai-fix")).Height(30).Padding(0, 10).Gap(8).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Background(p.AIViolet.Alpha(0.10)).Cursor(ui.CursorPointer)
						if aiRow.Hovered() {
							aiRow.Background(p.AIViolet.Alpha(0.20))
						}
						aiRow.Children(func() {
							ui.Row(c).Height(18).Padding(0, 6).Center().Radius(4).Background(p.AIViolet.Alpha(0.20)).Children(func() {
								theme.DrawIcon(c, theme.IconAI, 10, p.AIViolet)
							})
							ui.Text(c, aiTitle).FontSize(12).Bold().TextColor(p.AIViolet).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						})
						if aiRow.Clicked() {
							a.quickFixOpen = false
							var snippet strings.Builder
							fmt.Fprintf(&snippet, "%s:%d\n%s\n", tab.doc.RelPath, curLine1, tab.doc.Buffer.Line(curLine1-1))
							for _, d := range lineDiags {
								fmt.Fprintf(&snippet, "Diagnostic [%s]: %s\n", d.Severity, d.Message)
							}
							prompt := fmt.Sprintf(a.tr("请修复 %s 第 %d 行的编译诊断/问题，并确保通过类型检查。", "Fix the diagnostic at %s:%d and verify compilation."), tab.doc.RelPath, curLine1)
							a.openAIWithPrompt(prompt, []ai.ContextAttachment{{
								Kind:      "diagnostics",
								Label:     fmt.Sprintf("%s:L%d", tab.doc.RelPath, curLine1),
								Path:      tab.doc.RelPath,
								StartLine: curLine1,
								EndLine:   curLine1,
								Content:   snippet.String(),
							}}, false)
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
	win := a.win
	if win == nil {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "打开项目文件夹",
			ButtonLabel: "打开",
			Directory:   true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		target := filepath.Clean(paths[0])
		a.postUI(func() {
			a.switchWorkspace(target)
		})
	}()
}

func (a *App) pickFolderAndAddToWorkspace() {
	a.projectPickerOpen = false
	win := a.win
	if win == nil {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       a.tr("添加文件夹到当前工作区", "Add Folder to Workspace"),
			ButtonLabel: a.tr("添加", "Add"),
			Directory:   true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		target := filepath.Clean(paths[0])
		a.postUI(func() {
			a.addFolderToWorkspace(target)
		})
	}()
}

func (a *App) updateWindowWorkspaceTitle() {
	if a.win == nil || a.eng == nil {
		return
	}
	roots := a.eng.WorkspaceRoots()
	base := filepath.Base(a.eng.RootDir())
	if len(roots) > 1 {
		a.win.SetTitle(fmt.Sprintf("Gode — %s (+%d)", base, len(roots)-1))
	} else {
		a.win.SetTitle(fmt.Sprintf("Gode — %s", base))
	}
}

// addFolderToWorkspace attaches an additional project folder to the current
// multi-root workspace without opening a separate window.
func (a *App) addFolderToWorkspace(dir string) {
	if a.eng == nil {
		return
	}
	wasMulti := a.eng.IsMultiRoot()
	primaryAlias := ""
	if roots := a.eng.WorkspaceRoots(); len(roots) > 0 {
		primaryAlias = roots[0].Name
	}

	root, added, err := a.eng.AddWorkspaceRoot(dir)
	if err != nil {
		a.statusMsg = a.tr("添加文件夹失败: ", "Add folder failed: ") + err.Error()
		a.notifyToast(a.tr("添加文件夹失败", "Add Folder Failed"), err.Error(), "error")
		return
	}
	a.projectPickerOpen = false
	if !added {
		a.expandedDirs[root.Name] = true
		a.statusMsg = fmt.Sprintf(a.tr("目录已在工作区中: %s", "Folder already in workspace: %s"), root.Name)
		a.notifyToast(a.tr("目录已在工作区中", "Already in Workspace"), root.Name, "info")
		return
	}

	// Preserve currently expanded folders inside the primary root when transitioning 1 -> 2 roots.
	if !wasMulti && primaryAlias != "" {
		remapped := make(map[string]bool, len(a.expandedDirs)+2)
		for k, v := range a.expandedDirs {
			if !v || k == "" {
				continue
			}
			remapped[primaryAlias+"/"+k] = true
		}
		remapped[primaryAlias] = true
		a.expandedDirs = remapped
	}
	a.expandedDirs[root.Name] = true
	a.clearTreeSelection()
	a.showSidebar = true
	a.sidebarTab = 0

	config.RecordRecentWorkspace(&a.cfg, root.Dir)
	a.persistSettings()
	a.saveSession()
	a.updateWindowWorkspaceTitle()

	invalidateTreeModTimeCache()
	a.refreshFiles()
	a.refreshGit()
	a.statusMsg = fmt.Sprintf(a.tr("已添加目录到工作区: %s", "Added folder to workspace: %s"), root.Name)
	a.notifyToast(a.tr("已添加到工作区", "Folder Added to Workspace"), root.Name, "success")
}

// removeFolderFromWorkspace detaches a secondary folder from the current workspace,
// closing any tabs belonging to it and keeping disk files untouched.
func (a *App) removeFolderFromWorkspace(dir string) {
	if a.eng == nil {
		return
	}
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" {
		return
	}
	removedName := filepath.Base(cleanDir)
	for _, r := range a.eng.WorkspaceRoots() {
		if filepath.Clean(r.Dir) == cleanDir {
			removedName = r.Name
			break
		}
	}
	primaryAlias := ""
	if roots := a.eng.WorkspaceRoots(); len(roots) > 0 {
		primaryAlias = roots[0].Name
	}

	if err := a.eng.RemoveWorkspaceRoot(cleanDir); err != nil {
		a.statusMsg = a.tr("移除目录失败: ", "Remove folder failed: ") + err.Error()
		a.notifyToast(a.tr("移除目录失败", "Remove Folder Failed"), err.Error(), "warning")
		return
	}

	// Close any open primary/split tabs rooted under the removed directory.
	prefix := cleanDir + string(filepath.Separator)
	var toClose []string
	for abs := range a.tabs {
		if abs == cleanDir || strings.HasPrefix(abs, prefix) {
			toClose = append(toClose, abs)
		}
	}
	for _, abs := range toClose {
		a.closeTab(abs)
		delete(a.tabs, abs)
	}
	if len(a.splitOpenOrder) > 0 {
		kept := a.splitOpenOrder[:0]
		for _, abs := range a.splitOpenOrder {
			if abs == cleanDir || strings.HasPrefix(abs, prefix) {
				continue
			}
			kept = append(kept, abs)
		}
		a.splitOpenOrder = kept
	}
	if a.splitAbs == cleanDir || strings.HasPrefix(a.splitAbs, prefix) {
		if len(a.splitOpenOrder) > 0 {
			a.splitAbs = a.splitOpenOrder[len(a.splitOpenOrder)-1]
		} else {
			a.splitAbs = ""
			a.splitEditor = nil
			a.splitOpen = false
		}
	}

	// Clean expandedDirs (and unwrap primary prefix when returning 2 -> 1 root).
	delete(a.expandedDirs, removedName)
	remPrefix := removedName + "/"
	for k := range a.expandedDirs {
		if strings.HasPrefix(k, remPrefix) {
			delete(a.expandedDirs, k)
		}
	}
	if !a.eng.IsMultiRoot() && primaryAlias != "" {
		unwrapped := make(map[string]bool, len(a.expandedDirs))
		pPrefix := primaryAlias + "/"
		for k, v := range a.expandedDirs {
			if !v {
				continue
			}
			if strings.HasPrefix(k, pPrefix) {
				unwrapped[strings.TrimPrefix(k, pPrefix)] = true
			}
		}
		a.expandedDirs = unwrapped
	}
	a.clearTreeSelection()
	delete(a.gitStatusByRoot, cleanDir)
	if filepath.Clean(a.activeGitRoot) == cleanDir {
		a.setActiveGitRoot(a.eng.RootDir())
	}

	a.saveSession()
	a.updateWindowWorkspaceTitle()
	invalidateTreeModTimeCache()
	a.refreshFiles()
	a.refreshGit()
	a.statusMsg = fmt.Sprintf(a.tr("已从工作区移除: %s", "Removed from workspace: %s"), removedName)
	a.notifyToast(a.tr("已从工作区移除", "Folder Removed"), removedName, "info")
}

func (a *App) pickFolderAndOpenNewWindow() {
	a.projectPickerOpen = false
	win := a.win
	if win == nil {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "在新窗口中打开项目文件夹",
			ButtonLabel: "新窗口打开",
			Directory:   true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		target := filepath.Clean(paths[0])
		a.postUI(func() {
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
	if FocusExistingWindow(dir) {
		a.statusMsg = a.tr("已切换到已打开的窗口: ", "Focused existing window: ") + filepath.Base(dir)
		return
	}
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
	if a.eng != nil && git.SamePath(dir, a.eng.RootDir()) {
		a.projectPickerOpen = false
		return
	}

	newEng, err := engine.New(dir, "gui")
	if err != nil {
		a.statusMsg = "切换项目失败: " + err.Error()
		return
	}

	a.stopAllTimers()
	a.saveSession()
	oldEng := a.eng
	oldMgr := a.ai.mgr
	oldSchedules := a.detachWorkspaceSchedules()
	a.closeAllTerminals()

	a.eng = newEng
	newEng.SetGUIAttached(true)
	newEng.SetMCPPolicy(a.cfg.MCPMode, false)
	a.bindEngineHooks(newEng)

	// Reset workspace UI state cleanly (including diff tabs, split pane, and Git Log state)
	a.tabs = make(map[string]*editorTab)
	a.openOrder = nil
	a.tabMRU = nil
	a.activeAbs = ""
	a.provisionalAbs = ""
	a.diffTabs = nil
	a.activeDiffKey = ""
	a.splitOpen = false
	a.splitAbs = ""
	a.splitOpenOrder = nil
	a.splitEditor = nil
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
	a.closeNavChoices()
	a.searchResults = nil
	a.usagesItems = nil
	a.usagesCollapsed = nil
	a.findBarOpen = false
	a.renameOpen = false
	a.quickFixOpen = false
	a.projectPickerOpen = false
	a.lspScopeOpen = false
	a.goplsRSSBytes = 0
	a.goplsProcCount = 0
	a.goplsRSSCheckedAt = time.Time{}
	a.fsUndoStack = nil
	a.fsRedoStack = nil
	a.lastFSActionAt = time.Time{}
	a.lastTextUndoAt = time.Time{}
	a.treeClipPaths = nil
	a.treeClipCut = false
	a.closedTabs = nil
	clear(a.mediaCache)
	clear(a.debugPathCache)
	a.gitCommitMsg = ""
	a.gitAmend = false
	a.page = 0

	a.gitRepo = git.NewRepo(dir)
	a.activeGitRoot = a.gitRepo.Root()
	a.resetGitStateForRepoSwitch(a.activeGitRoot, false)
	a.resetAIForWorkspaceSwitch()
	if a.win != nil {
		a.startWorkspaceSchedules()
	}

	config.RecordRecentWorkspace(&a.cfg, dir)
	a.persistSettings()
	persistOpenWindowsSnapshot()

	if a.win != nil {
		a.win.SetTitle(fmt.Sprintf("Gode — %s", filepath.Base(dir)))
	}
	if a.onWorkspaceSwitch != nil {
		a.onWorkspaceSwitch(newEng)
	}

	// Configure multi-language LSPs (lazy on-demand start!) before opening the initial file.
	lspConfigs := a.cfg.BuildLSPConfigsForWorkspace(dir)
	newEng.ConfigureLSPs(lspConfigs)
	a.applyFormatterConfig(newEng)
	newEng.SetAutoStartLSP(true)

	// Start progressive Git refresh immediately (Stage 1 status returns in ~30-60ms).
	a.refreshGit()
	a.scheduleGitAutoFetch()

	// Walk workspace files off the UI thread when running with a window so large
	// projects switch instantaneously without blocking rendering or Git updates.
	if a.win == nil {
		a.refreshFiles()
		if initial := pickInitialFile(a.files); initial != "" {
			a.openFileTab(initial)
		}
		if activeTab := a.currentTab(); activeTab != nil && activeTab.doc != nil && !activeTab.doc.LargeFile && !activeTab.doc.BinaryFile {
			newEng.EnsureLSPForDoc(activeTab.doc)
		}
	} else {
		a.files = nil
		a.workspaceDirs = nil
		invalidateTreeModTimeCache()
		go func() {
			files, listErr := newEng.ListFiles(context.Background(), "")
			dirs := newEng.ListWorkspaceDirs()
			a.postUI(func() {
				if a.eng != newEng {
					return
				}
				if listErr == nil {
					a.files = files
				}
				a.workspaceDirs = dirs
				invalidateTreeModTimeCache()
				if len(a.openOrder) == 0 {
					if initial := pickInitialFile(a.files); initial != "" {
						a.openFileTab(initial)
						if activeTab := a.currentTab(); activeTab != nil && activeTab.doc != nil && !activeTab.doc.LargeFile && !activeTab.doc.BinaryFile {
							newEng.EnsureLSPForDoc(activeTab.doc)
						}
					}
				}
			})
		}()
	}
	go func() {
		oldSchedules.close()
		if oldMgr != nil {
			oldMgr.Close()
		}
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
	roots := a.eng.WorkspaceRoots()
	attachedSet := make(map[string]bool, len(roots))
	for _, r := range roots {
		attachedSet[filepath.Clean(r.Dir)] = true
	}
	recents := a.cfg.RecentWorkspaces
	if len(recents) == 0 {
		recents = []string{curRoot}
	}

	wincFloatingCard(c, p, &a.projectPickerOpen, 500, func() {
		ui.Column(c).FillWidth().MaxHeight(500).Children(func() {
			// Header
			ui.Row(c).Height(42).Padding(0, 12).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, a.tr("项目与多根目录工作区", "Projects & Multi-Root Workspace")).FontSize(12).Bold().TextColor(p.Text).Grow(1)
				if wincPillBtn(c, p, "proj-add-folder", a.tr("+ 添加目录", "+ Add Folder"), true) {
					a.pickFolderAndAddToWorkspace()
				}
				if wincPillBtn(c, p, "proj-new-win", a.tr("新窗口", "New Window"), false) {
					a.pickFolderAndOpenNewWindow()
				}
				if wincPillBtn(c, p, "proj-open-dir", a.tr("切换目录", "Open..."), false) {
					a.pickFolderAndSwitch()
				}
			})

			// Current Workspace Roots section (shown when 2+ folders attached, or as compact overview)
			if len(roots) > 1 {
				ui.Column(c).FillWidth().Padding(8, 10, 6, 10).Gap(3).Background(p.GroupBg.Alpha(0.45)).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Textf(c, a.tr("当前窗口已挂载 (%d 个项目)", "Attached in This Window (%d)"), len(roots)).
						FontSize(10.5).Bold().TextColor(p.TextMuted).Padding(0, 4, 2, 4)
					for ri, r := range roots {
						rc := r
						isPrimary := ri == 0
						rRow := ui.Row(c.Key("wsroot-row:"+rc.Dir)).Height(30).Padding(0, 8).Gap(8).
							AlignItems(ui.Center).Radius(theme.RadiusRow)
						if rRow.Hovered() {
							rRow.Background(p.Hover)
						}
						rRow.Children(func() {
							ui.Row(c).Width(20).Height(20).Center().Radius(5).Background(p.Accent.Alpha(0.16)).Children(func() {
								ui.Text(c, projectMonogram(rc.Name)).FontSize(8.5).Bold().TextColor(p.Accent)
							})
							ui.Text(c, rc.Name).FontSize(11.5).Bold().TextColor(p.Text).SingleLine()
							ui.Text(c, rc.Dir).FontSize(10).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if isPrimary {
								ui.Text(c, a.tr("主目录", "Primary")).FontSize(10).TextColor(p.Accent)
							} else {
								if wincIconBtn(c, p, "wsroot-rm:"+rc.Dir, theme.IconClose, 20, false, false, a.tr("从工作区移除", "Remove from Workspace")) {
									a.removeFolderFromWorkspace(rc.Dir)
								}
							}
						})
					}
				})
			}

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
						attached := attachedSet[target]
						row := ui.Row(c.Key("recproj:"+target)).Height(36).Padding(0, 10).Gap(10).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Transition(theme.HoverTransition())
						hovered := row.Hovered()
						if active {
							row.Background(p.CurrentFile)
						} else if hovered {
							row.Background(p.Hover)
						}
						var actionClicked bool
						row.Children(func() {
							ui.Row(c).Width(22).Height(22).Center().Radius(5).Background(badgeBg).Children(func() {
								ui.Text(c, projectMonogram(name)).FontSize(9.5).Bold().TextColor(badgeFg)
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								lbl := ui.Text(c, name).FontSize(12).SingleLine().Ellipsis("…")
								if active || attached {
									lbl.Bold().TextColor(p.Text)
								} else {
									lbl.TextColor(p.Text)
								}
								ui.Text(c, target).FontSize(10).TextColor(p.TextDim).SingleLine().Ellipsis("…")
							})
							if hovered {
								if !attached {
									addBtn := ui.Row(c.Key("recproj-add:"+target)).Height(22).Padding(0, 7).Center().
										Radius(4).Background(p.Accent.Alpha(0.14)).Cursor(ui.CursorPointer).
										Tooltip(a.tr("添加到当前工作区（同窗口多项目）", "Add to Current Workspace"))
									if addBtn.Hovered() {
										addBtn.Background(p.Accent.Alpha(0.24))
									}
									addBtn.Children(func() {
										ui.Text(c, a.tr("+ 加入", "+ Add")).FontSize(10.5).Bold().TextColor(p.Accent).SingleLine()
									})
									if addBtn.Clicked() {
										actionClicked = true
										a.addFolderToWorkspace(target)
									}
								}
								if wincIconBtn(c, p, "recproj-nw:"+target, theme.IconOpenExternal, 22, false, false, a.tr("在新窗口中打开此项目", "Open in New Window")) {
									actionClicked = true
									a.openWorkspaceInNewWindow(target)
								}
							} else if active {
								ui.Text(c, a.tr("✓ 主项目", "✓ Primary")).FontSize(10.5).Bold().TextColor(p.Accent)
							} else if attached {
								ui.Text(c, a.tr("✓ 已挂载", "✓ Attached")).FontSize(10.5).TextColor(p.GitAdd)
							}
						})
						row.ContextMenu(func(m *ui.Menu) {
							if !attached {
								if m.Item(a.tr("添加到当前工作区（同窗口多项目）", "Add Folder to Workspace")).Chosen() {
									a.addFolderToWorkspace(target)
								}
							} else if !active {
								if m.Item(a.tr("从当前工作区移除", "Remove from Workspace")).Chosen() {
									a.removeFolderFromWorkspace(target)
								}
							}
							if m.Item(a.tr("切换当前窗口到此项目", "Switch Window to Project")).Disabled(active).Chosen() {
								a.switchWorkspace(target)
							}
							if m.Item(a.tr("在新窗口中打开", "Open in New Window")).Chosen() {
								a.openWorkspaceInNewWindow(target)
							}
							m.Separator()
							if m.Item(a.tr("在访达中显示", "Reveal in Finder")).Chosen() {
								revealInOSFileManager(target)
							}
							if m.Item(a.tr("复制路径", "Copy Path")).Chosen() {
								c.WriteClipboard(target)
								a.statusMsg = a.tr("已复制 ", "Copied ") + target
							}
						})
						if row.Clicked() && !actionClicked {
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
