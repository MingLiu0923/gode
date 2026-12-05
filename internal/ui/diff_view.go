package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/git"
	"gode/internal/theme"
)

// loadGitDiff loads structured hunks (with word-level spans) for Winc's Bezier Ribbon Diff.
func (a *App) loadGitDiff(relPath string, staged bool) {
	if a.gitRepo == nil || relPath == "" {
		return
	}
	a.gitDiffRelPath = relPath
	a.gitDiffStaged = staged
	a.gitDiffFocusHunk = 0

	fetch := func() (*git.FileDiffResult, []git.BlameLine, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		res, err := a.gitRepo.FileDiff(ctx, relPath, staged)
		blames, _ := a.gitRepo.BlameFile(ctx, relPath)
		return res, blames, err
	}
	if a.win == nil {
		res, blames, err := fetch()
		if err == nil {
			a.gitDiffResult = res
		}
		a.gitBlameByFile[relPath] = blames
		return
	}
	go func() {
		res, blames, err := fetch()
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = "Diff 加载失败: " + err.Error()
				return
			}
			a.gitDiffResult = res
			a.gitBlameByFile[relPath] = blames
		})
	}()
}

// ensureBlameForFile asynchronously loads git blame for the active editor file.
func (a *App) ensureBlameForFile(relPath string) []git.BlameLine {
	if a.gitRepo == nil || !a.gitStatus.IsRepo || relPath == "" {
		return nil
	}
	if lines, ok := a.gitBlameByFile[relPath]; ok {
		return lines
	}
	if a.gitBlameLoading[relPath] {
		return nil
	}
	a.gitBlameLoading[relPath] = true
	if a.win == nil {
		blames, _ := a.gitRepo.BlameFile(context.Background(), relPath)
		a.gitBlameByFile[relPath] = blames
		a.gitBlameLoading[relPath] = false
		return blames
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		blames, _ := a.gitRepo.BlameFile(ctx, relPath)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			a.gitBlameByFile[relPath] = blames
			a.gitBlameLoading[relPath] = false
		})
	}()
	return nil
}

