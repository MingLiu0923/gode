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

type bookmarkEntry struct {
	AbsPath string
	RelPath string
	Line    int // 1-based
	Preview string
}

// toggleBookmark adds or removes a bookmark on the current editor line (F3).
func (a *App) toggleBookmark() {
	tab := a.currentTab()
	if tab == nil {
		return
	}
	line := tab.editor.CursorPos().Line + 1
	abs := tab.doc.AbsPath
	for i, bm := range a.bookmarks {
		if bm.AbsPath == abs && bm.Line == line {
			a.bookmarks = append(a.bookmarks[:i], a.bookmarks[i+1:]...)
			a.statusMsg = fmt.Sprintf("已移除书签 %s:%d", tab.doc.RelPath, line)
			return
		}
	}
	preview := strings.TrimSpace(tab.doc.Buffer.Line(line - 1))
	a.bookmarks = append(a.bookmarks, bookmarkEntry{
		AbsPath: abs,
		RelPath: filepath.ToSlash(tab.doc.RelPath),
		Line:    line,
		Preview: preview,
	})
	a.statusMsg = fmt.Sprintf("已添加书签 %s:%d", tab.doc.RelPath, line)
}

func (a *App) bookmarksForFile(absPath string) []int {
	var lines []int
	for _, bm := range a.bookmarks {
		if bm.AbsPath == absPath {
			lines = append(lines, bm.Line)
		}
	}
	return lines
}

// bookmarksModal renders Winc's floating Bookmarks navigator (⌘F3).
func (a *App) bookmarksModal(c *ui.Context, p theme.Palette) {
	if !a.bookmarksOpen {
		return
	}
	wincFloatingCard(c, p, &a.bookmarksOpen, 520, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(36).Padding(0, 12).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Textf(c, "书签列表 (Bookmarks · %d)", len(a.bookmarks)).FontSize(12).Bold().TextColor(p.Text).Grow(1)
				if len(a.bookmarks) > 0 {
					if wincPillBtn(c, p, "bm-clear", "清空", false) {
						a.bookmarks = nil
					}
				}
				if wincIconBtn(c, p, "bm-close", theme.IconClose, 20, false, false, "关闭") {
					a.bookmarksOpen = false
				}
			})

			if len(a.bookmarks) == 0 {
				ui.Column(c).FillWidth().Padding(24).Center().Gap(4).Children(func() {
					ui.Text(c, "暂无书签").FontSize(12.5).TextColor(p.TextMuted)
					ui.Text(c, "在代码行按 F3（或右键菜单）即可添加或移除书签").FontSize(11).TextColor(p.TextDim)
				})
				return
			}

			ui.Scroll(c).MaxHeight(300).FillWidth().Children(func() {
				ui.Column(c).Padding(6).Gap(2).Children(func() {
					for i, bm := range a.bookmarks {
						item := bm
						idx := i
						row := ui.Row(c.Key(fmt.Sprintf("bm-%d-%s-%d", idx, item.RelPath, item.Line))).
							Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
						if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Accent)
							ui.Textf(c, "%s:%d", item.RelPath, item.Line).FontSize(11.5).Bold().TextColor(p.Text)
							ui.Text(c, item.Preview).FontSize(11).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if wincIconBtn(c, p, fmt.Sprintf("bm-del-%d", idx), theme.IconClose, 18, false, false, "删除书签") {
								a.bookmarks = append(a.bookmarks[:idx], a.bookmarks[idx+1:]...)
							}
						})
						if row.Clicked() {
							a.pushHistory()
							a.navigateTo(item.AbsPath, item.Line, 1)
							a.bookmarksOpen = false
						}
					}
				})
			})
		})
	})
}

// --- GoLand Workspace Symbols (⌘⌥O) ---

func (a *App) openWorkspaceSymbols() {
	a.wsSymbolsOpen = true
	a.wsSymbolsQuery = ""
	a.wsSymbolsIdx = 0
	a.wsSymbolsErr = ""
	a.queryWorkspaceSymbols("")
}

func (a *App) queryWorkspaceSymbols(query string) {
	a.wsSymbolsLoading = true
	a.wsSymbolsErr = ""
	if a.win == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		items, err := a.eng.WorkspaceSymbols(ctx, query)
		a.wsSymbolsLoading = false
		if err != nil {
			a.wsSymbolsErr = err.Error()
		} else {
			a.wsSymbolsItems = items
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		items, err := a.eng.WorkspaceSymbols(ctx, query)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if a.wsSymbolsQuery != query {
				return
			}
			a.wsSymbolsLoading = false
			if err != nil {
				a.wsSymbolsErr = err.Error()
				return
			}
			a.wsSymbolsItems = items
			a.wsSymbolsIdx = 0
		})
	}()
}

