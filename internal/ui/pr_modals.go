package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/pr"
	"gode/internal/theme"
)

// renderPRModals renders whichever Pull Request modal dialogs are currently open.
func (a *App) renderPRModals(c *ui.Context, p theme.Palette) {
	if a.pr.createModal.Open {
		a.prCreateModal(c, p)
	}
	if a.pr.reviewModal.Open {
		a.prSubmitReviewModal(c, p)
	}
	if a.pr.reviewerModal.Open {
		a.prRequestReviewerModal(c, p)
	}
	if a.pr.labelModal.Open {
		a.prEditLabelsModal(c, p)
	}
}

// prPrimaryActionBtn renders a primary pill button with loading spinner & disabled support.
func prPrimaryActionBtn(c *ui.Context, p theme.Palette, key, label, busyLabel string, busy bool) bool {
	btn := ui.Row(c.Key(key)).Height(26).Padding(0, 12).Gap(6).Center().
		Radius(theme.RadiusRow).Transition(theme.HoverTransition()).Shrink(0)
	if busy {
		btn.Background(p.AccentFill.Alpha(0.60))
	} else {
		btn.Cursor(ui.CursorPointer)
		if btn.Hovered() {
			btn.Background(p.Accent)
		} else {
			btn.Background(p.AccentFill)
		}
	}
	btn.Children(func() {
		if busy {
			wincSpinner(c, 12, p.OnAccent)
			ui.Text(c, busyLabel).FontSize(11.5).Bold().TextColor(p.OnAccent).SingleLine()
		} else {
			ui.Text(c, label).FontSize(11.5).Bold().TextColor(p.OnAccent).SingleLine()
		}
	})
	if busy {
		return false
	}
	return btn.Clicked()
}

// prModalErrBanner renders a compact red error callout inside PR dialogs.
func prModalErrBanner(c *ui.Context, p theme.Palette, key, msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	ui.Row(c.Key(key)).FillWidth().Padding(8, 10).Gap(7).Radius(theme.RadiusRow).AlignItems(ui.Start).
		Background(p.Error.Alpha(0.10)).BorderWidth(1).BorderColor(p.Error.Alpha(0.36)).Children(func() {
		theme.DrawIcon(c, theme.IconAlert, 13.5, p.Error)
		ui.Text(c, msg).FontSize(11).TextColor(p.Error).Grow(1).MinWidth(0).Wrap()
	})
}

