package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/keymap"
	"gode/internal/theme"
)

var (
	searchTreeMu        sync.Mutex
	searchTreeCollapsed = map[*App]map[string]bool{}
)

func isSearchNodeCollapsed(a *App, key string) bool {
	searchTreeMu.Lock()
	defer searchTreeMu.Unlock()
	m := searchTreeCollapsed[a]
	return m != nil && m[key]
}

func toggleSearchNodeCollapsed(a *App, key string) {
	searchTreeMu.Lock()
	defer searchTreeMu.Unlock()
	m := searchTreeCollapsed[a]
	if m == nil {
		m = map[string]bool{}
		searchTreeCollapsed[a] = m
	}
	if m[key] {
		delete(m, key)
	} else {
		m[key] = true
	}
}

func resetSearchTreeCollapsed(a *App) {
	searchTreeMu.Lock()
	delete(searchTreeCollapsed, a)
	searchTreeMu.Unlock()
}

type searchFileGroup struct {
	relPath string
	base    string
	dir     string
	indices []int
}

type searchDirGroup struct {
	dir   string
	files []*searchFileGroup
	total int
}

func groupSearchMatches(results []engine.SearchMatch) []*searchDirGroup {
	var dirOrder []*searchDirGroup
	dirMap := map[string]*searchDirGroup{}
	fileMap := map[string]*searchFileGroup{}

	for i, h := range results {
		rel := filepath.ToSlash(h.RelPath)
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." {
			dir = ""
		}
		dg, ok := dirMap[dir]
		if !ok {
			dg = &searchDirGroup{dir: dir}
			dirMap[dir] = dg
			dirOrder = append(dirOrder, dg)
		}
		fg, ok := fileMap[rel]
		if !ok {
			fg = &searchFileGroup{
				relPath: rel,
				base:    filepath.Base(rel),
				dir:     dir,
			}
			fileMap[rel] = fg
			dg.files = append(dg.files, fg)
		}
		fg.indices = append(fg.indices, i)
		dg.total++
	}
	return dirOrder
}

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
		Query:            strings.TrimSpace(a.searchQuery),
		CaseSensitive:    a.searchCase,
		Regex:            a.searchRegex,
		WholeWord:        a.searchWholeWord,
		PathGlob:         a.searchMask,
		RespectGitIgnore: engine.BoolPtr(true),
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
	a.statusMsg = fmt.Sprintf(a.tr("全局替换完成：共替换 %d 处（%d 个文件）", "Replaced %d occurrences across %d files"), count, files)
}

