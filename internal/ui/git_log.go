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

var laneColors = []ui.Color{
	ui.Hex("#548AF7"),
	ui.Hex("#73BD79"),
	ui.Hex("#A78BFA"),
	ui.Hex("#F59E0B"),
	ui.Hex("#F75464"),
}

func (a *App) selectGitCommit(sha string) {
	a.gitSelectedSHA = sha
	if a.gitRepo == nil || sha == "" {
		return
	}
	if a.win == nil {
		a.gitSelectedFiles = a.gitRepo.CommitFiles(context.Background(), sha)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		files := a.gitRepo.CommitFiles(ctx, sha)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if a.gitSelectedSHA == sha {
				a.gitSelectedFiles = files
			}
		})
	}()
}

// gitLogPanelView renders Winc's 3-column Git Log panel:
// Left: Collapsible '/' prefix-grouped Branch Tree (Local / Remote / Tags / Worktrees)
// Center: GPU-drawn Commit Graph + Commit Rows + Search filter
// Right: Commit Detail Card (SHA, Cherry-Pick, New Branch, Changed Files -> Diff)
func (a *App) gitLogPanelView(c *ui.Context, p theme.Palette) {
	if !a.gitStatus.IsRepo {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, "当前工作区不是 Git 仓库").FontSize(12).TextColor(p.TextMuted)
		})
		return
	}

	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
		// Column 1: Collapsible Winc Branch Tree
		if a.branchTreeOpen {
			ui.Column(c).Width(215).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				ui.Row(c).Height(28).Padding(0, 8).Gap(5).AlignItems(ui.Center).Background(p.GroupBg).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					if wincIconBtn(c, p, "bt-hide", theme.IconSidebar, 20, false, false, "折叠分支树") {
						a.branchTreeOpen = false
					}
					ui.Text(c, "分支树").FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
					if wincPillBtn(c, p, "bt-new-br", "+ 分支", false) {
						a.openNewBranchForm(false)
					}
				})

				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(4).Gap(1).FillWidth().Children(func() {
						// All branches row
						allRow := ui.Row(c.Key("bt-all")).Height(23).Padding(0, 8).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if a.gitBranchFilter == "" || a.gitBranchFilter == "ALL" {
							allRow.Background(p.Selected)
						} else if allRow.Hovered() {
							allRow.Background(p.Hover)
						}
						allRow.Children(func() {
							ui.Text(c, "◉").FontSize(10.5).TextColor(p.Accent)
							ui.Text(c, "全部分支").FontSize(11.5).TextColor(p.Text).Grow(1)
							ui.Textf(c, "%d", len(a.gitCommits)).FontSize(10).TextColor(p.TextDim)
						})
						if allRow.Clicked() {
							a.gitBranchFilter = "ALL"
							a.refreshGit()
						}

						// Local branches ('/' prefix tree)
						localNames := make([]string, len(a.gitLocalBranches))
						for i, b := range a.gitLocalBranches {
							localNames[i] = b.Name
						}
						a.branchTreeGroup(c, p, "_local", fmt.Sprintf("本地分支 (%d)", len(localNames)), func() {
							a.renderPrefixTree(c, p, git.BuildPrefixTree(localNames), "local", 1, true)
						})

						// Remote branches ('/' prefix tree)
						remoteNames := make([]string, len(a.gitRemoteBranches))
						for i, b := range a.gitRemoteBranches {
							remoteNames[i] = b.Name
						}
						a.branchTreeGroup(c, p, "_remote", fmt.Sprintf("远程分支 (%d)", len(remoteNames)), func() {
							a.renderPrefixTree(c, p, git.BuildPrefixTree(remoteNames), "remote", 1, false)
						})

						// Tags
						if len(a.gitTags) > 0 {
							a.branchTreeGroup(c, p, "_tags", fmt.Sprintf("标签 Tags (%d)", len(a.gitTags)), func() {
								for _, tg := range a.gitTags {
									tag := tg
									r := ui.Row(c.Key("btag:"+tag)).Height(22).Padding(0, 8, 0, 22).Gap(5).AlignItems(ui.Center).Radius(theme.RadiusRow)
									if a.gitBranchFilter == tag {
										r.Background(p.Selected)
									} else if r.Hovered() {
										r.Background(p.Hover)
									}
									r.Children(func() {
										ui.Text(c, "#").FontSize(10.5).Bold().TextColor(p.Warning)
										ui.Text(c, tag).FontSize(11.5).TextColor(p.Text).Grow(1)
									})
									if r.Clicked() {
										a.gitBranchFilter = tag
										a.refreshGit()
									}
								}
							})
						}

						// Worktrees
						if len(a.gitWorktrees) > 0 {
							a.branchTreeGroup(c, p, "_wt", fmt.Sprintf("工作树 Worktrees (%d)", len(a.gitWorktrees)), func() {
								for _, wt := range a.gitWorktrees {
									w := wt
									r := ui.Row(c.Key("bwt:"+w.Path)).Height(22).Padding(0, 8, 0, 22).Gap(5).AlignItems(ui.Center).Radius(theme.RadiusRow)
									if r.Hovered() {
										r.Background(p.Hover)
									}
									r.Children(func() {
										ui.Text(c, "⊞").FontSize(10.5).TextColor(p.AIViolet)
										ui.Text(c, w.Name).FontSize(11.5).TextColor(p.Text).Grow(1)
										ui.Text(c, w.Branch).FontSize(10).TextColor(p.TextDim)
									})
									if r.Clicked() {
										a.statusMsg = "Worktree 路径: " + w.Path
									}
								}
							})
						}
					})
				})
			})
		}

		// Column 2: Commit Graph + Search
		ui.Column(c).Grow(1.5).MinWidth(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
			prevQ := a.gitLogQuery
			ui.Row(c).Height(28).Padding(0, 8).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				if !a.branchTreeOpen {
					if wincIconBtn(c, p, "bt-show", theme.IconSidebar, 20, false, false, "展开分支树") {
						a.branchTreeOpen = true
					}
				}
				ui.Text(c, "提交历史图 · Commit Graph").FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
				ui.SearchField(c, &a.gitLogQuery).Width(200).Placeholder("按提交信息搜索...")
			})
			if a.gitLogQuery != prevQ {
				a.refreshGit()
			}

			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					if len(a.gitCommits) == 0 {
						ui.Text(c, "无匹配提交").FontSize(12).TextColor(p.TextDim).Padding(12)
						return
					}
					for idx, cm := range a.gitCommits {
						cmCopy := cm
						sel := cmCopy.SHA == a.gitSelectedSHA
						row := ui.Row(c.Key("cm:"+cmCopy.FullSHA)).Height(28).Padding(0, 10, 0, 4).Gap(6).AlignItems(ui.Center)
						if sel {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						isFirst := idx == 0
						isLast := idx == len(a.gitCommits)-1
						row.Children(func() {
							// GPU Commit Graph lane & node
							graph := ui.Box(c).Width(42).Height(28).Shrink(0)
							lane := cmCopy.Lane
							col := laneColors[lane%len(laneColors)]
							bgCard := p.CardBg
							graph.Draw(func(pt *ui.Painter, r ui.Rect) {
								cx := r.X + 10 + float32(lane)*8
								cy := r.Y + r.H/2
								if !isFirst {
									pt.Line(cx, r.Y, cx, cy, 1.8, col)
								}
								if !isLast {
									pt.Line(cx, cy, cx, r.Y+r.H, 1.8, col)
								}
								// Node circle with subtle card outline
								outer := &ui.Path{}
								outer.Circle(cx, cy, 4.8)
								pt.FillPath(outer, bgCard)
								dot := &ui.Path{}
								dot.Circle(cx, cy, 3.6)
								pt.FillPath(dot, col)
							})

							// Ref badges (HEAD -> branch, origin/main, tags)
							for ri, ref := range cmCopy.Refs {
								if ri >= 2 {
									break
								}
								rCol := p.Accent
								if strings.HasPrefix(ref, "origin/") {
									rCol = p.GitAdd
								} else if strings.HasPrefix(ref, "tag:") {
									rCol = p.Warning
								}
								ui.Row(c.Key(fmt.Sprintf("ref:%s:%d", cmCopy.SHA, ri))).Height(18).Padding(0, 6).Center().
									Radius(4).Background(rCol.Alpha(0.16)).BorderWidth(1).BorderColor(rCol.Alpha(0.45)).Children(func() {
									ui.Text(c, ref).FontSize(10).Bold().TextColor(rCol)
								})
							}

							ui.Text(c, cmCopy.Subject).FontSize(12).TextColor(p.Text).Grow(1)
							ui.Text(c, cmCopy.Author).FontSize(11).TextColor(p.TextMuted)
							ui.Text(c, cmCopy.TimeAgo).FontSize(10.5).TextColor(p.TextDim)
							ui.Text(c, cmCopy.SHA).FontSize(10.5).TextColor(p.Accent)
						})
						row.ContextMenu(func(m *ui.Menu) {
							sha := cmCopy.FullSHA
							short := cmCopy.SHA
							subj := cmCopy.Subject
							if m.Item("Cherry-pick 此提交").Chosen() {
								a.runGitOp("Cherry-pick "+short, func(ctx context.Context) error { return a.gitRepo.CherryPick(ctx, sha) })
							}
							if m.Item("从此提交新建分支...").Chosen() {
								a.openNewBranchForm(false)
								a.newBranchBase = short
							}
							m.Separator()
							if m.Item("复制完整 Commit SHA").Chosen() {
								c.WriteClipboard(sha)
								a.statusMsg = "已复制 " + sha
							}
							if m.Item("复制短 SHA (" + short + ")").Chosen() {
								c.WriteClipboard(short)
								a.statusMsg = "已复制 " + short
							}
							if m.Item("复制提交信息").Chosen() {
								c.WriteClipboard(subj)
								a.statusMsg = "已复制提交信息"
							}
						})
						if row.Clicked() {
							a.selectGitCommit(cmCopy.SHA)
						}
					}
				})
			})
		})

		// Column 3: Commit Detail Card
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Height(28).Padding(0, 10).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, "提交详情 & 变更文件").FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
				if a.gitSelectedSHA != "" {
					ui.Text(c, a.gitSelectedSHA).FontSize(10.5).Bold().TextColor(p.Accent)
				}
			})

			var selected *git.Commit
			for i := range a.gitCommits {
				if a.gitCommits[i].SHA == a.gitSelectedSHA {
					selected = &a.gitCommits[i]
					break
				}
			}
			if selected == nil {
				ui.Column(c).Grow(1).Center().Children(func() {
					ui.Text(c, "点击左侧任意提交查看详情").FontSize(12).TextColor(p.TextDim)
				})
				return
			}

			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(10, 12).Gap(8).FillWidth().Children(func() {
					ui.Text(c, selected.Subject).FontSize(12.5).Bold().TextColor(p.Text)
					ui.Textf(c, "%s · %s · %s", selected.Author, selected.TimeAgo, selected.SHA).FontSize(11).TextColor(p.TextMuted)
					ui.Row(c).Gap(6).Children(func() {
						sha := selected.SHA
						if wincPillBtn(c, p, "cm-cp:"+sha, "Cherry-Pick", false) {
							a.runGitOp("Cherry-Pick "+sha, func(ctx context.Context) error { return a.gitRepo.CherryPick(ctx, sha) })
						}
						if wincPillBtn(c, p, "cm-br:"+sha, "基于此新建分支", false) {
							a.openNewBranchForm(false)
							a.newBranchBase = sha
						}
					})
					ui.Textf(c, "变更文件 (%d)", len(a.gitSelectedFiles)).FontSize(10.5).Bold().TextColor(p.TextDim).Padding(4, 0, 0, 0)
					for _, cf := range a.gitSelectedFiles {
						f := cf
						r := ui.Row(c.Key("cfdet:"+f.RelPath)).Height(24).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if r.Hovered() {
							r.Background(p.Hover)
						}
						r.Children(func() {
							col := p.GitMod
							if f.Status == "A" {
								col = p.GitAdd
							} else if f.Status == "D" {
								col = p.Error
							}
							ui.Text(c, f.Status).FontSize(10).Bold().TextColor(col)
							ui.Text(c, f.RelPath).FontSize(11.5).TextColor(p.Text).Grow(1)
							ui.Textf(c, "+%d", f.Added).FontSize(10.5).TextColor(p.GitAdd)
							ui.Textf(c, "−%d", f.Deleted).FontSize(10.5).TextColor(p.Error)
						})
						if r.Clicked() {
							abs := filepath.Join(a.gitRepo.Root(), filepath.FromSlash(f.RelPath))
							a.openFileTab(abs)
							a.page = 1
							a.loadGitDiff(f.RelPath, false)
						}
					}
				})
			})
		})
	})
}