func (a *App) workspaceSymbolsModal(c *ui.Context, p theme.Palette) {
	if !a.wsSymbolsOpen {
		return
	}
	prevQ := a.wsSymbolsQuery
	items := a.wsSymbolsItems
	if len(items) > 40 {
		items = items[:40]
	}
	if a.wsSymbolsIdx >= len(items) {
		a.wsSymbolsIdx = 0
	} else if a.wsSymbolsIdx < 0 && len(items) > 0 {
		a.wsSymbolsIdx = len(items) - 1
	}

	if c.Shortcut(0, ui.KeyDown) && len(items) > 0 {
		a.wsSymbolsIdx = (a.wsSymbolsIdx + 1) % len(items)
	}
	if c.Shortcut(0, ui.KeyUp) && len(items) > 0 {
		a.wsSymbolsIdx = (a.wsSymbolsIdx - 1 + len(items)) % len(items)
	}

	wincFloatingCard(c, p, &a.wsSymbolsOpen, 560, func() {
		var submitted bool
		ui.Column(c).FillWidth().Padding(10).Gap(6).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				theme.DrawIcon(c, theme.IconCode, 13, p.Accent)
				inp := ui.SearchField(c, &a.wsSymbolsQuery).Grow(1).AutoFocus().Placeholder("全工程符号搜索 (⌘⌥O · gopls workspace/symbol)...")
				if inp.Submitted() {
					submitted = true
				}
				ui.Text(c, "ESC").FontSize(10).TextColor(p.TextDim).Padding(0, 4)
			})
			if a.wsSymbolsQuery != prevQ {
				a.queryWorkspaceSymbols(a.wsSymbolsQuery)
			}

			if a.wsSymbolsErr != "" {
				ui.Text(c, "⚠ "+a.wsSymbolsErr).FontSize(11).TextColor(p.Error).Padding(4, 6)
			} else if a.wsSymbolsLoading {
				ui.Text(c, "正在向 gopls 查询全工程符号...").FontSize(11).TextColor(p.TextMuted).Padding(6, 6)
			} else if len(items) == 0 {
				ui.Text(c, "输入符号名关键词搜索整个 Go 工程的函数、结构体与接口").FontSize(11).TextColor(p.TextDim).Padding(6, 6)
			} else {
				ui.Scroll(c).MaxHeight(320).FillWidth().Children(func() {
					ui.Column(c).Gap(2).Children(func() {
						for i, sym := range items {
							s := sym
							sel := i == a.wsSymbolsIdx
							row := ui.Row(c.Key(fmt.Sprintf("wss-%d-%s-%d", i, s.Name, s.StartLine))).
								Height(28).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
							if sel {
								row.Background(p.Selected)
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								tag := s.Tag
								if tag == "" {
									tag = "S"
								}
								ui.Row(c).Width(16).Height(16).Center().Radius(3).Background(p.Accent.Alpha(0.16)).Children(func() {
									ui.Text(c, tag).FontSize(9.5).Bold().TextColor(p.Accent)
								})
								lbl := ui.Text(c, s.Name).FontSize(12).TextColor(p.Text).SingleLine()
								if sel {
									lbl.Bold()
								}
								ui.Text(c, s.Kind).FontSize(10.5).TextColor(p.TextDim)
								ui.Textf(c, "%s:%d", s.Signature, s.StartLine).FontSize(10.5).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							})
							if row.Clicked() {
								a.jumpWorkspaceSymbol(s)
							}
						}
					})
				})
			}
		})
		if submitted && len(items) > 0 {
			a.jumpWorkspaceSymbol(items[a.wsSymbolsIdx])
		}
	})
}

func (a *App) jumpWorkspaceSymbol(s engine.SymbolEntry) {
	a.wsSymbolsOpen = false
	if s.Signature == "" {
		return
	}
	abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(s.Signature)))
	a.pushHistory()
	a.navigateTo(abs, s.StartLine, 1)
	a.statusMsg = fmt.Sprintf("跳转到符号 %s (%s:%d)", s.Name, s.Signature, s.StartLine)
}