// triggerWorkspaceSearch runs WorkspaceSearch off the UI thread, cancelling any
// prior in-flight search job and publishing results safely via Window.Update.
func (a *App) triggerWorkspaceSearch() {
	q := strings.TrimSpace(a.searchQuery)
	a.searchSeq++
	seq := a.searchSeq
	resetSearchTreeCollapsed(a)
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
		Query:            q,
		CaseSensitive:    a.searchCase,
		Regex:            a.searchRegex,
		WholeWord:        a.searchWholeWord,
		PathGlob:         a.searchMask,
		RespectGitIgnore: engine.BoolPtr(true),
		MaxResults:       200,
	}

	eng := a.eng
	if eng == nil || a.winClosed.Load() {
		a.searchRunning = false
		return
	}

	// Headless / Tester mode (no live window): run synchronously with short timeout so tests observe results deterministically.
	if a.isHeadless() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		hits, err := eng.WorkspaceSearch(ctx, req)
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
		hits, err := eng.WorkspaceSearch(ctx, req)
		if ctx.Err() == context.Canceled {
			return
		}
		a.postUI(func() {
			if a.eng != eng || a.searchSeq != seq {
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

// searchDialogModal renders Winc's floating Find-in-Files Liquid Glass dialog
// with Whole-Word, glob filtering, List ↔ Tree grouped results, and live code preview.
func (a *App) searchDialogModal(c *ui.Context, p theme.Palette) {
	if !a.searchDialogOpen {
		return
	}

	wincDialog(c, p, &a.searchDialogOpen, 800, 570, false, func() {
		ui.Column(c).Fill().Children(func() {
			// Top query bar
			prevQ, prevMask := a.searchQuery, a.searchMask
			headerBg := p.GroupBg.Alpha(0.65)
			ui.Column(c).Padding(10, 12).Gap(7).Background(headerBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
					ui.SearchField(c, &a.searchQuery).Grow(1).MinWidth(0).AutoFocus().Placeholder(a.tr("在项目中全局搜索...", "Search across workspace..."))

					if searchOptChip(c, p, "sd-case", "Aa", a.searchCase, a.tr("区分大小写", "Match Case")) {
						a.searchCase = !a.searchCase
						a.triggerWorkspaceSearch()
					}
					if searchOptChip(c, p, "sd-word", "W", a.searchWholeWord, a.tr("全字匹配", "Match Whole Word")) {
						a.searchWholeWord = !a.searchWholeWord
						a.triggerWorkspaceSearch()
					}
					if searchOptChip(c, p, "sd-regex", ".*", a.searchRegex, a.tr("正则表达式", "Regular Expression")) {
						a.searchRegex = !a.searchRegex
						a.triggerWorkspaceSearch()
					}

					ui.TextInput(c, &a.searchMask).Width(118).Placeholder(a.tr("如 *.go, !*_test.go", "e.g. *.go, !*_test.go"))

					treeLbl := a.tr("树形", "Tree")
					treeTip := a.tr("切换列表 / 按目录与文件分组树形结果视图", "Toggle List / Grouped Tree results")
					if searchOptChip(c, p, "sd-tree-mode", treeLbl, a.searchTreeMode, treeTip) {
						a.searchTreeMode = !a.searchTreeMode
					}

					if searchOptChip(c, p, "sd-rep-tog", a.tr("替换", "Replace"), a.searchReplaceOpen, a.withShortcutHint(a.tr("展开/收起全局替换", "Toggle Global Replace"), keymap.ActionReplaceInPath)) {
						a.searchReplaceOpen = !a.searchReplaceOpen
					}
					if wincPillBtn(c, p, "sd-dock", a.tr("固定到面板", "Dock"), false) {
						a.searchDialogOpen = false
						a.focusSidebar(sidebarSearch)
						a.statusMsg = a.tr("已将搜索结果固定到左侧搜索面板", "Pinned search results to sidebar")
					}
					if wincIconBtn(c, p, "sd-close", theme.IconClose, 22, false, false, a.tr("关闭 (Esc)", "Close (Esc)")) {
						a.searchDialogOpen = false
					}
				})

				if a.searchReplaceOpen {
					ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
						ui.Text(c, a.tr("替换为", "Replace")).FontSize(11).TextColor(p.TextMuted).Width(44)
						ui.TextInput(c, &a.searchReplaceText).Grow(1).Placeholder(a.tr("输入全局替换内容...", "Replacement text..."))
						if len(a.searchResults) > 0 {
							selFile := a.searchResults[min(a.searchSelIdx, len(a.searchResults)-1)].AbsPath
							if wincPillBtn(c, p, "sd-rep-file", a.tr("替换此文件", "Replace File"), false) {
								a.runGlobalReplace(selFile)
							}
							if wincPillBtn(c, p, "sd-rep-all", a.tr("全部替换", "Replace All"), true) {
								a.runGlobalReplace("")
							}
						}
					})
				}

				ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
					if a.searchRunning {
						wincSpinner(c, 11, p.Accent)
					}
					status := a.tr("输入关键词搜索全工程代码（自动遵循 .gitignore）", "Type to search workspace (.gitignore respected)")
					if a.searchErr != "" {
						status = "⚠ " + a.searchErr
					} else if a.searchRunning {
						status = a.tr("正在搜索...", "Searching...")
					} else if strings.TrimSpace(a.searchQuery) != "" {
						fileSet := map[string]bool{}
						for _, h := range a.searchResults {
							fileSet[h.RelPath] = true
						}
						status = fmt.Sprintf(a.tr("找到 %d 处匹配（跨 %d 个文件）", "%d matches across %d files"), len(a.searchResults), len(fileSet))
					}
					col := p.TextDim
					if a.searchErr != "" {
						col = p.Error
					}
					ui.Text(c, status).FontSize(11).TextColor(col).Grow(1)
					ui.Text(c, a.tr("↑↓ 预览 · Enter 打开 · Esc 关闭", "↑↓ Preview · Enter Open · Esc Close")).FontSize(10.5).TextColor(p.TextDim)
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

			// Top half: Match list (flat List or collapsible grouped Tree)
			ui.Scroll(c).Height(232).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Column(c).Padding(4, 6).Gap(2).FillWidth().Children(func() {
					if len(a.searchResults) == 0 {
						msg := a.tr("输入关键词立即搜索...", "Type keywords to search...")
						if strings.TrimSpace(a.searchQuery) != "" && !a.searchRunning {
							msg = a.tr("未找到匹配结果", "No matches found")
						}
						ui.Text(c, msg).FontSize(12).TextColor(p.TextDim).Padding(12)
						return
					}

					if a.searchTreeMode {
						a.renderSearchTreeResults(c, p)
						return
					}

					for i, h := range a.searchResults {
						sel := i == a.searchSelIdx
						row := ui.Row(c.Key(fmt.Sprintf("sdh:%s:%d:%d", h.RelPath, h.Line, i))).
							Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow).
							Clip().Cursor(ui.CursorPointer)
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
							ui.Text(c, filepath.Base(h.RelPath)).FontSize(12).Bold().TextColor(nameCol).Shrink(0).SingleLine()
							ui.Textf(c, ":%d", h.Line).FontSize(11).TextColor(lineCol).Shrink(0).SingleLine().FontFeatures("tnum")
							ui.Text(c, normalizeSingleLineSnippet(h.Text)).FontSize(11.5).TextColor(codeCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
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
			ui.Column(c).Grow(1).FillWidth().Background(p.CardBg.Alpha(0.85)).Children(func() {
				if len(a.searchResults) == 0 || a.searchSelIdx >= len(a.searchResults) {
					ui.Column(c).Grow(1).Center().Children(func() {
						ui.Text(c, a.tr("选中任意匹配行以实时预览上下文代码", "Select a match to preview surrounding code")).FontSize(12).TextColor(p.TextDim)
					})
					return
				}
				hit := a.searchResults[a.searchSelIdx]
				ui.Row(c).Height(26).Padding(0, 12).AlignItems(ui.Center).Background(p.GroupBg.Alpha(0.75)).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Textf(c, a.tr("%s · 第 %d 行", "%s · Line %d"), hit.RelPath, hit.Line).FontSize(11).TextColor(p.TextMuted).Grow(1)
					if wincPillBtn(c, p, "sd-open-hit", a.tr("打开并跳转", "Open & Jump"), true) {
						a.pushHistory()
						a.navigateTo(hit.AbsPath, hit.Line, hit.Col)
						a.searchDialogOpen = false
					}
				})
				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).Padding(6, 0).FillWidth().Children(func() {
						for _, pl := range hit.Preview {
							lrow := ui.Row(c.Key(fmt.Sprintf("sdp:%d", pl.Line))).Height(22).Padding(0, 12, 0, 0).AlignItems(ui.Center).Clip()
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
								ui.Row(c).Width(42).Shrink(0).Padding(0, 8, 0, 0).Justify(ui.End).Children(func() {
									ui.Textf(c, "%d", pl.Line).FontSize(11).TextColor(numCol).SingleLine().FontFeatures("tnum")
								})
								txt := ui.Text(c, pl.Text).FontSize(a.cfg.FontSize - 0.5).TextColor(txtCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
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

func (a *App) renderSearchTreeResults(c *ui.Context, p theme.Palette) {
	dirGroups := groupSearchMatches(a.searchResults)
	for _, dg := range dirGroups {
		dirKey := "dir:" + dg.dir
		dirCollapsed := dg.dir != "" && isSearchNodeCollapsed(a, dirKey)
		fileIndent := float32(6)

		if dg.dir != "" {
			fileIndent = 20
			dirRow := ui.Row(c.Key("sdd:"+dg.dir)).Height(25).Padding(0, 8, 0, 6).Gap(6).
				AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer)
			if dirRow.Hovered() {
				dirRow.Background(p.Hover)
			}
			dirRow.Children(func() {
				chev := theme.IconChevD
				if dirCollapsed {
					chev = theme.IconChevR
				}
				theme.DrawIcon(c, chev, 9, p.TextDim)
				theme.DrawIcon(c, theme.IconFolder, 12.5, p.TextMuted)
				ui.Text(c, dg.dir).FontSize(11.5).Bold().TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Row(c).Height(16).Padding(0, 6).Center().Radius(8).Background(p.Hover).Children(func() {
					ui.Textf(c, "%d", dg.total).FontSize(10).TextColor(p.TextDim)
				})
			})
			if dirRow.Clicked() {
				toggleSearchNodeCollapsed(a, dirKey)
			}
			if dirCollapsed {
				continue
			}
		}

		for _, fg := range dg.files {
			fileKey := "file:" + fg.relPath
			fileCollapsed := isSearchNodeCollapsed(a, fileKey)
			fileRow := ui.Row(c.Key("sdf:"+fg.relPath)).Height(26).Padding(0, 8, 0, fileIndent).Gap(6).
				AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer)
			if fileRow.Hovered() {
				fileRow.Background(p.Hover)
			}
			fileRow.Children(func() {
				chev := theme.IconChevD
				if fileCollapsed {
					chev = theme.IconChevR
				}
				theme.DrawIcon(c, chev, 9, p.TextDim)
				theme.DrawFileIcon(c, fg.base, p)
				ui.Text(c, fg.base).FontSize(12).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Row(c).Height(16).Padding(0, 6).Center().Radius(8).Background(p.Accent.Alpha(0.16)).Children(func() {
					ui.Textf(c, "%d", len(fg.indices)).FontSize(10).Bold().TextColor(p.Accent)
				})
			})
			if fileRow.Clicked() {
				toggleSearchNodeCollapsed(a, fileKey)
			}
			if fileCollapsed {
				continue
			}

			hitIndent := fileIndent + 20
			for _, hitIdx := range fg.indices {
				h := a.searchResults[hitIdx]
				sel := hitIdx == a.searchSelIdx
				row := ui.Row(c.Key(fmt.Sprintf("sdth:%s:%d:%d", h.RelPath, h.Line, hitIdx))).
					Height(25).Padding(0, 8, 0, hitIndent).Gap(8).AlignItems(ui.Center).
					Radius(theme.RadiusRow).Cursor(ui.CursorPointer)
				if sel {
					row.Background(p.AccentFill)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					lineCol, codeCol := p.TextDim, p.TextMuted
					if sel {
						lineCol, codeCol = p.OnAccent.Alpha(0.85), p.OnAccent
					}
					ui.Textf(c, ":%d", h.Line).FontSize(10.5).Bold().TextColor(lineCol).Width(36)
					ui.Text(c, strings.TrimSpace(h.Text)).FontSize(11.5).TextColor(codeCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
				if row.Clicked() {
					if sel {
						a.pushHistory()
						a.navigateTo(h.AbsPath, h.Line, h.Col)
						a.searchDialogOpen = false
						return
					}
					a.searchSelIdx = hitIdx
				}
			}
		}
	}
}

func searchOptChip(c *ui.Context, p theme.Palette, key, label string, active bool, tip string) bool {
	chip := ui.Row(c.Key(key)).Height(22).Padding(0, 6).Center().Radius(4).
		Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if tip != "" {
		chip.Label(tip).Tooltip(tip)
	}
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
