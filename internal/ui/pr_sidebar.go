package ui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/git"
	"gode/internal/pr"
	"gode/internal/theme"
)

// prSidebarBody renders the Pull Requests sidebar inside the Git panel, switching
// between the PR Inbox and the active PR's Changed Files directory tree.
func (a *App) prSidebarBody(c *ui.Context, p theme.Palette) {
	a.ensurePRState()
	root := a.activePRRepoRoot()
	cache := a.prRepoCacheFor(root)

	if !a.gitStatus.IsRepo && a.gitRepo == nil && a.pr.testProvider == nil && len(cache.PRs) == 0 && len(a.pr.tabs) == 0 {
		ui.Column(c.Key("pr-sb-norepo")).Grow(1).FillWidth().MinHeight(0).Center().Gap(6).Padding(16).Children(func() {
			theme.DrawIcon(c, theme.IconPR, 20, p.TextDim)
			ui.Text(c, a.tr("当前目录不是 Git 仓库", "Not a Git repository")).FontSize(12).Bold().TextColor(p.TextMuted)
		})
		return
	}

	// Guarded one-shot lazy initial load when entering the PR sidebar for the first time.
	if !cache.Loading && cache.LoadedAt.IsZero() && cache.Err == "" && a.gitRepo != nil && (a.win != nil || a.pr.testProvider != nil) {
		a.refreshPRList(false)
	}

	if a.pr.sidebarView == prSidebarViewFiles {
		if pt := a.activePRTab(); pt != nil {
			a.prFilesSidebarBody(c, p, pt)
			return
		}
		a.pr.sidebarView = prSidebarViewInbox
	}

	a.prInboxSidebarBody(c, p, root, cache)
}

type prFileTreeEntry struct {
	Idx  int
	File git.FileDiffData
}

// prViewedCheckbox draws a crisp 14x14 emerald checkbox for marking PR files as viewed.
func prViewedCheckbox(c *ui.Context, p theme.Palette, key string, checked bool, tip string) bool {
	box := ui.Box(c.Key(key)).Width(14).Height(14).Shrink(0).Radius(3.5).
		Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if tip != "" {
		box.Label(tip).Tooltip(tip)
	}
	hovered := box.Hovered()
	borderCol := p.TextDim.Alpha(0.75)
	if hovered {
		borderCol = p.GitAdd
	}
	fillCol := p.GitAdd
	if checked && hovered {
		fillCol = p.GitAdd.Alpha(0.88)
	}
	checkCol := ui.Hex("#FFFFFF")
	if p.Dark {
		checkCol = ui.Hex("#14161A")
	}
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		if checked {
			pt.Fill(r, fillCol, 3.5)
			chk := &ui.Path{}
			chk.Cap(ui.RoundCap)
			chk.MoveTo(r.X+3.2, r.Y+7.2)
			chk.LineTo(r.X+5.9, r.Y+10.0)
			chk.LineTo(r.X+10.9, r.Y+4.3)
			pt.StrokePath(chk, 1.65, checkCol)
		} else {
			if hovered {
				pt.Fill(r, p.Hover, 3.5)
			}
			pt.Stroke(r, borderCol, 3.5, 1.2)
		}
	})
	return box.Clicked()
}

