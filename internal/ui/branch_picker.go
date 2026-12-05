package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
)

func (a *App) openBranchPickerModal() {
	a.branchPickerOpen = true
	a.branchPickerQuery = ""
	a.refreshGit()
}

func (a *App) openNewBranchForm(isWorktree bool) {
	a.branchPickerOpen = false
	a.newBranchOpen = true
	a.newBranchIsWT = isWorktree
	a.newBranchName = ""
	a.newBranchBase = a.gitStatus.Branch
	if a.newBranchBase == "" {
		a.newBranchBase = "HEAD"
	}
	a.newBranchCheckout = true
	a.newBranchWTPath = filepath.Join("..", filepath.Base(a.eng.RootDir())+"-wt")
}

// branchPickerModal renders Winc's Branch Picker Popover (view/git/picker.rs):
// search bar, Pull / Push / Fetch / New Branch / New Worktree, local & remote branches with Merge.
func (a *App) branchPickerModal(c *ui.Context, p theme.Palette) {
	if !a.branchPickerOpen {
		return
	}
	wincFloatingCard(c, p, &a.branchPickerOpen, 350, func() {
		ui.Column(c).Height(440).FillWidth().Children(func() {
			ui.Row(c).Padding(8, 10).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconSearch, 13, p.TextMuted)
				ui.SearchField(c, &a.branchPickerQuery).Grow(1).AutoFocus().Placeholder("搜索或切换分支...")
				if wincIconBtn(c, p, "bp-close", theme.IconClose, 20, false, false, "关闭") {
					a.branchPickerOpen = false
				}
			})

			q := strings.ToLower(strings.TrimSpace(a.branchPickerQuery))

			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(6).Gap(2).FillWidth().Children(func() {
					// Quick Git Actions when query is empty
					if q == "" {
						actRow := func(key, icon, title, right string, col ui.Color, fn func()) {
							r := ui.Row(c.Key(key)).Height(28).Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
							if r.Hovered() {
								r.Background(p.Hover)
							}
							r.Children(func() {
								ui.Text(c, icon).FontSize(12).Bold().TextColor(col)
								ui.Text(c, title).FontSize(12).TextColor(p.Text).Grow(1)
								if right != "" {
									ui.Text(c, right).FontSize(11).TextColor(col)
								}
							})
							if r.Clicked() {
								a.branchPickerOpen = false
								fn()
							}
						}
						actRow("bp-pull", "↓", "拉取远程 (Pull)", fmt.Sprintf("↓%d", a.gitStatus.Behind), p.Accent, func() {
							a.runGitOp("Git Pull", func(ctx context.Context) error { return a.gitRepo.Pull(ctx) })
						})
						actRow("bp-push", "↑", "推送远程 (Push)", fmt.Sprintf("↑%d", a.gitStatus.Ahead), p.GitAdd, func() {
							a.runGitOp("Git Push", func(ctx context.Context) error { return a.gitRepo.Push(ctx) })
						})
						actRow("bp-fetch", "↻", "获取远程更新 (Fetch)", "", p.TextMuted, func() {
							a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
						})
						actRow("bp-new", "+", "新建分支 (New Branch)...", "", p.Accent, func() {
							a.openNewBranchForm(false)
						})
						actRow("bp-wt", "⊞", "新建工作树 (New Worktree)...", "", p.AIViolet, func() {
							a.openNewBranchForm(true)
						})
						ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(4, 0)
					}

					// Local Branches
					ui.Textf(c, "本地分支 (%d)", len(a.gitLocalBranches)).FontSize(10.5).Bold().TextColor(p.TextDim).Padding(3, 8)
					for _, br := range a.gitLocalBranches {
						b := br
						if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
							continue
						}
						r := ui.Row(c.Key("bpl:"+b.Name)).Height(28).Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if b.Current {
							r.Background(p.Selected)
						} else if r.Hovered() {
							r.Background(p.Hover)
						}
						var mergedClicked bool
						r.Children(func() {
							mark := " "
							if b.Current {
								mark = "✓"
							}
							ui.Text(c, mark).FontSize(11).Bold().TextColor(p.Accent)
							ui.Text(c, b.Name).FontSize(12).TextColor(p.Text).Grow(1)
							ui.Text(c, b.TimeAgo).FontSize(10.5).TextColor(p.TextDim)
							if !b.Current {
								if wincPillBtn(c, p, "bpm:"+b.Name, "合并", false) {
									mergedClicked = true
									target := b.Name
									a.branchPickerOpen = false
									a.runGitOp("合并 "+target, func(ctx context.Context) error {
										err := a.gitRepo.Merge(ctx, target)
										if err != nil {
											st := a.gitRepo.Status(ctx)
											if len(st.Conflicts) > 0 && a.win != nil {
												a.win.Update(func() {
													a.gitStatus = st
													a.openConflictsDialog()
												})
												return fmt.Errorf("发现 %d 个冲突文件，请解决冲突", len(st.Conflicts))
											}
										}
										return err
									})
								}
							}
						})
						if r.Clicked() && !mergedClicked && !b.Current {
							target := b.Name
							a.branchPickerOpen = false
							a.runGitOp("切换分支 "+target, func(ctx context.Context) error { return a.gitRepo.Checkout(ctx, target) })
						}
					}

					// Remote Branches
					if len(a.gitRemoteBranches) > 0 {
						ui.Box(c).Height(1).FillWidth().Background(p.Border).Margin(5, 0)
						ui.Textf(c, "远程分支 (%d)", len(a.gitRemoteBranches)).FontSize(10.5).Bold().TextColor(p.TextDim).Padding(3, 8)
						for _, br := range a.gitRemoteBranches {
							b := br
							if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
								continue
							}
							r := ui.Row(c.Key("bpr:"+b.Name)).Height(27).Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
							if r.Hovered() {
								r.Background(p.Hover)
							}
							r.Children(func() {
								ui.Text(c, "☁").FontSize(11).TextColor(p.TextDim)
								ui.Text(c, b.Name).FontSize(11.5).TextColor(p.TextMuted).Grow(1)
								ui.Text(c, b.TimeAgo).FontSize(10.5).TextColor(p.TextDim)
							})
							if r.Clicked() {
								localName := b.Name
								if idx := strings.IndexByte(localName, '/'); idx >= 0 {
									localName = localName[idx+1:]
								}
								a.branchPickerOpen = false
								a.runGitOp("检出远程分支 "+localName, func(ctx context.Context) error { return a.gitRepo.Checkout(ctx, localName) })
							}
						}
					}
				})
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
			title := "新建分支 (New Branch)"
			if a.newBranchIsWT {
				title = "新建 Git Worktree"
			}
			ui.Row(c).Height(40).Padding(0, 14).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, title).FontSize(13).Bold().TextColor(p.Text).Grow(1)
				if wincIconBtn(c, p, "nb-close", theme.IconClose, 22, false, false, "关闭") {
					a.newBranchOpen = false
				}
			})

			ui.Column(c).Padding(16).Gap(12).FillWidth().Children(func() {
				ui.Column(c).Gap(4).FillWidth().Children(func() {
					ui.Text(c, "分支名称（支持 / 自动在分支树中分组，如 feat/mcp-dap）").FontSize(11.5).TextColor(p.TextMuted)
					ui.TextInput(c, &a.newBranchName).FillWidth().AutoFocus().Placeholder("feat/my-feature")
				})
				ui.Column(c).Gap(4).FillWidth().Children(func() {
					ui.Text(c, "基准分支 / Commit (Base)").FontSize(11.5).TextColor(p.TextMuted)
					ui.TextInput(c, &a.newBranchBase).FillWidth().Placeholder("main")
				})
				if a.newBranchIsWT {
					ui.Column(c).Gap(4).FillWidth().Children(func() {
						ui.Text(c, "Worktree 目录路径").FontSize(11.5).TextColor(p.TextMuted)
						ui.TextInput(c, &a.newBranchWTPath).FillWidth().Placeholder("../repo-wt")
					})
				} else {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Checkbox(c, &a.newBranchCheckout, "创建后立即切换到该分支")
					})
				}

				ui.Row(c).Gap(8).Justify(ui.End).FillWidth().Padding(4, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "nb-cancel", "取消", false) {
						a.newBranchOpen = false
					}
					if wincPillBtn(c, p, "nb-ok", "创建", true) || c.Shortcut(0, ui.KeyEnter) {
						name := strings.TrimSpace(a.newBranchName)
						base := strings.TrimSpace(a.newBranchBase)
						if name == "" {
							a.statusMsg = "请输入分支名称"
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
							a.runGitOp("创建 Worktree "+name, func(ctx context.Context) error {
								return a.gitRepo.CreateWorktree(ctx, wtPath, name, base)
							})
						} else {
							a.runGitOp("创建分支 "+name, func(ctx context.Context) error {
								return a.gitRepo.CreateBranch(ctx, name, base, doCo)
							})
						}
					}
				})
			})
		})
	})
}