func (a *App) branchTreeGroup(c *ui.Context, p theme.Palette, key, title string, body func()) {
	open := !a.btCollapsed[key]
	head := ui.Row(c.Key("btg:"+key)).Height(22).Padding(0, 6).Gap(5).AlignItems(ui.Center).Radius(theme.RadiusRow)
	if head.Hovered() {
		head.Background(p.Hover)
	}
	head.Children(func() {
		chev := theme.IconChevR
		if open {
			chev = theme.IconChevD
		}
		theme.DrawIcon(c, chev, 9, p.TextDim)
		ui.Text(c, title).FontSize(10.5).Bold().TextColor(p.TextDim).Grow(1)
	})
	if head.Clicked() {
		a.btCollapsed[key] = open
	}
	if open {
		body()
	}
}

func (a *App) renderPrefixTree(c *ui.Context, p theme.Palette, node *git.PrefixNode, scope string, depth int, allowCheckout bool) {
	if node == nil {
		return
	}
	for _, dir := range node.Dirs {
		d := dir
		key := scope + "/" + d.FullPath
		open := !a.btCollapsed[key]
		pad := float32(6 + depth*12)
		row := ui.Row(c.Key("btd:"+key)).Height(22).Padding(0, 6, 0, pad).Gap(4).AlignItems(ui.Center).Radius(theme.RadiusRow)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			chev := theme.IconChevR
			if open {
				chev = theme.IconChevD
			}
			theme.DrawIcon(c, chev, 9, p.TextDim)
			ui.Text(c, d.Name+"/").FontSize(11.5).TextColor(p.TextMuted).Grow(1)
		})
		if row.Clicked() {
			a.btCollapsed[key] = open
		}
		if open {
			a.renderPrefixTree(c, p, d, scope, depth+1, allowCheckout)
		}
	}
	for _, leaf := range node.Leaves {
		lf := leaf
		pad := float32(10 + depth*12)
		isCur := allowCheckout && lf.Full == a.gitStatus.Branch
		isSel := a.gitBranchFilter == lf.Full
		row := ui.Row(c.Key("btl:"+scope+":"+lf.Full)).Height(23).Padding(0, 6, 0, pad).Gap(5).AlignItems(ui.Center).Radius(theme.RadiusRow)
		if isSel {
			row.Background(p.Selected)
		} else if row.Hovered() {
			row.Background(p.Hover)
		}
		var coClicked bool
		row.Children(func() {
			if isCur {
				ui.Text(c, "✓").FontSize(10.5).Bold().TextColor(p.Accent)
			} else {
				theme.DrawIcon(c, theme.IconGit, 11, p.TextDim)
			}
			txt := ui.Text(c, lf.Leaf).FontSize(11.5).TextColor(p.Text).Grow(1)
			if isCur {
				txt.Bold()
			}
			if allowCheckout && !isCur && row.Hovered() {
				if wincPillBtn(c, p, "btco:"+lf.Full, "切换", false) {
					coClicked = true
					target := lf.Full
					a.runGitOp("切换分支 "+target, func(ctx context.Context) error { return a.gitRepo.Checkout(ctx, target) })
				}
			}
		})
		row.ContextMenu(func(m *ui.Menu) {
			target := lf.Full
			if m.Item("切换到分支 " + target).Disabled(!allowCheckout || isCur).Chosen() {
				a.runGitOp("切换分支 "+target, func(ctx context.Context) error { return a.gitRepo.Checkout(ctx, target) })
			}
			if m.Item("按此分支筛选提交历史").Chosen() {
				a.gitBranchFilter = target
				a.refreshGit()
			}
			if m.Item("基于此分支新建分支...").Chosen() {
				a.openNewBranchForm(false)
				a.newBranchBase = target
			}
			if m.Item("合并到当前分支 (Merge)").Disabled(isCur).Chosen() {
				a.runGitOp("合并 "+target, func(ctx context.Context) error { return a.gitRepo.Merge(ctx, target) })
			}
			m.Separator()
			if m.Item("复制分支名").Chosen() {
				c.WriteClipboard(target)
				a.statusMsg = "已复制 " + target
			}
			if allowCheckout {
				if m.Item("删除本地分支").Disabled(isCur).Danger().Chosen() {
					a.runGitOp("删除分支 "+target, func(ctx context.Context) error { return a.gitRepo.DeleteBranch(ctx, target) })
				}
			}
		})
		if row.Clicked() && !coClicked {
			a.gitBranchFilter = lf.Full
			a.refreshGit()
		}
	}
}