// prFilesSidebarBody renders the directory-grouped Changed Files tree for the active PR tab.
func (a *App) prFilesSidebarBody(c *ui.Context, p theme.Palette, pt *prTab) {
	if pt.ViewedFiles == nil {
		pt.ViewedFiles = make(map[string]bool)
	}
	if pt.DirCollapsed == nil {
		pt.DirCollapsed = make(map[string]bool)
	}

	totalCount := len(pt.Files)
	viewedCount := 0
	for _, f := range pt.Files {
		if pt.ViewedFiles[f.RelPath] {
			viewedCount++
		}
	}

	pendingByFile := make(map[string]int)
	unresolvedByFile := make(map[string]int)
	if pt.Detail != nil {
		for _, th := range pt.Detail.Threads {
			norm := filepath.ToSlash(strings.TrimSpace(th.Path))
			if norm == "" {
				continue
			}
			if th.IsPending {
				pendingByFile[norm]++
			} else if !th.IsResolved {
				unresolvedByFile[norm]++
			}
		}
	}

	ui.Column(c.Key("pr-files-sb")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// 1. Top Header: PR #N · Files (count), emerald viewed ratio, 4px progress bar, search filter
		ui.Column(c.Key("pr-files-hdr")).FillWidth().Shrink(0).Padding(8, 8, 7, 8).Gap(6).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("PR #%d · %s (%d)", pt.Number, a.tr("文件", "Files"), totalCount)).
					FontSize(11.5).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, fmt.Sprintf("%d / %d %s", viewedCount, totalCount, a.tr("已读", "viewed"))).
					FontSize(10.5).Bold().TextColor(p.GitAdd).Shrink(0).SingleLine()
			})

			// Sleek 4px emerald viewed progress bar
			pct := float32(0)
			if totalCount > 0 {
				pct = float32(viewedCount) * 100 / float32(totalCount)
			}
			ui.Row(c.Key("pr-files-prog-track")).FillWidth().Height(4).Radius(2).Background(p.Hover).Clip().Children(func() {
				if pct > 0 {
					ui.Box(c.Key("pr-files-prog-fill")).FillHeight().WidthPercent(pct).Radius(2).Background(p.GitAdd)
				}
			})

			ui.SearchField(c.Key("pr-files-filter"), &pt.FileFilter).FillWidth().Height(22).
				Placeholder(a.tr("筛选变更文件...", "Filter changed files..."))
		})

		// 2. Scrollable compacted directory tree
		query := strings.ToLower(strings.TrimSpace(pt.FileFilter))
		filtered := make([]prFileTreeEntry, 0, len(pt.Files))
		for idx, f := range pt.Files {
			if query != "" && !strings.Contains(strings.ToLower(f.RelPath), query) {
				continue
			}
			filtered = append(filtered, prFileTreeEntry{Idx: idx, File: f})
		}

		ui.Scroll(c.Key("pr-files-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).Padding(4, 6, 8, 6).Gap(1).FillWidth().Children(func() {
				if pt.Loading && len(pt.Files) == 0 {
					ui.Column(c.Key("pr-files-loading")).FillWidth().Padding(24, 10).Center().Gap(8).Children(func() {
						wincSpinner(c, 16, p.Accent)
						ui.Text(c, a.tr("正在加载变更文件...", "Loading changed files...")).FontSize(11.5).TextColor(p.TextMuted)
					})
					return
				}
				if len(pt.Files) == 0 {
					ui.Column(c.Key("pr-files-empty")).FillWidth().Padding(24, 10).Center().Gap(4).Children(func() {
						ui.Text(c, a.tr("该 PR 暂无变更文件", "No changed files in this PR")).FontSize(11.5).TextColor(p.TextDim)
					})
					return
				}
				if len(filtered) == 0 {
					ui.Column(c.Key("pr-files-nomatch")).FillWidth().Padding(20, 10).Center().Gap(4).Children(func() {
						ui.Text(c, a.tr("无匹配的变更文件", "No matching changed files")).FontSize(11.5).TextColor(p.TextDim)
					})
					return
				}

				tree := buildCompactDirTree(filtered, func(it prFileTreeEntry) string { return it.File.RelPath }, false)
				allDirPaths := collectDirTreePaths(tree, nil)

				var walk func(n *dirTreeNode[prFileTreeEntry], depth int)
				walk = func(n *dirTreeNode[prFileTreeEntry], depth int) {
					for _, d := range n.Dirs {
						dirNode := d
						open := !pt.DirCollapsed[dirNode.FullPath]
						leftPad := float32(6 + depth*12)

						dRow := ui.Row(c.Key("pr-fdir:"+dirNode.FullPath)).Height(24).Padding(0, 6, 0, leftPad).Gap(5).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Tooltip(dirNode.FullPath).Transition(theme.HoverTransition())
						if dRow.Hovered() {
							dRow.Background(p.Hover)
						}
						dRow.Children(func() {
							chev := theme.IconChevR
							fIcon := theme.IconFolder
							if open {
								chev = theme.IconChevD
								fIcon = theme.IconFolderOpen
							}
							theme.DrawIcon(c, chev, 8.5, p.TextDim)
							theme.DrawIcon(c, fIcon, 12, p.TextMuted)
							ui.Text(c, dirNode.Name).FontSize(11).Bold().TextColor(p.TextMuted).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Textf(c, "%d", dirNode.Total).FontSize(10).TextColor(p.TextDim).Shrink(0).SingleLine()
						})
						dRow.ContextMenu(func(m *ui.Menu) {
							dirItems := collectDirTreeItems(dirNode, nil)
							if m.Item(a.tr("标记此目录全部已读", "Mark Directory Viewed")).Chosen() {
								for _, it := range dirItems {
									pt.ViewedFiles[it.File.RelPath] = true
								}
							}
							if m.Item(a.tr("取消标记此目录已读", "Unmark Directory Viewed")).Chosen() {
								for _, it := range dirItems {
									delete(pt.ViewedFiles, it.File.RelPath)
								}
							}
							m.Separator()
							if m.Item(a.tr("折叠全部目录", "Collapse All Directories")).Chosen() {
								for _, dp := range allDirPaths {
									pt.DirCollapsed[dp] = true
								}
							}
							if m.Item(a.tr("展开全部目录", "Expand All Directories")).Chosen() {
								for _, dp := range allDirPaths {
									delete(pt.DirCollapsed, dp)
								}
							}
						})
						if dRow.Clicked() {
							pt.DirCollapsed[dirNode.FullPath] = open
						}
						if open {
							walk(dirNode, depth+1)
						}
					}

					for _, item := range n.Items {
						entry := item
						f := entry.File
						idx := entry.Idx
						viewed := pt.ViewedFiles[f.RelPath]
						selected := pt.ActiveFileIdx == idx
						leftPad := float32(10 + depth*12)
						norm := filepath.ToSlash(strings.TrimSpace(f.RelPath))
						pendingCnt := pendingByFile[norm]
						unresolvedCnt := unresolvedByFile[norm]
						totalThreads := pendingCnt + unresolvedCnt

						row := ui.Row(c.Key(fmt.Sprintf("pr-frow:%d:%s", idx, f.RelPath))).Height(24).
							Padding(0, 6, 0, leftPad).Gap(5).AlignItems(ui.Center).
							Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Tooltip(f.RelPath).Transition(theme.HoverTransition())
						if selected {
							row.Background(p.Accent.Alpha(0.16))
						} else if row.Hovered() {
							row.Background(p.Hover)
						}

						var chkClicked bool
						row.Children(func() {
							chkTip := a.tr("标记为已读 (v)", "Mark as viewed (v)")
							if viewed {
								chkTip = a.tr("取消已读标记 (v)", "Mark as unviewed (v)")
							}
							if prViewedCheckbox(c, p, fmt.Sprintf("pr-fchk:%d:%s", idx, f.RelPath), viewed, chkTip) {
								chkClicked = true
								if viewed {
									delete(pt.ViewedFiles, f.RelPath)
								} else {
									pt.ViewedFiles[f.RelPath] = true
								}
							}

							base := filepath.Base(f.RelPath)
							theme.DrawFileIcon(c, base, p)

							nameCol := p.Text
							if viewed && !selected {
								nameCol = p.TextMuted
							}
							nameTxt := ui.Text(c, base).FontSize(11.5).TextColor(nameCol).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if selected {
								nameTxt.Bold()
							}

							// Right slot: +add -del stats & comment count pill
							ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
								if f.Binary {
									ui.Text(c, "Bin").FontSize(9.5).TextColor(p.TextDim).SingleLine()
								} else {
									if f.Added > 0 {
										ui.Textf(c, "+%d", f.Added).FontSize(10).TextColor(p.GitAdd).SingleLine()
									}
									if f.Deleted > 0 {
										ui.Textf(c, "-%d", f.Deleted).FontSize(10).TextColor(p.GitDel).SingleLine()
									}
								}
								if totalThreads > 0 {
									pillBg := p.Hover
									pillFg := p.TextMuted
									tip := fmt.Sprintf(a.tr("%d 条未解决评论", "%d unresolved thread(s)"), unresolvedCnt)
									if pendingCnt > 0 {
										pillBg = p.Warning.Alpha(0.18)
										pillFg = p.Warning
										if unresolvedCnt > 0 {
											tip = fmt.Sprintf(a.tr("%d 条待提交 · %d 条未解决", "%d pending · %d unresolved"), pendingCnt, unresolvedCnt)
										} else {
											tip = fmt.Sprintf(a.tr("%d 条待提交评论", "%d pending thread(s)"), pendingCnt)
										}
									}
									ui.Row(c.Key(fmt.Sprintf("pr-fcm:%d", idx))).Height(16).Padding(0, 4).Gap(2).
										Center().Radius(4).Background(pillBg).Tooltip(tip).Children(func() {
										theme.DrawIcon(c, theme.IconComment, 9.5, pillFg)
										ui.Textf(c, "%d", totalThreads).FontSize(9.5).Bold().TextColor(pillFg).SingleLine()
									})
								}
							})
						})

						if row.Clicked() && !chkClicked {
							pt.ActiveFileIdx = idx
							pt.Composer = nil
							a.switchPRSubtab(pt, prSubtabFiles)
						}
					}
				}
				walk(tree, 0)
			})
		})

		// 3. Bottom Footer Bar (30px): Back to PR List + monospace shortcut hint
		ui.Row(c.Key("pr-files-footer")).Height(30).Shrink(0).FillWidth().Padding(0, 8).Gap(6).
			AlignItems(ui.Center).Background(p.GroupBg).
			BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			backBtn := ui.Row(c.Key("pr-files-back")).Height(22).Padding(0, 6).Gap(4).
				AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
				Transition(theme.HoverTransition()).Shrink(0)
			if backBtn.Hovered() {
				backBtn.Background(p.Hover)
			}
			backBtn.Children(func() {
				ui.Text(c, a.tr("← 返回 PR 列表", "← PR List")).FontSize(11).Bold().TextColor(p.Accent).SingleLine()
			})
			if backBtn.Clicked() {
				a.pr.sidebarView = prSidebarViewInbox
			}

			ui.Box(c).Grow(1)

			hintTxt := ui.Text(c, a.tr("j/k 切换 · v 已读", "j/k nav · v viewed")).
				FontSize(10).TextColor(p.TextDim).Shrink(0).SingleLine()
			if a.cfg.FontFamily != "" {
				hintTxt.Font(a.cfg.FontFamily)
			}
		})
	})
}