// prCreateModal renders the "New Pull Request" creation dialog with branch flow,
// AI draft generation, title/body inputs, Draft toggle, and submit button.
func (a *App) prCreateModal(c *ui.Context, p theme.Palette) {
	m := &a.pr.createModal
	if !m.Open {
		return
	}

	wincDialog(c, p, &m.Open, 540, 0, true, func() {
		ui.Column(c.Key("pr-create-dialog")).FillWidth().Children(func() {
			// Header
			ui.Row(c.Key("pr-create-hdr")).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconPR, 14.5, p.GitAdd)
				ui.Text(c, a.tr("新建 Pull Request", "New Pull Request")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if m.RepoRef.Owner != "" && m.RepoRef.Repo != "" {
					ui.Text(c, m.RepoRef.Owner+"/"+m.RepoRef.Repo).
						FontSize(10.5).TextColor(p.TextDim).Shrink(0).SingleLine()
				}
				if wincIconBtn(c, p, "pr-create-close", theme.IconClose, 22, false, false, a.tr("关闭 (Esc)", "Close (Esc)")) {
					m.Open = false
				}
			})

			// Body
			ui.Column(c.Key("pr-create-body-wrap")).Padding(16).Gap(12).FillWidth().Children(func() {
				// Branch flow row: Head -> Base (dropdown + custom input) + right-aligned AI Generate pill
				ui.Row(c.Key("pr-create-branch-row")).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					// Head branch badge (or input if detached/empty)
					if strings.TrimSpace(m.Head) != "" {
						ui.Row(c.Key("pr-create-head-badge")).Height(26).MaxWidth(155).Padding(0, 8).Gap(5).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Background(p.GroupBg).
							BorderWidth(1).BorderColor(p.Border).Tooltip(m.Head).Shrink(0).Children(func() {
							theme.DrawIcon(c, theme.IconGit, 11, p.Accent)
							hTxt := ui.Text(c, m.Head).FontSize(11).Bold().TextColor(p.Text).
								SingleLine().Ellipsis("…")
							if a.cfg.FontFamily != "" {
								hTxt.Font(a.cfg.FontFamily)
							}
						})
					} else {
						ui.TextInput(c.Key("pr-create-head-inp"), &m.Head).Width(112).
							Placeholder(a.tr("源分支 (head)", "head branch"))
					}

					ui.Text(c, "→").FontSize(12).Bold().TextColor(p.TextDim).Shrink(0)

					// Base branch input + dropdown selector
					ui.Row(c.Key("pr-create-base-wrap")).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.TextInput(c.Key("pr-create-base-inp"), &m.Base).Width(98).
							Placeholder("main")

						baseMenuBtn := ui.Row(c.Key("pr-create-base-menu")).Height(26).Padding(0, 7).Gap(3).
							Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							BorderWidth(1).BorderColor(p.Border).Transition(theme.HoverTransition()).
							Label(a.tr("选择目标分支", "Select base branch")).
							Tooltip(a.tr("从分支列表选择目标分支", "Pick base branch from list"))
						if baseMenuBtn.Hovered() {
							baseMenuBtn.Background(p.Hover)
						} else {
							baseMenuBtn.Background(p.GroupBg)
						}
						baseMenuBtn.Children(func() {
							theme.DrawIcon(c, theme.IconChevD, 10, p.TextMuted)
						})
						baseMenuBtn.Menu(func(menu *ui.Menu) {
							opts := m.BaseOptions
							if len(opts) == 0 {
								opts = []string{"main", "master", "develop"}
							}
							for _, b := range opts {
								br := b
								if menu.Item(br).Checked(m.Base == br).Chosen() {
									m.Base = br
								}
							}
						})
					})

					ui.Box(c).Grow(1)

					// Right-aligned AI Generate violet pill button
					aiBtn := ui.Row(c.Key("pr-create-ai-gen")).Height(26).Padding(0, 10).Gap(5).
						Center().Radius(theme.RadiusRow).BorderWidth(1).
						BorderColor(p.AIViolet.Alpha(0.42)).Transition(theme.HoverTransition()).Shrink(0)
					if m.AIGenerating {
						aiBtn.Background(p.AIViolet.Alpha(0.10))
					} else {
						aiBtn.Cursor(ui.CursorPointer)
						if aiBtn.Hovered() {
							aiBtn.Background(p.AIViolet.Alpha(0.24))
						} else {
							aiBtn.Background(p.AIViolet.Alpha(0.14))
						}
					}
					aiBtn.Children(func() {
						if m.AIGenerating {
							wincSpinner(c, 11.5, p.AIViolet)
							ui.Text(c, a.tr("AI 生成中...", "Generating...")).
								FontSize(11).Bold().TextColor(p.AIViolet).SingleLine()
						} else {
							ui.Text(c, a.tr("✦ AI 根据提交生成", "✦ AI Generate from Commits")).
								FontSize(11).Bold().TextColor(p.AIViolet).SingleLine()
						}
					})
					if !m.AIGenerating && aiBtn.Clicked() {
						a.generatePRDraftWithAI()
					}
				})

				// Title input
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("标题", "Title")).FontSize(11).Bold().TextColor(p.TextMuted)
					titleInp := ui.TextInput(c.Key("pr-create-title"), &m.Title).FillWidth().AutoFocus().
						Placeholder(a.tr("输入 Pull Request 标题...", "Enter Pull Request title..."))
					if titleInp.Submitted() && !m.Submitting {
						a.submitCreatePR()
					}
				})

				// Description textarea
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("描述", "Description")).FontSize(11).Bold().TextColor(p.TextMuted)
					ui.TextArea(c.Key("pr-create-body"), &m.Body).FillWidth().Height(150).
						Placeholder(a.tr("说明本次变更的背景、核心实现与验证步骤（支持 Markdown）...", "Describe the context, key changes, and verification steps (Markdown supported)..."))
				})

				prModalErrBanner(c, p, "pr-create-err", m.Err)

				// Footer: Draft checkbox + Cancel + Create Pull Request
				ui.Row(c.Key("pr-create-footer")).FillWidth().AlignItems(ui.Center).Gap(8).Padding(2, 0, 0, 0).Children(func() {
					ui.Checkbox(c.Key("pr-create-draft"), &m.Draft, a.tr("创建为 Draft PR", "Create as Draft PR"))
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "pr-create-cancel", a.tr("取消", "Cancel"), false) {
						m.Open = false
					}
					if prPrimaryActionBtn(
						c, p,
						"pr-create-submit",
						a.tr("创建 Pull Request", "Create Pull Request"),
						a.tr("创建中...", "Creating..."),
						m.Submitting,
					) || (!m.Submitting && c.Shortcut(ui.Cmd, ui.KeyEnter)) {
						a.submitCreatePR()
					}
				})
			})
		})
	})
}

