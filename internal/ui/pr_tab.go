package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/keymap"
	"gode/internal/pr"
	"gode/internal/theme"
)

// prTabView renders an independent Pull Request editor tab with a sticky 2-row
// header, optional post-merge branch cleanup banner, and four focused sub-tabs:
// Overview, Files (inline diff & review), Commits, and Checks.
func (a *App) prTabView(c *ui.Context, p theme.Palette, pt *prTab) {
	if pt == nil {
		return
	}
	ensurePRTabMaps(pt)
	a.syncPRAIReviewFromSession(pt)

	if pt.EditingTitle && c.Shortcut(0, ui.KeyEscape) {
		a.cancelEditingPRTitle(pt)
	}

	// Scoped single-key navigation & review shortcuts when no modal is open
	// and no text field / editor / terminal holds text input focus.
	if !a.hasPRModalOpen() && !a.hasBlockingModal() && !c.FocusTakesText() {
		if pt.Subtab == prSubtabFiles && len(pt.Files) > 0 {
			if pt.ActiveFileIdx < 0 {
				pt.ActiveFileIdx = 0
			}
			if pt.ActiveFileIdx >= len(pt.Files) {
				pt.ActiveFileIdx = len(pt.Files) - 1
			}
			if c.Shortcut(0, ui.KeyJ) {
				if pt.ActiveFileIdx+1 < len(pt.Files) {
					pt.ActiveFileIdx++
					pt.FocusLine = 0
					pt.DiffScroll = ui.ScrollState{}
				}
			} else if c.Shortcut(0, ui.KeyK) {
				if pt.ActiveFileIdx > 0 {
					pt.ActiveFileIdx--
					pt.FocusLine = 0
					pt.DiffScroll = ui.ScrollState{}
				}
			} else if c.Shortcut(0, ui.KeyV) {
				cur := pt.Files[pt.ActiveFileIdx]
				nextViewed := !pt.ViewedFiles[cur.RelPath]
				pt.ViewedFiles[cur.RelPath] = nextViewed
				if nextViewed && pt.ActiveFileIdx+1 < len(pt.Files) {
					pt.ActiveFileIdx++
					pt.FocusLine = 0
					pt.DiffScroll = ui.ScrollState{}
				}
			}
		}
		if c.Shortcut(0, ui.KeyR) {
			a.openPRReviewModal(pt)
		}
	}

	ui.Column(c.Key("pr-tab-root:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().Clip().
		Background(p.CardBg).Children(func() {
		// 1. Sticky 2-Row PR Header
		a.prTabHeaderView(c, p, pt)

		// 2. Optional Post-Merge Cleanup Banner
		if pt.PostMergeBanner {
			a.prPostMergeBannerView(c, p, pt)
		}

		// 3. Loading / Error states before initial detail loads
		if pt.Detail == nil {
			a.prTabLoadingOrErrorView(c, p, pt)
			return
		}

		// Subtle inline error banner if a refresh failed while cached detail exists
		if pt.Err != "" {
			ui.Row(c.Key("pr-refresh-err:"+pt.Key)).FillWidth().Shrink(0).Padding(6, 16).Gap(8).
				AlignItems(ui.Center).Background(p.Error.Alpha(0.10)).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Error.Alpha(0.28)).Children(func() {
				theme.DrawIcon(c, theme.IconAlert, 13, p.Error)
				ui.Text(c, pt.Err).FontSize(11.5).TextColor(p.Error).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if wincPillBtn(c, p, "pr-refresh-err-retry:"+pt.Key, a.tr("重试", "Retry"), false) {
					a.loadPRTabDetail(pt, true)
				}
			})
		}

		// 4. Active sub-tab body
		switch pt.Subtab {
		case prSubtabFiles:
			a.prFilesDiffView(c, p, pt)
		case prSubtabCommits:
			a.prCommitsView(c, p, pt)
		case prSubtabChecks:
			a.prChecksView(c, p, pt)
		default:
			a.prOverviewView(c, p, pt)
		}
	})
}

func ensurePRTabMaps(pt *prTab) {
	if pt.ViewedFiles == nil {
		pt.ViewedFiles = make(map[string]bool)
	}
	if pt.DirCollapsed == nil {
		pt.DirCollapsed = make(map[string]bool)
	}
	if pt.ReplyDrafts == nil {
		pt.ReplyDrafts = make(map[string]string)
	}
	if pt.AppliedSuggestions == nil {
		pt.AppliedSuggestions = make(map[string]bool)
	}
	if pt.CheckLogs == nil {
		pt.CheckLogs = make(map[string]string)
	}
	if pt.CheckLogLoading == nil {
		pt.CheckLogLoading = make(map[string]bool)
	}
	if pt.DraftedHotspots == nil {
		pt.DraftedHotspots = make(map[string]bool)
	}
}

func (a *App) prMonoFamily() string {
	if fam := strings.TrimSpace(a.cfg.FontFamily); fam != "" {
		return fam
	}
	return "monospace"
}

func (a *App) prTabHeaderView(c *ui.Context, p theme.Palette, pt *prTab) {
	monoFam := a.prMonoFamily()
	prInfo := pt.Summary
	if pt.Detail != nil && pt.Detail.PR.Number > 0 {
		prInfo = pt.Detail.PR
	}

	availW := a.prTabAvailableWidth(c)
	ui.Column(c.Key("pr-hdr:"+pt.Key)).FillWidth().Shrink(0).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		// Row 1: State pill + #N + Title + head -> base + Right action cluster
		ui.Row(c.Key("pr-hdr-r1:"+pt.Key)).FillWidth().Padding(10, 16, 6, 16).Gap(8).
			AlignItems(ui.Center).Clip().Children(func() {
			// State badge pill
			prTabStateBadge(c, p, "pr-state:"+pt.Key, prInfo.State, prInfo.IsDraft)

			// #N monospace dim
			ui.Textf(c, "#%d", pt.Number).Font(monoFam).FontSize(13).TextColor(p.TextDim).
				Shrink(0).SingleLine()

			// Bold PR title (inline editable)
			title := strings.TrimSpace(prInfo.Title)
			if title == "" {
				title = fmt.Sprintf("Pull Request #%d", pt.Number)
			}
			if pt.EditingTitle {
				titleInp := ui.TextInput(c.Key("pr-title-edit-in:"+pt.Key), &pt.TitleDraft).
					Grow(1).MinWidth(140).AutoFocus().
					Placeholder(a.tr("输入 PR 标题 (Enter 保存, Esc 取消)…", "Enter PR title (Enter to save, Esc to cancel)…"))
				if titleInp.Submitted() && !pt.TitleSaving {
					a.savePRTitle(pt)
				}
				saveBtn := ui.Row(c.Key("pr-title-save:"+pt.Key)).Height(24).Padding(0, 9).Gap(4).Shrink(0).
					Center().Radius(theme.RadiusRow).Transition(theme.HoverTransition())
				if pt.TitleSaving {
					saveBtn.Background(p.AccentFill.Alpha(0.6))
				} else {
					saveBtn.Cursor(ui.CursorPointer)
					if saveBtn.Hovered() {
						saveBtn.Background(p.Accent)
					} else {
						saveBtn.Background(p.AccentFill)
					}
				}
				saveBtn.Children(func() {
					if pt.TitleSaving {
						wincSpinner(c, 10, p.OnAccent)
					}
					ui.Text(c, a.tr("保存", "Save")).FontSize(11).Bold().TextColor(p.OnAccent).SingleLine()
				})
				if !pt.TitleSaving && saveBtn.Clicked() {
					a.savePRTitle(pt)
				}
				cancelBtn := ui.Row(c.Key("pr-title-cancel:"+pt.Key)).Height(24).Padding(0, 8).Shrink(0).
					Center().Radius(theme.RadiusRow).Background(p.Hover).BorderWidth(1).BorderColor(p.Border).
					Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
				if cancelBtn.Hovered() {
					cancelBtn.Background(p.CurrentFile)
				}
				cancelBtn.Children(func() {
					ui.Text(c, a.tr("取消", "Cancel")).FontSize(11).TextColor(p.TextMuted).SingleLine()
				})
				if !pt.TitleSaving && cancelBtn.Clicked() {
					a.cancelEditingPRTitle(pt)
				}
			} else {
				titleRow := ui.Row(c.Key("pr-title-wrap:" + pt.Key)).Grow(1).MinWidth(0).Gap(6).
					AlignItems(ui.Center).Clip()
				titleRow.Children(func() {
					tEl := ui.Text(c, title).FontSize(14).Bold().TextColor(p.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(title)
					if tEl.DoubleClicked() {
						a.startEditingPRTitle(pt)
					}
					editTitleBtn := ui.Row(c.Key("pr-title-edit-btn:"+pt.Key)).Height(20).Padding(0, 6).Shrink(0).
						Center().Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
						Tooltip(a.tr("修改 PR 标题", "Edit PR Title"))
					if editTitleBtn.Hovered() {
						editTitleBtn.Background(p.Hover)
					}
					editTitleBtn.Children(func() {
						ui.Text(c, a.tr("改标题", "Rename")).FontSize(10).TextColor(p.TextDim).SingleLine()
					})
					if editTitleBtn.Clicked() {
						a.startEditingPRTitle(pt)
					}
				})
			}

			// Monospace head -> base pill (auto-hide while editing title or on tighter widths so action buttons never clip)
			if !pt.EditingTitle && (prInfo.HeadRef != "" || prInfo.BaseRef != "") && (availW == 0 || availW >= 1140) {
				branchLabel := fmt.Sprintf("%s → %s", prInfo.HeadRef, prInfo.BaseRef)
				ui.Row(c.Key("pr-branch-pill:"+pt.Key)).Height(22).Padding(0, 8).Shrink(0).MaxWidth(210).
					AlignItems(ui.Center).Radius(4).Background(p.Hover).Clip().
					BorderWidth(1).BorderColor(p.Border).Tooltip(branchLabel).Children(func() {
					ui.Text(c, branchLabel).Font(monoFam).FontSize(10.5).TextColor(p.TextMuted).
						MinWidth(0).Grow(1).SingleLine().Ellipsis("…")
				})
			}

			// Right action cluster
			ui.Row(c.Key("pr-hdr-acts:" + pt.Key)).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
				// + 带入 AI (attaches full PR context chip to AI sidebar composer without auto-sending)
				attachTip := a.tr("将此 PR 的描述、变更与讨论作为上下文带入右侧 AI 对话框（不自动发送）", "Attach this PR's full context to the AI sidebar composer without auto-sending")
				attachBtn := ui.Row(c.Key("pr-btn-attach-ai:"+pt.Key)).Height(24).Padding(0, 8).Gap(4).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.32)).
					Transition(theme.HoverTransition()).
					Label(attachTip).Tooltip(attachTip)
				if attachBtn.Hovered() {
					attachBtn.Background(p.AIViolet.Alpha(0.18))
				} else {
					attachBtn.Background(p.Hover)
				}
				attachBtn.Children(func() {
					ui.Text(c, a.tr("+ 带入 AI", "+ Send to AI")).FontSize(11).TextColor(p.AIViolet).SingleLine()
				})
				if attachBtn.Clicked() {
					a.attachPRToAI(c, pt)
				}
				// ✦ AI Review violet-tinted pill button (opens/starts Plan-mode AI sidebar review chat)
				aiTip := a.tr("在右侧 AI 侧栏以 Plan 只读模式审查此 PR（继承当前默认权限，绝不自动提交到 GitHub）", "Open Plan-mode AI Review chat in sidebar (inherits your permission; never auto-posts to GitHub)")
				aiBtn := ui.Row(c.Key("pr-btn-ai:"+pt.Key)).Height(24).Padding(0, 9).Gap(5).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.38)).
					Transition(theme.HoverTransition()).
					Label(aiTip).Tooltip(aiTip)
				if aiBtn.Hovered() {
					aiBtn.Background(p.AIViolet.Alpha(0.22))
				} else {
					aiBtn.Background(p.AIViolet.Alpha(0.12))
				}
				aiBtn.Children(func() {
					if pt.AIReviewLoading {
						wincSpinner(c, 11, p.AIViolet)
						ui.Text(c, a.tr("AI 审查中…", "Reviewing…")).FontSize(11).Bold().TextColor(p.AIViolet).SingleLine()
					} else if pt.AIReviewSessionID != "" {
						ui.Text(c, a.tr("✦ AI 对话", "✦ AI Chat")).FontSize(11).Bold().TextColor(p.AIViolet).SingleLine()
					} else {
						ui.Text(c, "✦ AI Review").FontSize(11).Bold().TextColor(p.AIViolet).SingleLine()
					}
				})
				if aiBtn.Clicked() {
					a.triggerPRAIReview(pt)
				}

				// Worktree ▾ dropdown menu button
				wtBtn := ui.Row(c.Key("pr-btn-wt:"+pt.Key)).Height(24).Padding(0, 9).Gap(4).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					BorderWidth(1).BorderColor(p.Border).Transition(theme.HoverTransition()).
					Label(a.tr("Worktree 与分支操作", "Worktree & Branch Actions"))
				if wtBtn.Hovered() {
					wtBtn.Background(p.CurrentFile)
				} else {
					wtBtn.Background(p.Hover)
				}
				wtBtn.Children(func() {
					if pt.ActionBusy == "worktree" {
						wincSpinner(c, 11, p.Accent)
					}
					ui.Text(c, "Worktree ▾").FontSize(11).TextColor(p.Text).SingleLine()
				})
				wtBtn.Menu(func(m *ui.Menu) {
					if m.Item(a.tr("✨ 在新 Worktree 窗口打开 (推荐)", "✨ Open in New Worktree Window (Recommended)")).
						Disabled(a.gitRepo == nil || pt.ActionBusy != "").Chosen() {
						a.openPRInNewWorktree(pt)
					}
					if m.Item(a.tr("本地 Checkout 分支", "Checkout Branch Locally")).
						Disabled(a.gitRepo == nil).Chosen() {
						a.checkoutPRBranchLocally(pt)
					}
					m.Separator()
					if m.Item(a.tr("在浏览器打开 PR", "Open PR in Browser")).
						Disabled(prInfo.URL == "").Chosen() {
						c.Services().OpenURL(prInfo.URL)
					}
					if m.Item(a.tr("复制 PR 链接", "Copy PR Link")).
						Disabled(prInfo.URL == "").Chosen() {
						c.WriteClipboard(prInfo.URL)
						a.notifyToast(a.tr("已复制 PR 链接", "PR Link Copied"), prInfo.URL, "ok")
					}
				})

				// Review (N) ▾ primary blue pill button
				pendingN := countPendingPRThreads(pt)
				reviewLabel := "Review ▾"
				if pendingN > 0 {
					reviewLabel = fmt.Sprintf("Review (%d) ▾", pendingN)
				}
				revBtn := ui.Row(c.Key("pr-btn-review:"+pt.Key)).Height(24).Padding(0, 10).Gap(4).
					Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Transition(theme.HoverTransition()).
					Label(a.tr("提交 Review (快捷键 r)", "Submit Review (shortcut r)"))
				if revBtn.Hovered() {
					revBtn.Background(p.Accent)
				} else {
					revBtn.Background(p.AccentFill)
				}
				revBtn.Children(func() {
					ui.Text(c, reviewLabel).FontSize(11).Bold().TextColor(p.OnAccent).SingleLine()
				})
				if revBtn.Clicked() {
					a.openPRReviewModal(pt)
				}

				// Merge ▾ green pill button
				canMerge := prInfo.State == pr.StateOpen && pt.ActionBusy != "merge"
				mergeBg := ui.Hex("#238636")
				mergeHover := ui.Hex("#2EA043")
				if !p.Dark {
					mergeBg = ui.Hex("#1A7F37")
					mergeHover = ui.Hex("#1F883D")
				}
				mergeBtn := ui.Row(c.Key("pr-btn-merge:"+pt.Key)).Height(24).Padding(0, 10).Gap(4).
					Center().Radius(theme.RadiusRow).Transition(theme.HoverTransition()).
					Label(a.tr("合并此 Pull Request", "Merge Pull Request"))
				if canMerge {
					mergeBtn.Cursor(ui.CursorPointer)
					if mergeBtn.Hovered() {
						mergeBtn.Background(mergeHover)
					} else {
						mergeBtn.Background(mergeBg)
					}
				} else {
					mergeBtn.Background(p.Hover).BorderWidth(1).BorderColor(p.Border)
				}
				mergeBtn.Children(func() {
					if pt.ActionBusy == "merge" {
						wincSpinner(c, 11, p.TextMuted)
					}
					fg := p.TextDim
					if canMerge {
						fg = ui.Hex("#FFFFFF")
					}
					t := ui.Text(c, "Merge ▾").FontSize(11).TextColor(fg).SingleLine()
					if canMerge {
						t.Bold()
					}
				})
				if canMerge {
					mergeBtn.Menu(func(m *ui.Menu) {
						if m.Item(a.tr("Squash and merge (压缩合并)", "Squash and merge")).Chosen() {
							a.mergePRTab(pt, pr.MergeSquash)
						}
						if m.Item(a.tr("Create a merge commit (合并提交)", "Create a merge commit")).Chosen() {
							a.mergePRTab(pt, pr.MergeCommit)
						}
						if m.Item(a.tr("Rebase and merge (变基合并)", "Rebase and merge")).Chosen() {
							a.mergePRTab(pt, pr.MergeRebase)
						}
					})
				}

				// Refresh icon button
				if wincIconBtn(c, p, "pr-btn-refresh:"+pt.Key, theme.IconRefresh, 24, false, pt.Loading, a.tr("刷新 PR", "Refresh PR")) {
					a.loadPRTabDetail(pt, true)
				}
			})
		})

		// Row 2: Sub-tabs strip (Overview | Files <count> | Commits <count> | Checks <summary>)
		fileCount := len(pt.Files)
		if fileCount == 0 {
			fileCount = prInfo.ChangedFiles
		}
		commitCount := 0
		if pt.Detail != nil {
			commitCount = len(pt.Detail.Commits)
		}
		chkSum := prComputeChecksSummary(pt)

		ui.Row(c.Key("pr-subtabs:"+pt.Key)).FillWidth().Height(32).Padding(0, 16).Gap(4).
			AlignItems(ui.Stretch).Children(func() {
			drawTab := func(idx int, label string, badgeText string, badgeCol ui.Color, badgeBg ui.Color) {
				active := pt.Subtab == idx
				el := ui.Column(c.Key(fmt.Sprintf("pr-subtab:%s:%d", pt.Key, idx))).
					FillHeight().Shrink(0).Cursor(ui.CursorPointer).
					Transition(theme.HoverTransition())
				if !active && el.Hovered() {
					el.Background(p.Hover)
				}
				el.Children(func() {
					ui.Row(c).Grow(1).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
						txt := ui.Text(c, label).FontSize(12).SingleLine()
						if active {
							txt.Bold().TextColor(p.Text)
						} else {
							txt.TextColor(p.TextMuted)
						}
						if badgeText != "" {
							ui.Row(c).Height(17).Padding(0, 6).Center().Radius(8.5).Background(badgeBg).Children(func() {
								ui.Text(c, badgeText).FontSize(10).Bold().TextColor(badgeCol).SingleLine()
							})
						}
					})
					barCol := ui.Transparent
					if active {
						barCol = p.Accent
					}
					ui.Box(c).FillWidth().Height(2).Radius(1).Background(barCol)
				})
				if el.Clicked() && !active {
					a.switchPRSubtab(pt, idx)
				}
			}

			drawTab(prSubtabOverview, a.tr("概览", "Overview"), "", ui.Transparent, ui.Transparent)

			filesBadge := ""
			if fileCount > 0 {
				filesBadge = strconv.Itoa(fileCount)
			}
			drawTab(prSubtabFiles, a.tr("文件", "Files"), filesBadge, p.TextMuted, p.Hover)

			commitsBadge := ""
			if commitCount > 0 {
				commitsBadge = strconv.Itoa(commitCount)
			}
			drawTab(prSubtabCommits, a.tr("提交", "Commits"), commitsBadge, p.TextMuted, p.Hover)

			chkBadge := ""
			chkCol := p.TextMuted
			chkBg := p.Hover
			if chkSum.Total > 0 {
				switch {
				case chkSum.Fail > 0:
					chkBadge = fmt.Sprintf("✗ %d/%d", chkSum.Fail, chkSum.Total)
					chkCol = p.Error
					chkBg = p.Error.Alpha(0.14)
				case chkSum.Pending > 0:
					chkBadge = fmt.Sprintf("◔ %d/%d", chkSum.Pass, chkSum.Total)
					chkCol = p.Warning
					chkBg = p.Warning.Alpha(0.15)
				default:
					chkBadge = fmt.Sprintf("✓ %d/%d", chkSum.Pass, chkSum.Total)
					chkCol = p.GitAdd
					chkBg = p.GitAdd.Alpha(0.14)
				}
			}
			drawTab(prSubtabChecks, a.tr("检查", "Checks"), chkBadge, chkCol, chkBg)
		})
	})
}