// prInboxSidebarBody renders the PR Inbox sidebar with search, filters, post-push banner,
// current branch spotlight card, auth/error states, and scrollable PR cards.
func (a *App) prInboxSidebarBody(c *ui.Context, p theme.Palette, root string, cache *prRepoCache) {
	viewerLogin := strings.TrimSpace(cache.AuthStatus.User.Login)
	isMine := func(item pr.PullRequest) bool {
		return item.IsMine || (viewerLogin != "" && strings.EqualFold(item.Author.Login, viewerLogin))
	}

	reviewCount := 0
	mineCount := 0
	allCount := len(cache.PRs)
	for _, item := range cache.PRs {
		if item.ReviewRequested {
			reviewCount++
		}
		if isMine(item) {
			mineCount++
		}
	}

	ui.Column(c.Key("pr-inbox-sb")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// 1. Compact Header: Title + New PR + Refresh, SearchField, Filter pills + State Menu
		ui.Column(c.Key("pr-inbox-hdr")).FillWidth().Shrink(0).Padding(8, 8, 7, 8).Gap(6).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			// Title row
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, "Pull Requests").FontSize(12).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
					if cache.RepoRef.Owner != "" && cache.RepoRef.Repo != "" {
						ui.Text(c, cache.RepoRef.Owner+"/"+cache.RepoRef.Repo).
							FontSize(10).TextColor(p.TextDim).SingleLine().Ellipsis("…")
					}
				})

				// "+ 新建 PR" pill button
				newBtn := ui.Row(c.Key("pr-sb-new")).Height(22).Padding(0, 7).Gap(3).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Background(p.AccentFill).Transition(theme.HoverTransition()).Shrink(0).
					Label(a.tr("新建 PR", "New PR"))
				if newBtn.Hovered() {
					newBtn.Background(p.Accent)
				}
				newBtn.Children(func() {
					ui.Text(c, a.tr("+ 新建 PR", "+ New PR")).FontSize(10.5).Bold().TextColor(p.OnAccent).SingleLine()
				})
				if newBtn.Clicked() {
					a.openCreatePRModal("")
				}

				if wincIconBtn(c, p, "pr-sb-refresh", theme.IconRefresh, 22, false, cache.Loading,
					a.tr("刷新 Pull Requests", "Refresh Pull Requests")) {
					a.refreshPRList(true)
				}
			})

			// Search input
			ui.SearchField(c.Key("pr-sb-search"), &a.pr.searchQuery).FillWidth().Height(23).
				Placeholder(a.tr("搜索 PR 标题、作者、#编号...", "Search PR title, author, #number..."))

			// Filter pill row: 3 segmented pills + right-aligned state filter menu button
			ui.Row(c).FillWidth().Gap(3).AlignItems(ui.Center).Wrap().Children(func() {
				drawTabPill := func(key, tabID, label string, count int) {
					active := a.pr.inboxTab == tabID
					btn := ui.Row(c.Key(key)).Height(21).Padding(0, 6).Gap(3).Center().
						Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition()).Shrink(0)
					if active {
						btn.Background(p.Accent.Alpha(0.16)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.42))
					} else if btn.Hovered() {
						btn.Background(p.Hover)
					} else {
						btn.Background(p.GroupBg)
					}
					btn.Children(func() {
						fg := p.TextMuted
						if active {
							fg = p.Accent
						}
						lbl := ui.Text(c, label).FontSize(10.5).TextColor(fg).SingleLine()
						if active {
							lbl.Bold()
						}
						if count > 0 || allCount > 0 {
							cntCol := p.TextDim
							if active {
								cntCol = p.Accent
							}
							ui.Textf(c, "%d", count).FontSize(9.5).TextColor(cntCol).SingleLine()
						}
					})
					if btn.Clicked() {
						a.pr.inboxTab = tabID
					}
				}

				drawTabPill("pr-tab-review", "review", a.tr("待我审", "Review"), reviewCount)
				drawTabPill("pr-tab-mine", "mine", a.tr("我的", "Mine"), mineCount)
				drawTabPill("pr-tab-all", "all", a.tr("全部", "All"), allCount)

				ui.Box(c).Grow(1)

				// Right-aligned state filter menu button
				stateLabel := a.prStateFilterLabel(a.pr.stateFilter)
				stBtn := ui.Row(c.Key("pr-sb-state-filter")).Height(21).Padding(0, 6).Gap(2).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					BorderWidth(1).BorderColor(p.Border).Transition(theme.HoverTransition()).Shrink(0)
				if stBtn.Hovered() {
					stBtn.Background(p.Hover)
				} else {
					stBtn.Background(p.GroupBg)
				}
				stBtn.Children(func() {
					ui.Text(c, stateLabel+" ▾").FontSize(10.5).TextColor(p.TextMuted).SingleLine()
				})
				stBtn.Menu(func(m *ui.Menu) {
					opts := []struct {
						val   pr.FilterState
						label string
					}{
						{pr.FilterOpen, "Open"},
						{pr.FilterMerged, "Merged"},
						{pr.FilterClosed, "Closed"},
						{pr.FilterAll, a.tr("全部", "All")},
					}
					for _, o := range opts {
						opt := o
						if m.Item(opt.label).Checked(a.pr.stateFilter == opt.val).Chosen() {
							if a.pr.stateFilter != opt.val {
								a.pr.stateFilter = opt.val
								a.refreshPRList(false)
							}
						}
					}
				})
			})
		})

		// 2. Scrollable Body
		ui.Scroll(c.Key("pr-inbox-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).Padding(8, 8, 12, 8).Gap(8).FillWidth().Children(func() {
				// 2a. Post-Push Quick Banner
				if cache.PostPushBranch != "" && cache.PRsByBranch[cache.PostPushBranch] == nil {
					pushedBranch := cache.PostPushBranch
					ui.Column(c.Key("pr-postpush-banner")).FillWidth().Padding(8, 10).Gap(6).
						Radius(theme.RadiusBar).Background(p.Accent.Alpha(0.10)).
						BorderWidth(1).BorderColor(p.Accent.Alpha(0.32)).Children(func() {
						ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
							theme.DrawIcon(c, theme.IconPush, 12, p.Accent)
							ui.Text(c, fmt.Sprintf(a.tr("已推送分支 %s", "Pushed branch %s"), pushedBranch)).
								FontSize(11).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if wincIconBtn(c, p, "pr-postpush-dismiss", theme.IconClose, 18, false, false, a.tr("忽略", "Dismiss")) {
								cache.PostPushBranch = ""
							}
						})
						ui.Row(c).FillWidth().Children(func() {
							if wincPillBtn(c, p, "pr-postpush-create", a.tr("+ 创建 PR →", "+ Create PR →"), true) {
								a.openCreatePRModal(pushedBranch)
							}
						})
					})
				}

				// 2b. Current Branch Spotlight Card
				curBranch := strings.TrimSpace(a.gitStatus.Branch)
				if curBranch != "" && cache.Err == "" {
					if cache.CurrentBranchPR != nil {
						a.prSpotlightCard(c, p, root, cache, curBranch, cache.CurrentBranchPR)
					} else if curBranch != "main" && curBranch != "master" && curBranch != "develop" {
						ui.Column(c.Key("pr-spotlight-empty")).FillWidth().Padding(8, 10).Gap(6).
							Radius(theme.RadiusBar).Background(p.GroupBg).
							BorderWidth(1).BorderColor(p.Border).Children(func() {
							ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
								theme.DrawIcon(c, theme.IconGit, 11.5, p.TextMuted)
								ui.Text(c, fmt.Sprintf(a.tr("当前分支 %s 尚无 PR", "No PR yet for branch %s"), curBranch)).
									FontSize(11).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							})
							ui.Row(c).FillWidth().Children(func() {
								if wincPillBtn(c, p, "pr-spotlight-create", a.tr("+ 为当前分支创建 PR", "+ Create PR for Current Branch"), false) {
									a.openCreatePRModal(curBranch)
								}
							})
						})
					}
				}

				// 2c. Loading / Unauthenticated / Error States
				if cache.Loading && len(cache.PRs) == 0 {
					ui.Column(c.Key("pr-inbox-loading")).FillWidth().Padding(28, 12).Center().Gap(8).Children(func() {
						wincSpinner(c, 18, p.Accent)
						ui.Text(c, a.tr("正在加载 Pull Requests...", "Loading Pull Requests...")).
							FontSize(11.5).TextColor(p.TextMuted)
					})
					return
				}

				if cache.Err != "" {
					if strings.Contains(strings.ToLower(cache.Err), "unauthenticated") {
						ui.Column(c.Key("pr-auth-onboarding")).FillWidth().Padding(11, 12).Gap(8).
							Radius(theme.RadiusBar).Background(p.GroupBg).
							BorderWidth(1).BorderColor(p.Border).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								theme.DrawIcon(c, theme.IconPR, 14, p.Accent)
								ui.Text(c, a.tr("尚未登录 GitHub", "GitHub Not Connected")).
									FontSize(12).Bold().TextColor(p.Text)
							})
							ui.Text(c, a.tr(
								"Gode 会自动检测本机 `gh auth login` 登录态，你也可以前往「设置 → Git」配置 Personal Access Token（安全存储于系统钥匙串）。",
								"Gode automatically detects your local `gh auth login` session, or you can configure a Personal Access Token in Settings → Git (stored securely in the OS keychain).",
							)).FontSize(11).TextColor(p.TextMuted).FillWidth().Wrap()
							ui.Column(c).FillWidth().Gap(5).Children(func() {
								if wincPillBtn(c, p, "pr-auth-redetect", a.tr("重新检测 gh 登录", "Re-detect gh Login"), true) {
									a.refreshPRList(true)
								}
								if wincPillBtn(c, p, "pr-auth-settings", a.tr("前往设置配置 Token", "Configure Token in Settings"), false) {
									a.openSettings("git")
								}
							})
						})
					} else {
						ui.Column(c.Key("pr-inbox-err")).FillWidth().Padding(10, 11).Gap(7).
							Radius(theme.RadiusBar).Background(p.Error.Alpha(0.08)).
							BorderWidth(1).BorderColor(p.Error.Alpha(0.32)).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								theme.DrawIcon(c, theme.IconAlert, 13, p.Error)
								ui.Text(c, a.tr("加载 PR 列表失败", "Failed to load PRs")).
									FontSize(11.5).Bold().TextColor(p.Error)
							})
							ui.Text(c, cache.Err).FontSize(10.5).TextColor(p.TextMuted).FillWidth().Wrap()
							ui.Row(c).FillWidth().Children(func() {
								if wincPillBtn(c, p, "pr-err-retry", a.tr("重试", "Retry"), false) {
									a.refreshPRList(true)
								}
							})
						})
					}
					return
				}

				// 2d. Filtered PR Cards List
				q := strings.ToLower(strings.TrimSpace(a.pr.searchQuery))
				qNum := strings.TrimPrefix(q, "#")
				filteredPRs := make([]pr.PullRequest, 0, len(cache.PRs))
				for _, item := range cache.PRs {
					switch a.pr.inboxTab {
					case "review":
						if !item.ReviewRequested {
							continue
						}
					case "mine":
						if !isMine(item) {
							continue
						}
					}
					if q != "" {
						numStr := strconv.Itoa(item.Number)
						matched := strings.Contains(strings.ToLower(item.Title), q) ||
							strings.Contains(strings.ToLower(item.Author.Login), q) ||
							strings.Contains(strings.ToLower(item.Author.Name), q) ||
							strings.Contains(strings.ToLower(item.HeadRef), q) ||
							strings.Contains(numStr, qNum) ||
							("#"+numStr) == q
						if !matched {
							continue
						}
					}
					filteredPRs = append(filteredPRs, item)
				}

				if len(filteredPRs) == 0 {
					ui.Column(c.Key("pr-inbox-empty")).FillWidth().Padding(24, 12).Center().Gap(5).Children(func() {
						theme.DrawIcon(c, theme.IconPR, 18, p.TextDim)
						emptyMsg := a.tr("当前筛选条件下暂无 Pull Request", "No Pull Requests match this filter")
						switch {
						case q != "":
							emptyMsg = a.tr("未找到匹配的 Pull Request", "No matching Pull Requests")
						case a.pr.inboxTab == "review":
							emptyMsg = a.tr("暂无待你审核的 PR", "No PRs awaiting your review")
						case a.pr.inboxTab == "mine":
							emptyMsg = a.tr("暂无你创建的 PR", "No PRs authored by you")
						}
						ui.Text(c, emptyMsg).FontSize(11.5).TextColor(p.TextDim).Wrap()
					})
					return
				}

				activeTab := a.activePRTab()
				ui.Column(c.Key("pr-card-list")).FillWidth().Gap(5).Children(func() {
					for i := range filteredPRs {
						prCur := filteredPRs[i]
						isActive := activeTab != nil && activeTab.Number == prCur.Number &&
							filepath.Clean(activeTab.RepoRoot) == filepath.Clean(root)
						a.prInboxCard(c, p, root, cache, prCur, isActive)
					}
				})
			})
		})
	})
}

