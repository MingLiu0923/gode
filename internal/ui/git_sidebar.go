package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/git"
	"gode/internal/theme"
)

// refreshGit asynchronously updates Git status, branches, worktrees, and log
// off the UI thread and publishes via Window.Update.
func (a *App) refreshGit() {
	if a.gitRepo == nil {
		return
	}
	run := func() (git.StatusSnapshot, []git.BranchInfo, []git.BranchInfo, []string, []git.WorktreeInfo, []git.Commit) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		st := a.gitRepo.Status(ctx)
		if !st.IsRepo {
			return st, nil, nil, nil, nil, nil
		}
		local, remote, tags, wts := a.gitRepo.Branches(ctx)
		commits := a.gitRepo.Log(ctx, 60, a.gitBranchFilter, a.gitLogQuery)
		return st, local, remote, tags, wts, commits
	}
	if a.win == nil {
		a.gitStatus, a.gitLocalBranches, a.gitRemoteBranches, a.gitTags, a.gitWorktrees, a.gitCommits = run()
		if a.gitSelectedSHA == "" && len(a.gitCommits) > 0 {
			a.gitSelectedSHA = a.gitCommits[0].SHA
			a.gitSelectedFiles = a.gitRepo.CommitFiles(context.Background(), a.gitSelectedSHA)
		}
		return
	}
	go func() {
		st, local, remote, tags, wts, commits := run()
		var selFiles []git.CommitFile
		selSHA := a.gitSelectedSHA
		if selSHA == "" && len(commits) > 0 {
			selSHA = commits[0].SHA
		}
		if selSHA != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			selFiles = a.gitRepo.CommitFiles(ctx, selSHA)
		}
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			a.gitStatus = st
			a.gitLocalBranches = local
			a.gitRemoteBranches = remote
			a.gitTags = tags
			a.gitWorktrees = wts
			a.gitCommits = commits
			if selSHA != "" {
				a.gitSelectedSHA = selSHA
				a.gitSelectedFiles = selFiles
			}
		})
	}()
}

// runGitOp executes a mutating git action off the UI thread, reports status, and refreshes Git state.
func (a *App) runGitOp(label string, fn func(ctx context.Context) error) {
	if a.gitRepo == nil {
		return
	}
	a.statusMsg = label + "..."
	execFn := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return fn(ctx)
	}
	if a.win == nil {
		if err := execFn(); err != nil {
			a.statusMsg = label + "失败: " + err.Error()
		} else {
			a.statusMsg = label + "完成"
		}
		a.refreshGit()
		return
	}
	go func() {
		err := execFn()
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = label + "失败: " + err.Error()
			} else {
				a.statusMsg = label + "完成"
			}
			a.refreshFiles()
			a.refreshGit()
			if a.page == 1 && a.gitDiffRelPath != "" {
				a.loadGitDiff(a.gitDiffRelPath, a.gitDiffStaged)
			}
		})
	}()
}

