package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/git"
	"gode/internal/theme"
)

func (a *App) branchSortMode() git.BranchSortMode {
	if strings.EqualFold(strings.TrimSpace(a.cfg.GitBranchSort), string(git.BranchSortName)) {
		return git.BranchSortName
	}
	return git.BranchSortRecent
}

func (a *App) toggleBranchSortMode() {
	if a.branchSortMode() == git.BranchSortRecent {
		a.cfg.GitBranchSort = string(git.BranchSortName)
	} else {
		a.cfg.GitBranchSort = string(git.BranchSortRecent)
	}
	a.persistSettings()
}

func (a *App) expandBranchPrefixFolders(branchName string) {
	parts := strings.Split(strings.TrimSpace(branchName), "/")
	if len(parts) < 2 {
		return
	}
	accum := ""
	for i := 0; i < len(parts)-1; i++ {
		if accum == "" {
			accum = parts[i]
		} else {
			accum += "/" + parts[i]
		}
		key := "local/" + accum
		if a.branchPickerCollapsed != nil {
			delete(a.branchPickerCollapsed, key)
		}
		if a.btCollapsed != nil {
			delete(a.btCollapsed, key)
		}
	}
}

func (a *App) openBranchPickerModal() {
	a.branchPickerOpen = true
	a.branchPickerQuery = ""
	a.branchPickerSelected = ""
	a.branchPickerSelRemote = false
	if a.branchPickerCollapsed == nil {
		a.branchPickerCollapsed = map[string]bool{
			"_tags": true,
		}
	}
	a.refreshGit()
}

func (a *App) openNewBranchForm(isWorktree bool) {
	base := a.gitStatus.Branch
	if base == "" {
		base = "HEAD"
	}
	a.openNewBranchFormFrom(base, isWorktree, "")
}

func (a *App) openNewBranchFormFrom(base string, isWorktree bool, suggestedName string) {
	a.branchPickerOpen = false
	a.newBranchOpen = true
	a.newBranchIsWT = isWorktree
	a.newBranchName = strings.TrimSpace(suggestedName)
	base = strings.TrimSpace(base)
	if base == "" {
		base = a.gitStatus.Branch
	}
	if base == "" {
		base = "HEAD"
	}
	a.newBranchBase = base
	a.newBranchCheckout = true
	wtSuffix := "wt"
	if a.newBranchName != "" {
		wtSuffix = strings.ReplaceAll(a.newBranchName, "/", "-")
	}
	gitRoot := ""
	if a.gitRepo != nil {
		gitRoot = a.gitRepo.Root()
	}
	if gitRoot == "" && a.eng != nil {
		gitRoot = a.eng.RootDir()
	}
	a.newBranchWTPath = filepath.Join("..", filepath.Base(gitRoot)+"-"+wtSuffix)
}

func (a *App) openRenameBranchModal(target string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return
	}
	a.branchPickerOpen = false
	a.branchRenameOpen = true
	a.branchRenameOld = target
	a.branchRenameNew = target
}

func (a *App) checkoutBranch(target string, isRemote bool) {
	target = strings.TrimSpace(target)
	if target == "" || a.gitRepo == nil {
		return
	}
	if isRemote {
		_, localName, ok := git.SplitRemoteBranch(target)
		label := a.tr("检出远程分支 ", "Checkout ") + target
		if ok {
			label = a.tr("检出远程分支 ", "Checkout ") + localName
			a.expandBranchPrefixFolders(localName)
		}
		a.runGitOp(label, func(ctx context.Context) error {
			return a.gitRepo.CheckoutRemote(ctx, target)
		})
		return
	}
	a.expandBranchPrefixFolders(target)
	a.runGitOp(a.tr("切换分支 ", "Checkout ")+target, func(ctx context.Context) error {
		return a.gitRepo.Checkout(ctx, target)
	})
}

func (a *App) runGitConflictAwareOp(label string, fn func(ctx context.Context) error) {
	a.runGitOp(label, func(ctx context.Context) error {
		err := fn(ctx)
		if err != nil && a.gitRepo != nil {
			st := a.gitRepo.Status(ctx)
			if len(st.Conflicts) > 0 && a.win != nil {
				a.win.Update(func() {
					a.gitStatus = st
					a.openConflictsDialog()
				})
				return fmt.Errorf(a.tr("发现 %d 个冲突文件，请解决冲突", "Found %d conflicted file(s); please resolve conflicts"), len(st.Conflicts))
			}
		}
		return err
	})
}

func (a *App) mergeBranchIntoCurrent(target string) {
	target = strings.TrimSpace(target)
	if target == "" || a.gitRepo == nil {
		return
	}
	a.runGitConflictAwareOp(a.tr("合并 ", "Merge ")+target, func(ctx context.Context) error {
		return a.gitRepo.Merge(ctx, target)
	})
}

func (a *App) rebaseCurrentOnto(target string) {
	target = strings.TrimSpace(target)
	if target == "" || a.gitRepo == nil {
		return
	}
	a.runGitConflictAwareOp(a.tr("变基到 ", "Rebase onto ")+target, func(ctx context.Context) error {
		return a.gitRepo.Rebase(ctx, target)
	})
}

func (a *App) checkoutAndRebaseBranchOntoCurrent(target string) {
	target = strings.TrimSpace(target)
	onto := strings.TrimSpace(a.gitStatus.Branch)
	if target == "" || onto == "" || target == onto || a.gitRepo == nil {
		return
	}
	a.runGitConflictAwareOp(fmt.Sprintf(a.tr("检出 %s 并变基到 %s", "Checkout %s & Rebase onto %s"), target, onto), func(ctx context.Context) error {
		return a.gitRepo.CheckoutAndRebaseOnto(ctx, target, onto)
	})
}

func (a *App) updateBranch(target string) {
	target = strings.TrimSpace(target)
	if target == "" || a.gitRepo == nil {
		return
	}
	a.runGitOp(a.tr("拉取更新 ", "Update ")+target, func(ctx context.Context) error {
		return a.gitRepo.UpdateBranch(ctx, target)
	})
}

func (a *App) pushBranch(target string) {
	target = strings.TrimSpace(target)
	if target == "" || a.gitRepo == nil {
		return
	}
	a.runGitOp(a.tr("推送分支 ", "Push ")+target, func(ctx context.Context) error {
		return a.gitRepo.PushBranch(ctx, target)
	})
}

