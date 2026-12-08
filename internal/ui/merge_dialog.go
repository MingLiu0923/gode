package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/theme"
)

// openConflictsDialog opens IntelliJ IDEA's multi-file Conflicts dialog.
func (a *App) openConflictsDialog() {
	a.conflictsModalOpen = true
	if len(a.gitStatus.Conflicts) > 0 && a.cfSelectedRel == "" {
		a.cfSelectedRel = a.gitStatus.Conflicts[0].RelPath
	}
}

// openIdeaMergeModal loads Base/Ours/Theirs for relPath and opens IDEA's 3-Way Merge Revisions modal.
func (a *App) openIdeaMergeModal(relPath string) {
	if a.gitRepo == nil || relPath == "" {
		return
	}
	a.conflictsModalOpen = false
	a.ideaMergeOpen = true
	a.ideaMergeRelPath = relPath
	a.ideaMergeUndo = nil
	a.ideaMergeErr = ""
	a.ideaMergeFocusIdx = 0

	load := func() (*git.MergeFile, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return a.gitRepo.LoadMergeFile(ctx, relPath)
	}
	if a.win == nil {
		mf, err := load()
		if err != nil {
			a.ideaMergeErr = err.Error()
		} else {
			a.ideaMergeFile = mf
			a.ideaMergeInitial = cloneMergeHunks(mf.Hunks)
		}
		return
	}
	go func() {
		mf, err := load()
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.ideaMergeErr = err.Error()
				return
			}
			a.ideaMergeFile = mf
			a.ideaMergeInitial = cloneMergeHunks(mf.Hunks)
		})
	}()
}

func cloneMergeHunks(src []git.MergeHunk) []git.MergeHunk {
	out := make([]git.MergeHunk, len(src))
	for i, h := range src {
		c := h
		c.ResultLines = append([]string(nil), h.ResultLines...)
		c.AppliedOrder = append([]string(nil), h.AppliedOrder...)
		out[i] = c
	}
	return out
}

func (a *App) pushIdeaMergeUndo() {
	if a.ideaMergeFile == nil {
		return
	}
	a.ideaMergeUndo = append(a.ideaMergeUndo, cloneMergeHunks(a.ideaMergeFile.Hunks))
	if len(a.ideaMergeUndo) > 40 {
		a.ideaMergeUndo = a.ideaMergeUndo[1:]
	}
}

func (a *App) ideaMergeUndoStep() {
	if a.ideaMergeFile == nil || len(a.ideaMergeUndo) == 0 {
		return
	}
	last := a.ideaMergeUndo[len(a.ideaMergeUndo)-1]
	a.ideaMergeUndo = a.ideaMergeUndo[:len(a.ideaMergeUndo)-1]
	a.ideaMergeFile.Hunks = last
	a.statusMsg = "↩ 已撤销上一步合并操作"
}

func (a *App) ideaMergeResetAll() {
	if a.ideaMergeFile == nil || len(a.ideaMergeInitial) == 0 {
		return
	}
	a.pushIdeaMergeUndo()
	a.ideaMergeFile.Hunks = cloneMergeHunks(a.ideaMergeInitial)
	a.statusMsg = "↺ 已重置中间合并结果回初始 Base 状态"
}

// ideaMergeApplySide implements IntelliJ IDEA's sequential combine model:
// - First side accepted replaces Base cleanly.
// - Second side accepted APPENDS right after the first side (keeping both in chosen order!).
// - Ignoring a side dims it and converts the other side into a non-conflict change.
func (a *App) ideaMergeApplySide(hunkIdx int, side, op string) {
	if a.ideaMergeFile == nil || hunkIdx < 0 || hunkIdx >= len(a.ideaMergeFile.Hunks) {
		return
	}
	a.pushIdeaMergeUndo()
	h := &a.ideaMergeFile.Hunks[hunkIdx]
	if op == "ignore" {
		if side == "left" {
			h.LeftState = git.SideIgnored
		} else {
			h.RightState = git.SideIgnored
		}
		return
	}
	src := h.Left
	if side == "right" {
		src = h.Right
	}
	if len(h.AppliedOrder) == 0 {
		h.ResultLines = append([]string(nil), src...)
	} else {
		h.ResultLines = append(h.ResultLines, src...)
	}
	h.AppliedOrder = append(h.AppliedOrder, side)
	if side == "left" {
		h.LeftState = git.SideAccepted
	} else {
		h.RightState = git.SideAccepted
	}
}