// prSubmitReviewModal renders the PR Review submission modal with pending thread count,
// summary textarea, and 3 selectable radio cards (Approve / Request Changes / Comment).
func (a *App) prSubmitReviewModal(c *ui.Context, p theme.Palette) {
	m := &a.pr.reviewModal
	if !m.Open {
		return
	}
	if m.Event == "" {
		m.Event = pr.ReviewEventApprove
	}

	var pt *prTab
	for _, t := range a.pr.tabs {
		if t.Key == m.TabKey {
			pt = t
			break
		}
	}
	pendingCount := countPendingPRThreads(pt)

	wincDialog(c, p, &m.Open, 440, 0, true, func() {
		ui.Column(c.Key("pr-review-dialog")).FillWidth().Children(func() {
			// Header
			ui.Row(c.Key("pr-review-hdr")).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconCheck, 14, p.Accent)
				hdrTitle := a.tr("提交 Review", "Submit Review")
				if pt != nil {
					hdrTitle = fmt.Sprintf("%s · #%d", hdrTitle, pt.Number)
				}
				ui.Text(c, hdrTitle).FontSize(13).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if wincIconBtn(c, p, "pr-review-close", theme.IconClose, 22, false, false, a.tr("关闭 (Esc)", "Close (Esc)")) {
					m.Open = false
				}
			})

			// Body
			ui.Column(c.Key("pr-review-body-wrap")).Padding(16).Gap(12).FillWidth().Children(func() {
				// Pending inline thread count badge
				if pendingCount > 0 {
					ui.Row(c.Key("pr-review-pending")).FillWidth().Padding(7, 10).Gap(6).
						Radius(theme.RadiusRow).AlignItems(ui.Center).
						Background(p.Warning.Alpha(0.14)).BorderWidth(1).BorderColor(p.Warning.Alpha(0.38)).Children(func() {
						theme.DrawIcon(c, theme.IconComment, 12, p.Warning)
						ui.Text(c, fmt.Sprintf(a.tr("%d 条待提交行内评论", "%d pending inline comment(s)"), pendingCount)).
							FontSize(11).Bold().TextColor(p.Warning).SingleLine()
					})
				}

				// Summary TextArea
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("Review 总结", "Review Summary")).FontSize(11).Bold().TextColor(p.TextMuted)
					ui.TextArea(c.Key("pr-review-summary"), &m.Body).FillWidth().Height(96).
						Placeholder(a.tr("填写 Review 总结（可选）...", "Leave a review summary (optional)..."))
				})

				// 3 selectable radio cards
				type reviewChoice struct {
					event   string
					title   string
					desc    string
					col     ui.Color
					neutral bool
				}
				choices := []reviewChoice{
					{
						event: pr.ReviewEventApprove,
						title: "✓ Approve",
						desc:  a.tr("通过审核，允许合入目标分支", "Approve changes and allow merging into base branch"),
						col:   p.GitAdd,
					},
					{
						event: pr.ReviewEventRequestChanges,
						title: "✕ Request Changes",
						desc:  a.tr("需修复提出的问题后再合并", "Request fixes that must be addressed before merging"),
						col:   p.Error,
					},
					{
						event:   pr.ReviewEventComment,
						title:   "💬 Comment",
						desc:    a.tr("仅发表意见，不改变审批状态", "Leave general feedback without explicit approval"),
						col:     p.Accent,
						neutral: true,
					},
				}

				ui.Column(c.Key("pr-review-choices")).FillWidth().Gap(7).Children(func() {
					for _, ch := range choices {
						opt := ch
						selected := m.Event == opt.event
						row := ui.Row(c.Key("pr-rev-opt-"+opt.event)).FillWidth().Padding(9, 11).Gap(10).
							AlignItems(ui.Start).Radius(theme.RadiusBar).BorderWidth(1).
							Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
						if selected {
							if opt.neutral {
								row.Background(p.Hover).BorderColor(p.Accent)
							} else {
								row.Background(opt.col.Alpha(0.12)).BorderColor(opt.col)
							}
						} else if row.Hovered() {
							row.Background(p.Hover).BorderColor(p.PopupBorder)
						} else {
							row.Background(p.CardBg).BorderColor(p.Border)
						}
						row.Children(func() {
							// Radio indicator
							ringCol := p.Border
							if selected {
								ringCol = opt.col
							}
							ui.Row(c).Width(14).Height(14).Shrink(0).Margin(2, 0, 0, 0).Center().
								Radius(7).BorderWidth(1.5).BorderColor(ringCol).Children(func() {
								if selected {
									ui.Box(c).Width(6).Height(6).Radius(3).Background(opt.col)
								}
							})

							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								titleCol := opt.col
								if opt.neutral {
									titleCol = p.Text
								}
								ui.Text(c, opt.title).FontSize(12).Bold().TextColor(titleCol).SingleLine()
								ui.Text(c, opt.desc).FontSize(11).TextColor(p.TextMuted).FillWidth().Wrap()
							})
						})
						if row.Clicked() {
							m.Event = opt.event
						}
					}
				})

				prModalErrBanner(c, p, "pr-review-err", m.Err)

				// Footer
				ui.Row(c.Key("pr-review-footer")).FillWidth().Justify(ui.End).Gap(8).Padding(2, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "pr-review-cancel", a.tr("取消", "Cancel"), false) {
						m.Open = false
					}
					if prPrimaryActionBtn(
						c, p,
						"pr-review-submit",
						a.tr("提交 Review", "Submit Review"),
						a.tr("提交中...", "Submitting..."),
						m.Submitting,
					) || (!m.Submitting && c.Shortcut(ui.Cmd, ui.KeyEnter)) {
						a.submitPRReviewModal()
					}
				})
			})
		})
	})
}