func (a *App) prPostMergeBannerView(c *ui.Context, p theme.Palette, pt *prTab) {
	base := strings.TrimSpace(pt.Summary.BaseRef)
	if base == "" {
		base = "main"
	}
	head := strings.TrimSpace(pt.MergedLocalHint)
	if head == "" {
		head = strings.TrimSpace(pt.Summary.HeadRef)
	}

	ui.Row(c.Key("pr-postmerge-banner:"+pt.Key)).FillWidth().Shrink(0).Padding(8, 16).Gap(10).
		AlignItems(ui.Center).Background(p.GitAdd.Alpha(0.12)).
		BorderWidth(0, 0, 1, 0).BorderColor(p.GitAdd.Alpha(0.32)).Children(func() {
		theme.DrawIcon(c, theme.IconCheck, 14, p.GitAdd)
		msg := fmt.Sprintf(
			a.tr("PR #%d 已合入 %s，是否切回 %s 并删除本地分支 %s？", "PR #%d merged into %s. Switch back to %s and delete local branch %s?"),
			pt.Number, base, base, head,
		)
		ui.Text(c, msg).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

		cleanBtn := ui.Row(c.Key("pr-postmerge-clean:"+pt.Key)).Height(24).Padding(0, 10).Center().
			Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
		if cleanBtn.Hovered() {
			cleanBtn.Background(p.GitAdd.Alpha(0.28))
		} else {
			cleanBtn.Background(p.GitAdd.Alpha(0.18))
		}
		cleanBtn.BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.45)).Children(func() {
			ui.Text(c, a.tr("一键切回并清理", "Switch & Clean Up")).FontSize(11).Bold().TextColor(p.GitAdd).SingleLine()
		})
		if cleanBtn.Clicked() {
			a.cleanupMergedPRBranch(pt)
		}

		if wincIconBtn(c, p, "pr-postmerge-close:"+pt.Key, theme.IconClose, 20, false, false, a.tr("关闭提示", "Dismiss")) {
			pt.PostMergeBanner = false
		}
	})
}