func (a *App) compareBranchWithCurrent(target string) {
	target = strings.TrimSpace(target)
	if target == "" || a.gitRepo == nil {
		return
	}
	base := strings.TrimSpace(a.gitStatus.Branch)
	if base == "" {
		base = "HEAD"
	}
	a.branchPickerOpen = false
	a.openCompareRefsDiffTab(base, target)
}

func (a *App) showBranchInGitLog(target string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return
	}
	a.branchPickerOpen = false
	a.showBottom = true
	a.bottomTab = bottomGitLog
	a.gitBranchFilter = target
	a.refreshGit()
}

func (a *App) deleteLocalBranch(target string, force bool) {
	target = strings.TrimSpace(target)
	if target == "" || a.gitRepo == nil {
		return
	}
	if force {
		a.runGitOp(a.tr("强制删除分支 ", "Force Delete ")+target, func(ctx context.Context) error {
			return a.gitRepo.ForceDeleteBranch(ctx, target)
		})
		return
	}
	a.runGitOp(a.tr("删除分支 ", "Delete ")+target, func(ctx context.Context) error {
		return a.gitRepo.DeleteBranch(ctx, target)
	})
}

func (a *App) deleteRemoteBranch(remoteRef string) {
	remoteRef = strings.TrimSpace(remoteRef)
	if remoteRef == "" || a.gitRepo == nil {
		return
	}
	a.runGitOp(a.tr("删除远程分支 ", "Delete Remote ")+remoteRef, func(ctx context.Context) error {
		return a.gitRepo.DeleteRemoteBranch(ctx, remoteRef)
	})
}

// branchContextMenu populates an IntelliJ IDEA + Winc-style right-click context
// menu for any local or remote branch. Shared by both the Branch Picker popup
// and the Git Log left Branch Tree.
func (a *App) branchContextMenu(c *ui.Context, m *ui.Menu, info git.BranchInfo, closePicker bool) {
	target := info.Name
	curBranch := strings.TrimSpace(a.gitStatus.Branch)
	isCur := !info.Remote && (info.Current || (curBranch != "" && target == curBranch))
	curLabel := curBranch
	if curLabel == "" {
		curLabel = "HEAD"
	}
	done := func() {
		if closePicker {
			a.branchPickerOpen = false
		}
	}

	if !info.Remote {
		if m.Item(a.tr("检出分支 (Checkout)", "Checkout")).Disabled(isCur).Chosen() {
			done()
			a.checkoutBranch(target, false)
		}
		if m.Item(fmt.Sprintf(a.tr("检出并变基到 '%s'", "Checkout and Rebase onto '%s'"), curLabel)).Disabled(isCur || curBranch == "").Chosen() {
			done()
			a.checkoutAndRebaseBranchOntoCurrent(target)
		}
		if m.Item(a.tr("基于此分支新建分支...", "New Branch from Here...")).Chosen() {
			a.openNewBranchFormFrom(target, false, "")
		}
		if m.Item(a.tr("基于此分支新建工作树...", "New Worktree from Here...")).Chosen() {
			a.openNewBranchFormFrom(target, true, "")
		}
		m.Separator()
		canUpdate := isCur || strings.TrimSpace(info.Upstream) != ""
		if m.Item(a.tr("拉取更新 (Update / Pull)", "Update / Pull")).Disabled(!canUpdate).Chosen() {
			done()
			a.updateBranch(target)
		}
		if m.Item(a.tr("推送到远程 (Push)", "Push")).Chosen() {
			done()
			a.pushBranch(target)
		}
		m.Separator()
		if m.Item(fmt.Sprintf(a.tr("合并到 '%s' (Merge)", "Merge into '%s'"), curLabel)).Disabled(isCur).Chosen() {
			done()
			a.mergeBranchIntoCurrent(target)
		}
		if m.Item(fmt.Sprintf(a.tr("变基 '%s' 到此分支 (Rebase)", "Rebase '%s' onto Here"), curLabel)).Disabled(isCur).Chosen() {
			done()
			a.rebaseCurrentOnto(target)
		}
		if m.Item(fmt.Sprintf(a.tr("与 '%s' 对比差异 (Compare)", "Compare with '%s'"), curLabel)).Disabled(isCur).Chosen() {
			a.compareBranchWithCurrent(target)
		}
		if m.Item(a.tr("在 Git Log 中查看历史", "Show in Git Log")).Chosen() {
			a.showBranchInGitLog(target)
		}
		m.Separator()
		if m.Item(a.tr("重命名分支...", "Rename...")).Chosen() {
			a.openRenameBranchModal(target)
		}
		if m.Item(a.tr("复制分支名", "Copy Branch Name")).Chosen() {
			c.WriteClipboard(target)
			a.notifyToast(a.tr("已复制分支名", "Branch Copied"), target, "info")
		}
		m.Separator()
		if m.Item(a.tr("删除本地分支 (Delete)", "Delete Branch")).Disabled(isCur).Chosen() {
			done()
			a.deleteLocalBranch(target, false)
		}
		if m.Item(a.tr("强制删除分支 (Force Delete)", "Force Delete Branch")).Disabled(isCur).Danger().Chosen() {
			done()
			a.deleteLocalBranch(target, true)
		}
		return
	}

	// Remote branch context menu
	_, shortName, _ := git.SplitRemoteBranch(target)
	if m.Item(a.tr("检出为本地分支 (Checkout)", "Checkout")).Chosen() {
		done()
		a.checkoutBranch(target, true)
	}
	if m.Item(a.tr("检出为新本地分支...", "New Branch from Here...")).Chosen() {
		a.openNewBranchFormFrom(target, false, shortName)
	}
	if m.Item(a.tr("基于此分支新建工作树...", "New Worktree from Here...")).Chosen() {
		a.openNewBranchFormFrom(target, true, shortName)
	}
	m.Separator()
	if m.Item(fmt.Sprintf(a.tr("合并到 '%s' (Merge)", "Merge into '%s'"), curLabel)).Chosen() {
		done()
		a.mergeBranchIntoCurrent(target)
	}
	if m.Item(fmt.Sprintf(a.tr("变基 '%s' 到此分支 (Rebase)", "Rebase '%s' onto Here"), curLabel)).Chosen() {
		done()
		a.rebaseCurrentOnto(target)
	}
	if m.Item(fmt.Sprintf(a.tr("与 '%s' 对比差异 (Compare)", "Compare with '%s'"), curLabel)).Chosen() {
		a.compareBranchWithCurrent(target)
	}
	if m.Item(a.tr("在 Git Log 中查看历史", "Show in Git Log")).Chosen() {
		a.showBranchInGitLog(target)
	}
	m.Separator()
	if m.Item(a.tr("复制分支名", "Copy Branch Name")).Chosen() {
		c.WriteClipboard(target)
		a.notifyToast(a.tr("已复制分支名", "Branch Copied"), target, "info")
	}
	m.Separator()
	if m.Item(a.tr("删除远程分支 (Delete Remote)", "Delete Remote Branch")).Danger().Chosen() {
		done()
		a.deleteRemoteBranch(target)
	}
}

