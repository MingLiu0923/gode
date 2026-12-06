package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/theme"
)

// openSearchDialog opens Winc's floating Find-in-Files modal (⌘⇧F).
func (a *App) openSearchDialog(prefill string) {
	if prefill != "" {
		a.searchQuery = prefill
	}
	a.searchDialogOpen = true
	a.searchSelIdx = 0
	a.triggerWorkspaceSearch()
}

func (a *App) runGlobalReplace(onlyAbsPath string) {
	req := engine.SearchRequest{
		Query:         strings.TrimSpace(a.searchQuery),
		CaseSensitive: a.searchCase,
		Regex:         a.searchRegex,
		FileMask:      a.searchMask,
	}
	if req.Query == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	files, count, err := a.eng.WorkspaceReplace(ctx, req, a.searchReplaceText, onlyAbsPath)
	if err != nil {
		a.searchErr = err.Error()
		return
	}
	a.refreshFiles()
	a.refreshGit()
	a.triggerWorkspaceSearch()
	a.statusMsg = fmt.Sprintf("全局替换完成：共替换 %d 处（%d 个文件）", count, files)
}

// triggerWorkspaceSearch runs WorkspaceSearch off the UI thread, cancelling any
// prior in-flight search job and publishing results safely via Window.Update.
func (a *App) triggerWorkspaceSearch() {
	q := strings.TrimSpace(a.searchQuery)
	a.searchSeq++
	seq := a.searchSeq
	if a.searchCancel != nil {
		a.searchCancel()
		a.searchCancel = nil
	}
	if q == "" {
		a.searchResults = nil
		a.searchErr = ""
		a.searchRunning = false
		return
	}

	req := engine.SearchRequest{
		Query:         q,
		CaseSensitive: a.searchCase,
		Regex:         a.searchRegex,
		FileMask:      a.searchMask,
		MaxResults:    200,
	}

	// Headless / Tester mode (no live window): run synchronously with short timeout so tests observe results deterministically.
	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		hits, err := a.eng.WorkspaceSearch(ctx, req)
		a.searchRunning = false
		if err != nil {
			a.searchErr = err.Error()
			a.searchResults = nil
		} else {
			a.searchErr = ""
			a.searchResults = hits
			if a.searchSelIdx >= len(hits) {
				a.searchSelIdx = 0
			}
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	a.searchCancel = cancel
	a.searchRunning = true
	go func() {
		defer cancel()
		hits, err := a.eng.WorkspaceSearch(ctx, req)
		if ctx.Err() == context.Canceled || a.win == nil {
			return
		}
		a.win.Update(func() {
			if a.searchSeq != seq {
				return
			}
			a.searchRunning = false
			if err != nil {
				a.searchErr = err.Error()
				a.searchResults = nil
			} else {
				a.searchErr = ""
				a.searchResults = hits
				if a.searchSelIdx >= len(hits) {
					a.searchSelIdx = 0
				}
			}
		})
	}()
}

// searchDialogModal renders Winc's floating Find-in-Files dialog (search_dialog.rs)
// with live match list on top and syntax-contextual code preview below.
func (a *App) searchDialogModal(c *ui.Context, p theme.Palette) {
	if !a.searchDialogOpen {
		return
	}

	wincDialog(c, p, &a.searchDialogOpen, 780, 560, false, func() {
		ui.Column(c).Fill().Children(func() {
			// Top query bar
			prevQ, prevMask := a.searchQuery, a.searchMask
			ui.Column(c).Padding(10, 12).Gap(7).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
					theme.DrawIcon(c, theme.IconSearch, 13.5, p.TextMuted)
					ui.SearchField(c, &a.searchQuery).Grow(1).AutoFocus().Placeholder("在项目中全局搜索...")

					if searchOptChip(c, p, "sd-case", "Aa", a.searchCase, "区分大小写") {
						a.searchCase = !a.searchCase
						a.triggerWorkspaceSearch()
					}
					if searchOptChip(c, p, "sd-regex", ".*", a.searchRegex, "正则表达式") {
						a.searchRegex = !a.searchRegex
						a.triggerWorkspaceSearch()
					}

					ui.TextInput(c, &a.searchMask).Width(105).Placeholder("如 *.go")

					if searchOptChip(c, p, "sd-rep-tog", "替换", a.searchReplaceOpen, "展开/收起全局替换 (⇧⌘R)") {
						a.searchReplaceOpen = !a.searchReplaceOpen
					}
					if wincPillBtn(c, p, "sd-dock", "固定到面板", false) {
						a.searchDialogOpen = false
						a.showSidebar = true
						a.sidebarTab = 1
						a.statusMsg = "已将搜索结果固定到左侧搜索面板"
					}
					if wincIconBtn(c, p, "sd-close", theme.IconClose, 22, false, false, "关闭 (Esc)") {
						a.searchDialogOpen = false
					}
				})

				if a.searchReplaceOpen {
					ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
						ui.Text(c, "替换为").FontSize(11).TextColor(p.TextMuted).Width(42)
						ui.TextInput(c, &a.searchReplaceText).Grow(1).Placeholder("输入全局替换内容...")
						if len(a.searchResults) > 0 {
							selFile := a.searchResults[min(a.searchSelIdx, len(a.searchResults)-1)].AbsPath
							if wincPillBtn(c, p, "sd-rep-file", "替换此文件", false) {
								a.runGlobalReplace(selFile)
							}
							if wincPillBtn(c, p, "sd-rep-all", "全部替换", true) {
								a.runGlobalReplace("")
							}
						}
					})
				}

				ui.Row(c).AlignItems(ui.Center).FillWidth().Children(func() {
					status := "输入关键词搜索全工程代码"
					if a.searchErr != "" {
						status = "⚠ " + a.searchErr
					} else if a.searchRunning {
						status = "正在搜索..."
					} else if strings.TrimSpace(a.searchQuery) != "" {
						fileSet := map[string]bool{}
						for _, h := range a.searchResults {
							fileSet[h.RelPath] = true
						}
						status = fmt.Sprintf("找到 %d 处匹配（跨 %d 个文件）", len(a.searchResults), len(fileSet))
					}
					col := p.TextDim
					if a.searchErr != "" {
						col = p.Error
					}
					ui.Text(c, status).FontSize(11).TextColor(col).Grow(1)
					ui.Text(c, "↑↓ 预览 · Enter 打开 · Esc 关闭").FontSize(10.5).TextColor(p.TextDim)
				})
			})
			if a.searchQuery != prevQ || a.searchMask != prevMask {
				a.triggerWorkspaceSearch()
			}

			// Keyboard navigation inside floating search dialog
			if len(a.searchResults) > 0 {
				if c.Shortcut(0, ui.KeyDown) {
					a.searchSelIdx = (a.searchSelIdx + 1) % len(a.searchResults)
				}
				if c.Shortcut(0, ui.KeyUp) {
					a.searchSelIdx = (a.searchSelIdx - 1 + len(a.searchResults)) % len(a.searchResults)
				}
				if c.Shortcut(0, ui.KeyEnter) {
					hit := a.searchResults[a.searchSelIdx]
					a.pushHistory()
					a.navigateTo(hit.AbsPath, hit.Line, hit.Col)
					a.searchDialogOpen = false
					return
				}
			}

			// Top half: Match list
			ui.Scroll(c).Height(225).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Column(c).Padding(4, 6).Gap(2).FillWidth().Children(func() {
					if len(a.searchResults) == 0 {
						msg := "输入关键词立即搜索..."
						if strings.TrimSpace(a.searchQuery) != "" && !a.searchRunning {
							msg = "未找到匹配结果"
						}
						ui.Text(c, msg).FontSize(12).TextColor(p.TextDim).Padding(12)
						return
					}
					for i, h := range a.searchResults {
						sel := i == a.searchSelIdx
						row := ui.Row(c.Key(fmt.Sprintf("sdh:%s:%d:%d", h.RelPath, h.Line, i))).
							Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if sel {
							row.Background(p.AccentFill)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							nameCol, lineCol, codeCol := p.Text, p.TextDim, p.TextMuted
							if sel {
								nameCol, lineCol, codeCol = p.OnAccent, p.OnAccent.Alpha(0.82), p.OnAccent.Alpha(0.92)
							}
							theme.DrawFileIcon(c, filepath.Base(h.RelPath), p)
							ui.Text(c, filepath.Base(h.RelPath)).FontSize(12).Bold().TextColor(nameCol)
							ui.Textf(c, ":%d", h.Line).FontSize(11).TextColor(lineCol)
							ui.Text(c, h.Text).FontSize(11.5).TextColor(codeCol).Grow(1)
						})
						if row.Clicked() {
							if sel {
								a.pushHistory()
								a.navigateTo(h.AbsPath, h.Line, h.Col)
								a.searchDialogOpen = false
								return
							}
							a.searchSelIdx = i
						}
					}
				})
			})

			// Bottom half: Live code preview of selected hit
			ui.Column(c).Grow(1).FillWidth().Background(p.CardBg).Children(func() {
				if len(a.searchResults) == 0 || a.searchSelIdx >= len(a.searchResults) {
					ui.Column(c).Grow(1).Center().Children(func() {
						ui.Text(c, "选中任意匹配行以实时预览上下文代码").FontSize(12).TextColor(p.TextDim)
					})
					return
				}
				hit := a.searchResults[a.searchSelIdx]
				ui.Row(c).Height(26).Padding(0, 12).AlignItems(ui.Center).Background(p.GroupBg).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Textf(c, "%s · 第 %d 行", hit.RelPath, hit.Line).FontSize(11).TextColor(p.TextMuted).Grow(1)
					if wincPillBtn(c, p, "sd-open-hit", "打开并跳转", true) {
						a.pushHistory()
						a.navigateTo(hit.AbsPath, hit.Line, hit.Col)
						a.searchDialogOpen = false
					}
				})
				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(6, 0).FillWidth().Children(func() {
						for _, pl := range hit.Preview {
							lrow := ui.Row(c.Key(fmt.Sprintf("sdp:%d", pl.Line))).Height(22).Padding(0, 12, 0, 0).AlignItems(ui.Center)
							if pl.IsHit {
								lrow.Background(p.CurrentLine).BorderWidth(0, 0, 0, 2).BorderColor(p.Accent)
							}
							lrow.Children(func() {
								numCol := p.Gutter
								txtCol := p.SynText
								if pl.IsHit {
									numCol = p.Accent
									txtCol = p.Text
								}
								ui.Row(c).Width(42).Padding(0, 8, 0, 0).Justify(ui.End).Children(func() {
									ui.Textf(c, "%d", pl.Line).FontSize(11).TextColor(numCol)
								})
								txt := ui.Text(c, pl.Text).FontSize(a.cfg.FontSize - 0.5).TextColor(txtCol).Grow(1)
								if pl.IsHit {
									txt.Bold()
								}
							})
						}
					})
				})
			})
		})
	})
}

func searchOptChip(c *ui.Context, p theme.Palette, key, label string, active bool, tip string) bool {
	chip := ui.Row(c.Key(key)).Height(22).Padding(0, 6).Center().Radius(4).Label(tip)
	fg := p.TextMuted
	if active {
		chip.Background(p.Selected).BorderWidth(1).BorderColor(p.Accent)
		fg = p.Accent
	} else {
		chip.Background(p.CardBg).BorderWidth(1).BorderColor(p.Border)
		if chip.Hovered() {
			chip.Background(p.Hover)
			fg = p.Text
		}
	}
	chip.Children(func() {
		ui.Text(c, label).FontSize(11).Bold().TextColor(fg)
	})
	return chip.Clicked()
}