func (a *App) prTabLoadingOrErrorView(c *ui.Context, p theme.Palette, pt *prTab) {
	if pt.Loading {
		ui.Column(c.Key("pr-loading:" + pt.Key)).Grow(1).FillWidth().Center().Gap(10).Padding(28).Children(func() {
			wincSpinner(c, 20, p.Accent)
			ui.Text(c, a.tr("正在加载 Pull Request 详情…", "Loading Pull Request details…")).
				FontSize(13).TextColor(p.TextMuted)
			if pt.Summary.Title != "" {
				ui.Textf(c, "#%d · %s", pt.Number, pt.Summary.Title).FontSize(11.5).TextColor(p.TextDim)
			}
		})
		return
	}

	ui.Column(c.Key("pr-err:" + pt.Key)).Grow(1).FillWidth().Center().Gap(10).Padding(28).Children(func() {
		if pt.Err != "" {
			theme.DrawIcon(c, theme.IconErrorCircle, 24, p.Error)
			ui.Text(c, a.tr("加载 Pull Request 失败", "Failed to load Pull Request")).
				FontSize(14).Bold().TextColor(p.Error)
			ui.Text(c, pt.Err).FontSize(12).TextColor(p.TextMuted).Wrap().MaxWidth(520)
		} else {
			theme.DrawIcon(c, theme.IconPR, 24, p.TextDim)
			ui.Text(c, a.tr("尚未加载 PR 详情", "Pull Request details not loaded")).
				FontSize(13).TextColor(p.TextMuted)
		}
		if wincPillBtn(c, p, "pr-err-retry:"+pt.Key, a.tr("重试", "Retry"), true) {
			a.loadPRTabDetail(pt, true)
		}
	})
}

// ==================== SUB-TAB 0: OVERVIEW ====================