// ideaResolveSimpleConflicts implements IDEA's Magic Wand button: auto-applies
// every non-conflicting single-side change while leaving true red conflicts untouched.
func (a *App) ideaResolveSimpleConflicts() {
	if a.ideaMergeFile == nil {
		return
	}
	count := 0
	for _, h := range a.ideaMergeFile.Hunks {
		if h.IsSimplePending() {
			count++
		}
	}
	if count == 0 {
		a.statusMsg = "当前没有可自动解决的简单单侧变更"
		return
	}
	a.pushIdeaMergeUndo()
	for i := range a.ideaMergeFile.Hunks {
		h := &a.ideaMergeFile.Hunks[i]
		if !h.IsSimplePending() {
			continue
		}
		if h.LeftState == git.SidePending {
			if len(h.AppliedOrder) == 0 {
				h.ResultLines = append([]string(nil), h.Left...)
			} else {
				h.ResultLines = append(h.ResultLines, h.Left...)
			}
			h.LeftState = git.SideAccepted
			h.AppliedOrder = append(h.AppliedOrder, "left")
		} else if h.RightState == git.SidePending {
			if len(h.AppliedOrder) == 0 {
				h.ResultLines = append([]string(nil), h.Right...)
			} else {
				h.ResultLines = append(h.ResultLines, h.Right...)
			}
			h.RightState = git.SideAccepted
			h.AppliedOrder = append(h.AppliedOrder, "right")
		}
	}
	a.statusMsg = fmt.Sprintf("✨ 魔棒已自动解决 %d 处无冲突变更，仅剩红色冲突待决策", count)
}

func (a *App) ideaAcceptAll(side string) {
	if a.ideaMergeFile == nil {
		return
	}
	a.pushIdeaMergeUndo()
	for i := range a.ideaMergeFile.Hunks {
		h := &a.ideaMergeFile.Hunks[i]
		if h.LeftState != git.SidePending && h.RightState != git.SidePending {
			continue
		}
		if side == "left" {
			if h.LeftState != git.SideNone {
				h.ResultLines = append([]string(nil), h.Left...)
				h.LeftState = git.SideAccepted
				h.AppliedOrder = []string{"left"}
			}
			if h.RightState == git.SidePending {
				h.RightState = git.SideIgnored
			}
		} else {
			if h.RightState != git.SideNone {
				h.ResultLines = append([]string(nil), h.Right...)
				h.RightState = git.SideAccepted
				h.AppliedOrder = []string{"right"}
			}
			if h.LeftState == git.SidePending {
				h.LeftState = git.SideIgnored
			}
		}
	}
}

