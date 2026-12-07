package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/keymap"
	"gode/internal/theme"
)

// statusBarView renders Winc's 26px status bar directly on recessed FrameBg
// with clickable path breadcrumbs, diagnostics, Delve/BP, keymap preset, gopls, and MCP pill.
func (a *App) statusBarView(c *ui.Context, p theme.Palette, tab *editorTab) {
	errs, warns := a.eng.DiagnosticCounts()
	bps, _ := a.eng.ListBreakpoints(context.Background())
	dbg, _ := a.eng.DebugState(context.Background())

	ui.Row(c).Height(theme.StatusBarHeight).Padding(0, 12).Gap(8).AlignItems(ui.Center).Background(p.FrameBg).Children(func() {
		// Far-Left: Clickable Git Branch pill (opens Winc Branch Picker!)
		if a.gitStatus.IsRepo && a.gitStatus.Branch != "" {
			brBtn := ui.Row(c.Key("sb-branch")).Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).Radius(4)
			if brBtn.Hovered() {
				brBtn.Background(p.Hover)
			}
			brBtn.Children(func() {
				theme.DrawIcon(c, theme.IconGit, 11, p.TextMuted)
				ui.Text(c, a.gitStatus.Branch).FontSize(11).TextColor(p.Text).MaxWidth(190).SingleLine().Ellipsis("…")
				if len(a.gitStatus.Conflicts) > 0 {
					ui.Textf(c, "(!%d)", len(a.gitStatus.Conflicts)).FontSize(10.5).Bold().TextColor(p.Error)
				}
			})
			brBtn.ContextMenu(func(m *ui.Menu) {
				if m.Item("切换分支 / Worktree...").Chosen() {
					a.openBranchPickerModal()
				}
				if m.Item("新建分支...").Chosen() {
					a.openNewBranchForm(false)
				}
				m.Separator()
				if m.Item("拉取远程 (Git Pull)").Chosen() {
					a.runGitOp("Git Pull", func(ctx context.Context) error { return a.gitRepo.Pull(ctx) })
				}
				if m.Item("推送远程 (Git Push)").Chosen() {
					a.runGitOp("Git Push", func(ctx context.Context) error { return a.gitRepo.Push(ctx) })
				}
				if m.Item("获取更新 (Git Fetch)").Chosen() {
					a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
				}
				m.Separator()
				if m.Item("打开 Git Log 提交历史").Chosen() {
					a.showBottom = true
					a.bottomTab = bottomGitLog
					a.refreshGit()
				}
				if m.Item("复制当前分支名").Chosen() {
					c.WriteClipboard(a.gitStatus.Branch)
					a.statusMsg = "已复制 " + a.gitStatus.Branch
				}
			})
			if brBtn.Clicked() {
				a.openBranchPickerModal()
			}
		}

		// Left: Diagnostics
		probBtn := ui.Row(c.Key("sb-prob")).Height(20).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(4)
		if probBtn.Hovered() {
			probBtn.Background(p.Hover)
		}
		probBtn.Children(func() {
			errCol := p.TextDim
			if errs > 0 {
				errCol = p.Error
			}
			ui.Textf(c, "⊗ %d", errs).FontSize(11).TextColor(errCol)
			warnCol := p.TextDim
			if warns > 0 {
				warnCol = p.Warning
			}
			ui.Textf(c, "△ %d", warns).FontSize(11).TextColor(warnCol)
		})
		if probBtn.Clicked() {
			a.showBottom = true
			a.bottomTab = bottomProblems
		}

		// Delve & Breakpoint status
		bpBtn := ui.Row(c.Key("sb-dbg")).Height(20).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(4)
		if bpBtn.Hovered() {
			bpBtn.Background(p.Hover)
		}
		bpBtn.Children(func() {
			dotCol := p.TextDim
			txtCol := p.TextMuted
			label := fmt.Sprintf("dlv: idle · %d BP", len(bps))
			if dbg != nil && (dbg.State == "paused" || dbg.State == "running") {
				if dbg.State == "paused" {
					dotCol = p.Warning
					txtCol = p.Text
					if dbg.CurrentRelPath != "" {
						label = fmt.Sprintf("dlv: %s:%d · %d BP", filepath.Base(dbg.CurrentRelPath), dbg.CurrentLine, len(bps))
					} else {
						label = fmt.Sprintf("dlv: paused · %d BP", len(bps))
					}
				} else {
					dotCol = p.Success
					txtCol = p.Text
					label = fmt.Sprintf("dlv: running · %d BP", len(bps))
				}
			}
			ui.Box(c).Width(5).Height(5).Radius(2.5).Background(dotCol)
			ui.Text(c, label).FontSize(11).TextColor(txtCol)
		})
		if bpBtn.Clicked() {
			a.showBottom = true
			a.bottomTab = bottomDebug
		}

		// Winc Clickable Path Breadcrumbs (status/crumbs.rs)
		if tab != nil && tab.doc.RelPath != "" {
			segs := strings.Split(filepath.ToSlash(tab.doc.RelPath), "/")
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				accum := ""
				for i, seg := range segs {
					if i > 0 {
						ui.Text(c, "›").FontSize(11).TextColor(p.TextDim)
					}
					if accum == "" {
						accum = seg
					} else {
						accum += "/" + seg
					}
					isFile := i == len(segs)-1
					dirTarget := accum
					crumb := ui.Row(c.Key("crumb:"+dirTarget)).Height(20).Padding(0, 4).AlignItems(ui.Center).Radius(4)
					if crumb.Hovered() {
						crumb.Background(p.Hover)
					}
					crumb.Children(func() {
						col := p.TextMuted
						if isFile {
							col = p.Text
						}
						ui.Text(c, seg).FontSize(11).TextColor(col)
					})
					if crumb.Clicked() {
						if isFile {
							a.showSidebar = true
							a.sidebarTab = 0
							a.revealFileInTree(tab.doc.RelPath)
						} else {
							a.showSidebar = true
							a.sidebarTab = 0
							a.expandAncestors(dirTarget + "/_")
							a.expandedDirs[dirTarget] = true
							a.treeSelectedDir = dirTarget
							a.statusMsg = "已定位目录: " + dirTarget
						}
					}
				}
			})
		}

		if a.statusMsg != "" {
			ui.Text(c, "· "+a.statusMsg).FontSize(11).TextColor(p.TextDim)
		}

		ui.Box(c).Grow(1)

		// Available Update Pill (visible when a newer GitHub Release is detected or ready to relaunch)
		if a.updateNeedsRelaunch || a.updateResult.HasUpdate {
			updBtn := ui.Row(c.Key("sb-update")).Height(20).Padding(0, 7).Gap(4).AlignItems(ui.Center).Radius(4).
				Background(p.AccentFill.Alpha(0.18))
			if updBtn.Hovered() {
				updBtn.Background(p.AccentFill.Alpha(0.28))
			}
			updBtn.Children(func() {
				lbl := "↑ " + a.updateResult.Latest
				if a.updateNeedsRelaunch {
					lbl = "↻ 重启更新"
				}
				ui.Text(c, lbl).FontSize(11).Bold().TextColor(p.Accent)
			})
			if updBtn.Clicked() {
				if a.updateNeedsRelaunch {
					a.relaunchAfterUpdate()
				} else {
					a.openSettings("about")
				}
			}
		}

		// Quick Blame Toggle
		if a.gitStatus.IsRepo {
			blBtn := ui.Row(c.Key("sb-blame")).Height(20).Padding(0, 6).AlignItems(ui.Center).Radius(4)
			if blBtn.Hovered() {
				blBtn.Background(p.Hover)
			}
			blBtn.Children(func() {
				col := p.TextDim
				if a.cfg.InlineBlame {
					col = p.TextMuted
				}
				ui.Text(c, "Blame").FontSize(11).TextColor(col)
			})
			if blBtn.Clicked() {
				a.cfg.InlineBlame = !a.cfg.InlineBlame
				a.persistSettings()
				a.statusMsg = "已切换行内 Git Blame 显示"
			}
		}

		// Right: Keymap Preset Pill (click to open Settings → Keymap)
		kmBtn := ui.Row(c.Key("sb-keymap")).Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).Radius(4)
		if kmBtn.Hovered() {
			kmBtn.Background(p.Hover)
		}
		kmBtn.Children(func() {
			short := "IDEA"
			switch a.cfg.KeymapPreset {
			case "winc":
				short = "Winc"
			case "vscode":
				short = "VSCode"
			default:
				short = "GoLand/IDEA"
			}
			theme.DrawIcon(c, theme.IconCommand, 10.5, p.TextDim)
			ui.Text(c, short).FontSize(11).TextColor(p.TextMuted)
		})
		if kmBtn.Clicked() {
			a.openSettings("keymap")
		}

		// Clickable Cursor Position + Selection / Multi-Cursor Stats + Line Ending (Winc status.rs)
		if tab != nil {
			pos := tab.editor.CursorPos()
			sels := tab.editor.Selections()
			var selSuffix string
			if len(sels) > 1 {
				selSuffix = fmt.Sprintf(" · %d cursors", len(sels))
			} else if len(sels) == 1 && sels[0].Anchor != sels[0].Head {
				lo, hi := sels[0].Anchor, sels[0].Head
				if lo > hi {
					lo, hi = hi, lo
				}
				selTxt := tab.editor.SelectedText()
				lines := strings.Count(selTxt, "\n") + 1
				if lines > 1 {
					selSuffix = fmt.Sprintf(" (%dL, %d)", lines, hi-lo)
				} else {
					selSuffix = fmt.Sprintf(" (%d)", hi-lo)
				}
			}

			lnBtn := ui.Row(c.Key("sb-goto-line")).Height(20).Padding(0, 6).Justify(ui.End).AlignItems(ui.Center).Radius(4)
			if selSuffix == "" {
				lnBtn.MinWidth(84)
			}
			if a.gotoLineOpen {
				lnBtn.Background(p.CurrentFile)
			} else if lnBtn.Hovered() {
				lnBtn.Background(p.Hover)
			}
			lnBtn.Children(func() {
				ui.Textf(c, "Ln %d, Col %d%s", pos.Line+1, pos.Col+1, selSuffix).FontSize(11).TextColor(p.TextMuted)
			})
			if lnBtn.Clicked() {
				a.gotoLineOpen = true
				a.gotoLineInput = fmt.Sprintf("%d", pos.Line+1)
			}

			eol := "LF"
			if strings.Contains(tab.doc.Buffer.String(), "\r\n") {
				eol = "CRLF"
			}
			ui.Text(c, eol).FontSize(10.5).TextColor(p.TextDim)
		}

		// gopls status (calm at rest, colored only when active/error)
		lspStat := a.eng.LSPStatus()
		lspDot := p.TextDim
		if strings.Contains(lspStat, "ready") || strings.Contains(lspStat, "connected") {
			lspDot = p.Success.Alpha(0.8)
		} else if strings.Contains(lspStat, "start") || strings.Contains(lspStat, "index") {
			lspDot = p.Warning.Alpha(0.8)
		} else if strings.Contains(lspStat, "err") || strings.Contains(lspStat, "fail") {
			lspDot = p.Error
		}
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(5).Height(5).Radius(2.5).Background(lspDot)
			ui.Textf(c, "gopls: %s", lspStat).FontSize(11).TextColor(p.TextMuted)
		})

		// Passenger MCP status pill (quiet at rest; lights up violet only when an AI agent is actively working or awaiting approval)
		mcpActive := a.eng.CurrentAgentTool() != "" || a.eng.PendingPermission() != nil
		mcpBtn := ui.Row(c.Key("sb-mcp")).Height(20).Padding(0, 7).Gap(5).AlignItems(ui.Center).Radius(4)
		if mcpActive {
			mcpBtn.Background(p.AIViolet.Alpha(0.14))
		} else if mcpBtn.Hovered() {
			mcpBtn.Background(p.Hover)
		}
		mcpBtn.Children(func() {
			dotCol := p.AIViolet.Alpha(0.65)
			txtCol := p.TextMuted
			if mcpActive {
				dotCol = p.AIViolet
				txtCol = p.AIViolet
			}
			ui.Box(c).Width(5).Height(5).Radius(2.5).Background(dotCol)
			lbl := "MCP · " + a.cfg.MCPMode
			if a.mcpLabel != "" {
				lbl = a.mcpLabel + " · " + a.cfg.MCPMode
			}
			txt := ui.Text(c, lbl).FontSize(11).TextColor(txtCol)
			if mcpActive {
				txt.Bold()
			}
		})
		mcpBtn.ContextMenu(func(m *ui.Menu) {
			if m.Item("打开 MCP 网关控制台").Chosen() {
				a.showBottom = true
				a.bottomTab = bottomMCP
			}
			if m.Item("自动跟随 AI 跳转代码").Checked(a.cfg.FollowAgent).Chosen() {
				a.cfg.FollowAgent = !a.cfg.FollowAgent
				a.persistSettings()
			}
			m.Separator()
			if m.Item("复制 MCP 客户端配置 JSON").Chosen() {
				c.WriteClipboard(a.mcpClientConfigJSON())
				a.statusMsg = "已复制 MCP 配置 JSON"
			}
			if m.Item("MCP 安全与权限设置...").Chosen() {
				a.openSettings("mcp")
			}
		})
		if mcpBtn.Clicked() {
			a.showBottom = true
			a.bottomTab = bottomMCP
		}
	})
}