func countPrefixLeaves(node *git.PrefixNode) int {
	if node == nil {
		return 0
	}
	total := len(node.Leaves)
	for _, d := range node.Dirs {
		total += countPrefixLeaves(d)
	}
	return total
}

// branchPickerModal renders an IntelliJ IDEA + Winc-style Git Branches Popup:
//   - Single clean search bar (no duplicate search icons) + compact Pull/Push/Fetch/New toolbar
//   - '/' prefix-grouped collapsible Branch Tree for Local & Remote branches, Worktrees & Tags
//   - Strict single-line truncation with tooltips (never wraps or overlaps adjacent rows)
//   - Clicking a branch opens its IDEA-style contextual Action Pane instead of switching directly
//   - Right-clicking any branch opens the full IDEA/Winc Git context menu
func (a *App) branchPickerModal(c *ui.Context, p theme.Palette) {
	if !a.branchPickerOpen {
		return
	}
	if a.branchPickerCollapsed == nil {
		a.branchPickerCollapsed = map[string]bool{"_tags": true}
	}

	localByName := make(map[string]git.BranchInfo, len(a.gitLocalBranches))
	for _, b := range a.gitLocalBranches {
		localByName[b.Name] = b
	}
	remoteByName := make(map[string]git.BranchInfo, len(a.gitRemoteBranches))
	for _, b := range a.gitRemoteBranches {
		remoteByName[b.Name] = b
	}

	var selInfo git.BranchInfo
	hasSelection := false
	if a.branchPickerSelected != "" {
		if a.branchPickerSelRemote {
			if info, ok := remoteByName[a.branchPickerSelected]; ok {
				selInfo = info
				hasSelection = true
			}
		} else {
			if info, ok := localByName[a.branchPickerSelected]; ok {
				selInfo = info
				hasSelection = true
			}
		}
		if !hasSelection {
			a.branchPickerSelected = ""
			a.branchPickerSelRemote = false
		}
	}

	cardW := float32(430)
	if hasSelection {
		cardW = 690
	}

	wincFloatingCard(c, p, &a.branchPickerOpen, cardW, func() {
		ui.Column(c).Height(500).FillWidth().Children(func() {
			// 1. Clean single-icon Search Header (ui.SearchField renders its own magnifier!)
			sortMode := a.branchSortMode()
			ui.Row(c).Height(42).Padding(0, 10).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.SearchField(c.Key("bp-search"), &a.branchPickerQuery).Grow(1).MinWidth(0).AutoFocus().
					Placeholder(a.tr("搜索分支、远程分支或标签...", "Search branches, remotes, tags..."))
				sortLbl := a.tr("名称 A-Z", "A-Z")
				sortTip := a.tr("当前：按名称自然排序，当前分支置顶（点击切换为按最近切换排序）", "Sorted by name with current branch pinned (click for recent)")
				if sortMode == git.BranchSortRecent {
					sortLbl = a.tr("最近切换", "Recent")
					sortTip = a.tr("当前：按最近切换与提交时间排序，切换后的分支排在最上面（点击切换为按名称排序）", "Sorted by recent checkout & commit (click for name)")
				}
				sortBtn := ui.Row(c.Key("bp-sort")).Height(24).Padding(0, 7).Gap(4).AlignItems(ui.Center).
					Radius(theme.RadiusRow).Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(sortTip).Transition(theme.HoverTransition())
				if sortBtn.Hovered() {
					sortBtn.Background(p.Hover).BorderColor(p.Accent.Alpha(0.45))
				}
				sortBtn.Children(func() {
					theme.DrawIcon(c, iconSortOrder, 11, p.Accent)
					ui.Text(c, sortLbl).FontSize(10.5).Bold().TextColor(p.TextMuted).SingleLine()
				})
				if sortBtn.Clicked() {
					a.toggleBranchSortMode()
				}
				if wincIconBtn(c, p, "bp-fetch-top", theme.IconRefresh, 24, false, false, a.tr("获取远程更新 (Fetch)", "Fetch from Remote")) {
					a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
				}
				if wincIconBtn(c, p, "bp-close", theme.IconClose, 22, false, false, a.tr("关闭 (Esc)", "Close (Esc)")) {
					a.branchPickerOpen = false
				}
			})

			q := strings.ToLower(strings.TrimSpace(a.branchPickerQuery))

			// 2. Main Body: Left Branch Tree | Optional Right IDEA Action Inspector
			ui.Row(c).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				// Left Pane: Quick Actions + Collapsible Branch Tree
				ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
					if q == "" {
						a.branchPickerQuickActions(c, p)
					}

					// Build filtered local/remote lists sorted consistently (both folders & leaves)
					var filteredLocal []git.BranchInfo
					for _, b := range a.gitLocalBranches {
						if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
							continue
						}
						filteredLocal = append(filteredLocal, b)
					}
					var filteredRemote []git.BranchInfo
					for _, b := range a.gitRemoteBranches {
						if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
							continue
						}
						filteredRemote = append(filteredRemote, b)
					}
					var matchedTags []string
					for _, tg := range a.gitTags {
						if q != "" && !strings.Contains(strings.ToLower(tg), q) {
							continue
						}
						matchedTags = append(matchedTags, tg)
					}

					ui.Scroll(c.Key("bp-tree-scroll")).Grow(1).FillWidth().Children(func() {
						ui.Column(c).Padding(6).Gap(2).FillWidth().Children(func() {
							// Local Branches Tree
							a.branchPickerGroup(c, p, "_local", a.tr("本地分支", "Local Branches"), len(filteredLocal), q != "", func() {
								if len(filteredLocal) == 0 {
									ui.Text(c, a.tr("无匹配的本地分支", "No matching local branches")).
										FontSize(11).TextColor(p.TextDim).Padding(4, 10).SingleLine()
									return
								}
								a.renderBranchPickerTree(c, p, git.BuildSortedPrefixTree(filteredLocal, sortMode), localByName, "local", 0, false, q != "")
							})

							// Remote Branches Tree
							if len(a.gitRemoteBranches) > 0 && (q == "" || len(filteredRemote) > 0) {
								ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(4, 2)
								a.branchPickerGroup(c, p, "_remote", a.tr("远程分支", "Remote Branches"), len(filteredRemote), q != "", func() {
									a.renderBranchPickerTree(c, p, git.BuildSortedPrefixTree(filteredRemote, sortMode), remoteByName, "remote", 0, true, q != "")
								})
							}

							// Worktrees (shown when multiple worktrees exist and query is empty)
							if q == "" && len(a.gitWorktrees) > 1 {
								ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(4, 2)
								a.branchPickerGroup(c, p, "_wt", a.tr("工作树", "Worktrees"), len(a.gitWorktrees), false, func() {
									curRoot := ""
									if a.gitRepo != nil {
										curRoot = filepath.Clean(a.gitRepo.Root())
									}
									for _, wt := range a.gitWorktrees {
										w := wt
										isCur := curRoot != "" && filepath.Clean(w.Path) == curRoot
										lbl := w.Name
										if w.Main {
											lbl = a.tr("主工作树", "Main") + " (" + w.Name + ")"
										}
										row := ui.Row(c.Key("bpwt:"+w.Path)).Height(27).Padding(0, 8, 0, 14).Gap(6).
											AlignItems(ui.Center).Radius(theme.RadiusRow).Clip().Cursor(ui.CursorPointer).
											Tooltip(w.Path)
										if isCur {
											row.Background(p.Selected)
										} else if row.Hovered() {
											row.Background(p.Hover)
										}
										row.Children(func() {
											icCol := p.AIViolet
											if isCur {
												icCol = p.Accent
											}
											theme.DrawIcon(c, theme.IconFolder, 11, icCol)
											txt := ui.Text(c, lbl).FontSize(12).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
											if isCur {
												txt.Bold().TextColor(p.Text)
											} else {
												txt.TextColor(p.TextMuted)
											}
											if w.Branch != "" {
												ui.Text(c, w.Branch).FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
											}
										})
										row.ContextMenu(func(m *ui.Menu) {
											wtPath := w.Path
											wtName := w.Name
											if m.Item(a.tr("切换到此工作树", "Switch to Worktree")).Disabled(isCur).Chosen() {
												a.branchPickerOpen = false
												a.switchWorkspace(wtPath)
											}
											if m.Item(a.tr("在新窗口打开", "Open in New Window")).Chosen() {
												a.branchPickerOpen = false
												a.openWorkspaceInNewWindow(wtPath)
											}
											m.Separator()
											if m.Item(a.tr("移除工作树", "Remove Worktree")).Disabled(w.Main || isCur).Danger().Chosen() {
												a.branchPickerOpen = false
												a.runGitOp(a.tr("移除工作树 ", "Remove Worktree ")+wtName, func(ctx context.Context) error {
													return a.gitRepo.RemoveWorktree(ctx, wtPath, false)
												})
											}
										})
									}
								})
							}

							// Tags (collapsed by default; auto-expands on search matches)
							if len(matchedTags) > 0 {
								ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(4, 2)
								a.branchPickerGroup(c, p, "_tags", a.tr("标签", "Tags"), len(matchedTags), q != "", func() {
									for _, tg := range matchedTags {
										tag := tg
										row := ui.Row(c.Key("bptag:"+tag)).Height(26).Padding(0, 8, 0, 14).Gap(6).
											AlignItems(ui.Center).Radius(theme.RadiusRow).Clip().Cursor(ui.CursorPointer).
											Tooltip(tag)
										if row.Hovered() {
											row.Background(p.Hover)
										}
										row.Children(func() {
											ui.Text(c, "#").FontSize(11).Bold().TextColor(p.Warning).Shrink(0).SingleLine()
											ui.Text(c, tag).FontSize(11.5).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
										})
										row.ContextMenu(func(m *ui.Menu) {
											t := tag
											if m.Item(a.tr("检出此标签 (Checkout)", "Checkout Tag")).Chosen() {
												a.branchPickerOpen = false
												a.runGitOp(a.tr("检出标签 ", "Checkout ")+t, func(ctx context.Context) error {
													return a.gitRepo.Checkout(ctx, t)
												})
											}
											if m.Item(a.tr("基于此标签新建分支...", "New Branch from Tag...")).Chosen() {
												a.openNewBranchFormFrom(t, false, "")
											}
											if m.Item(a.tr("在 Git Log 中查看", "Show in Git Log")).Chosen() {
												a.showBranchInGitLog(t)
											}
											m.Separator()
											if m.Item(a.tr("复制标签名", "Copy Tag Name")).Chosen() {
												c.WriteClipboard(t)
												a.notifyToast(a.tr("已复制标签名", "Tag Copied"), t, "info")
											}
											if m.Item(a.tr("删除标签 (Delete Tag)", "Delete Tag")).Danger().Chosen() {
												a.branchPickerOpen = false
												a.runGitOp(a.tr("删除标签 ", "Delete Tag ")+t, func(ctx context.Context) error {
													return a.gitRepo.DeleteTag(ctx, t)
												})
											}
										})
									}
								})
							}
						})
					})
				})

				// Right Pane: IDEA-style Branch Actions Inspector (opens on branch click)
				if hasSelection {
					a.branchPickerActionPane(c, p, selInfo)
				}
			})

			// 3. Subtle Footer Bar
			ui.Row(c).Height(26).Padding(0, 10).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				cur := a.gitStatus.Branch
				if cur == "" {
					cur = "HEAD"
				}
				theme.DrawIcon(c, theme.IconGit, 10.5, p.Accent)
				ui.Text(c, cur).FontSize(10.5).Bold().TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, a.tr("单击查看操作 · 右键菜单", "Click for actions · Right-click menu")).
					FontSize(10).TextColor(p.TextDim).Shrink(0).SingleLine()
			})
		})
	})
}