// prRequestReviewerModal renders the compact modal to invite GitHub reviewers.
func (a *App) prRequestReviewerModal(c *ui.Context, p theme.Palette) {
	m := &a.pr.reviewerModal
	if !m.Open {
		return
	}

	wincDialog(c, p, &m.Open, 380, 0, true, func() {
		ui.Column(c.Key("pr-reviewer-dialog")).FillWidth().Children(func() {
			// Header
			ui.Row(c.Key("pr-reviewer-hdr")).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconPR, 14, p.Accent)
				ui.Text(c, a.tr("邀请 Reviewer", "Request Reviewers")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if wincIconBtn(c, p, "pr-reviewer-close", theme.IconClose, 22, false, false, a.tr("关闭 (Esc)", "Close (Esc)")) {
					m.Open = false
				}
			})

			// Body
			ui.Column(c.Key("pr-reviewer-body-wrap")).Padding(16).Gap(10).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("GitHub 用户名", "GitHub Usernames")).FontSize(11).Bold().TextColor(p.TextMuted)
					inp := ui.TextInput(c.Key("pr-reviewer-input"), &m.Input).FillWidth().AutoFocus().
						Placeholder(a.tr("输入 GitHub 用户名（多个用逗号分隔）...", "Enter GitHub usernames (comma-separated)..."))
					if inp.Submitted() && !m.Submitting {
						a.submitPRReviewerModal()
					}
					ui.Text(c, a.tr("支持逗号或空格分隔多个用户名（如 octocat, alice）", "Separate multiple usernames with commas or spaces (e.g. octocat, alice)")).
						FontSize(10.5).TextColor(p.TextDim)
				})

				prModalErrBanner(c, p, "pr-reviewer-err", m.Err)

				// Footer
				ui.Row(c.Key("pr-reviewer-footer")).FillWidth().Justify(ui.End).Gap(8).Padding(2, 0, 0, 0).Children(func() {
					if wincPillBtn(c, p, "pr-reviewer-cancel", a.tr("取消", "Cancel"), false) {
						m.Open = false
					}
					if prPrimaryActionBtn(
						c, p,
						"pr-reviewer-submit",
						a.tr("发送邀请", "Request Review"),
						a.tr("发送中...", "Sending..."),
						m.Submitting,
					) {
						a.submitPRReviewerModal()
					}
				})
			})
		})
	})
}