// shortcutHint returns the current formatted shortcut string for an action.
func (a *App) shortcutHint(id keymap.ActionID) string {
	for _, b := range a.bindings {
		if b.ID == id {
			return b.Stroke
		}
	}
	return ""
}

// gotoLineModal renders a compact Winc floating Go-to-Line:Col card (⌘L or click Ln/Col).
func (a *App) gotoLineModal(c *ui.Context, p theme.Palette) {
	if !a.gotoLineOpen {
		return
	}
	tab := a.currentTab()
	if tab == nil {
		a.gotoLineOpen = false
		return
	}
	wincFloatingCard(c, p, &a.gotoLineOpen, 340, func() {
		var submitted bool
		ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "跳转到行 / 列").FontSize(12).Bold().TextColor(p.Text).Grow(1)
				ui.Textf(c, "共 %d 行", tab.doc.Buffer.LineCount()).FontSize(10.5).TextColor(p.TextDim)
			})
			inp := ui.TextInput(c, &a.gotoLineInput).FillWidth().AutoFocus().Placeholder("例如 120 或 120:15")
			if inp.Submitted() {
				submitted = true
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Enter 跳转 · Esc 取消").FontSize(10.5).TextColor(p.TextDim).Grow(1)
				if wincPillBtn(c, p, "gtl-go", "跳转", true) {
					submitted = true
				}
			})
		})
		if submitted {
			raw := strings.TrimSpace(a.gotoLineInput)
			parts := strings.SplitN(raw, ":", 2)
			ln, err := strconv.Atoi(strings.TrimSpace(parts[0]))
			col := 1
			if len(parts) == 2 {
				if cNum, cErr := strconv.Atoi(strings.TrimSpace(parts[1])); cErr == nil && cNum > 0 {
					col = cNum
				}
			}
			if err == nil && ln > 0 {
				a.pushHistory()
				maxLn := max(1, tab.doc.Buffer.LineCount())
				if ln > maxLn {
					ln = maxLn
				}
				tab.editor.GoTo(editor.Pos{Line: ln - 1, Col: max(0, col-1)})
				a.gotoLineOpen = false
				a.statusMsg = fmt.Sprintf("已跳转到第 %d 行", ln)
			}
		}
	})
}