// conflictsDialogModal renders IntelliJ IDEA's multi-file Conflicts dialog.
func (a *App) conflictsDialogModal(c *ui.Context, p theme.Palette) {
	if !a.conflictsModalOpen {
		return
	}
	wincDialog(c, p, &a.conflictsModalOpen, 640, 0, true, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(42).Padding(0, 14).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, "合并冲突 — Conflicts (IDEA)").FontSize(13.5).Bold().TextColor(p.Text).Grow(1)
				ui.Textf(c, "%d 个冲突文件", len(a.gitStatus.Conflicts)).FontSize(11).TextColor(p.TextMuted)
				if wincIconBtn(c, p, "cfd-close", theme.IconClose, 22, false, false, "关闭") {
					a.conflictsModalOpen = false
				}
			})

			ui.Row(c).Padding(14, 16).Gap(14).AlignItems(ui.Start).FillWidth().Children(func() {
				// Left: Conflicted files table
				ui.Column(c).Grow(1).Background(p.CardBg).Radius(theme.RadiusBar).
					BorderWidth(1).BorderColor(p.Border).Children(func() {
					if len(a.gitStatus.Conflicts) == 0 {
						ui.Text(c, "✓ 所有冲突文件均已解决！").FontSize(12.5).Bold().TextColor(p.GitAdd).Padding(20)
						return
					}
					for _, f := range a.gitStatus.Conflicts {
						cf := f
						sel := a.cfSelectedRel == cf.RelPath
						row := ui.Row(c.Key("cfd:"+cf.RelPath)).Height(36).Padding(0, 10).Gap(8).AlignItems(ui.Center)
						if sel {
							row.Background(p.Selected)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							theme.DrawFileIcon(c, filepath.Base(cf.RelPath), p)
							ui.Column(c).Grow(1).Gap(1).Children(func() {
								ui.Text(c, filepath.Base(cf.RelPath)).FontSize(12).Bold().TextColor(p.Text)
								ui.Text(c, filepath.ToSlash(filepath.Dir(cf.RelPath))).FontSize(10.5).TextColor(p.TextDim)
							})
							ui.Text(c, "双方均已修改").FontSize(10.5).Bold().TextColor(p.Error)
						})
						if row.Clicked() {
							if sel {
								a.openIdeaMergeModal(cf.RelPath)
								return
							}
							a.cfSelectedRel = cf.RelPath
						}
					}
				})

				// Right: IDEA 3-button action stack
				ui.Column(c).Width(148).Shrink(0).Gap(8).Children(func() {
					selRel := a.cfSelectedRel
					if selRel == "" && len(a.gitStatus.Conflicts) > 0 {
						selRel = a.gitStatus.Conflicts[0].RelPath
					}
					if wincPillBtn(c, p, "cfd-ours", "采用己方 (Yours)", false) && selRel != "" {
						rel := selRel
						a.runGitOp("采用己方 "+filepath.Base(rel), func(ctx context.Context) error {
							return a.gitRepo.ResolveSideQuickly(ctx, rel, "ours")
						})
					}
					if wincPillBtn(c, p, "cfd-theirs", "采用对方 (Theirs)", false) && selRel != "" {
						rel := selRel
						a.runGitOp("采用对方 "+filepath.Base(rel), func(ctx context.Context) error {
							return a.gitRepo.ResolveSideQuickly(ctx, rel, "theirs")
						})
					}
					if wincPillBtn(c, p, "cfd-merge", "合并... (Merge)", true) && selRel != "" {
						a.openIdeaMergeModal(selRel)
					}
					ui.Text(c, "点击文件后点「合并...」打开 IDEA 三栏合并窗口。").FontSize(10.5).TextColor(p.TextDim)
				})
			})

			ui.Row(c).Height(40).Padding(0, 14).Justify(ui.End).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				if wincPillBtn(c, p, "cfd-done", "关闭", false) {
					a.conflictsModalOpen = false
				}
			})
		})
	})
}