func (a *App) prSpotlightCard(c *ui.Context, p theme.Palette, root string, cache *prRepoCache, curBranch string, brPR *pr.PullRequest) {
	prCopy := *brPR
	approvedCnt := countPRApprovals(prCopy)
	chk := prCopy.ChecksSummary

	card := ui.Column(c.Key(fmt.Sprintf("pr-spotlight-%d", prCopy.Number))).FillWidth().
		Padding(8, 10).Gap(5).Radius(theme.RadiusBar).
		BorderWidth(1).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if card.Hovered() {
		card.Background(p.Accent.Alpha(0.14)).BorderColor(p.Accent)
	} else {
		card.Background(p.Accent.Alpha(0.08)).BorderColor(p.Accent.Alpha(0.45))
	}

	card.Children(func() {
		// Row 1: Current branch label + #N
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			theme.DrawIcon(c, theme.IconGit, 11, p.Accent)
			ui.Text(c, fmt.Sprintf("%s · %s", a.tr("当前分支", "Current Branch"), curBranch)).
				FontSize(10.5).Bold().TextColor(p.Accent).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			numTxt := ui.Textf(c, "#%d", prCopy.Number).FontSize(10.5).TextColor(p.TextMuted).Shrink(0).SingleLine()
			if a.cfg.FontFamily != "" {
				numTxt.Font(a.cfg.FontFamily)
			}
		})

		// Row 2: PR Title
		ui.Text(c, prCopy.Title).FontSize(12).Bold().TextColor(p.Text).FillWidth().SingleLine().Ellipsis("…")

		// Row 3: CI status chip + comment count + approval count
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Wrap().Children(func() {
			if chk.Total > 0 {
				var ciLabel string
				var ciCol ui.Color
				switch {
				case chk.Fail > 0:
					ciLabel = fmt.Sprintf("✗ %d %s", chk.Fail, a.tr("失败", "failed"))
					ciCol = p.Error
				case chk.Pending > 0:
					ciLabel = fmt.Sprintf("◔ CI %d/%d", chk.Pass, chk.Total)
					ciCol = p.Warning
				default:
					ciLabel = fmt.Sprintf("✓ CI %d/%d", chk.Pass, chk.Total)
					ciCol = p.GitAdd
				}
				ui.Row(c).Height(17).Padding(0, 5).Center().Radius(4).Background(ciCol.Alpha(0.15)).Children(func() {
					ui.Text(c, ciLabel).FontSize(9.5).Bold().TextColor(ciCol).SingleLine()
				})
			}

			if prCopy.CommentCount > 0 {
				ui.Row(c).Height(17).Padding(0, 5).Gap(3).Center().Radius(4).Background(p.Hover).Children(func() {
					theme.DrawIcon(c, theme.IconComment, 9.5, p.TextMuted)
					ui.Textf(c, "%d", prCopy.CommentCount).FontSize(9.5).TextColor(p.TextMuted).SingleLine()
				})
			}

			if approvedCnt > 0 {
				ui.Row(c).Height(17).Padding(0, 5).Center().Radius(4).Background(p.GitAdd.Alpha(0.15)).Children(func() {
					ui.Text(c, fmt.Sprintf("✓ %d %s", approvedCnt, a.tr("批准", "approved"))).
						FontSize(9.5).Bold().TextColor(p.GitAdd).SingleLine()
				})
			} else if prCopy.ReviewDecision == pr.ReviewChangesRequested {
				ui.Row(c).Height(17).Padding(0, 5).Center().Radius(4).Background(p.Error.Alpha(0.15)).Children(func() {
					ui.Text(c, a.tr("需修改", "Changes req.")).FontSize(9.5).Bold().TextColor(p.Error).SingleLine()
				})
			}
		})
	})

	a.attachPRCardContextMenu(c, card, root, cache, prCopy)
	if card.Clicked() {
		a.openPRTab(prCopy.Number, &prCopy)
	}
}