// wincBezierDiffView renders Winc's signature Side-by-Side Bezier Ribbon Git Diff:
// - Left (HEAD) & Right (Working Tree) panes with line numbers facing the center ribbon
// - GPU-drawn cubic Bezier ribbons connecting exact old/new line spans
// - Blue = Modified (with word-level highlights), Green = Added, Gray = Deleted
// - Interactive » revert hunk & per-hunk stage button + Blame toggle + Split/Unified switch.
func (a *App) wincBezierDiffView(c *ui.Context, p theme.Palette, tab *editorTab) {
	rel := a.gitDiffRelPath
	if tab != nil {
		tabRel := filepath.ToSlash(tab.doc.RelPath)
		if rel != tabRel {
			rel = tabRel
			a.loadGitDiff(rel, false)
		}
	}
	res := a.gitDiffResult

	// Winc Diff Toolbar
	ui.Row(c).Height(34).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		title := rel
		if title == "" {
			title = "Git Diff"
		}
		ui.Text(c, title).FontSize(12).Bold().TextColor(p.Text)
		if res != nil {
			ui.Textf(c, "+%d", res.Added).FontSize(11).Bold().TextColor(p.GitAdd)
			ui.Textf(c, "−%d", res.Deleted).FontSize(11).Bold().TextColor(p.Error)
			ui.Textf(c, "· %d 处改动", len(res.Hunks)).FontSize(11).TextColor(p.TextMuted)
		}
		ui.Box(c).Grow(1)

		if res != nil && len(res.Hunks) > 1 {
			if wincPillBtn(c, p, "wd-prev", "↑", false) {
				a.gitDiffFocusHunk = (a.gitDiffFocusHunk - 1 + len(res.Hunks)) % len(res.Hunks)
			}
			if wincPillBtn(c, p, "wd-next", "↓", false) {
				a.gitDiffFocusHunk = (a.gitDiffFocusHunk + 1) % len(res.Hunks)
			}
		}
		if searchOptChip(c, p, "wd-blame", "Blame", a.cfg.GutterBlame, "在 Diff 左侧显示 Git Blame 追溯信息") {
			a.cfg.GutterBlame = !a.cfg.GutterBlame
			a.persistSettings()
		}
		wincModeSeg(c, p, "wd-layout", &a.diffLayout, "并排", "单栏")
		if wincPillBtn(c, p, "wd-refresh", "刷新", false) {
			a.loadGitDiff(rel, a.gitDiffStaged)
		}
		if !a.gitDiffStaged && res != nil && len(res.Hunks) > 0 {
			if wincPillBtn(c, p, "wd-stage-file", "暂存此文件", true) {
				a.runGitOp("暂存 "+filepath.Base(rel), func(ctx context.Context) error { return a.gitRepo.Stage(ctx, rel) })
			}
		}
	})

	if res == nil || len(res.Hunks) == 0 {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Text(c, "与 HEAD 相比无差异").FontSize(14).Bold().TextColor(p.Text)
			ui.Text(c, "修改代码或在左侧 Git 面板点击任意变动文件，即可查看 Winc 贝塞尔并排 Diff。").FontSize(12).TextColor(p.TextMuted)
		})
		return
	}

	// Unified single-column mode
	if a.diffLayout == 1 {
		a.renderUnifiedDiffView(c, p, res)
		return
	}

	// Side-by-Side Winc Bezier Ribbon Diff
	blames := a.gitBlameByFile[rel]
	blameAt := func(ln int) *git.BlameLine {
		for i := range blames {
			if blames[i].Line == ln {
				return &blames[i]
			}
		}
		return nil
	}

	const lh = theme.CodeLineHeight

	type ribbonBand struct {
		hunkIdx int
		kind    string
		ly0     float32
		ly1     float32
		ry0     float32
		ry1     float32
	}

	// Precompute exact Y spans for Left & Right panes so GPU Bezier curves align to the pixel!
	var bands []ribbonBand
	var lY, rY float32
	for i, h := range res.Hunks {
		if i > 0 {
			lY += lh
			rY += lh
		}
		ctxBeforeH := float32(len(h.CtxBefore)) * lh
		lY += ctxBeforeH
		rY += ctxBeforeH

		ly0, ry0 := lY, rY
		if len(h.LeftLines) > 0 {
			lY += float32(len(h.LeftLines)) * lh
		} else {
			lY += 2
		}
		if len(h.RightLines) > 0 {
			rY += float32(len(h.RightLines)) * lh
		} else {
			rY += 2
		}
		bands = append(bands, ribbonBand{hunkIdx: i, kind: h.Kind, ly0: ly0, ly1: lY, ry0: ry0, ry1: rY})

		ctxAfterH := float32(len(h.CtxAfter)) * lh
		lY += ctxAfterH
		rY += ctxAfterH
	}
	totalH := max(lY, rY) + 40

	// Column headers
	ui.Row(c).Height(26).Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).AlignItems(ui.Center).Children(func() {
		leftTitle := "HEAD · 原始版本"
		rightTitle := "工作区 · 当前修改"
		if a.gitDiffStaged {
			rightTitle = "暂存区 (Index)"
		}
		ui.Row(c).Grow(1).Padding(0, 12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, leftTitle).FontSize(11).Bold().TextColor(p.TextMuted)
		})
		ui.Box(c).Width(46).Height(26).BorderWidth(0, 1, 0, 1).BorderColor(p.Border)
		ui.Row(c).Grow(1).Padding(0, 12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, rightTitle).FontSize(11).Bold().TextColor(p.Text)
		})
	})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Start).Children(func() {
			// LEFT PANE (HEAD / Old) — line numbers face the center ribbon!
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				for hi, h := range res.Hunks {
					if hi > 0 {
						wincDiffFoldRow(c, p, fmt.Sprintf("lfold-%d", hi))
					}
					for ci, cl := range h.CtxBefore {
						a.diffCodeRow(c, p, fmt.Sprintf("lcb-%d-%d", hi, ci), cl, "", true, a.cfg.GutterBlame, blameAt(cl.Num))
					}
					if len(h.LeftLines) > 0 {
						for li, ll := range h.LeftLines {
							a.diffCodeRow(c, p, fmt.Sprintf("ll-%d-%d", hi, li), ll, h.Kind, true, a.cfg.GutterBlame, blameAt(ll.Num))
						}
					} else {
						ui.Box(c).Height(2).FillWidth().Background(p.DiffAddEdge)
					}
					for ci, cl := range h.CtxAfter {
						a.diffCodeRow(c, p, fmt.Sprintf("lca-%d-%d", hi, ci), cl, "", true, a.cfg.GutterBlame, blameAt(cl.Num))
					}
				}
			})

			// CENTER GPU BEZIER RIBBON (46px wide) + » Revert & + Stage Hunk controls!
			ui.Box(c).Width(46).Height(totalH).Shrink(0).Background(p.CardBg).
				BorderWidth(0, 1, 0, 1).BorderColor(p.Border).Children(func() {
				canvas := ui.Box(c).Fill()
				canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
					for _, b := range bands {
						fill, edge := diffKindColors(b.kind, p)
						path := &ui.Path{}
						ly1 := max(b.ly1, b.ly0+2)
						ry1 := max(b.ry1, b.ry0+2)
						path.MoveTo(r.X, r.Y+b.ly0)
						path.CubeTo(r.X+r.W*0.55, r.Y+b.ly0, r.X+r.W*0.45, r.Y+b.ry0, r.X+r.W, r.Y+b.ry0)
						path.LineTo(r.X+r.W, r.Y+ry1)
						path.CubeTo(r.X+r.W*0.45, r.Y+ry1, r.X+r.W*0.55, r.Y+ly1, r.X, r.Y+ly1)
						path.Close()
						pt.FillPath(path, fill)
						pt.StrokePath(path, 1, edge)
					}
				})

				// Interactive » Revert & Stage controls centered on each Bezier ribbon!
				for _, b := range bands {
					h := res.Hunks[b.hunkIdx]
					cy := (b.ly0+b.ly1+b.ry0+b.ry1)/4 - 9
					if cy < 2 {
						cy = 2
					}
					ui.Row(c.Key(fmt.Sprintf("ribctrl-%d", b.hunkIdx))).Absolute().Left(3).Top(cy).Gap(2).Children(func() {
						if !a.gitDiffStaged {
							revBtn := ui.Row(c.Key(fmt.Sprintf("rev-%d", b.hunkIdx))).Width(18).Height(18).Center().
								Radius(4).Background(p.PopupBg).BorderWidth(1).BorderColor(p.PopupBorder).Label("» 还原此块改动")
							if revBtn.Hovered() {
								revBtn.BorderColor(p.Accent)
							}
							revBtn.Children(func() {
								ui.Text(c, "»").FontSize(11).Bold().TextColor(p.Text)
							})
							if revBtn.Clicked() {
								hCopy := h
								a.runGitOp("还原改动块", func(ctx context.Context) error {
									return a.gitRepo.RevertHunk(ctx, rel, hCopy)
								})
							}

							stgBtn := ui.Row(c.Key(fmt.Sprintf("stgh-%d", b.hunkIdx))).Width(18).Height(18).Center().
								Radius(4).Background(p.AccentFill).BorderWidth(1).BorderColor(p.Accent).Label("暂存此块改动 (Stage Hunk)")
							stgBtn.Children(func() {
								ui.Text(c, "+").FontSize(11).Bold().TextColor(p.OnAccent)
							})
							if stgBtn.Clicked() {
								hCopy := h
								a.runGitOp("暂存改动块", func(ctx context.Context) error {
									return a.gitRepo.StageHunk(ctx, rel, hCopy)
								})
							}
						}
					})
				}
			})

			// RIGHT PANE (Working Tree / New) — line numbers face the center ribbon!
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				for hi, h := range res.Hunks {
					if hi > 0 {
						wincDiffFoldRow(c, p, fmt.Sprintf("rfold-%d", hi))
					}
					for ci, cl := range h.CtxBefore {
						a.diffCodeRow(c, p, fmt.Sprintf("rcb-%d-%d", hi, ci), cl, "", false, false, nil)
					}
					if len(h.RightLines) > 0 {
						for ri, rl := range h.RightLines {
							a.diffCodeRow(c, p, fmt.Sprintf("rl-%d-%d", hi, ri), rl, h.Kind, false, false, nil)
						}
					} else {
						ui.Box(c).Height(2).FillWidth().Background(p.DiffDelEdge)
					}
					for ci, cl := range h.CtxAfter {
						a.diffCodeRow(c, p, fmt.Sprintf("rca-%d-%d", hi, ci), cl, "", false, false, nil)
					}
				}
			})
		})
	})
}