func (a *App) branchPickerQuickActions(c *ui.Context, p theme.Palette) {
	ui.Column(c).Padding(8, 8, 6, 8).Gap(6).FillWidth().
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		// Row 1: Pull / Push / Fetch compact pill bar
		ui.Row(c).Gap(6).FillWidth().AlignItems(ui.Center).Children(func() {
			syncBtn := func(key string, icon theme.IconSpec, label, badge string, iconCol, badgeCol ui.Color, fn func()) {
				btn := ui.Row(c.Key(key)).Height(27).Grow(1).MinWidth(0).Padding(0, 8).Gap(5).
					Center().Radius(theme.RadiusRow).Background(p.GroupBg).
					BorderWidth(1).BorderColor(p.Border).Cursor(ui.CursorPointer).
					Transition(theme.HoverTransition())
				if btn.Hovered() {
					btn.Background(p.Hover).BorderColor(p.Accent.Alpha(0.45))
				}
				btn.Children(func() {
					theme.DrawIcon(c, icon, 12, iconCol)
					ui.Text(c, label).FontSize(11.5).TextColor(p.Text).SingleLine()
					if badge != "" {
						ui.Text(c, badge).FontSize(10.5).Bold().TextColor(badgeCol).FontFeatures("tnum").SingleLine()
					}
				})
				if btn.Clicked() {
					a.branchPickerOpen = false
					fn()
				}
			}

			pullBadge := ""
			if a.gitStatus.Behind > 0 {
				pullBadge = fmt.Sprintf("↓%d", a.gitStatus.Behind)
			}
			pushBadge := ""
			if a.gitStatus.Ahead > 0 {
				pushBadge = fmt.Sprintf("↑%d", a.gitStatus.Ahead)
			}
			syncBtn("bp-pull", theme.IconPull, a.tr("拉取", "Pull"), pullBadge, p.Accent, p.Accent, func() {
				a.runGitOp("Git Pull", func(ctx context.Context) error { return a.gitRepo.Pull(ctx) })
			})
			syncBtn("bp-push", theme.IconPush, a.tr("推送", "Push"), pushBadge, p.GitAdd, p.GitAdd, func() {
				a.runGitOp("Git Push", func(ctx context.Context) error { return a.gitRepo.Push(ctx) })
			})
			syncBtn("bp-fetch", theme.IconRefresh, a.tr("获取", "Fetch"), "", p.TextMuted, p.TextDim, func() {
				a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
			})
		})

		// Row 2: New Branch / New Worktree
		ui.Row(c).Gap(6).FillWidth().AlignItems(ui.Center).Children(func() {
			createBtn := func(key string, icon theme.IconSpec, label string, col ui.Color, fn func()) {
				btn := ui.Row(c.Key(key)).Height(26).Grow(1).MinWidth(0).Padding(0, 8).Gap(5).
					AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Transition(theme.HoverTransition())
				if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					theme.DrawIcon(c, icon, 11.5, col)
					ui.Text(c, label).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
				if btn.Clicked() {
					fn()
				}
			}
			createBtn("bp-new", theme.IconPlus, a.tr("新建分支...", "New Branch..."), p.Accent, func() {
				a.openNewBranchForm(false)
			})
			createBtn("bp-wt", theme.IconFolder, a.tr("新建工作树...", "New Worktree..."), p.AIViolet, func() {
				a.openNewBranchForm(true)
			})
		})
	})
}