func (a *App) prInboxCard(c *ui.Context, p theme.Palette, root string, cache *prRepoCache, prCur pr.PullRequest, isActive bool) {
	card := ui.Column(c.Key(fmt.Sprintf("pr-card-%d", prCur.Number))).FillWidth().
		Padding(7, 9).Gap(4).Radius(theme.RadiusBar).
		BorderWidth(1).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if isActive {
		card.Background(p.Accent.Alpha(0.14)).BorderColor(p.Accent)
	} else if card.Hovered() {
		card.Background(p.Hover).BorderColor(p.PopupBorder)
	} else {
		card.Background(p.GroupBg.Alpha(0.65)).BorderColor(p.Border.Alpha(0.75))
	}

	card.Children(func() {
		// Row 1: State icon + PR title (ellipsis) + monospace #N
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			ic, icCol := prStateIconAndColor(prCur, p)
			theme.DrawIcon(c, ic, 12.5, icCol)

			titleCol := p.Text
			if prCur.State == pr.StateClosed {
				titleCol = p.TextMuted
			}
			titleTxt := ui.Text(c, prCur.Title).FontSize(11.5).TextColor(titleCol).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if isActive {
				titleTxt.Bold()
			}

			numTxt := ui.Textf(c, "#%d", prCur.Number).FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
			if a.cfg.FontFamily != "" {
				numTxt.Font(a.cfg.FontFamily)
			}
		})

		// Row 2: @author · <relative time> + CI / Draft / Merged pill + comments count
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			author := prCur.Author.Login
			if author == "" {
				author = prCur.Author.Name
			}
			t := prCur.UpdatedAt
			if t.IsZero() {
				t = prCur.CreatedAt
			}
			rel := a.formatPRRelativeTime(t)
			meta := ""
			if author != "" {
				meta = "@" + author
			}
			if rel != "" {
				if meta != "" {
					meta += " · " + rel
				} else {
					meta = rel
				}
			}
			ui.Text(c, meta).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				switch {
				case prCur.State == pr.StateDraft || prCur.IsDraft:
					ui.Row(c).Height(16).Padding(0, 4).Center().Radius(4).Background(p.Hover).Children(func() {
						ui.Text(c, "Draft").FontSize(9.5).TextColor(p.TextMuted).SingleLine()
					})
				case prCur.State == pr.StateMerged:
					ui.Row(c).Height(16).Padding(0, 4).Center().Radius(4).Background(p.AIViolet.Alpha(0.16)).Children(func() {
						ui.Text(c, "Merged").FontSize(9.5).Bold().TextColor(p.AIViolet).SingleLine()
					})
				case prCur.State == pr.StateClosed:
					ui.Row(c).Height(16).Padding(0, 4).Center().Radius(4).Background(p.Error.Alpha(0.14)).Children(func() {
						ui.Text(c, "Closed").FontSize(9.5).TextColor(p.Error).SingleLine()
					})
				}

				if prCur.ChecksSummary.Total > 0 {
					chk := prCur.ChecksSummary
					var glyph string
					var col ui.Color
					switch {
					case chk.Fail > 0:
						glyph = "✗"
						col = p.Error
					case chk.Pending > 0:
						glyph = "◔"
						col = p.Warning
					default:
						glyph = "✓"
						col = p.GitAdd
					}
					ciTip := fmt.Sprintf("CI: %d/%d pass, %d fail, %d pending", chk.Pass, chk.Total, chk.Fail, chk.Pending)
					ui.Row(c).Height(16).Padding(0, 4).Center().Radius(4).Background(col.Alpha(0.14)).Tooltip(ciTip).Children(func() {
						ui.Text(c, glyph).FontSize(9.5).Bold().TextColor(col).SingleLine()
					})
				}

				if prCur.CommentCount > 0 {
					ui.Row(c).Height(16).Padding(0, 3).Gap(2).Center().Children(func() {
						theme.DrawIcon(c, theme.IconComment, 9.5, p.TextDim)
						ui.Textf(c, "%d", prCur.CommentCount).FontSize(9.5).TextColor(p.TextMuted).SingleLine()
					})
				}
			})
		})
	})

	a.attachPRCardContextMenu(c, card, root, cache, prCur)
	if card.Clicked() {
		a.openPRTab(prCur.Number, &prCur)
	}
}