func (a *App) prOverviewView(c *ui.Context, p theme.Palette, pt *prTab) {
	det := pt.Detail
	if det == nil {
		return
	}
	opts, cmOpts := ensurePRMarkdownOptions(a, c.Services(), p, pt)
	availW := a.prTabAvailableWidth(c)
	twoCol := availW == 0 || availW >= 860

	renderLeftBody := func() {
		// 1. Collapsible AI Review Summary Card
		if pt.AIReviewSessionID != "" || pt.AIReviewLoading || pt.AIReview != nil || pt.AIReviewErr != "" {
			a.prAIReviewCardView(c, p, pt)
		}

		// 2. PR Description Card
		a.prDescriptionCardView(c, p, pt, det, opts)

		// 3. Activity & Review Threads Section
		a.prActivitySectionView(c, p, pt, det, cmOpts)
	}

	if twoCol {
		// Wide/fullscreen two-column layout: full-width responsive main scroll on the left
		// paired with a sticky right-docked metadata rail (no right-side dead void on 2K/4K displays).
		ui.Row(c.Key("pr-ov-split:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().
			AlignItems(ui.Stretch).Clip().Children(func() {
			ui.Scroll(c.Key("pr-ov-scroll:" + pt.Key)).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Clip().
				TrackScroll(&pt.OverviewScroll).Children(func() {
				ui.Column(c.Key("pr-ov-main:"+pt.Key)).FillWidth().Padding(20, 24, 32, 24).Gap(16).Children(func() {
					renderLeftBody()
				})
			})

			ui.Scroll(c.Key("pr-ov-rail-scroll:"+pt.Key)).Width(296).Shrink(0).FillHeight().MinHeight(0).Clip().
				BorderWidth(0, 0, 0, 1).BorderColor(p.Border).
				TrackScroll(&pt.OverviewRailScroll).Children(func() {
				ui.Column(c.Key("pr-ov-rail:"+pt.Key)).FillWidth().Padding(20, 16, 28, 16).Gap(12).Children(func() {
					a.prOverviewRightRailView(c, p, pt, det)
				})
			})
		})
		return
	}

	ui.Scroll(c.Key("pr-ov-scroll:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().Clip().
		TrackScroll(&pt.OverviewScroll).Children(func() {
		ui.Column(c.Key("pr-ov-stack:"+pt.Key)).FillWidth().Padding(16, 18, 28, 18).Gap(18).Children(func() {
			ui.Column(c.Key("pr-ov-main:" + pt.Key)).FillWidth().MinWidth(0).Gap(16).Children(func() {
				renderLeftBody()
			})
			ui.Column(c.Key("pr-ov-rail:" + pt.Key)).FillWidth().Gap(12).Children(func() {
				a.prOverviewRightRailView(c, p, pt, det)
			})
		})
	})
}

func (a *App) prAIReviewCardView(c *ui.Context, p theme.Palette, pt *prTab) {
	monoFam := a.prMonoFamily()
	ui.Column(c.Key("pr-ai-card:"+pt.Key)).FillWidth().Padding(12, 14).Gap(10).
		Radius(theme.RadiusCard).Background(p.AIViolet.Alpha(0.08)).
		BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.32)).Children(func() {
		// Card Header
		ui.Row(c.Key("pr-ai-hdr:" + pt.Key)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, a.tr("✦ AI Review 摘要", "✦ AI Review Summary")).
				FontSize(12.5).Bold().TextColor(p.AIViolet).SingleLine()
			ui.Row(c).Height(18).Padding(0, 6).Shrink(0).Center().Radius(4).
				Background(p.CardBg.Alpha(0.75)).BorderWidth(1).BorderColor(p.Border).Children(func() {
				ui.Text(c, a.tr("Plan 只读起草 · 人工确认发出", "Plan Draft · Human Confirm")).
					FontSize(9.5).TextColor(p.TextMuted).SingleLine()
			})
			if pt.AIReviewLoading {
				wincSpinner(c, 12, p.AIViolet)
				ui.Text(c, a.tr("正在右侧 AI 侧栏审查中…", "Streaming in AI sidebar…")).
					FontSize(11).TextColor(p.TextMuted).SingleLine()
			}
			ui.Box(c).Grow(1)
			if !pt.AIReviewLoading && pt.AIReview != nil && strings.TrimSpace(pt.AIReview.Summary) != "" {
				revDraftBtn := ui.Row(c.Key("pr-ai-fill-review:"+pt.Key)).Height(21).Padding(0, 8).Center().
					Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Background(p.Hover).BorderWidth(1).BorderColor(p.Border).
					Transition(theme.HoverTransition()).
					Tooltip(a.tr("将 AI 摘要预填进 Review 审批弹窗，由你确认选择 Approve / Request Changes / Comment 后提交", "Prefill Review dialog with AI summary for your confirmation"))
				if revDraftBtn.Hovered() {
					revDraftBtn.Background(p.CurrentFile)
				}
				revDraftBtn.Children(func() {
					ui.Text(c, a.tr("填入 Review 总结", "Prefill Review")).FontSize(10.5).TextColor(p.Text).SingleLine()
				})
				if revDraftBtn.Clicked() {
					draft := pt.AIReview.Summary
					if len(pt.AIReview.Bullets) > 0 {
						draft += "\n\n"
						for _, b := range pt.AIReview.Bullets {
							draft += "- " + b + "\n"
						}
					}
					a.openPRReviewModalWithDraft(pt, draft)
				}
			}
			if pt.AIReviewSessionID != "" {
				chatLbl := a.tr("在 AI 侧栏继续对话 →", "Continue in AI Chat →")
				if pt.AIReviewLoading {
					chatLbl = a.tr("查看实时对话 →", "View Live Chat →")
				}
				chatBtn := ui.Row(c.Key("pr-ai-open-chat:"+pt.Key)).Height(21).Padding(0, 8).Center().
					Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Background(p.AIViolet.Alpha(0.16)).BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.38)).
					Transition(theme.HoverTransition())
				if chatBtn.Hovered() {
					chatBtn.Background(p.AIViolet.Alpha(0.26))
				}
				chatBtn.Children(func() {
					ui.Text(c, chatLbl).FontSize(10.5).Bold().TextColor(p.AIViolet).SingleLine()
				})
				if chatBtn.Clicked() {
					a.openPRAIReviewSession(pt)
				}
			}
			if pt.AIReviewLoading && pt.AIReviewSessionID != "" && a.ai.mgr != nil {
				stopBtn := ui.Row(c.Key("pr-ai-stop:"+pt.Key)).Height(21).Padding(0, 7).Center().
					Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					Background(p.Error.Alpha(0.14)).BorderWidth(1).BorderColor(p.Error.Alpha(0.35)).
					Transition(theme.HoverTransition())
				if stopBtn.Hovered() {
					stopBtn.Background(p.Error.Alpha(0.24))
				}
				stopBtn.Children(func() {
					ui.Text(c, a.tr("停止", "Stop")).FontSize(10.5).Bold().TextColor(p.Error).SingleLine()
				})
				if stopBtn.Clicked() {
					a.ai.mgr.Cancel(pt.AIReviewSessionID)
				}
			} else if !pt.AIReviewLoading {
				if wincIconBtn(c, p, "pr-ai-rerun:"+pt.Key, theme.IconRefresh, 20, false, false, a.tr("新开一轮 AI Review 对话", "Start Fresh AI Review Chat")) {
					a.startPRAIReviewChat(pt, true)
				}
			}
			toggleLbl := a.tr("展开", "Expand")
			if pt.AIReviewExpanded {
				toggleLbl = a.tr("收起", "Collapse")
			}
			tog := ui.Row(c.Key("pr-ai-toggle:"+pt.Key)).Height(20).Padding(0, 7).Center().
				Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
			if tog.Hovered() {
				tog.Background(p.AIViolet.Alpha(0.16))
			}
			tog.Children(func() {
				ui.Text(c, toggleLbl).FontSize(11).TextColor(p.AIViolet).SingleLine()
			})
			if tog.Clicked() {
				pt.AIReviewExpanded = !pt.AIReviewExpanded
			}
		})

		if !pt.AIReviewExpanded {
			return
		}

		if pt.AIReviewErr != "" {
			ui.Text(c, pt.AIReviewErr).FontSize(11.5).TextColor(p.Error).Wrap()
		}

		rep := pt.AIReview
		if rep == nil {
			return
		}

		if strings.TrimSpace(rep.Summary) != "" {
			ui.Text(c, rep.Summary).FontSize(12.5).TextColor(p.Text).Wrap().LineHeight(1.45)
		}

		if len(rep.Bullets) > 0 {
			ui.Column(c.Key("pr-ai-bullets:" + pt.Key)).FillWidth().Gap(4).Children(func() {
				for bi, b := range rep.Bullets {
					ui.Row(c.Key(fmt.Sprintf("pr-ai-b:%s:%d", pt.Key, bi))).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
						ui.Text(c, "•").FontSize(12).Bold().TextColor(p.AIViolet).Shrink(0)
						ui.Text(c, b).FontSize(12).TextColor(p.TextMuted).Grow(1).MinWidth(0).Wrap().LineHeight(1.4)
					})
				}
			})
		}

		if len(rep.Hotspots) > 0 {
			undraftedCount := 0
			for _, h := range rep.Hotspots {
				if strings.TrimSpace(h.FilePath) != "" && strings.TrimSpace(h.Note) != "" && !pt.DraftedHotspots[prHotspotDraftKey(h)] {
					undraftedCount++
				}
			}
			ui.Column(c.Key("pr-ai-hotspots:"+pt.Key)).FillWidth().Gap(6).Padding(2, 0, 0, 0).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, a.tr("风险热点 (%d)", "Risk Hotspots (%d)"), len(rep.Hotspots)).
						FontSize(11).Bold().TextColor(p.TextMuted)
					ui.Box(c).Grow(1)
					if undraftedCount > 0 {
						batchBtn := ui.Row(c.Key("pr-ai-hs-batch:"+pt.Key)).Height(21).Padding(0, 8).Gap(4).Center().
							Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Background(p.Warning.Alpha(0.14)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.38)).
							Transition(theme.HoverTransition()).
							Tooltip(a.tr("将所有热点加入你的私密 Pending Review 草稿队列，不会立即公开，需你点顶部 Review ▾ 确认发出", "Add all hotspots to your private Pending review drafts; nothing is published until you submit"))
						if batchBtn.Hovered() {
							batchBtn.Background(p.Warning.Alpha(0.24))
						}
						batchBtn.Children(func() {
							if pt.ActionBusy == "pending:all" {
								wincSpinner(c, 10, p.Warning)
							}
							ui.Textf(c, a.tr("+ 一键加入待提交 Review (%d)", "+ Queue All as Pending (%d)"), undraftedCount).
								FontSize(10.5).Bold().TextColor(p.Warning).SingleLine()
						})
						if batchBtn.Clicked() && pt.ActionBusy == "" {
							a.addAllHotspotsAsPendingReview(pt)
						}
					}
				})
				for hi, h := range rep.Hotspots {
					hs := h
					hsKey := prHotspotDraftKey(hs)
					isDrafted := pt.DraftedHotspots[hsKey]
					sevCol, sevLabel := prHotspotSeverityStyle(p, hs.Severity)
					loc := hs.FilePath
					if hs.Line > 0 {
						loc = fmt.Sprintf("%s:%d", hs.FilePath, hs.Line)
					}
					row := ui.Row(c.Key(fmt.Sprintf("pr-ai-hs:%s:%d", pt.Key, hi))).
						FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).
						Radius(theme.RadiusRow).Background(p.CardBg.Alpha(0.82)).
						BorderWidth(1).BorderColor(p.Border).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition())
					if row.Hovered() {
						row.BorderColor(p.AIViolet.Alpha(0.5)).Background(p.CardBg)
					}
					jumpClicked := false
					draftClicked := false
					pendingClicked := false
					row.Children(func() {
						ui.Row(c).Height(18).Padding(0, 6).Shrink(0).Center().Radius(4).
							Background(sevCol.Alpha(0.15)).Children(func() {
							ui.Text(c, sevLabel).FontSize(9.5).Bold().TextColor(sevCol).SingleLine()
						})
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							if loc != "" {
								ui.Text(c, loc).Font(monoFam).FontSize(11.5).Bold().TextColor(p.Text).
									SingleLine().Ellipsis("…")
							}
							if hs.Note != "" {
								ui.Text(c, hs.Note).FontSize(11.5).TextColor(p.TextMuted).Wrap().LineHeight(1.35)
							}
						})
						if isDrafted {
							ui.Row(c).Height(22).Padding(0, 7).Shrink(0).Center().Radius(theme.RadiusRow).
								Background(p.GitAdd.Alpha(0.14)).BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.35)).Children(func() {
								ui.Text(c, a.tr("✓ 已在 Pending", "✓ In Pending")).
									FontSize(10).Bold().TextColor(p.GitAdd).SingleLine()
							})
						} else if hs.FilePath != "" {
							pBtn := ui.Row(c.Key(fmt.Sprintf("pr-ai-hs-pend:%s:%d", pt.Key, hi))).
								Height(22).Padding(0, 7).Shrink(0).Center().Radius(theme.RadiusRow).
								Background(p.Warning.Alpha(0.13)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.35)).
								Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
								Tooltip(a.tr("直接加入待提交 Review 草稿队列（私密草稿，需点 Review ▾ 确认才发出）", "Add to private Pending review drafts"))
							if pBtn.Hovered() {
								pBtn.Background(p.Warning.Alpha(0.24))
							}
							pBtn.Children(func() {
								ui.Text(c, a.tr("+ 待提交", "+ Pending")).
									FontSize(10.5).Bold().TextColor(p.Warning).SingleLine()
							})
							if pBtn.Clicked() {
								pendingClicked = true
							}
						}
						dBtn := ui.Row(c.Key(fmt.Sprintf("pr-ai-hs-draft:%s:%d", pt.Key, hi))).
							Height(22).Padding(0, 7).Shrink(0).Center().Radius(theme.RadiusRow).
							Background(p.Hover).BorderWidth(1).BorderColor(p.Border).
							Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
							Tooltip(a.tr("仅预填到本地 Diff 行内评论框，不会自动发送到 GitHub", "Prefill local inline diff composer only; never auto-posts to GitHub"))
						if dBtn.Hovered() {
							dBtn.Background(p.CurrentFile)
						}
						dBtn.Children(func() {
							ui.Text(c, a.tr("填入评论框", "Draft")).
								FontSize(10.5).TextColor(p.TextMuted).SingleLine()
						})
						if dBtn.Clicked() {
							draftClicked = true
						}
						jBtn := ui.Row(c.Key(fmt.Sprintf("pr-ai-hs-go:%s:%d", pt.Key, hi))).
							Height(22).Padding(0, 8).Shrink(0).Center().Radius(theme.RadiusRow).
							Background(p.AIViolet.Alpha(0.14)).Cursor(ui.CursorPointer).
							Transition(theme.HoverTransition())
						if jBtn.Hovered() {
							jBtn.Background(p.AIViolet.Alpha(0.24))
						}
						jBtn.Children(func() {
							ui.Text(c, a.tr("跳转 →", "Jump →")).
								FontSize(10.5).Bold().TextColor(p.AIViolet).SingleLine()
						})
						if jBtn.Clicked() {
							jumpClicked = true
						}
					})
					if pendingClicked {
						a.addHotspotAsPendingReview(pt, hs)
					} else if draftClicked {
						a.prefillPRInlineCommentFromHotspot(pt, hs)
					} else if jumpClicked || row.Clicked() {
						a.jumpPRToFileLine(pt, hs.FilePath, hs.Line)
					}
				}
			})
		}
	})
}

func prHotspotSeverityStyle(p theme.Palette, sev string) (ui.Color, string) {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "high", "critical":
		return p.Error, "HIGH"
	case "low":
		return p.Accent, "LOW"
	default:
		return p.Warning, "MED"
	}
}

func (a *App) prDescriptionCardView(c *ui.Context, p theme.Palette, pt *prTab, det *pr.PRDetail, opts *markdown.Options) {
	author := prUserLogin(det.PR.Author)
	bodyMD := pr.SanitizeMarkdown(det.PR.Body)
	ui.Column(c.Key("pr-desc-card:"+pt.Key)).FillWidth().Padding(16, 18).Gap(12).
		Radius(theme.RadiusCard).Background(p.CardBg).
		BorderWidth(1).BorderColor(p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			prTabAvatarCircle(c, p, author, 22)
			ui.Text(c, "@"+author).FontSize(12).Bold().TextColor(p.Text).SingleLine()
			if rel := a.prRelTime(det.PR.CreatedAt); rel != "" {
				ui.Textf(c, a.tr("创建于 %s", "opened %s"), rel).FontSize(11.5).TextColor(p.TextDim).SingleLine()
			}
			ui.Box(c).Grow(1)
			if relUp := a.prRelTime(det.PR.UpdatedAt); relUp != "" && !det.PR.UpdatedAt.Equal(det.PR.CreatedAt) {
				ui.Textf(c, a.tr("更新于 %s", "updated %s"), relUp).FontSize(11).TextColor(p.TextDim).SingleLine()
			}
			if bodyMD != "" {
				if diffMicroTextBtn(c, p, "pr-desc-copy:"+pt.Key, a.tr("复制", "Copy"), false, a.tr("复制 PR 描述", "Copy PR description")) {
					c.WriteClipboard(bodyMD)
					a.notifyToast(a.tr("已复制 PR 描述", "Description Copied"), fmt.Sprintf("#%d", pt.Number), "ok")
				}
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(p.Border.Alpha(0.7))

		if bodyMD == "" {
			ui.Text(c, a.tr("暂无 PR 描述。", "No description provided.")).
				FontSize(12.5).TextColor(p.TextDim)
		} else {
			markdown.View(c.Key("pr-md:"+pt.Key), bodyMD, opts).FillWidth()
		}
	})
}