// ideaMergeModal renders IntelliJ IDEA's iconic 3-Way Merge Revisions modal:
// Local (Yours) | GPU Left Bezier Ribbon (» ×) | Result (Base -> Editable + Undo/Reset in header) | GPU Right Bezier Ribbon (× «) | Remote (Theirs)
func (a *App) ideaMergeModal(c *ui.Context, p theme.Palette) {
	if !a.ideaMergeOpen {
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyZ) {
		a.ideaMergeUndoStep()
	}

	mf := a.ideaMergeFile
	conflictsCnt, simpleCnt := 0, 0
	if mf != nil {
		for _, h := range mf.Hunks {
			if h.IsConflict() {
				conflictsCnt++
			} else if h.IsSimplePending() {
				simpleCnt++
			}
		}
	}

	wincDialog(c, p, &a.ideaMergeOpen, 1240, 760, true, func() {
		ui.Column(c).Fill().Background(p.CardBg).Children(func() {
			// Titlebar
			ui.Row(c).Height(38).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, "⚡").FontSize(13).TextColor(p.Error)
				ui.Textf(c, "Merge Revisions for %s", a.ideaMergeRelPath).FontSize(13).Bold().TextColor(p.Text)
				badgeTxt := fmt.Sprintf("%d 处冲突 · %d 处非冲突变更", conflictsCnt, simpleCnt)
				badgeCol := p.Error
				if conflictsCnt == 0 && simpleCnt == 0 {
					badgeTxt = "✓ 全部已处理"
					badgeCol = p.GitAdd
				} else if conflictsCnt == 0 {
					badgeCol = p.Accent
				}
				ui.Row(c).Height(20).Padding(0, 8).Center().Radius(99).Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Text(c, badgeTxt).FontSize(11).Bold().TextColor(badgeCol)
				})
				ui.Box(c).Grow(1)
				if wincPillBtn(c, p, "im-list-btn", "冲突文件列表...", false) {
					a.ideaMergeOpen = false
					a.openConflictsDialog()
				}
				if wincIconBtn(c, p, "im-close", theme.IconClose, 22, false, false, "关闭 (Esc)") {
					a.ideaMergeOpen = false
				}
			})

			// IDEA Top Merge Toolbar
			ui.Row(c).Height(36).Padding(0, 12).Gap(6).AlignItems(ui.Center).Background(p.CardBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				if wincPillBtn(c, p, "im-wand", "✨ 自动解决简单变更", simpleCnt > 0) {
					a.ideaResolveSimpleConflicts()
				}
				wincSep(c, p)
				if wincPillBtn(c, p, "im-all-l", "全部采用左侧", false) {
					a.ideaAcceptAll("left")
				}
				if wincPillBtn(c, p, "im-all-r", "全部采用右侧", false) {
					a.ideaAcceptAll("right")
				}
				wincSep(c, p)
				undoLbl := "↩ 撤销"
				if len(a.ideaMergeUndo) > 0 {
					undoLbl = fmt.Sprintf("↩ 撤销 (%d)", len(a.ideaMergeUndo))
				}
				if wincPillBtn(c, p, "im-undo-top", undoLbl, false) {
					a.ideaMergeUndoStep()
				}
				if wincPillBtn(c, p, "im-reset-top", "↺ 重置", false) {
					a.ideaMergeResetAll()
				}
				ui.Box(c).Grow(1)
				ui.Text(c, "■ 冲突").FontSize(10.5).Bold().TextColor(p.Error)
				ui.Text(c, "■ 修改").FontSize(10.5).Bold().TextColor(p.Accent)
				ui.Text(c, "■ 新增").FontSize(10.5).Bold().TextColor(p.GitAdd)
				ui.Text(c, "· 中间结果区可直接编辑").FontSize(10.5).TextColor(p.TextMuted)
			})

			if a.ideaMergeErr != "" {
				ui.Column(c).Grow(1).Center().Children(func() {
					ui.Text(c, "⚠ "+a.ideaMergeErr).FontSize(13).TextColor(p.Error)
				})
				return
			}
			if mf == nil {
				ui.Column(c).Grow(1).Center().Children(func() {
					ui.Text(c, "正在加载 Base / Local / Remote 三方版本...").FontSize(12.5).TextColor(p.TextMuted)
				})
				return
			}

			// 3-Column Headers (with Undo + Reset buttons right inside Middle Result Header!)
			ui.Row(c).Height(30).Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Padding(0, 10).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "你的版本 · Local (%s)", mf.OursLabel).FontSize(11.5).Bold().TextColor(p.Text)
				})
				ui.Row(c).Width(44).Height(30).Center().BorderWidth(0, 1, 0, 1).BorderColor(p.Border).Children(func() {
					ui.Text(c, "» ×").FontSize(10.5).TextColor(p.TextMuted)
				})
				ui.Row(c).Grow(1.1).MinWidth(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "合并结果 · Result (%s)", filepath.Base(mf.RelPath)).FontSize(11.5).Bold().TextColor(p.Text).Grow(1)
					midUndo := "↩ 撤销"
					if len(a.ideaMergeUndo) > 0 {
						midUndo = fmt.Sprintf("↩ 撤销 (%d)", len(a.ideaMergeUndo))
					}
					if wincPillBtn(c, p, "im-mid-undo", midUndo, false) {
						a.ideaMergeUndoStep()
					}
					if wincPillBtn(c, p, "im-mid-reset", "↺ 重置", false) {
						a.ideaMergeResetAll()
					}
				})
				ui.Row(c).Width(44).Height(30).Center().BorderWidth(0, 1, 0, 1).BorderColor(p.Border).Children(func() {
					ui.Text(c, "× «").FontSize(10.5).TextColor(p.TextMuted)
				})
				ui.Row(c).Grow(1).MinWidth(0).Padding(0, 10).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "对方版本 · Remote (%s)", mf.TheirsLabel).FontSize(11.5).Bold().TextColor(p.Text)
				})
			})

			// Synchronized 3-Pane Body with GPU Bezier Ribbons + Inline Word-Level Highlights!
			a.renderIdeaMergeBody(c, p, mf)

			// Footer Bar
			ui.Row(c).Height(44).Padding(0, 14).Gap(10).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				if conflictsCnt > 0 {
					ui.Textf(c, "● 剩余 %d 处红色冲突（点左 » 后右侧仍可点 « 追加保留两侧，或点 × 忽略）", conflictsCnt).
						FontSize(11.5).Bold().TextColor(p.Error).Grow(1)
				} else {
					ui.Text(c, "✓ 0 处冲突，点击右侧「应用并标记为已解决」写入文件并 git add").
						FontSize(11.5).Bold().TextColor(p.GitAdd).Grow(1)
				}
				if wincPillBtn(c, p, "im-cancel", "取消", false) {
					a.ideaMergeOpen = false
				}
				if wincPillBtn(c, p, "im-apply", "应用并标记为已解决 (Apply)", conflictsCnt == 0) {
					if conflictsCnt > 0 {
						a.statusMsg = fmt.Sprintf("还有 %d 处红色冲突未处理，请先采纳或忽略", conflictsCnt)
						return
					}
					rel := mf.RelPath
					content := mf.RenderResult()
					a.ideaMergeOpen = false
					a.runGitOp("标记已解决 "+filepath.Base(rel), func(ctx context.Context) error {
						return a.gitRepo.SaveResolved(ctx, rel, content)
					})
				}
			})
		})
	})
}