func (a *App) branchPickerGroup(c *ui.Context, p theme.Palette, key, title string, count int, forceOpen bool, body func()) {
	open := forceOpen || !a.branchPickerCollapsed[key]
	head := ui.Row(c.Key("bpg:"+key)).Height(24).Padding(0, 6).Gap(5).
		AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
		Transition(theme.HoverTransition())
	if head.Hovered() {
		head.Background(p.Hover)
	}
	head.Children(func() {
		chev := theme.IconChevR
		if open {
			chev = theme.IconChevD
		}
		theme.DrawIcon(c, chev, 9, p.TextDim)
		ui.Text(c, title).FontSize(11).Bold().TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Row(c).Height(16).Padding(0, 6).Center().Radius(8).Background(p.Hover).Shrink(0).Children(func() {
			ui.Textf(c, "%d", count).FontSize(9.5).TextColor(p.TextMuted).FontFeatures("tnum").SingleLine()
		})
	})
	if head.Clicked() && !forceOpen {
		a.branchPickerCollapsed[key] = open
	}
	if open {
		ui.Column(c.Key("bpgb:" + key)).FillWidth().Gap(1).Children(body)
	}
}

func (a *App) renderBranchPickerTree(
	c *ui.Context,
	p theme.Palette,
	node *git.PrefixNode,
	infoByName map[string]git.BranchInfo,
	scope string,
	depth int,
	isRemote bool,
	forceOpen bool,
) {
	if node == nil {
		return
	}

	renderLeaf := func(lf git.PrefixLeaf) {
		info, ok := infoByName[lf.Full]
		if !ok {
			info = git.BranchInfo{Name: lf.Full, Remote: isRemote}
		}
		isSel := a.branchPickerSelected == lf.Full && a.branchPickerSelRemote == isRemote
		pad := float32(10 + depth*14)

		row := ui.Row(c.Key("bpl:"+scope+":"+lf.Full)).Height(28).Padding(0, 8, 0, pad).Gap(6).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Clip().Cursor(ui.CursorPointer).
			Transition(theme.HoverTransition()).Tooltip(lf.Full)
		hovered := row.Hovered()
		if isSel {
			row.Background(p.Selected).BorderWidth(1).BorderColor(p.Accent.Alpha(0.40))
		} else if info.Current {
			row.Background(p.CurrentFile)
		} else if hovered {
			row.Background(p.Hover)
		}

		row.Children(func() {
			if info.Current {
				theme.DrawIcon(c, theme.IconCheck, 11, p.Accent)
			} else if isRemote {
				theme.DrawIcon(c, theme.IconGlobe, 11, p.TextDim)
			} else {
				theme.DrawIcon(c, theme.IconGit, 11, p.TextMuted)
			}

			lbl := ui.Text(c, lf.Leaf).FontSize(12).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if info.Current || isSel {
				lbl.Bold().TextColor(p.Text)
			} else if isRemote {
				lbl.TextColor(p.TextMuted)
			} else {
				lbl.TextColor(p.Text)
			}

			if !isRemote && (info.Ahead > 0 || info.Behind > 0) {
				ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
					if info.Ahead > 0 {
						ui.Textf(c, "↑%d", info.Ahead).FontSize(10).Bold().TextColor(p.GitAdd).FontFeatures("tnum").SingleLine()
					}
					if info.Behind > 0 {
						ui.Textf(c, "↓%d", info.Behind).FontSize(10).Bold().TextColor(p.Accent).FontFeatures("tnum").SingleLine()
					}
				})
			}

			if info.TimeAgo != "" {
				ui.Text(c, info.TimeAgo).FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
			}

			if hovered || isSel {
				chevCol := p.TextDim
				if isSel {
					chevCol = p.Accent
				}
				theme.DrawIcon(c, theme.IconChevR, 9.5, chevCol)
			}
		})

		row.ContextMenu(func(m *ui.Menu) {
			a.branchContextMenu(c, m, info, true)
		})

		// Single click selects branch & opens/switches IDEA Action Pane — NEVER checks out directly!
		if row.Clicked() {
			if isSel {
				a.branchPickerSelected = ""
				a.branchPickerSelRemote = false
			} else {
				a.branchPickerSelected = lf.Full
				a.branchPickerSelRemote = isRemote
			}
		}
	}

	renderDir := func(d *git.PrefixNode) {
		key := scope + "/" + d.FullPath
		open := forceOpen || !a.branchPickerCollapsed[key]
		pad := float32(6 + depth*14)
		count := countPrefixLeaves(d)

		row := ui.Row(c.Key("bpd:"+key)).Height(26).Padding(0, 8, 0, pad).Gap(5).
			AlignItems(ui.Center).Radius(theme.RadiusRow).Clip().Cursor(ui.CursorPointer).
			Transition(theme.HoverTransition()).Tooltip(d.FullPath + "/")
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			chev := theme.IconChevR
			folderIc := theme.IconFolder
			if open {
				chev = theme.IconChevD
				folderIc = theme.IconFolderOpen
			}
			theme.DrawIcon(c, chev, 8.5, p.TextDim)
			icCol := p.TextMuted
			if d.HasCurrent {
				icCol = p.Accent
			}
			theme.DrawIcon(c, folderIc, 11.5, icCol)
			dirTxt := ui.Text(c, d.Name).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if d.HasCurrent {
				dirTxt.Bold().TextColor(p.Text)
			} else {
				dirTxt.TextColor(p.TextMuted)
			}
			ui.Textf(c, "%d", count).FontSize(10).TextColor(p.TextDim).Shrink(0).FontFeatures("tnum").SingleLine()
		})
		row.ContextMenu(func(m *ui.Menu) {
			k := key
			if open {
				if m.Item(a.tr("折叠此分组", "Collapse Group")).Chosen() {
					a.branchPickerCollapsed[k] = true
				}
			} else {
				if m.Item(a.tr("展开此分组", "Expand Group")).Chosen() {
					a.branchPickerCollapsed[k] = false
				}
			}
		})
		if row.Clicked() && !forceOpen {
			a.branchPickerCollapsed[key] = open
		}
		if open {
			ui.Column(c.Key("bpdb:" + key)).FillWidth().Gap(1).Children(func() {
				a.renderBranchPickerTree(c, p, d, infoByName, scope, depth+1, isRemote, forceOpen)
			})
		}
	}

	if len(node.Items) > 0 {
		for _, it := range node.Items {
			if it.Leaf != nil {
				renderLeaf(*it.Leaf)
			} else if it.Dir != nil {
				renderDir(it.Dir)
			}
		}
		return
	}
	for _, lf := range node.Leaves {
		renderLeaf(lf)
	}
	for _, d := range node.Dirs {
		renderDir(d)
	}
}