func (a *App) prActivitySectionView(c *ui.Context, p theme.Palette, pt *prTab, det *pr.PRDetail, cmOpts *markdown.Options) {
	var unresolved, resolved []pr.ReviewThread
	for _, th := range det.Threads {
		if th.IsResolved {
			resolved = append(resolved, th)
		} else {
			unresolved = append(unresolved, th)
		}
	}

	ui.Column(c.Key("pr-activity:" + pt.Key)).FillWidth().Gap(12).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, a.tr("讨论与评审记录", "Activity & Review Threads")).
				FontSize(13).Bold().TextColor(p.Text)
			totalItems := len(unresolved) + len(det.Timeline)
			if totalItems > 0 {
				ui.Row(c).Height(18).Padding(0, 6).Center().Radius(9).Background(p.Hover).Children(func() {
					ui.Text(c, strconv.Itoa(totalItems)).FontSize(10.5).Bold().TextColor(p.TextMuted).SingleLine()
				})
			}
		})

		// 1. Unresolved inline review threads first
		for ti, th := range unresolved {
			a.prOverviewThreadCard(c, p, pt, th, fmt.Sprintf("pr-ov-th:%s:%s:%d", pt.Key, th.ID, ti), false)
		}

		// 2. General timeline comments
		for ci, cm := range det.Timeline {
			comment := cm
			author := prUserLogin(comment.Author)
			body := pr.SanitizeMarkdown(comment.Body)
			tlKey := fmt.Sprintf("pr-tl:%s:%s:%d", pt.Key, comment.ID, ci)
			ui.Column(c.Key(tlKey)).
				FillWidth().Padding(12, 14).Gap(8).Radius(theme.RadiusCard).
				Background(p.GroupBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					prTabAvatarCircle(c, p, author, 20)
					ui.Text(c, "@"+author).FontSize(11.5).Bold().TextColor(p.Text).SingleLine()
					if rel := a.prRelTime(comment.CreatedAt); rel != "" {
						ui.Text(c, rel).FontSize(11).TextColor(p.TextDim).SingleLine()
					}
					ui.Box(c).Grow(1)
					if body != "" {
						if diffMicroTextBtn(c, p, tlKey+":copy", a.tr("复制", "Copy"), false, a.tr("复制评论内容", "Copy comment")) {
							c.WriteClipboard(body)
							a.notifyToast(a.tr("已复制评论内容", "Comment Copied"), "@"+author, "ok")
						}
						if prAIBadgeBtn(c, p, tlKey+":ai", a.tr("✦ 带入 AI", "✦ To AI"), a.tr("将此评论作为上下文带入右侧 AI 对话框", "Attach this comment to the AI sidebar composer")) {
							a.attachPRCommentToAI(c, pt, comment)
						}
					}
				})
				if body == "" {
					ui.Text(c, a.tr("（无内容）", "(empty)")).FontSize(12).TextColor(p.TextDim)
				} else {
					markdown.View(c.Key(fmt.Sprintf("pr-tl-md:%s:%s:%d", pt.Key, comment.ID, ci)), body, cmOpts).FillWidth()
				}
			})
		}

		// 3. Collapsible Resolved conversations toggle
		if len(resolved) > 0 {
			arrow := "▸"
			if pt.ShowResolved {
				arrow = "▾"
			}
			tog := ui.Row(c.Key("pr-ov-resolved-tog:"+pt.Key)).FillWidth().Height(30).Padding(0, 10).Gap(6).
				AlignItems(ui.Center).Radius(theme.RadiusRow).Background(p.GroupBg).
				BorderWidth(1).BorderColor(p.Border).Cursor(ui.CursorPointer).
				Transition(theme.HoverTransition())
			if tog.Hovered() {
				tog.Background(p.Hover)
			}
			tog.Children(func() {
				ui.Textf(c, a.tr("%s %d 条已解决讨论 (Resolved)", "%s %d resolved conversations"), arrow, len(resolved)).
					FontSize(11.5).TextColor(p.TextMuted).SingleLine()
			})
			if tog.Clicked() {
				pt.ShowResolved = !pt.ShowResolved
			}

			if pt.ShowResolved {
				for ti, th := range resolved {
					a.prOverviewThreadCard(c, p, pt, th, fmt.Sprintf("pr-ov-res:%s:%s:%d", pt.Key, th.ID, ti), true)
				}
			}
		}

		// 4. Bottom General Comment Composer
		ui.Column(c.Key("pr-ov-composer:"+pt.Key)).FillWidth().Padding(12, 14).Gap(8).
			Radius(theme.RadiusCard).Background(p.CardBg).
			BorderWidth(1).BorderColor(p.Border).Children(func() {
			ui.Text(c, a.tr("发表评论", "Leave a comment")).FontSize(12).Bold().TextColor(p.Text)
			ta := ui.TextArea(c.Key("pr-ov-comment-ta:"+pt.Key), &pt.OverviewComment).
				FillWidth().Height(78).
				Placeholder(fmt.Sprintf(
					a.tr("输入评论（支持 Markdown，%s 发送）…", "Write a comment (Markdown supported, %s to post)…"),
					keymap.DisplayStroke("⌘↵"),
				))
			if ta.Focused() && c.Shortcut(ui.Cmd, ui.KeyEnter) {
				a.postPRGeneralComment(pt)
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, a.tr("%s 快速发送", "%s to send"), keymap.DisplayStroke("⌘↵")).
					FontSize(10.5).TextColor(p.TextDim)
				ui.Box(c).Grow(1)
				canPost := strings.TrimSpace(pt.OverviewComment) != "" && pt.ActionBusy != "comment"
				postBtn := ui.Row(c.Key("pr-ov-comment-send:"+pt.Key)).Height(26).Padding(0, 12).Gap(6).
					Center().Radius(theme.RadiusRow).Transition(theme.HoverTransition())
				if canPost {
					postBtn.Cursor(ui.CursorPointer)
					if postBtn.Hovered() {
						postBtn.Background(p.Accent)
					} else {
						postBtn.Background(p.AccentFill)
					}
				} else {
					postBtn.Background(p.Hover)
				}
				postBtn.Children(func() {
					if pt.ActionBusy == "comment" {
						wincSpinner(c, 11, p.TextMuted)
					}
					fg := p.TextDim
					if canPost {
						fg = p.OnAccent
					}
					t := ui.Text(c, a.tr("发送评论", "Comment")).FontSize(11.5).TextColor(fg).SingleLine()
					if canPost {
						t.Bold()
					}
				})
				if canPost && postBtn.Clicked() {
					a.postPRGeneralComment(pt)
				}
			})
		})
	})
}

func (a *App) prOverviewThreadCard(c *ui.Context, p theme.Palette, pt *prTab, th pr.ReviewThread, key string, resolved bool) {
	monoFam := a.prMonoFamily()
	firstAuthor := "reviewer"
	var firstTime time.Time
	if len(th.Comments) > 0 {
		firstAuthor = prUserLogin(th.Comments[0].Author)
		firstTime = th.Comments[0].CreatedAt
	}
	dispLine := prThreadAnchorLine(th)
	locLabel := th.Path
	if dispLine > 0 {
		locLabel = fmt.Sprintf("%s:%d", th.Path, dispLine)
	}

	borderCol := p.Border
	if th.IsPending {
		borderCol = p.Warning.Alpha(0.55)
	} else if !resolved {
		borderCol = p.Accent.Alpha(0.28)
	}
	cardBg := p.GroupBg
	if resolved {
		cardBg = p.GroupBg.Alpha(0.65)
	}

	ui.Column(c.Key(key)).FillWidth().Radius(theme.RadiusCard).Background(cardBg).
		BorderWidth(1).BorderColor(borderCol).Clip().Children(func() {
		// Thread Header
		ui.Row(c.Key(key+":hdr")).FillWidth().Padding(8, 12).Gap(7).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			prTabAvatarCircle(c, p, firstAuthor, 20)
			ui.Text(c, "@"+firstAuthor).FontSize(11.5).Bold().TextColor(p.Text).Shrink(0).SingleLine()
			if rel := a.prRelTime(firstTime); rel != "" {
				ui.Text(c, rel).FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
			}
			if th.IsPending {
				ui.Row(c).Height(18).Padding(0, 6).Shrink(0).Center().Radius(4).
					Background(p.Warning.Alpha(0.18)).Children(func() {
					ui.Text(c, "Pending").FontSize(10).Bold().TextColor(p.Warning).SingleLine()
				})
			}
			if locLabel != "" {
				locBtn := ui.Row(c.Key(key+":loc")).Height(20).Padding(0, 6).MinWidth(0).MaxWidth(280).
					AlignItems(ui.Center).Radius(4).Background(p.Hover).
					Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).Tooltip(locLabel)
				if locBtn.Hovered() {
					locBtn.Background(p.Accent.Alpha(0.14))
				}
				locBtn.Children(func() {
					ui.Text(c, locLabel).Font(monoFam).FontSize(10.5).TextColor(p.Accent).SingleLine().Ellipsis("…")
				})
				if locBtn.Clicked() {
					a.jumpPRToFileLine(pt, th.Path, dispLine)
				}
			}
			ui.Box(c).Grow(1)

			if copyTxt := formatPRThreadForCopy(th); copyTxt != "" {
				if diffMicroTextBtn(c, p, key+":copy", a.tr("复制", "Copy"), false, a.tr("复制此评审讨论内容", "Copy review comment text")) {
					c.WriteClipboard(copyTxt)
					a.notifyToast(a.tr("已复制评论内容", "Comment Copied"), locLabel, "ok")
				}
				if prAIBadgeBtn(c, p, key+":ai", a.tr("✦ 带入 AI", "✦ To AI"), a.tr("将此评论及附近 Diff 上下文带入右侧 AI 对话框", "Attach this review comment and surrounding diff to AI chat")) {
					a.attachPRThreadToAI(c, pt, th)
				}
			}
			if th.Path != "" {
				if diffMicroTextBtn(c, p, key+":diff", a.tr("在 Diff 中查看", "View in Diff"), false, "") {
					a.jumpPRToFileLine(pt, th.Path, dispLine)
				}
			}
			resLabel := a.tr("解决", "Resolve")
			if resolved {
				resLabel = a.tr("重新打开", "Unresolve")
			}
			if diffMicroTextBtn(c, p, key+":res", resLabel, false, "") {
				a.toggleResolvePRThread(pt, th)
			}
		})

		// Comments & Replies
		ui.Column(c.Key(key+":body")).FillWidth().Padding(10, 12).Gap(8).Children(func() {
			for ci, cm := range th.Comments {
				replyCM := cm
				if ci > 0 {
					ui.Box(c).FillWidth().Height(1).Background(p.Border.Alpha(0.6))
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						au := prUserLogin(replyCM.Author)
						prTabAvatarCircle(c, p, au, 16)
						ui.Text(c, "@"+au).FontSize(11).Bold().TextColor(p.Text).SingleLine()
						if rel := a.prRelTime(replyCM.CreatedAt); rel != "" {
							ui.Text(c, rel).FontSize(10).TextColor(p.TextDim).SingleLine()
						}
						ui.Box(c).Grow(1)
						if txt := pr.SanitizeMarkdown(replyCM.Body); txt != "" {
							if diffMicroTextBtn(c, p, fmt.Sprintf("%s:rcopy:%d", key, ci), a.tr("复制", "Copy"), false, a.tr("复制此条回复", "Copy this reply")) {
								c.WriteClipboard(txt)
								a.notifyToast(a.tr("已复制回复内容", "Reply Copied"), "@"+au, "ok")
							}
						}
					})
				}
				a.renderPRCommentBody(c, p, pt, th, replyCM, "", "", nil, fmt.Sprintf("%s:cm:%d", key, ci))
			}
		})

		// Inline reply box on unresolved threads in Overview
		if !resolved {
			a.renderPRThreadReplyBar(c, p, pt, th, key+":reply")
		}
	})
}