func (a *App) renderIdeaMergeBody(c *ui.Context, p theme.Palette, mf *git.MergeFile) {
	const lh = theme.MergeLineHeight

	type mBand struct {
		hunkIdx int
		l0, l1  float32
		m0, m1  float32
		r0, r1  float32
	}
	var bands []mBand
	var lY, mY, rY float32
	for hi, h := range mf.Hunks {
		ctxH := float32(len(h.CtxBefore)) * lh
		lY += ctxH
		mY += ctxH
		rY += ctxH

		l0, m0, r0 := lY, mY, rY
		if len(h.Left) > 0 {
			lY += float32(len(h.Left)) * lh
		} else {
			lY += 2
		}
		if len(h.ResultLines) > 0 {
			mY += float32(len(h.ResultLines)) * lh
		} else {
			mY += lh
		}
		if len(h.Right) > 0 {
			rY += float32(len(h.Right)) * lh
		} else {
			rY += 2
		}
		bands = append(bands, mBand{hunkIdx: hi, l0: l0, l1: lY, m0: m0, m1: mY, r0: r0, r1: rY})
	}
	afterH := float32(len(mf.CtxAfter)) * lh
	lY += afterH
	mY += afterH
	rY += afterH
	totalH := max(lY, max(mY, rY)) + 36

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Start).Children(func() {
			// LEFT PANE (Local / Yours)
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ln := 1
				for hi, h := range mf.Hunks {
					for ci, s := range h.CtxBefore {
						a.mergePlainRow(c, p, fmt.Sprintf("mlc-%d-%d", hi, ci), ln, s, true)
						ln++
					}
					bg, wbg := mergeSideColors(h, "left", p)
					if len(h.Left) == 0 {
						ui.Box(c).Height(2).FillWidth().Background(p.DiffAddEdge)
					} else {
						for li, s := range h.Left {
							var spans []git.WordSpan
							if li < len(h.LeftSpans) {
								spans = h.LeftSpans[li]
							}
							a.mergeSpanRow(c, p, fmt.Sprintf("ml-%d-%d", hi, li), ln, s, spans, bg, wbg, true, h.LeftState == git.SideIgnored)
							ln++
						}
					}
				}
				for ci, s := range mf.CtxAfter {
					a.mergePlainRow(c, p, fmt.Sprintf("mla-%d", ci), ln, s, true)
					ln++
				}
			})

			// LEFT GPU BEZIER RIBBON (44px) + » / × buttons
			ui.Box(c).Width(44).Height(totalH).Shrink(0).Background(p.CardBg).
				BorderWidth(0, 1, 0, 1).BorderColor(p.Border).Children(func() {
				canvas := ui.Box(c).Fill()
				canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
					for _, b := range bands {
						h := mf.Hunks[b.hunkIdx]
						if h.LeftState == git.SideNone {
							continue
						}
						fill, edge := mergeRibbonColors(h, "left", p)
						drawBezierBand(pt, r, b.l0, b.l1, b.m0, b.m1, fill, edge, h.LeftState == git.SidePending)
					}
				})
				for _, b := range bands {
					h := mf.Hunks[b.hunkIdx]
					if h.LeftState != git.SidePending {
						continue
					}
					idx := b.hunkIdx
					cy := (b.l0+b.l1+b.m0+b.m1)/4 - 9
					if cy < 2 {
						cy = 2
					}
					ui.Row(c.Key(fmt.Sprintf("mlact-%d", idx))).Absolute().Left(3).Top(cy).Gap(2).Children(func() {
						if mergeMicroBtn(c, p, fmt.Sprintf("mla-%d", idx), "»", p.Accent, "采用左侧改动") {
							a.ideaMergeApplySide(idx, "left", "accept")
						}
						if mergeMicroBtn(c, p, fmt.Sprintf("mlr-%d", idx), "×", p.Error, "忽略左侧改动") {
							a.ideaMergeApplySide(idx, "left", "ignore")
						}
					})
				}
			})

			// CENTER RESULT PANE (Starts as Base · Directly Editable!)
			ui.Column(c).Grow(1.1).MinWidth(0).Children(func() {
				ln := 1
				for hi := range mf.Hunks {
					h := &mf.Hunks[hi]
					for ci, s := range h.CtxBefore {
						a.mergePlainRow(c, p, fmt.Sprintf("mmc-%d-%d", hi, ci), ln, s, false)
						ln++
					}
					bg := ui.Transparent
					if h.IsConflict() {
						bg = p.ConflictBg
					} else if h.IsSimplePending() {
						if strings.HasSuffix(h.Kind, "_add") {
							bg = p.DiffAddBg
						} else {
							bg = p.DiffModBg
						}
					}
					if len(h.ResultLines) == 0 {
						ui.Row(c.Key(fmt.Sprintf("mmempty-%d", hi))).Height(lh).Padding(0, 10).AlignItems(ui.Center).
							BorderWidth(1, 0, 1, 0).BorderColor(p.DiffAddEdge).Children(func() {
							ui.Text(c, "（Base 无此行 — 点击左侧 » 或 ✨ 魔棒插入）").FontSize(10.5).TextColor(p.TextDim)
						})
					} else {
						for mi := range h.ResultLines {
							row := ui.Row(c.Key(fmt.Sprintf("mm-%d-%d", hi, mi))).Height(lh).FillWidth().AlignItems(ui.Center)
							if bg != ui.Transparent {
								row.Background(bg)
							}
							row.Children(func() {
								ui.Row(c).Width(32).Padding(0, 6).Justify(ui.End).Children(func() {
									ui.Textf(c, "%d", ln).FontSize(10.5).TextColor(p.Gutter)
								})
								// Directly editable result line!
								prev := h.ResultLines[mi]
								ui.TextInput(c, &h.ResultLines[mi]).Grow(1).Label("编辑合并结果")
								if h.ResultLines[mi] != prev {
									// Save prior state into undo stack on first edit of this line.
									snap := cloneMergeHunks(mf.Hunks)
									snap[hi].ResultLines[mi] = prev
									a.ideaMergeUndo = append(a.ideaMergeUndo, snap)
									if len(a.ideaMergeUndo) > 40 {
										a.ideaMergeUndo = a.ideaMergeUndo[1:]
									}
									a.statusMsg = fmt.Sprintf("已手工编辑合并结果（%s 可撤销）", keymap.DisplayStroke("⌘Z"))
								}
							})
							ln++
						}
					}
				}
				for ci, s := range mf.CtxAfter {
					a.mergePlainRow(c, p, fmt.Sprintf("mma-%d", ci), ln, s, false)
					ln++
				}
			})

			// RIGHT GPU BEZIER RIBBON (44px) + × / « buttons
			ui.Box(c).Width(44).Height(totalH).Shrink(0).Background(p.CardBg).
				BorderWidth(0, 1, 0, 1).BorderColor(p.Border).Children(func() {
				canvas := ui.Box(c).Fill()
				canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
					for _, b := range bands {
						h := mf.Hunks[b.hunkIdx]
						if h.RightState == git.SideNone {
							continue
						}
						fill, edge := mergeRibbonColors(h, "right", p)
						drawBezierBand(pt, r, b.m0, b.m1, b.r0, b.r1, fill, edge, h.RightState == git.SidePending)
					}
				})
				for _, b := range bands {
					h := mf.Hunks[b.hunkIdx]
					if h.RightState != git.SidePending {
						continue
					}
					idx := b.hunkIdx
					cy := (b.m0+b.m1+b.r0+b.r1)/4 - 9
					if cy < 2 {
						cy = 2
					}
					ui.Row(c.Key(fmt.Sprintf("mract-%d", idx))).Absolute().Left(3).Top(cy).Gap(2).Children(func() {
						if mergeMicroBtn(c, p, fmt.Sprintf("mrr-%d", idx), "×", p.Error, "忽略右侧改动") {
							a.ideaMergeApplySide(idx, "right", "ignore")
						}
						if mergeMicroBtn(c, p, fmt.Sprintf("mra-%d", idx), "«", p.GitAdd, "采用右侧改动") {
							a.ideaMergeApplySide(idx, "right", "accept")
						}
					})
				}
			})

			// RIGHT PANE (Remote / Theirs)
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ln := 1
				for hi, h := range mf.Hunks {
					for ci, s := range h.CtxBefore {
						a.mergePlainRow(c, p, fmt.Sprintf("mrc-%d-%d", hi, ci), ln, s, false)
						ln++
					}
					bg, wbg := mergeSideColors(h, "right", p)
					if len(h.Right) == 0 {
						ui.Box(c).Height(2).FillWidth().Background(p.DiffAddEdge.Alpha(0.5))
					} else {
						for ri, s := range h.Right {
							var spans []git.WordSpan
							if ri < len(h.RightSpans) {
								spans = h.RightSpans[ri]
							}
							a.mergeSpanRow(c, p, fmt.Sprintf("mr-%d-%d", hi, ri), ln, s, spans, bg, wbg, false, h.RightState == git.SideIgnored)
							ln++
						}
					}
				}
				for ci, s := range mf.CtxAfter {
					a.mergePlainRow(c, p, fmt.Sprintf("mra-%d", ci), ln, s, false)
					ln++
				}
			})
		})
	})
}