// changesSidebarBody renders Winc's full Git sidebar panel (View 2).
func (a *App) changesSidebarBody(c *ui.Context, p theme.Palette) {
	if !a.gitStatus.IsRepo {
		ui.Column(c).Fill().Center().Gap(6).Padding(16).Children(func() {
			theme.DrawIcon(c, theme.IconGit, 20, p.TextDim)
			ui.Text(c, "当前目录不是 Git 仓库").FontSize(12).Bold().TextColor(p.TextMuted)
		})
		return
	}
	st := a.gitStatus

	ui.Column(c).Fill().Children(func() {
		// Remote & Stash quick toolbar
		ui.Row(c).Padding(6, 8).Gap(4).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			pullLbl := "↓ Pull"
			if st.Behind > 0 {
				pullLbl = fmt.Sprintf("↓ Pull %d", st.Behind)
			}
			if wincPillBtn(c, p, "git-pull", pullLbl, false) {
				a.runGitOp("Git Pull", func(ctx context.Context) error { return a.gitRepo.Pull(ctx) })
			}
			pushLbl := "↑ Push"
			if st.Ahead > 0 {
				pushLbl = fmt.Sprintf("↑ Push %d", st.Ahead)
			}
			if wincPillBtn(c, p, "git-push", pushLbl, false) {
				a.runGitOp("Git Push", func(ctx context.Context) error { return a.gitRepo.Push(ctx) })
			}
			ui.Box(c).Grow(1)
			if wincIconBtn(c, p, "git-stash-btn", theme.IconStash, 22, false, false, "储藏当前更改 (Stash)") {
				a.runGitOp("Git Stash", func(ctx context.Context) error { return a.gitRepo.StashSave(ctx, "") })
			}
			if wincIconBtn(c, p, "git-log-btn", theme.IconGit, 22, a.showBottom && a.bottomTab == bottomGitLog, false, "打开 Git 日志与分支树 (⌘9)") {
				a.showBottom = true
				a.bottomTab = bottomGitLog
				a.refreshGit()
			}
		})

		// Commit box + Amend + Commit button
		ui.Column(c).Padding(8).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.TextArea(c, &a.gitCommitMsg).FillWidth().Height(52).Label("输入提交信息...")
			ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
				lbl := fmt.Sprintf("提交 (%d)", len(st.Staged))
				if a.gitAmend {
					lbl = "Amend 提交"
				}
				if wincPillBtn(c, p, "git-commit-go", lbl, true) {
					msg := strings.TrimSpace(a.gitCommitMsg)
					if msg == "" {
						a.statusMsg = "请先输入提交信息"
					} else if len(st.Staged) == 0 && !a.gitAmend {
						a.statusMsg = "请先点击 + 暂存需要提交的文件"
					} else {
						amend := a.gitAmend
						a.gitCommitMsg = ""
						a.gitAmend = false
						a.runGitOp("Git Commit", func(ctx context.Context) error { return a.gitRepo.Commit(ctx, msg, amend) })
					}
				}
				ui.Box(c).Grow(1)
				ui.Checkbox(c, &a.gitAmend, "Amend")
			})
		})

		// Scrollable Conflicts + Staged + Unstaged + Stashes
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).Padding(6, 6, 14, 6).Gap(2).FillWidth().Children(func() {
				// 1. Merge Conflicts (IDEA Conflicts Dialog + 3-Way Merge!)
				if len(st.Conflicts) > 0 {
					ui.Row(c).Height(24).Padding(0, 6).AlignItems(ui.Center).Children(func() {
						ui.Textf(c, "合并冲突 (%d)", len(st.Conflicts)).FontSize(11).Bold().TextColor(p.Error).Grow(1)
						if wincPillBtn(c, p, "git-resolve-all", "解决冲突...", false) {
							a.openConflictsDialog()
						}
					})
					for _, f := range st.Conflicts {
						cf := f
						row := ui.Row(c.Key("cf:"+cf.RelPath)).Height(25).Padding(0, 8).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							ui.Text(c, "!").FontSize(11).Bold().TextColor(p.Error)
							theme.DrawFileIcon(c, filepath.Base(cf.RelPath), p)
							ui.Text(c, filepath.Base(cf.RelPath)).FontSize(12).Bold().TextColor(p.Error).Grow(1)
							ui.Text(c, "冲突").FontSize(10).Bold().TextColor(p.Error)
						})
						row.ContextMenu(func(m *ui.Menu) {
							if m.Item("打开 IDEA 三栏合并...").Chosen() {
								a.openIdeaMergeModal(cf.RelPath)
							}
							m.Separator()
							if m.Item("采用本地版本 (Accept Yours)").Chosen() {
								rel := cf.RelPath
								a.runGitOp("保留本地 "+filepath.Base(rel), func(ctx context.Context) error {
									return a.gitRepo.ResolveSideQuickly(ctx, rel, "ours")
								})
							}
							if m.Item("采用远程版本 (Accept Theirs)").Chosen() {
								rel := cf.RelPath
								a.runGitOp("保留远程 "+filepath.Base(rel), func(ctx context.Context) error {
									return a.gitRepo.ResolveSideQuickly(ctx, rel, "theirs")
								})
							}
							m.Separator()
							if m.Item("打开源文件").Chosen() {
								a.openFileTab(filepath.Join(a.gitRepo.Root(), filepath.FromSlash(cf.RelPath)))
							}
							if m.Item("复制相对路径").Chosen() {
								c.WriteClipboard(cf.RelPath)
								a.statusMsg = "已复制 " + cf.RelPath
							}
						})
						if row.Clicked() {
							a.openIdeaMergeModal(cf.RelPath)
						}
					}
				}

				// 2. Staged
				ui.Row(c).Height(24).Padding(6, 6, 0, 6).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "已暂存 (%d)", len(st.Staged)).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
					if len(st.Staged) > 0 {
						if wincPillBtn(c, p, "git-unstage-all", "全部取消", false) {
							a.runGitOp("取消全部暂存", func(ctx context.Context) error { return a.gitRepo.UnstageAll(ctx) })
						}
					}
				})
				if len(st.Staged) == 0 {
					ui.Text(c, "无暂存文件").FontSize(11).TextColor(p.TextDim).Padding(2, 10)
				}
				for _, f := range st.Staged {
					a.gitFileRow(c, p, f, true)
				}

				// 3. Unstaged
				ui.Row(c).Height(24).Padding(8, 6, 0, 6).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "未暂存改动 (%d)", len(st.Unstaged)).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
					if len(st.Unstaged) > 0 {
						if wincPillBtn(c, p, "git-stage-all", "全部暂存", false) {
							a.runGitOp("全部暂存", func(ctx context.Context) error { return a.gitRepo.StageAll(ctx) })
						}
					}
				})
				if len(st.Unstaged) == 0 {
					ui.Text(c, "工作区干净 ✓").FontSize(11).TextColor(p.TextDim).Padding(2, 10)
				}
				for _, f := range st.Unstaged {
					a.gitFileRow(c, p, f, false)
				}

				// 4. Stashes
				ui.Row(c).Height(24).Padding(10, 6, 0, 6).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "储藏 Stashes (%d)", len(st.Stashes)).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
					if wincPillBtn(c, p, "git-stash-new", "+ 储藏", false) {
						a.runGitOp("Git Stash", func(ctx context.Context) error { return a.gitRepo.StashSave(ctx, "") })
					}
				})
				if len(st.Stashes) == 0 {
					ui.Text(c, "无储藏记录").FontSize(11).TextColor(p.TextDim).Padding(2, 10)
				}
				for _, s := range st.Stashes {
					stItem := s
					sRow := ui.Row(c.Key("stash:"+stItem.ID)).Height(25).Padding(0, 8).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
					if sRow.Hovered() {
						sRow.Background(p.Hover)
					}
					sRow.Children(func() {
						ui.Text(c, stItem.ID).FontSize(10.5).Bold().TextColor(p.Accent)
						ui.Text(c, stItem.Message).FontSize(11).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if wincPillBtn(c, p, "pop:"+stItem.ID, "Pop", false) {
							a.runGitOp("弹出储藏 "+stItem.ID, func(ctx context.Context) error { return a.gitRepo.StashPop(ctx, stItem.ID) })
						}
					})
					sRow.ContextMenu(func(m *ui.Menu) {
						id := stItem.ID
						if m.Item("弹出并删除 (Pop)").Chosen() {
							a.runGitOp("弹出储藏 "+id, func(ctx context.Context) error { return a.gitRepo.StashPop(ctx, id) })
						}
						if m.Item("应用并保留 (Apply)").Chosen() {
							a.runGitOp("应用储藏 "+id, func(ctx context.Context) error { return a.gitRepo.StashApply(ctx, id) })
						}
						m.Separator()
						if m.Item("删除储藏 (Drop)").Danger().Chosen() {
							a.runGitOp("删除储藏 "+id, func(ctx context.Context) error { return a.gitRepo.StashDrop(ctx, id) })
						}
					})
				}
			})
		})
	})
}