func (a *App) prOverviewRightRailView(c *ui.Context, p theme.Palette, pt *prTab, det *pr.PRDetail) {
	monoFam := a.prMonoFamily()

	// 1. Reviewers Card
	ui.Column(c.Key("pr-rail-reviewers:"+pt.Key)).FillWidth().Padding(12, 12).Gap(8).
		Radius(theme.RadiusCard).Background(p.GroupBg).
		BorderWidth(1).BorderColor(p.Border).Children(func() {
		ui.Text(c, a.tr("评审人", "Reviewers")).FontSize(11.5).Bold().TextColor(p.TextMuted)
		if len(det.PR.Reviewers) == 0 {
			ui.Text(c, a.tr("暂未指派评审人", "No reviewers assigned")).FontSize(11.5).TextColor(p.TextDim)
		} else {
			for ri, rv := range det.PR.Reviewers {
				login := prUserLogin(rv.User)
				stText, stCol := prReviewerDecisionStyle(p, rv.State)
				ui.Row(c.Key(fmt.Sprintf("pr-rail-rv:%s:%d:%s", pt.Key, ri, login))).
					FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					prTabAvatarCircle(c, p, login, 20)
					ui.Text(c, "@"+login).FontSize(11.5).TextColor(p.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Row(c).Height(18).Padding(0, 6).Shrink(0).Center().Radius(4).
						Background(stCol.Alpha(0.14)).Children(func() {
						ui.Text(c, stText).FontSize(10).Bold().TextColor(stCol).SingleLine()
					})
				})
			}
		}
		reqBtn := ui.Row(c.Key("pr-rail-req-rv:" + pt.Key)).FillWidth().Height(26).Center().
			Radius(theme.RadiusRow).Background(p.Hover).BorderWidth(1).BorderColor(p.Border).
			Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
		if reqBtn.Hovered() {
			reqBtn.Background(p.CurrentFile)
		}
		reqBtn.Children(func() {
			ui.Text(c, a.tr("+ 请求评审人", "+ Request reviewer")).FontSize(11.5).TextColor(p.Text).SingleLine()
		})
		if reqBtn.Clicked() {
			a.openPRReviewerModal(pt)
		}
	})

	// 2. Checks Summary Card
	chkSum := prComputeChecksSummary(pt)
	ui.Column(c.Key("pr-rail-checks:"+pt.Key)).FillWidth().Padding(12, 12).Gap(7).
		Radius(theme.RadiusCard).Background(p.GroupBg).
		BorderWidth(1).BorderColor(p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, "Checks (%d/%d)", chkSum.Pass, chkSum.Total).
				FontSize(11.5).Bold().TextColor(p.TextMuted).Grow(1).MinWidth(0)
			if len(det.Checks) > 0 {
				allBtn := ui.Row(c.Key("pr-rail-checks-all:"+pt.Key)).Height(18).Padding(0, 5).Center().
					Radius(4).Cursor(ui.CursorPointer)
				if allBtn.Hovered() {
					allBtn.Background(p.Hover)
				}
				allBtn.Children(func() {
					ui.Text(c, a.tr("全部 →", "All →")).FontSize(10.5).TextColor(p.Accent).SingleLine()
				})
				if allBtn.Clicked() {
					a.switchPRSubtab(pt, prSubtabChecks)
				}
			}
		})
		if len(det.Checks) == 0 {
			ui.Text(c, a.tr("暂无 CI 检查项", "No checks reported")).FontSize(11.5).TextColor(p.TextDim)
		} else {
			limit := min(len(det.Checks), 8)
			for ci := 0; ci < limit; ci++ {
				chk := det.Checks[ci]
				idx := ci
				sym, col, _ := prCheckStatusVisual(p, chk)
				row := ui.Row(c.Key(fmt.Sprintf("pr-rail-chk:%s:%d:%s", pt.Key, ci, chk.ID))).
					FillWidth().Height(24).Padding(0, 6).Gap(6).AlignItems(ui.Center).
					Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
				if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ui.Text(c, sym).FontSize(11).Bold().TextColor(col).Shrink(0)
					ui.Text(c, chk.Name).FontSize(11.5).TextColor(p.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if chk.Duration != "" {
						ui.Text(c, chk.Duration).FontSize(10).TextColor(p.TextDim).Shrink(0).SingleLine()
					}
				})
				if row.Clicked() {
					pt.ActiveCheckIdx = idx
					a.switchPRSubtab(pt, prSubtabChecks)
				}
			}
		}
	})

	// 3. Branch & Worktree Card
	ui.Column(c.Key("pr-rail-wt:"+pt.Key)).FillWidth().Padding(12, 12).Gap(8).
		Radius(theme.RadiusCard).Background(p.GroupBg).
		BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		ui.Text(c, a.tr("分支与 Worktree", "Branch & Worktree")).FontSize(11.5).Bold().TextColor(p.TextMuted)
		branchTip := fmt.Sprintf("%s → %s", det.PR.HeadRef, det.PR.BaseRef)
		ui.Column(c).FillWidth().Padding(7, 9).Gap(4).Radius(4).Background(p.CardBg).
			BorderWidth(1).BorderColor(p.Border).Clip().Tooltip(branchTip).Children(func() {
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Clip().Children(func() {
				ui.Text(c, det.PR.HeadRef).Font(monoFam).FontSize(11).Bold().TextColor(p.Text).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if det.PR.HeadRef != "" {
					copyBtn := ui.Row(c.Key("pr-rail-copy-branch:"+pt.Key)).Height(18).Padding(0, 5).Shrink(0).
						Center().Radius(3).Cursor(ui.CursorPointer).Tooltip(a.tr("复制源分支名", "Copy head branch name"))
					if copyBtn.Hovered() {
						copyBtn.Background(p.Hover)
					}
					copyBtn.Children(func() {
						ui.Text(c, a.tr("复制", "Copy")).FontSize(9.5).TextColor(p.TextDim).SingleLine()
					})
					if copyBtn.Clicked() {
						c.WriteClipboard(det.PR.HeadRef)
						a.notifyToast(a.tr("已复制分支名", "Branch Copied"), det.PR.HeadRef, "ok")
					}
				}
			})
			if det.PR.BaseRef != "" {
				ui.Text(c, "→ "+det.PR.BaseRef).Font(monoFam).FontSize(10.5).TextColor(p.TextMuted).
					FillWidth().MinWidth(0).SingleLine().Ellipsis("…")
			}
		})
		wtBtn := ui.Row(c.Key("pr-rail-wt-open:"+pt.Key)).FillWidth().Height(28).Padding(0, 10).Gap(5).
			Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
			BorderWidth(1).BorderColor(p.Accent.Alpha(0.4)).Transition(theme.HoverTransition())
		if wtBtn.Hovered() {
			wtBtn.Background(p.Accent.Alpha(0.20))
		} else {
			wtBtn.Background(p.Accent.Alpha(0.11))
		}
		wtBtn.Children(func() {
			if pt.ActionBusy == "worktree" {
				wincSpinner(c, 11, p.Accent)
			}
			ui.Text(c, a.tr("✨ 在新 Worktree 窗口打开", "✨ Open in New Worktree Window")).
				FontSize(11).Bold().TextColor(p.Accent).SingleLine()
		})
		if wtBtn.Clicked() && a.gitRepo != nil && pt.ActionBusy == "" {
			a.openPRInNewWorktree(pt)
		}
	})

	// 4. Changes Summary Card
	add := det.PR.Additions
	del := det.PR.Deletions
	nFiles := len(pt.Files)
	if nFiles == 0 {
		nFiles = det.PR.ChangedFiles
	}
	ui.Column(c.Key("pr-rail-changes:"+pt.Key)).FillWidth().Padding(12, 12).Gap(8).
		Radius(theme.RadiusCard).Background(p.GroupBg).
		BorderWidth(1).BorderColor(p.Border).Children(func() {
		ui.Text(c, a.tr("变更统计", "Changes")).FontSize(11.5).Bold().TextColor(p.TextMuted)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, "+%d", add).Font(monoFam).FontSize(12).Bold().TextColor(p.GitAdd).SingleLine()
			ui.Textf(c, "-%d", del).Font(monoFam).FontSize(12).Bold().TextColor(p.GitDel).SingleLine()
			ui.Box(c).Grow(1)
			ui.Textf(c, a.tr("%d 个文件", "%d files"), nFiles).FontSize(11).TextColor(p.TextMuted).SingleLine()
		})
		total := add + del
		if total > 0 {
			ui.Row(c).FillWidth().Height(6).Radius(3).Clip().Background(p.Hover).Children(func() {
				if add > 0 {
					ui.Box(c).Grow(float32(add)).FillHeight().Background(p.GitAdd)
				}
				if del > 0 {
					ui.Box(c).Grow(float32(del)).FillHeight().Background(p.GitDel)
				}
			})
		}
	})

	// 5. Labels Card (always visible with edit action)
	ui.Column(c.Key("pr-rail-labels:"+pt.Key)).FillWidth().Padding(12, 12).Gap(8).
		Radius(theme.RadiusCard).Background(p.GroupBg).
		BorderWidth(1).BorderColor(p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, a.tr("标签", "Labels")).FontSize(11.5).Bold().TextColor(p.TextMuted).Grow(1).MinWidth(0)
			editBtn := ui.Row(c.Key("pr-rail-labels-edit:"+pt.Key)).Height(20).Padding(0, 7).Shrink(0).Center().
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("添加或移除此 PR 的标签", "Add or remove PR labels"))
			if editBtn.Hovered() {
				editBtn.Background(p.Hover)
			}
			editBtn.Children(func() {
				ui.Text(c, a.tr("编辑", "Edit")).FontSize(10.5).TextColor(p.Accent).SingleLine()
			})
			if editBtn.Clicked() {
				a.openPRLabelModal(pt)
			}
		})
		if len(det.PR.Labels) == 0 {
			addHint := ui.Row(c.Key("pr-rail-labels-empty:" + pt.Key)).FillWidth().Height(26).Center().
				Radius(theme.RadiusRow).Background(p.Hover).BorderWidth(1).BorderColor(p.Border).
				Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
			if addHint.Hovered() {
				addHint.Background(p.CurrentFile)
			}
			addHint.Children(func() {
				ui.Text(c, a.tr("+ 添加标签", "+ Add labels")).FontSize(11).TextColor(p.TextMuted).SingleLine()
			})
			if addHint.Clicked() {
				a.openPRLabelModal(pt)
			}
		} else {
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				for li, lb := range det.PR.Labels {
					col := prTabLabelColor(lb.Color, p.Accent)
					ui.Row(c.Key(fmt.Sprintf("pr-rail-lb:%s:%d", pt.Key, li))).
						Height(20).Padding(0, 8).Center().Radius(10).
						Background(col.Alpha(0.16)).BorderWidth(1).BorderColor(col.Alpha(0.42)).Children(func() {
						ui.Text(c, lb.Name).FontSize(10.5).Bold().TextColor(col).SingleLine()
					})
				}
			})
		}
	})
}