func (a *App) mergePlainRow(c *ui.Context, p theme.Palette, key string, ln int, text string, numRight bool) {
	ui.Row(c.Key(key)).Height(theme.MergeLineHeight).FillWidth().AlignItems(ui.Center).Children(func() {
		num := func() {
			ui.Row(c).Width(32).Padding(0, 6).Justify(ui.End).Children(func() {
				ui.Textf(c, "%d", ln).FontSize(10.5).TextColor(p.Gutter)
			})
		}
		code := func() {
			ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8).Clip().Children(func() {
				ui.Text(c, text).FontSize(a.cfg.FontSize - 0.5).TextColor(p.SynText)
			})
		}
		if numRight {
			code()
			num()
		} else {
			num()
			code()
		}
	})
}

func (a *App) mergeSpanRow(c *ui.Context, p theme.Palette, key string, ln int, fallback string, spans []git.WordSpan, bg, wordBg ui.Color, numRight, dimmed bool) {
	row := ui.Row(c.Key(key)).Height(theme.MergeLineHeight).FillWidth().AlignItems(ui.Center)
	if bg != ui.Transparent {
		row.Background(bg)
	}
	row.Children(func() {
		num := func() {
			ui.Row(c).Width(32).Padding(0, 6).Justify(ui.End).Children(func() {
				ui.Textf(c, "%d", ln).FontSize(10.5).TextColor(p.Gutter)
			})
		}
		code := func() {
			ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8).AlignItems(ui.Center).Clip().Children(func() {
				txtCol := p.SynText
				if dimmed {
					txtCol = p.TextDim
				}
				if len(spans) == 0 {
					ui.Text(c, fallback).FontSize(a.cfg.FontSize - 0.5).TextColor(txtCol)
					return
				}
				for si, sp := range spans {
					if sp.Text == "" {
						continue
					}
					t := ui.Text(c.Key(si), sp.Text).FontSize(a.cfg.FontSize - 0.5).TextColor(txtCol)
					if sp.Changed && !dimmed && wordBg != ui.Transparent {
						t.Background(wordBg).Radius(2)
					}
				}
			})
		}
		if numRight {
			code()
			num()
		} else {
			num()
			code()
		}
	})
}

