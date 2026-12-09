package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/keymap"
	"gode/internal/theme"
)

func (a *App) openBreakpointsModal() {
	a.breakpointsOpen = true
	a.bpCondKey = ""
}

// breakpointKey identifies a breakpoint independently of its position in the list.
func breakpointKey(bp engine.Breakpoint) string {
	return fmt.Sprintf("%s:%d", bp.Path, bp.Line)
}

// selectBreakpoint selects bp in the Breakpoints dialog and loads its condition for editing.
func (a *App) selectBreakpoint(idx int, bp engine.Breakpoint) {
	a.bpSelIdx = idx
	a.bpCondKey = breakpointKey(bp)
	a.bpCondInput = bp.Condition
}

// resolveBreakpointSelection keeps the dialog's selection on the same breakpoint, keyed
// by Path:Line in a.bpCondKey (a.bpCondInput is the condition being edited for it),
// while MCP or the editor add and remove breakpoints. When that breakpoint is gone, or
// nothing is selected yet, it falls back to the one now at the previous index
// (a.bpSelIdx). It returns the selected index, or -1 when there are no breakpoints.
func (a *App) resolveBreakpointSelection(bps []engine.Breakpoint) int {
	if len(bps) == 0 {
		return -1
	}
	for i, bp := range bps {
		if breakpointKey(bp) == a.bpCondKey {
			a.bpSelIdx = i
			return i
		}
	}
	idx := min(max(a.bpSelIdx, 0), len(bps)-1)
	a.selectBreakpoint(idx, bps[idx])
	return idx
}