// branchPickerActionPane renders the right-hand IntelliJ IDEA-style contextual
// action panel for the selected branch so users can inspect and choose actions
// safely without accidentally checking out on click.
func (a *App) branchPickerActionPane(c *ui.Context, p theme.Palette, info git.BranchInfo) {
	target := info.Name
	curBranch := strings.TrimSpace(a.gitStatus.Branch)
	isCur := !info.Remote && (info.Current || (curBranch != "" && target == curBranch))
	curLabel := curBranch
	if curLabel == "" {
		curLabel = "HEAD"
	}

	ui.Column(c.Key("bp-action-pane")).Width(260).Shrink(0).FillHeight().Background(p.GroupBg).
		BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
		// Selected Branch Header
		ui.Column(c).Padding(10, 12, 8, 12).Gap(4).FillWidth().
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
				if isCur {
					theme.DrawIcon(c, theme.IconCheck, 12, p.Accent)
				} else if info.Remote {
					theme.DrawIcon(c, theme.IconGlobe, 12, p.TextMuted)
				} else {
					theme.DrawIcon(c, theme.IconGit, 12, p.Accent)
				}
				kindLbl := a.tr("本地分支", "Local Branch")
				kindCol := p.Accent
				if isCur {
					kindLbl = a.tr("当前分支", "Current Branch")
				} else if info.Remote {
					kindLbl = a.tr("远程分支", "Remote Branch")
					kindCol = p.TextMuted
				}
				ui.Text(c, kindLbl).FontSize(10.5).Bold().TextColor(kindCol).Grow(1).SingleLine()
				if wincIconBtn(c, p, "bpa-close", theme.IconClose, 18, false, false, a.tr("收起操作栏", "Close Actions")) {
					a.branchPickerSelected = ""
					a.branchPickerSelRemote = false
				}
			})
			ui.Text(c, target).FontSize(12).Bold().TextColor(p.Text).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(target)
			metaParts := make([]string, 0, 3)
			if info.Upstream != "" {
				metaParts = append(metaParts, "→ "+info.Upstream)
			}
			if info.Ahead > 0 {
				metaParts = append(metaParts, fmt.Sprintf("↑%d", info.Ahead))
			}
			if info.Behind > 0 {
				metaParts = append(metaParts, fmt.Sprintf("↓%d", info.Behind))
			}
			if info.TimeAgo != "" {
				metaParts = append(metaParts, info.TimeAgo)
			}
			if len(metaParts) > 0 {
				ui.Text(c, strings.Join(metaParts, " · ")).FontSize(10.5).TextColor(p.TextDim).MinWidth(0).SingleLine().Ellipsis("…")
			}
		})

		// Action Items List
		ui.Scroll(c.Key("bp-action-scroll")).Grow(1).FillWidth().Children(func() {
			ui.Column(c).Padding(6).Gap(1).FillWidth().Children(func() {
				actionItem := func(key string, icon theme.IconSpec, label string, disabled, danger bool, fn func()) {
					row := ui.Row(c.Key("bpa:"+key)).Height(28).Padding(0, 9).Gap(8).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Clip().
						Transition(theme.HoverTransition()).Tooltip(label)
					if !disabled {
						row.Cursor(ui.CursorPointer)
						if row.Hovered() {
							if danger {
								row.Background(p.Error.Alpha(0.12))
							} else {
								row.Background(p.Hover)
							}
						}
					}
					row.Children(func() {
						icCol := p.TextMuted
						txtCol := p.Text
						if disabled {
							icCol = p.TextDim.Alpha(0.55)
							txtCol = p.TextDim.Alpha(0.65)
						} else if danger {
							icCol = p.Error
							txtCol = p.Error
						}
						theme.DrawIcon(c, icon, 12, icCol)
						ui.Text(c, label).FontSize(11.5).TextColor(txtCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					})
					if !disabled && row.Clicked() {
						fn()
					}
				}
				sep := func() {
					ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(4, 4)
				}

				if !info.Remote {
					actionItem("checkout", theme.IconCheck, a.tr("检出分支 (Checkout)", "Checkout"), isCur, false, func() {
						a.branchPickerOpen = false
						a.checkoutBranch(target, false)
					})
					actionItem("co-rebase", theme.IconGit, fmt.Sprintf(a.tr("检出并变基到 '%s'", "Checkout & Rebase onto '%s'"), curLabel), isCur || curBranch == "", false, func() {
						a.branchPickerOpen = false
						a.checkoutAndRebaseBranchOntoCurrent(target)
					})
					actionItem("new-br", theme.IconPlus, a.tr("基于此分支新建分支...", "New Branch from Here..."), false, false, func() {
						a.openNewBranchFormFrom(target, false, "")
					})
					actionItem("new-wt", theme.IconFolder, a.tr("基于此分支新建工作树...", "New Worktree from Here..."), false, false, func() {
						a.openNewBranchFormFrom(target, true, "")
					})
					sep()
					canUpdate := isCur || strings.TrimSpace(info.Upstream) != ""
					actionItem("update", theme.IconPull, a.tr("拉取更新 (Update / Pull)", "Update / Pull"), !canUpdate, false, func() {
						a.branchPickerOpen = false
						a.updateBranch(target)
					})
					actionItem("push", theme.IconPush, a.tr("推送到远程 (Push)", "Push"), false, false, func() {
						a.branchPickerOpen = false
						a.pushBranch(target)
					})
					sep()
					actionItem("merge", theme.IconGit, fmt.Sprintf(a.tr("合并到 '%s' (Merge)", "Merge into '%s'"), curLabel), isCur, false, func() {
						a.branchPickerOpen = false
						a.mergeBranchIntoCurrent(target)
					})
					actionItem("rebase", theme.IconGit, fmt.Sprintf(a.tr("变基 '%s' 到此分支", "Rebase '%s' onto Here"), curLabel), isCur, false, func() {
						a.branchPickerOpen = false
						a.rebaseCurrentOnto(target)
					})
					actionItem("compare", theme.IconDiff, fmt.Sprintf(a.tr("与 '%s' 对比差异", "Compare with '%s'"), curLabel), isCur, false, func() {
						a.compareBranchWithCurrent(target)
					})
					actionItem("log", theme.IconHistory, a.tr("在 Git Log 中查看历史", "Show in Git Log"), false, false, func() {
						a.showBranchInGitLog(target)
					})
					sep()
					actionItem("rename", theme.IconCode, a.tr("重命名分支...", "Rename Branch..."), false, false, func() {
						a.openRenameBranchModal(target)
					})
					actionItem("copy", theme.IconCopy, a.tr("复制分支名", "Copy Branch Name"), false, false, func() {
						c.WriteClipboard(target)
						a.notifyToast(a.tr("已复制分支名", "Branch Copied"), target, "info")
					})
					sep()
					actionItem("delete", theme.IconClose, a.tr("删除本地分支 (Delete)", "Delete Branch"), isCur, false, func() {
						a.branchPickerOpen = false
						a.deleteLocalBranch(target, false)
					})
					actionItem("force-delete", theme.IconAlert, a.tr("强制删除分支 (Force Delete)", "Force Delete Branch"), isCur, true, func() {
						a.branchPickerOpen = false
						a.deleteLocalBranch(target, true)
					})
				} else {
					_, shortName, _ := git.SplitRemoteBranch(target)
					actionItem("checkout", theme.IconCheck, a.tr("检出为本地分支 (Checkout)", "Checkout"), false, false, func() {
						a.branchPickerOpen = false
						a.checkoutBranch(target, true)
					})
					actionItem("new-br", theme.IconPlus, a.tr("检出为新本地分支...", "New Branch from Here..."), false, false, func() {
						a.openNewBranchFormFrom(target, false, shortName)
					})
					actionItem("new-wt", theme.IconFolder, a.tr("基于此分支新建工作树...", "New Worktree from Here..."), false, false, func() {
						a.openNewBranchFormFrom(target, true, shortName)
					})
					sep()
					actionItem("merge", theme.IconGit, fmt.Sprintf(a.tr("合并到 '%s' (Merge)", "Merge into '%s'"), curLabel), false, false, func() {
						a.branchPickerOpen = false
						a.mergeBranchIntoCurrent(target)
					})
					actionItem("rebase", theme.IconGit, fmt.Sprintf(a.tr("变基 '%s' 到此分支", "Rebase '%s' onto Here"), curLabel), false, false, func() {
						a.branchPickerOpen = false
						a.rebaseCurrentOnto(target)
					})
					actionItem("compare", theme.IconDiff, fmt.Sprintf(a.tr("与 '%s' 对比差异", "Compare with '%s'"), curLabel), false, false, func() {
						a.compareBranchWithCurrent(target)
					})
					actionItem("log", theme.IconHistory, a.tr("在 Git Log 中查看历史", "Show in Git Log"), false, false, func() {
						a.showBranchInGitLog(target)
					})
					sep()
					actionItem("copy", theme.IconCopy, a.tr("复制分支名", "Copy Branch Name"), false, false, func() {
						c.WriteClipboard(target)
						a.notifyToast(a.tr("已复制分支名", "Branch Copied"), target, "info")
					})
					sep()
					actionItem("del-remote", theme.IconAlert, a.tr("删除远程分支 (Delete Remote)", "Delete Remote Branch"), false, true, func() {
						a.branchPickerOpen = false
						a.deleteRemoteBranch(target)
					})
				}
			})
		})
	})
}