func (a *App) gitFileRow(c *ui.Context, p theme.Palette, f git.FileStatus, staged bool) {
	prefix := "u:"
	if staged {
		prefix = "s:"
	}
	row := ui.Row(c.Key(prefix+f.RelPath)).Height(25).Padding(0, 6).Gap(5).AlignItems(ui.Center).Radius(theme.RadiusRow)
	if a.page == 1 && a.gitDiffRelPath == f.RelPath && a.gitDiffStaged == staged {
		row.Background(p.Selected)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}

	var acted bool
	row.Children(func() {
		theme.DrawFileIcon(c, filepath.Base(f.RelPath), p)
		col := p.GitMod
		switch f.Code {
		case "A", "?":
			col = p.GitAdd
		case "D":
			col = p.GitDel
		}
		ui.Text(c, filepath.Base(f.RelPath)).FontSize(12).TextColor(col).Grow(1)
		ui.Text(c, f.Code).FontSize(10).Bold().TextColor(col)

		if !staged {
			if wincIconBtn(c, p, "disc:"+f.RelPath, theme.IconClock, 18, false, false, "还原工作区修改") {
				acted = true
				rel := f.RelPath
				a.runGitOp("还原 "+filepath.Base(rel), func(ctx context.Context) error { return a.gitRepo.Discard(ctx, rel) })
			}
			if wincIconBtn(c, p, "stg:"+f.RelPath, theme.IconPlus, 18, false, false, "暂存文件") {
				acted = true
				rel := f.RelPath
				a.runGitOp("暂存 "+filepath.Base(rel), func(ctx context.Context) error { return a.gitRepo.Stage(ctx, rel) })
			}
		} else {
			if wincIconBtn(c, p, "unstg:"+f.RelPath, theme.IconClose, 18, false, false, "取消暂存") {
				acted = true
				rel := f.RelPath
				a.runGitOp("取消暂存 "+filepath.Base(rel), func(ctx context.Context) error { return a.gitRepo.Unstage(ctx, rel) })
			}
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		rel := f.RelPath
		abs := filepath.Join(a.gitRepo.Root(), filepath.FromSlash(rel))
		if m.Item("审阅文件 Diff").Chosen() {
			a.openFileTab(abs)
			a.page = 1
			a.loadGitDiff(rel, staged)
		}
		if m.Item("打开源文件").Chosen() {
			a.openFileTab(abs)
			a.page = 0
		}
		m.Separator()
		if staged {
			if m.Item("取消暂存 (Unstage)").Chosen() {
				a.runGitOp("取消暂存 "+filepath.Base(rel), func(ctx context.Context) error { return a.gitRepo.Unstage(ctx, rel) })
			}
		} else {
			if m.Item("暂存文件 (Stage)").Chosen() {
				a.runGitOp("暂存 "+filepath.Base(rel), func(ctx context.Context) error { return a.gitRepo.Stage(ctx, rel) })
			}
			if m.Item("丢弃工作区修改 (Discard)").Danger().Chosen() {
				a.runGitOp("还原 "+filepath.Base(rel), func(ctx context.Context) error { return a.gitRepo.Discard(ctx, rel) })
			}
		}
		m.Separator()
		if m.Item("在文件树中定位").Chosen() {
			a.showSidebar = true
			a.sidebarTab = 0
			a.revealFileInTree(rel)
		}
		if m.Item("复制相对路径").Chosen() {
			c.WriteClipboard(rel)
			a.statusMsg = "已复制 " + rel
		}
	})
	if row.Clicked() && !acted {
		abs := filepath.Join(a.gitRepo.Root(), filepath.FromSlash(f.RelPath))
		a.openFileTab(abs)
		a.page = 1
		a.loadGitDiff(f.RelPath, staged)
	}
}