func (a *App) attachPRCardContextMenu(c *ui.Context, el ui.Element, root string, cache *prRepoCache, prCur pr.PullRequest) {
	prURL := prCardURL(cache.RepoRef, prCur)
	el.ContextMenu(func(m *ui.Menu) {
		if m.Item(a.tr("打开 PR", "Open PR")).Chosen() {
			a.openPRTab(prCur.Number, &prCur)
		}
		if m.Item(a.tr("✦ 将此 PR 带入 AI 对话", "✦ Send PR to AI Chat")).Chosen() {
			a.attachPRSummaryToAI(c, root, cache.RepoRef, prCur)
		}
		if m.Item(a.tr("在新 Worktree 窗口打开", "Open in New Worktree Window")).Disabled(a.gitRepo == nil).Chosen() {
			pt := a.findPRTab(root, prCur.Number)
			if pt == nil {
				pt = &prTab{
					Key:      a.prTabKey(root, prCur.Number),
					RepoRoot: root,
					RepoRef:  cache.RepoRef,
					Number:   prCur.Number,
					Summary:  prCur,
				}
			}
			a.openPRInNewWorktree(pt)
		}
		m.Separator()
		if m.Item(a.tr("复制 PR 链接", "Copy PR Link")).Disabled(prURL == "").Chosen() {
			c.WriteClipboard(prURL)
			a.notifyToast(a.tr("已复制 PR 链接", "PR Link Copied"), prURL, "info")
		}
		if m.Item(a.tr("在浏览器打开", "Open in Browser")).Disabled(prURL == "").Chosen() {
			c.Services().OpenURL(prURL)
		}
	})
}