func (a *App) renderUnifiedDiffView(c *ui.Context, p theme.Palette, res *git.FileDiffResult) {
	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(4, 0, 20, 0).Children(func() {
			for hi, h := range res.Hunks {
				if hi > 0 {
					wincDiffFoldRow(c, p, fmt.Sprintf("ufold-%d", hi))
				}
				for ci, cl := range h.CtxBefore {
					a.diffCodeRow(c, p, fmt.Sprintf("ucb-%d-%d", hi, ci), cl, "", false, false, nil)
				}
				for li, ll := range h.LeftLines {
					a.diffCodeRow(c, p, fmt.Sprintf("ul-%d-%d", hi, li), ll, "del", false, false, nil)
				}
				for ri, rl := range h.RightLines {
					a.diffCodeRow(c, p, fmt.Sprintf("ur-%d-%d", hi, ri), rl, "add", false, false, nil)
				}
				for ci, cl := range h.CtxAfter {
					a.diffCodeRow(c, p, fmt.Sprintf("uca-%d-%d", hi, ci), cl, "", false, false, nil)
				}
			}
		})
	})
}

func (a *App) diffCodeRow(c *ui.Context, p theme.Palette, key string, dl git.DiffLine, kind string, numOnRight bool, showBlame bool, bl *git.BlameLine) {
	row := ui.Row(c.Key(key)).Height(theme.CodeLineHeight).FillWidth().AlignItems(ui.Center)
	var wordBg ui.Color
	switch kind {
	case "mod":
		row.Background(p.DiffModBg)
		wordBg = p.DiffModWord
	case "add":
		row.Background(p.DiffAddBg)
		wordBg = p.DiffAddWord
	case "del":
		row.Background(p.DiffDelBg)
		wordBg = p.DiffDelWord
	}

	renderNum := func() {
		ui.Row(c).Width(36).Padding(0, 6).Justify(ui.End).Children(func() {
			if dl.Num > 0 {
				ui.Textf(c, "%d", dl.Num).FontSize(10.5).TextColor(p.Gutter)
			}
		})
	}
	renderCode := func() {
		ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8).AlignItems(ui.Center).Clip().Children(func() {
			if len(dl.Spans) == 0 {
				ui.Text(c, dl.Text).FontSize(a.cfg.FontSize - 0.5).TextColor(p.SynText)
				return
			}
			for si, sp := range dl.Spans {
				if sp.Text == "" {
					continue
				}
				t := ui.Text(c.Key(si), sp.Text).FontSize(a.cfg.FontSize - 0.5).TextColor(p.SynText)
				if sp.Changed && wordBg != ui.Transparent {
					t.Background(wordBg).Radius(2)
				}
			}
		})
	}

	row.Children(func() {
		if showBlame {
			ui.Row(c).Width(112).Shrink(0).Padding(0, 6).Gap(4).AlignItems(ui.Center).
				BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				if bl != nil {
					ageCol := p.Accent
					if bl.AgeBucket == 1 {
						ageCol = p.GitAdd
					} else if bl.AgeBucket == 2 {
						ageCol = p.TextDim
					}
					ui.Box(c).Width(2).Height(16).Background(ageCol)
					ui.Text(c, bl.Author).FontSize(10).TextColor(p.TextMuted).Grow(1)
					ui.Text(c, bl.TimeAgo).FontSize(10).TextColor(p.TextDim)
				}
			})
		}
		if numOnRight {
			renderCode()
			renderNum()
		} else {
			renderNum()
			renderCode()
		}
	})
}

func wincDiffFoldRow(c *ui.Context, p theme.Palette, key string) {
	ui.Row(c.Key(key)).Height(theme.CodeLineHeight).FillWidth().Center().Background(p.GroupBg).
		BorderWidth(1, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Text(c, "⋯  已折叠未变更代码  ⋯").FontSize(10.5).TextColor(p.TextDim)
	})
}

func diffKindColors(kind string, p theme.Palette) (fill, edge ui.Color) {
	switch kind {
	case "add":
		return p.DiffAddBg, p.DiffAddEdge
	case "del":
		return p.DiffDelBg, p.DiffDelEdge
	default:
		return p.DiffModBg, p.DiffModEdge
	}
}