// ==================== SUB-TAB 2: COMMITS ====================

func (a *App) prCommitsView(c *ui.Context, p theme.Palette, pt *prTab) {
	det := pt.Detail
	if det == nil || len(det.Commits) == 0 {
		ui.Column(c.Key("pr-commits-empty:" + pt.Key)).Grow(1).FillWidth().Center().Gap(8).Padding(24).Children(func() {
			theme.DrawIcon(c, theme.IconGit, 22, p.TextDim)
			ui.Text(c, a.tr("此 Pull Request 暂无提交记录", "No commits in this Pull Request")).
				FontSize(13).TextColor(p.TextMuted)
		})
		return
	}
	monoFam := a.prMonoFamily()

	ui.Scroll(c.Key("pr-commits-scroll:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
		ui.Column(c).FillWidth().Padding(18, 24, 28, 24).Gap(8).Children(func() {
			ui.Textf(c, a.tr("共 %d 次提交", "%d Commits"), len(det.Commits)).
				FontSize(12).Bold().TextColor(p.TextMuted)

			for ci, cm := range det.Commits {
				commit := cm
				shortSHA := strings.TrimSpace(commit.ShortSHA)
				if shortSHA == "" && len(commit.SHA) >= 7 {
					shortSHA = commit.SHA[:7]
				}
				subject, _, _ := strings.Cut(strings.TrimSpace(commit.Message), "\n")
				if subject == "" {
					subject = a.tr("(无提交信息)", "(no commit message)")
				}
				hasLocal := a.prHasLocalCommitHint(pt, commit.SHA)

				card := ui.Row(c.Key(fmt.Sprintf("pr-cm:%s:%d:%s", pt.Key, ci, commit.SHA))).
					FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center).
					Radius(theme.RadiusCard).Background(p.CardBg).
					BorderWidth(1).BorderColor(p.Border).Cursor(ui.CursorPointer).
					Transition(theme.HoverTransition())
				if card.Hovered() {
					card.Background(p.Hover).BorderColor(p.Accent.Alpha(0.35))
				}

				diffClicked := false
				card.Children(func() {
					// Monospace ShortSHA pill
					ui.Row(c).Height(22).Padding(0, 7).Shrink(0).Center().Radius(4).
						Background(p.Accent.Alpha(0.12)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.28)).Children(func() {
						ui.Text(c, shortSHA).Font(monoFam).FontSize(11).Bold().TextColor(p.Accent).SingleLine()
					})

					// Subject + @author · time
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Text(c, subject).FontSize(12.5).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
						meta := "@" + strings.TrimPrefix(strings.TrimSpace(commit.Author), "@")
						if strings.TrimSpace(commit.Author) == "" {
							meta = a.tr("未知作者", "unknown")
						}
						if tStr := strings.TrimSpace(commit.AuthoredAt); tStr != "" {
							meta += " · " + prFormatCommitTime(a, tStr)
						}
						ui.Text(c, meta).FontSize(11).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					})

					// +add -del stats
					if commit.Additions > 0 || commit.Deletions > 0 {
						ui.Row(c).Shrink(0).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Textf(c, "+%d", commit.Additions).Font(monoFam).FontSize(11).TextColor(p.GitAdd).SingleLine()
							ui.Textf(c, "-%d", commit.Deletions).Font(monoFam).FontSize(11).TextColor(p.GitDel).SingleLine()
						})
					}

					// Right-aligned local commit diff button when available in local repo
					if hasLocal && commit.SHA != "" {
						if wincPillBtn(c, p, fmt.Sprintf("pr-cm-diff:%s:%d", pt.Key, ci), a.tr("查看此提交 Diff", "View Commit Diff"), false) {
							diffClicked = true
						}
					}
				})

				if diffClicked {
					a.openCommitDiffTab(commit.SHA, shortSHA, "", subject)
				} else if card.Clicked() {
					a.switchPRSubtab(pt, prSubtabFiles)
				}
			}
		})
	})
}

func (a *App) prHasLocalCommitHint(pt *prTab, sha string) bool {
	sha = strings.TrimSpace(sha)
	if sha == "" || a.gitRepo == nil {
		return false
	}
	if pt != nil && pt.LocalDiffReady {
		return true
	}
	for _, gc := range a.gitCommits {
		if (gc.FullSHA != "" && strings.EqualFold(gc.FullSHA, sha)) ||
			(gc.SHA != "" && strings.HasPrefix(strings.ToLower(sha), strings.ToLower(gc.SHA))) {
			return true
		}
	}
	return false
}

// ==================== SUB-TAB 3: CHECKS ====================

func (a *App) prChecksView(c *ui.Context, p theme.Palette, pt *prTab) {
	det := pt.Detail
	if det == nil || len(det.Checks) == 0 {
		ui.Column(c.Key("pr-chks-empty:" + pt.Key)).Grow(1).FillWidth().Center().Gap(8).Padding(24).Children(func() {
			theme.DrawIcon(c, theme.IconTest, 22, p.TextDim)
			ui.Text(c, a.tr("此 Pull Request 暂无 CI 检查项", "No CI checks reported for this Pull Request")).
				FontSize(13).TextColor(p.TextMuted)
		})
		return
	}

	if pt.ActiveCheckIdx < 0 {
		pt.ActiveCheckIdx = 0
	}
	if pt.ActiveCheckIdx >= len(det.Checks) {
		pt.ActiveCheckIdx = len(det.Checks) - 1
	}
	activeChk := det.Checks[pt.ActiveCheckIdx]
	monoFam := a.prMonoFamily()

	// Lazily request log for the active check once if neither cached nor loading.
	if activeChk.ID != "" {
		if _, cached := pt.CheckLogs[activeChk.ID]; !cached && !pt.CheckLogLoading[activeChk.ID] {
			a.loadPRCheckLog(pt, activeChk)
		}
	}

	ui.Row(c.Key("pr-chks-split:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().
		AlignItems(ui.Stretch).Clip().Children(func() {
		// Left Check Runs List (260px)
		ui.Column(c.Key("pr-chks-list-col:"+pt.Key)).Width(260).Shrink(0).FillHeight().MinHeight(0).
			Background(p.GroupBg).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Clip().Children(func() {
			ui.Row(c).Height(34).Shrink(0).Padding(0, 12).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, a.tr("检查项 (%d)", "Checks (%d)"), len(det.Checks)).
					FontSize(11.5).Bold().TextColor(p.TextMuted)
			})
			ui.Scroll(c.Key("pr-chks-list-scroll:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
				ui.Column(c).FillWidth().Padding(6, 6).Gap(2).Children(func() {
					for ci, chk := range det.Checks {
						item := chk
						idx := ci
						selected := idx == pt.ActiveCheckIdx
						sym, col, running := prCheckStatusVisual(p, item)
						row := ui.Row(c.Key(fmt.Sprintf("pr-chk-row:%s:%d:%s", pt.Key, ci, item.ID))).
							FillWidth().Height(34).Padding(0, 8).Gap(8).AlignItems(ui.Center).
							Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
						if selected {
							row.Background(p.CurrentFile)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							if running {
								wincSpinner(c, 11, col)
							} else {
								ui.Text(c, sym).FontSize(12).Bold().TextColor(col).Shrink(0)
							}
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								t := ui.Text(c, item.Name).FontSize(12).SingleLine().Ellipsis("…")
								if selected {
									t.Bold().TextColor(p.Text)
								} else {
									t.TextColor(p.TextMuted)
								}
								if item.Duration != "" {
									ui.Text(c, item.Duration).FontSize(10).TextColor(p.TextDim).SingleLine()
								}
							})
						})
						if row.Clicked() {
							pt.ActiveCheckIdx = idx
							a.loadPRCheckLog(pt, item)
						}
					}
				})
			})
		})

		// Right Log Viewer
		ui.Column(c.Key("pr-chks-log-col:" + pt.Key)).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Clip().Children(func() {
			sym, col, running := prCheckStatusVisual(p, activeChk)
			// Log Header
			ui.Row(c.Key("pr-chk-log-hdr:"+pt.Key+":"+activeChk.ID)).FillWidth().Height(36).Shrink(0).
				Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				if running {
					wincSpinner(c, 12, col)
				} else {
					ui.Text(c, sym).FontSize(13).Bold().TextColor(col).Shrink(0)
				}
				ui.Text(c, activeChk.Name).FontSize(12.5).Bold().TextColor(p.Text).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if activeChk.Duration != "" {
					ui.Text(c, activeChk.Duration).Font(monoFam).FontSize(11).TextColor(p.TextDim).Shrink(0).SingleLine()
				}
				if wincIconBtn(c, p, "pr-chk-reload:"+pt.Key+":"+activeChk.ID, theme.IconRefresh, 22, false, pt.CheckLogLoading[activeChk.ID], a.tr("重新加载日志", "Reload check log")) {
					delete(pt.CheckLogs, activeChk.ID)
					a.loadPRCheckLog(pt, activeChk)
				}
				if activeChk.DetailsURL != "" {
					if wincPillBtn(c, p, "pr-chk-open-url:"+pt.Key+":"+activeChk.ID, a.tr("在浏览器打开完整日志", "Open Full Log in Browser"), false) {
						c.Services().OpenURL(activeChk.DetailsURL)
					}
				}
			})

			// Log Body
			if pt.CheckLogLoading[activeChk.ID] {
				ui.Column(c.Key("pr-chk-log-loading:" + pt.Key + ":" + activeChk.ID)).Grow(1).FillWidth().Center().Gap(8).Children(func() {
					wincSpinner(c, 16, p.Accent)
					ui.Text(c, a.tr("正在获取检查日志…", "Fetching check log…")).FontSize(12).TextColor(p.TextMuted)
				})
				return
			}

			rawLog := pt.CheckLogs[activeChk.ID]
			if strings.TrimSpace(rawLog) == "" {
				rawLog = activeChk.Summary
			}
			cleanLog := strings.ReplaceAll(stripANSI(rawLog), "\r\n", "\n")
			if strings.TrimSpace(cleanLog) == "" {
				ui.Column(c.Key("pr-chk-log-empty:" + pt.Key + ":" + activeChk.ID)).Grow(1).FillWidth().Center().Gap(8).Children(func() {
					ui.Text(c, a.tr("该检查项暂无文本日志输出。", "No text log output available for this check.")).
						FontSize(12).TextColor(p.TextDim)
				})
				return
			}

			lines := strings.Split(cleanLog, "\n")
			const maxDisplayLines = 2000
			truncated := false
			if len(lines) > maxDisplayLines {
				lines = lines[len(lines)-maxDisplayLines:]
				truncated = true
			}

			ui.Scroll(c.Key("pr-chk-log-scroll:" + pt.Key + ":" + activeChk.ID)).
				Grow(1).MinHeight(0).FillWidth().Clip().Background(p.CardBg).Children(func() {
				ui.Column(c).FillWidth().Padding(10, 14, 18, 14).Gap(1).Children(func() {
					if truncated {
						ui.Textf(c, a.tr("仅显示最后 %d 行日志，完整输出请在浏览器查看。", "Showing last %d lines; open in browser for the full log."), maxDisplayLines).
							FontSize(11).TextColor(p.Warning).Padding(0, 0, 8, 0)
					}
					for li, ln := range lines {
						lineCol := prCheckLogLineColor(p, ln)
						txt := strings.ReplaceAll(ln, "\t", "    ")
						if txt == "" {
							txt = " "
						}
						ui.Row(c.Key(fmt.Sprintf("pr-chk-ln:%s:%d", activeChk.ID, li))).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
							ui.Textf(c, "%4d", li+1).Font(monoFam).FontSize(11).TextColor(p.Gutter).Shrink(0).SingleLine()
							ui.Text(c, txt).Font(monoFam).FontSize(11.5).TextColor(lineCol).
								Grow(1).MinWidth(0).Wrap().LineHeight(1.38)
						})
					}
				})
			})
		})
	})
}