func (a *App) prStateFilterLabel(st pr.FilterState) string {
	switch st {
	case pr.FilterMerged:
		return "Merged"
	case pr.FilterClosed:
		return "Closed"
	case pr.FilterAll:
		return a.tr("全部", "All")
	default:
		return "Open"
	}
}

func (a *App) formatPRRelativeTime(t time.Time) string {
	s := formatRelativeTimeShort(t)
	if s == "刚刚" {
		return a.tr("刚刚", "now")
	}
	return s
}

func prStateIconAndColor(item pr.PullRequest, p theme.Palette) (theme.IconSpec, ui.Color) {
	switch {
	case item.State == pr.StateMerged:
		return theme.IconPRMerge, p.AIViolet
	case item.State == pr.StateDraft || item.IsDraft:
		return theme.IconPR, p.TextDim
	case item.State == pr.StateClosed:
		return theme.IconPR, p.Error
	default:
		return theme.IconPR, p.GitAdd
	}
}

func countPRApprovals(item pr.PullRequest) int {
	n := 0
	for _, r := range item.Reviewers {
		if r.State == pr.ReviewApproved {
			n++
		}
	}
	if n == 0 && item.ReviewDecision == pr.ReviewApproved {
		n = 1
	}
	return n
}

func prCardURL(ref pr.RepoRef, item pr.PullRequest) string {
	if u := strings.TrimSpace(item.URL); u != "" {
		return u
	}
	host := strings.TrimSpace(ref.Host)
	if host == "" {
		host = "github.com"
	}
	if ref.Owner != "" && ref.Repo != "" && item.Number > 0 {
		return fmt.Sprintf("https://%s/%s/%s/pull/%d", host, ref.Owner, ref.Repo, item.Number)
	}
	return ""
}