// branchRenameModal renders the global Rename Branch dialog reachable from both
// the Branch Picker popup and the Git Log branch tree.
func (a *App) branchRenameModal(c *ui.Context, p theme.Palette) {
	if !a.branchRenameOpen {
		return
	}
	wincFloatingCard(c, p, &a.branchRenameOpen, 380, func() {
		ui.Column(c).FillWidth().Padding(14).Gap(10).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, a.tr("重命名分支", "Rename Branch")).FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "br-ren-close", theme.IconClose, 20, false, false, a.tr("关闭", "Close")) {
					a.branchRenameOpen = false
				}
			})
			ui.Text(c, a.tr("原分支名: ", "Current: ")+a.branchRenameOld).FontSize(11).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			inp := ui.TextInput(c.Key("br-ren-input"), &a.branchRenameNew).FillWidth().AutoFocus().
				Placeholder(a.tr("输入新分支名称", "New branch name"))
			submit := func() {
				oldName := strings.TrimSpace(a.branchRenameOld)
				newName := strings.TrimSpace(a.branchRenameNew)
				if newName == "" || newName == oldName {
					a.branchRenameOpen = false
					return
				}
				a.branchRenameOpen = false
				a.runGitOp(a.tr("重命名分支 ", "Rename ")+oldName, func(ctx context.Context) error {
					return a.gitRepo.RenameBranch(ctx, oldName, newName)
				})
			}
			if inp.Submitted() {
				submit()
			}
			ui.Row(c).FillWidth().Justify(ui.End).Gap(6).Children(func() {
				if wincPillBtn(c, p, "br-ren-cancel", a.tr("取消", "Cancel"), false) {
					a.branchRenameOpen = false
				}
				if wincPillBtn(c, p, "br-ren-ok", a.tr("重命名", "Rename"), true) {
					submit()
				}
			})
		})
	})
}