// prEditLabelsModal renders an interactive GitHub label picker allowing search,
// toggling repository labels, adding custom label names, and saving atomically.
func (a *App) prEditLabelsModal(c *ui.Context, p theme.Palette) {
	m := &a.pr.labelModal
	if !m.Open {
		return
	}
	var pt *prTab
	for _, t := range a.pr.tabs {
		if t.Key == m.TabKey {
			pt = t
			break
		}
	}

	wincDialog(c, p, &m.Open, 440, 0, true, func() {
		ui.Column(c.Key("pr-labels-dialog")).FillWidth().Children(func() {
			// Header
			ui.Row(c.Key("pr-labels-hdr")).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconPR, 14, p.Accent)
				ui.Text(c, a.tr("编辑 PR 标签", "Edit PR Labels")).
					FontSize(13).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if pt != nil {
					if wincIconBtn(c, p, "pr-labels-refresh", theme.IconRefresh, 22, false, m.Loading, a.tr("刷新仓库标签", "Refresh repository labels")) {
						a.loadPRRepoLabels(pt, true)
					}
				}
				if wincIconBtn(c, p, "pr-labels-close", theme.IconClose, 22, false, false, a.tr("关闭 (Esc)", "Close (Esc)")) {
					m.Open = false
				}
			})

			// Body
			ui.Column(c.Key("pr-labels-body")).Padding(14, 16).Gap(10).FillWidth().Children(func() {
				// Search / custom label input
				qTrim := strings.TrimSpace(m.Search)
				qLow := strings.ToLower(qTrim)
				inp := ui.TextInput(c.Key("pr-labels-search"), &m.Search).FillWidth().AutoFocus().
					Placeholder(a.tr("搜索标签，或输入新标签名后回车添加…", "Filter labels, or type a label name and press Enter…"))
				if inp.Submitted() && qTrim != "" {
					a.addCustomPRModalLabel(qTrim)
					qTrim = ""
					qLow = ""
				}

				// Selected label preview pills (click × to remove)
				if len(m.Selected) > 0 {
					ui.Row(c.Key("pr-labels-sel-pills")).FillWidth().Wrap().Gap(5).Children(func() {
						seen := make(map[string]bool, len(m.Selected))
						renderSelPill := func(name, colorHex string) {
							low := strings.ToLower(strings.TrimSpace(name))
							if !m.Selected[low] || seen[low] {
								return
							}
							seen[low] = true
							col := prTabLabelColor(colorHex, p.Accent)
							pill := ui.Row(c.Key("pr-lb-sel:"+low)).Height(21).Padding(0, 7).Gap(4).Center().
								Radius(10.5).Background(col.Alpha(0.18)).BorderWidth(1).BorderColor(col.Alpha(0.45)).
								Cursor(ui.CursorPointer).Tooltip(a.tr("点击移除标签", "Click to remove label"))
							pill.Children(func() {
								ui.Text(c, name).FontSize(10.5).Bold().TextColor(col).SingleLine()
								ui.Text(c, "×").FontSize(11).Bold().TextColor(col.Alpha(0.85)).SingleLine()
							})
							if pill.Clicked() {
								a.togglePRModalLabel(name)
							}
						}
						for _, lb := range m.Available {
							renderSelPill(lb.Name, lb.Color)
						}
						for low, ok := range m.Selected {
							if ok && !seen[low] {
								renderSelPill(m.Names[low], "")
							}
						}
					})
				}

				// Repository labels checklist
				exactMatch := false
				filtered := make([]pr.Label, 0, len(m.Available))
				for _, lb := range m.Available {
					if qLow != "" {
						if strings.EqualFold(lb.Name, qTrim) {
							exactMatch = true
						}
						if !strings.Contains(strings.ToLower(lb.Name), qLow) &&
							!strings.Contains(strings.ToLower(lb.Description), qLow) {
							continue
						}
					}
					filtered = append(filtered, lb)
				}

				ui.Column(c.Key("pr-labels-list-wrap")).FillWidth().MaxHeight(260).
					Radius(theme.RadiusRow).Background(p.CardBg).
					BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
					if m.Loading && len(m.Available) == 0 {
						ui.Row(c).FillWidth().Height(72).Center().Gap(8).Children(func() {
							wincSpinner(c, 13, p.Accent)
							ui.Text(c, a.tr("正在加载仓库标签…", "Loading repository labels…")).
								FontSize(11.5).TextColor(p.TextMuted)
						})
					} else {
						ui.Scroll(c.Key("pr-labels-scroll")).FillWidth().MaxHeight(258).Clip().Children(func() {
							ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
								if qTrim != "" && !exactMatch {
									addRow := ui.Row(c.Key("pr-lb-custom-add")).FillWidth().Height(30).Padding(0, 8).Gap(6).
										AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
										Background(p.Accent.Alpha(0.10)).Transition(theme.HoverTransition())
									if addRow.Hovered() {
										addRow.Background(p.Accent.Alpha(0.18))
									}
									addRow.Children(func() {
										ui.Textf(c, a.tr("+ 添加标签 \"%s\"", "+ Add label \"%s\""), qTrim).
											FontSize(11.5).Bold().TextColor(p.Accent).SingleLine().Ellipsis("…")
									})
									if addRow.Clicked() {
										a.addCustomPRModalLabel(qTrim)
									}
								}

								if len(filtered) == 0 && qTrim == "" {
									ui.Row(c).FillWidth().Height(54).Center().Children(func() {
										ui.Text(c, a.tr("暂无仓库标签，可在上方输入标签名后回车添加", "No repository labels found; type a name above and press Enter")).
											FontSize(11).TextColor(p.TextDim)
									})
								}

								for li, lb := range filtered {
									item := lb
									checked := m.Selected[strings.ToLower(item.Name)]
									col := prTabLabelColor(item.Color, p.Accent)
									row := ui.Row(c.Key(fmt.Sprintf("pr-lb-opt:%d:%s", li, item.Name))).
										FillWidth().Padding(6, 8).Gap(8).AlignItems(ui.Center).
										Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
										Transition(theme.HoverTransition())
									if checked {
										row.Background(p.Accent.Alpha(0.10))
									} else if row.Hovered() {
										row.Background(p.Hover)
									}
									row.Children(func() {
										// Checkbox
										cbBg := ui.Transparent
										cbBorder := p.Border
										if checked {
											cbBg = p.Accent
											cbBorder = p.Accent
										}
										ui.Row(c).Width(14).Height(14).Shrink(0).Center().Radius(3).
											Background(cbBg).BorderWidth(1.2).BorderColor(cbBorder).Children(func() {
											if checked {
												theme.DrawIcon(c, theme.IconCheck, 9.5, p.OnAccent)
											}
										})
										// Color dot
										ui.Box(c).Width(9).Height(9).Shrink(0).Radius(4.5).Background(col)
										// Name + description
										ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
											ui.Text(c, item.Name).FontSize(11.5).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
											if item.Description != "" {
												ui.Text(c, item.Description).FontSize(10).TextColor(p.TextDim).SingleLine().Ellipsis("…")
											}
										})
									})
									if row.Clicked() {
										a.togglePRModalLabel(item.Name)
									}
								}
							})
						})
					}
				})

				prModalErrBanner(c, p, "pr-labels-err", m.Err)

				// Footer
				ui.Row(c.Key("pr-labels-footer")).FillWidth().Gap(8).AlignItems(ui.Center).Padding(2, 0, 0, 0).Children(func() {
					ui.Textf(c, a.tr("已选 %d 个标签", "%d selected"), len(m.Selected)).
						FontSize(11).TextColor(p.TextDim)
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "pr-labels-cancel", a.tr("取消", "Cancel"), false) {
						m.Open = false
					}
					if prPrimaryActionBtn(
						c, p,
						"pr-labels-submit",
						a.tr("保存标签", "Save Labels"),
						a.tr("保存中...", "Saving..."),
						m.Submitting,
					) || (!m.Submitting && c.Shortcut(ui.Cmd, ui.KeyEnter)) {
						a.submitPRLabelModal()
					}
				})
			})
		})
	})
}