// breakpointsModal renders GoLand's View Breakpoints dialog (⇧⌘F8):
// left pane lists every active breakpoint across all files (User & AI),
// right pane shows a live syntax-highlighted source preview + condition editor.
func (a *App) breakpointsModal(c *ui.Context, p theme.Palette) {
	if !a.breakpointsOpen || a.eng == nil {
		return
	}
	bps, _ := a.eng.ListBreakpoints(context.Background())
	selIdx := a.resolveBreakpointSelection(bps)

	wincDialog(c, p, &a.breakpointsOpen, 760, 470, true, func() {
		ui.Column(c).Fill().Children(func() {
			// Header
			ui.Row(c).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Box(c).Width(9).Height(9).Radius(4.5).Background(p.Error)
				ui.Text(c, fmt.Sprintf(a.tr("全部断点 (Breakpoints · %s)", "Breakpoints (%s)"), a.shortcutHint(keymap.ActionViewBreakpoints))).FontSize(13).Bold().TextColor(p.Text)
				ui.Row(c).Height(18).Padding(0, 6).Center().Radius(9).Background(p.GroupBg).
					BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Textf(c, "%d", len(bps)).FontSize(10.5).Bold().TextColor(p.TextMuted).FontFeatures("tnum")
				})
				ui.Box(c).Grow(1)
				if len(bps) > 0 {
					if wincDangerBtn(c, p, "bp-clear-all", a.tr("清空全部", "Remove All")) {
						a.eng.ClearBreakpoints()
						a.bpSelIdx = 0
						a.bpCondKey = ""
						a.bpCondInput = ""
						a.notifyToast(a.tr("已清空全部断点", "Cleared All Breakpoints"), "", "info")
					}
				}
				if wincIconBtn(c, p, "bp-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					a.breakpointsOpen = false
				}
			})

			if len(bps) == 0 {
				ui.Column(c).Grow(1).Center().Gap(8).Padding(24).Children(func() {
					ui.Box(c).Width(14).Height(14).Radius(7).Background(p.Error.Alpha(0.30))
					ui.Text(c, a.tr("当前没有设置断点", "No Breakpoints Set")).FontSize(13.5).Bold().TextColor(p.Text)
					toggleHint := a.shortcutHint(keymap.ActionToggleBreakpoint)
					ui.Text(c, fmt.Sprintf(a.tr("点击编辑器行号区域，或按 %s 在当前行添加/取消断点。", "Click the editor gutter or press %s to toggle a line breakpoint."), toggleHint)).
						FontSize(11.5).TextColor(p.TextMuted)
				})
				return
			}

			// Body: Left Breakpoint List | Right Source Preview + Condition Editor
			ui.Row(c).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				// Left list
				ui.Column(c).Width(290).Shrink(0).FillHeight().Background(p.GroupBg).
					BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
					ui.Scroll(c.Key("bp-list-scroll")).Grow(1).FillWidth().Children(func() {
						ui.Column(c).Padding(8).Gap(3).FillWidth().Children(func() {
							for i, item := range bps {
								idx := i
								bp := item
								sel := idx == selIdx
								row := ui.Row(c.Key(fmt.Sprintf("bp-row:%s:%d", bp.RelPath, bp.Line))).
									Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).Radius(theme.RadiusRow).
									Cursor(ui.CursorPointer)
								if sel {
									row.Background(p.CurrentFile)
								} else if row.Hovered() {
									row.Background(p.Hover)
								}
								var delClicked bool
								row.Children(func() {
									dotCol := p.Error
									if bp.Source == "ai" {
										dotCol = p.AIViolet
									}
									ui.Box(c).Width(7).Height(7).Radius(3.5).Shrink(0).Background(dotCol)
									lbl := fmt.Sprintf("%s:%d", filepath.Base(bp.RelPath), bp.Line)
									txt := ui.Text(c, lbl).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
									if sel {
										txt.Bold().TextColor(p.Text)
									} else {
										txt.TextColor(p.TextMuted)
									}
									if bp.Condition != "" {
										ui.Row(c).Height(15).Padding(0, 4).Center().Radius(3).Background(p.Accent.Alpha(0.14)).Children(func() {
											ui.Text(c, "?").FontSize(9.5).Bold().TextColor(p.Accent)
										})
									}
									if bp.Source == "ai" {
										ui.Row(c).Height(15).Padding(0, 4).Center().Radius(3).Background(p.AIViolet.Alpha(0.16)).Children(func() {
											ui.Text(c, "AI").FontSize(9).Bold().TextColor(p.AIViolet)
										})
									}
									if sel || row.Hovered() {
										if wincIconBtn(c, p, fmt.Sprintf("bp-del:%s:%d", bp.RelPath, bp.Line), theme.IconClose, 18, false, false, a.tr("移除断点", "Remove Breakpoint")) {
											delClicked = true
											_, _ = a.eng.ToggleBreakpoint(context.Background(), bp.Path, bp.Line, "", bp.Source)
										}
									}
								})
								// Re-clicking the selected row keeps the condition being typed.
								if row.Clicked() && !delClicked && breakpointKey(bp) != a.bpCondKey {
									a.selectBreakpoint(idx, bp)
								}
							}
						})
					})
				})

				// Right details + live code preview + condition editor (re-resolved so a
				// row clicked this frame shows immediately).
				selIdx = a.resolveBreakpointSelection(bps)
				if selIdx < 0 {
					return
				}
				sel := bps[selIdx]

				ui.Column(c).Grow(1).MinWidth(0).FillHeight().Padding(14, 16).Gap(12).Children(func() {
					// File path + line + jump button
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Textf(c, "%s:%d", filepath.Base(sel.RelPath), sel.Line).FontSize(13).Bold().TextColor(p.Text)
							ui.Text(c, sel.RelPath).FontSize(11).TextColor(p.TextDim).SingleLine().Ellipsis("…")
						})
						if wincPillBtn(c, p, "bp-jump-src", a.tr("跳转到源码", "Go to Source"), true) {
							a.breakpointsOpen = false
							a.pushHistory()
							a.navigateTo(sel.Path, sel.Line, 1)
						}
					})

					// Condition editor
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, a.tr("条件表达式 (Condition · 命中时满足才暂停)", "Condition (suspend only when expression is true)")).
							FontSize(11).Bold().TextColor(p.TextMuted)
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							inp := ui.TextInput(c, &a.bpCondInput).Grow(1).Placeholder(`例如: i > 10 && err != nil`)
							if wincPillBtn(c, p, "bp-save-cond", a.tr("保存条件", "Apply"), false) || inp.Submitted() {
								if err := a.eng.SetBreakpointCondition(sel.Path, sel.Line, a.bpCondInput); err != nil {
									a.notifyToast(a.tr("更新断点条件失败", "Failed to Update Condition"), err.Error(), "error")
								} else {
									a.notifyToast(a.tr("已更新断点条件", "Breakpoint Condition Saved"), fmt.Sprintf("%s:%d", filepath.Base(sel.RelPath), sel.Line), "success")
								}
							}
						})
					})

					// Live 7-line code snippet preview centered around sel.Line
					ui.Column(c).Grow(1).FillWidth().MinHeight(0).Gap(4).Children(func() {
						ui.Text(c, a.tr("源码预览", "Source Preview")).FontSize(11).Bold().TextColor(p.TextMuted)
						previewLines, startLine := a.breakpointPreviewLines(sel, 3)
						langName, tok := tokenizerForPath(sel.RelPath)
						font := a.diffCodeFont()
						ui.Scroll(c.Key("bp-prev-scroll")).Grow(1).FillWidth().
							Radius(theme.RadiusRow).Background(p.GroupBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
							ui.Column(c).Padding(6, 0).Gap(0).FillWidth().Children(func() {
								for i, txt := range previewLines {
									ln := startLine + i
									isBP := ln == sel.Line
									row := ui.Row(c.Key(fmt.Sprintf("bp-pv-%d", ln))).Height(theme.CodeLineHeight).FillWidth().
										Padding(0, 10).Gap(8).AlignItems(ui.Center)
									if isBP {
										row.Background(p.Error.Alpha(0.16))
									}
									row.Children(func() {
										if isBP {
											ui.Box(c).Width(6).Height(6).Radius(3).Shrink(0).Background(p.Error)
										} else {
											ui.Box(c).Width(6).Height(6).Shrink(0)
										}
										numCol := p.Gutter
										if isBP {
											numCol = p.Error
										}
										ui.Textf(c, "%4d", ln).FontSize(10.5).TextColor(numCol).FontFeatures("tnum").Shrink(0)
										renderSyntaxDiffLineNamed(c, p, langName, tok, txt, nil, ui.Transparent, font)
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

type bpPreviewCacheEntry struct {
	path       string
	line       int
	radius     int
	modTime    int64
	lines      []string
	startLine1 int
}

var bpPreviewCache bpPreviewCacheEntry

func (a *App) breakpointPreviewLines(bp engine.Breakpoint, ctxRadius int) (lines []string, startLine1 int) {
	var fullLines []string
	if t, ok := a.tabs[bp.Path]; ok && t != nil && t.doc != nil && !t.doc.BinaryFile {
		n := t.doc.Buffer.LineCount()
		start0 := max(0, bp.Line-1-ctxRadius)
		end0 := min(n-1, bp.Line-1+ctxRadius)
		for i := start0; i <= end0; i++ {
			fullLines = append(fullLines, t.doc.Buffer.Line(i))
		}
		return fullLines, start0 + 1
	}
	var mtime int64
	if st, sErr := os.Stat(bp.Path); sErr == nil {
		mtime = st.ModTime().UnixNano()
	}
	if bpPreviewCache.path == bp.Path && bpPreviewCache.line == bp.Line && bpPreviewCache.radius == ctxRadius && bpPreviewCache.modTime == mtime && len(bpPreviewCache.lines) > 0 {
		return bpPreviewCache.lines, bpPreviewCache.startLine1
	}
	data, err := os.ReadFile(bp.Path)
	if err != nil {
		return []string{"(无法读取源文件)"}, bp.Line
	}
	all := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	start0 := max(0, bp.Line-1-ctxRadius)
	end0 := min(len(all)-1, bp.Line-1+ctxRadius)
	var out []string
	if start0 <= end0 {
		out = all[start0 : end0+1]
	}
	bpPreviewCache = bpPreviewCacheEntry{
		path:       bp.Path,
		line:       bp.Line,
		radius:     ctxRadius,
		modTime:    mtime,
		lines:      out,
		startLine1: start0 + 1,
	}
	return out, start0 + 1
}