// newBranchModal renders Winc's New Branch / New Worktree creation form dialog.
func (a *App) newBranchModal(c *ui.Context, p theme.Palette) {
	if !a.newBranchOpen {
		return
	}
	wincDialog(c, p, &a.newBranchOpen, 430, 0, true, func() {
		ui.Column(c).FillWidth().Children(func() {
			title := a.tr("新建分支 (New Branch)", "New Branch")
			if a.newBranchIsWT {
				title = a.tr("新建 Git Worktree", "New Git Worktree")
			}
			ui.Row(c).Height(40).Padding(0, 14).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, title).FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "nb-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.newBranchOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(12).FillWidth().Children(func() {
				ui.Column(c).Gap(4).FillWidth().Children(func() {
					ui.Text(c, a.tr("分支名称（支持 / 自动在分支树中分组，如 feat/mcp-dap）", "Branch name (use / to group in branch tree, e.g. feat/mcp-dap)")).FontSize(11.5).TextColor(p.TextMuted)
					ui.TextInput(c, &a.newBranchName).FillWidth().AutoFocus().Placeholder("feat/my-feature")
				})
				ui.Column(c).Gap(4).FillWidth().Children(func() {
					ui.Text(c, a.tr("基准分支 / Commit (Base)", "Base Branch / Commit")).FontSize(11.5).TextColor(p.TextMuted)
					ui.TextInput(c, &a.newBranchBase).FillWidth().Placeholder("main")
				})
				if a.newBranchIsWT {
					ui.Column(c).Gap(4).FillWidth().Children(func() {
						ui.Text(c, a.tr("Worktree 目录路径", "Worktree Directory Path")).FontSize(11.5).TextColor(p.TextMuted)
						ui.TextInput(c, &a.newBranchWTPath).FillWidth().Placeholder("../repo-wt")
					})
				} else {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Checkbox(c, &a.newBranchCheckout, a.tr("创建后立即切换到该分支", "Checkout immediately after creation"))
					})
				}

				ui.Row(c).Gap(8).Justify(ui.End).FillWidth().Padding(4, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "nb-cancel", a.tr("取消", "Cancel"), false) {
						a.newBranchOpen = false
					}
					if wincPillBtn(c, p, "nb-ok", a.tr("创建", "Create"), true) || c.Shortcut(0, ui.KeyEnter) {
						name := strings.TrimSpace(a.newBranchName)
						base := strings.TrimSpace(a.newBranchBase)
						if name == "" {
							a.statusMsg = a.tr("请输入分支名称", "Please enter a branch name")
							return
						}
						isWT := a.newBranchIsWT
						wtPath := strings.TrimSpace(a.newBranchWTPath)
						doCo := a.newBranchCheckout
						a.newBranchOpen = false
						if isWT {
							if wtPath == "" {
								wtPath = filepath.Join("..", strings.ReplaceAll(name, "/", "-"))
							}
							a.runGitOp(a.tr("创建 Worktree ", "Create Worktree ")+name, func(ctx context.Context) error {
								return a.gitRepo.CreateWorktree(ctx, wtPath, name, base)
							})
						} else {
							a.runGitOp(a.tr("创建分支 ", "Create Branch ")+name, func(ctx context.Context) error {
								return a.gitRepo.CreateBranch(ctx, name, base, doCo)
							})
						}
					}
				})
			})
		})
	})
}