func mergeSideColors(h git.MergeHunk, side string, p theme.Palette) (bg, wordBg ui.Color) {
	st := h.LeftState
	if side == "right" {
		st = h.RightState
	}
	if st == git.SideNone || st == git.SideIgnored {
		return ui.Transparent, ui.Transparent
	}
	if h.IsConflict() {
		return p.ConflictBg, p.ConflictWord
	}
	if strings.HasSuffix(h.Kind, "_add") {
		return p.DiffAddBg, p.DiffAddWord
	}
	return p.DiffModBg, p.DiffModWord
}

func mergeRibbonColors(h git.MergeHunk, side string, p theme.Palette) (fill, edge ui.Color) {
	if h.IsConflict() {
		return p.ConflictBg, p.ConflictEdge
	}
	if side == "left" && h.Kind == "left_add" {
		return p.DiffAddBg, p.DiffAddEdge
	}
	if side == "right" && h.Kind == "right_add" {
		return p.DiffAddBg, p.DiffAddEdge
	}
	return p.DiffModBg, p.DiffModEdge
}

func drawBezierBand(pt *ui.Painter, r ui.Rect, ay0, ay1, by0, by1 float32, fill, edge ui.Color, pending bool) {
	a1 := max(ay1, ay0+3)
	b1 := max(by1, by0+3)
	if !pending {
		fill = fill.Alpha(0.28)
		edge = edge.Alpha(0.28)
	}
	path := &ui.Path{}
	path.MoveTo(r.X, r.Y+ay0)
	path.CubeTo(r.X+r.W*0.55, r.Y+ay0, r.X+r.W*0.45, r.Y+by0, r.X+r.W, r.Y+by0)
	path.LineTo(r.X+r.W, r.Y+b1)
	path.CubeTo(r.X+r.W*0.45, r.Y+b1, r.X+r.W*0.55, r.Y+a1, r.X, r.Y+a1)
	path.Close()
	pt.FillPath(path, fill)
	pt.StrokePath(path, 1, edge)
}

func mergeMicroBtn(c *ui.Context, p theme.Palette, key, label string, hoverTint ui.Color, tip string) bool {
	btn := ui.Row(c.Key(key)).Width(18).Height(18).Center().Radius(4).
		Background(p.PopupBg).BorderWidth(1).BorderColor(p.PopupBorder).Label(tip)
	fg := p.Text
	if btn.Hovered() {
		btn.BorderColor(hoverTint).Background(hoverTint.Alpha(0.2))
		fg = hoverTint
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11).Bold().TextColor(fg)
	})
	return btn.Clicked()
}