// ==================== SHARED SMALL HELPERS ====================

func prTabStateBadge(c *ui.Context, p theme.Palette, key string, state pr.State, isDraft bool) {
	label := "Open"
	fg := p.GitAdd
	bg := p.GitAdd.Alpha(0.16)
	border := p.GitAdd.Alpha(0.35)
	icon := theme.IconPR

	switch {
	case state == pr.StateMerged:
		label = "Merged"
		fg = p.AIViolet
		bg = p.AIViolet.Alpha(0.16)
		border = p.AIViolet.Alpha(0.38)
		icon = theme.IconPRMerge
	case state == pr.StateClosed:
		label = "Closed"
		fg = p.Error
		bg = p.Error.Alpha(0.15)
		border = p.Error.Alpha(0.35)
		icon = theme.IconErrorCircle
	case state == pr.StateDraft || isDraft:
		label = "Draft"
		fg = p.TextMuted
		bg = p.Hover
		border = p.Border
	}

	ui.Row(c.Key(key)).Height(22).Padding(0, 8).Gap(4).Shrink(0).Center().
		Radius(11).Background(bg).BorderWidth(1).BorderColor(border).Children(func() {
		theme.DrawIcon(c, icon, 11.5, fg)
		ui.Text(c, label).FontSize(11).Bold().TextColor(fg).SingleLine()
	})
}

func prTabAvatarCircle(c *ui.Context, p theme.Palette, login string, size float32) {
	initial := "?"
	trimmed := strings.TrimPrefix(strings.TrimSpace(login), "@")
	if trimmed != "" {
		r := []rune(trimmed)
		initial = strings.ToUpper(string(r[0]))
	}
	tint := prAvatarTint(p, trimmed)
	ui.Row(c).Width(size).Height(size).Shrink(0).Center().Radius(size / 2).
		Background(tint.Alpha(0.20)).BorderWidth(1).BorderColor(tint.Alpha(0.40)).Children(func() {
		ui.Text(c, initial).FontSize(size * 0.52).Bold().TextColor(tint).SingleLine()
	})
}

func prAvatarTint(p theme.Palette, seed string) ui.Color {
	palette := []ui.Color{p.Accent, p.GitAdd, p.AIViolet, p.Warning, p.GitMod}
	if seed == "" {
		return p.Accent
	}
	sum := 0
	for i := 0; i < len(seed); i++ {
		sum = sum*31 + int(seed[i])
	}
	if sum < 0 {
		sum = -sum
	}
	return palette[sum%len(palette)]
}

func prUserLogin(u pr.User) string {
	if s := strings.TrimSpace(u.Login); s != "" {
		return s
	}
	if s := strings.TrimSpace(u.Name); s != "" {
		return s
	}
	return "ghost"
}

func (a *App) prRelTime(t time.Time) string {
	s := formatRelativeTimeShort(t)
	if s == "刚刚" {
		return a.tr("刚刚", "just now")
	}
	return s
}

func prFormatCommitTime(a *App, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return a.prRelTime(parsed)
		}
	}
	return raw
}

func prComputeChecksSummary(pt *prTab) pr.ChecksSummary {
	if pt == nil {
		return pr.ChecksSummary{}
	}
	if pt.Detail != nil && len(pt.Detail.Checks) > 0 {
		var s pr.ChecksSummary
		s.Total = len(pt.Detail.Checks)
		for _, chk := range pt.Detail.Checks {
			_, _, running := prCheckStatusVisual(theme.Palette{}, chk)
			if running {
				s.Pending++
				continue
			}
			conc := strings.ToLower(strings.TrimSpace(chk.Conclusion))
			switch conc {
			case "success", "neutral", "skipped":
				s.Pass++
			case "":
				s.Pending++
			default:
				s.Fail++
			}
		}
		return s
	}
	if pt.Detail != nil && pt.Detail.PR.ChecksSummary.Total > 0 {
		return pt.Detail.PR.ChecksSummary
	}
	return pt.Summary.ChecksSummary
}

func prCheckStatusVisual(p theme.Palette, chk pr.CheckRun) (symbol string, col ui.Color, running bool) {
	status := strings.ToLower(strings.TrimSpace(chk.Status))
	conc := strings.ToLower(strings.TrimSpace(chk.Conclusion))
	if status == "in_progress" {
		return "◔", p.Warning, true
	}
	if status == "queued" || status == "pending" || status == "waiting" || (status != "completed" && conc == "") {
		return "◔", p.Warning, false
	}
	switch conc {
	case "success":
		return "✓", p.GitAdd, false
	case "neutral", "skipped":
		return "○", p.TextMuted, false
	case "":
		return "◔", p.Warning, false
	default:
		return "✕", p.Error, false
	}
}

func prCheckLogLineColor(p theme.Palette, ln string) ui.Color {
	low := strings.ToLower(ln)
	switch {
	case strings.Contains(low, "--- fail:"),
		strings.Contains(low, "\tfail\t"),
		strings.HasPrefix(strings.TrimSpace(low), "fail\t"),
		strings.HasPrefix(strings.TrimSpace(low), "fail "),
		strings.Contains(low, "panic:"),
		strings.Contains(low, "fatal:"),
		strings.Contains(low, "error:"),
		strings.Contains(low, "[error]"),
		strings.Contains(low, `"level":"error"`),
		strings.Contains(low, `"level":"fatal"`),
		strings.Contains(low, "exit status "):
		return p.Error
	case strings.Contains(low, "[warn]"),
		strings.Contains(low, "warning:"),
		strings.Contains(low, `"level":"warn"`):
		return p.Warning
	default:
		return p.SynText
	}
}

func prReviewerDecisionStyle(p theme.Palette, dec pr.ReviewDecision) (string, ui.Color) {
	switch dec {
	case pr.ReviewApproved:
		return "✓ Approved", p.GitAdd
	case pr.ReviewChangesRequested:
		return "✕ Changes", p.Error
	case pr.ReviewCommented:
		return "● Commented", p.Accent
	default:
		return "◔ Pending", p.Warning
	}
}

func prTabLabelColor(raw string, fallback ui.Color) ui.Color {
	h := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(h) != 6 {
		return fallback
	}
	for i := 0; i < 6; i++ {
		ch := h[i]
		isHex := (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
		if !isHex {
			return fallback
		}
	}
	return ui.Hex("#" + h)
}

func prThreadAnchorLine(th pr.ReviewThread) int {
	if th.Line > 0 {
		return th.Line
	}
	return th.OriginalLine
}

func normalizePRSide(side string) string {
	if strings.EqualFold(strings.TrimSpace(side), "LEFT") {
		return "LEFT"
	}
	return "RIGHT"
}

// prAIBadgeBtn renders a compact violet-tinted micro action pill (e.g. "✦ 带入 AI").
func prAIBadgeBtn(c *ui.Context, p theme.Palette, key, label, tip string) bool {
	btn := ui.Row(c.Key(key)).Height(20).Padding(0, 7).Shrink(0).Center().
		Radius(4).Cursor(ui.CursorPointer).
		BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.35)).
		Transition(theme.HoverTransition())
	if tip != "" {
		btn.Tooltip(tip)
	}
	if btn.Hovered() {
		btn.Background(p.AIViolet.Alpha(0.22))
	} else {
		btn.Background(p.AIViolet.Alpha(0.11))
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(10).Bold().TextColor(p.AIViolet).SingleLine()
	})
	return btn.Clicked()
}
