package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/keymap"
	"gode/internal/theme"
)

var iconGitHistory = theme.IconSpec{
	SFName:   "clock.arrow.circlepath",
	Weight:   sfsymbols.Regular,
	Fallback: ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"><path d="M3 8a5 5 0 1 0 1.4-3.5L3 6"/><polyline points="3 2.8 3 6 6.2 6"/><polyline points="8 5.2 8 8.2 10.2 9.4"/></svg>`)),
}

func displayLanguageName(langID, relPath string) string {
	switch strings.ToLower(strings.TrimSpace(langID)) {
	case "go":
		return "Go"
	case "java":
		return "Java"
	case "typescript":
		return "TypeScript"
	case "typescriptreact":
		return "TSX"
	case "javascript":
		return "JavaScript"
	case "javascriptreact":
		return "JSX"
	case "python":
		return "Python"
	case "rust":
		return "Rust"
	case "kotlin":
		return "Kotlin"
	case "scala":
		return "Scala"
	case "cpp", "c++":
		return "C++"
	case "c":
		return "C"
	case "swift":
		return "Swift"
	case "zig":
		return "Zig"
	case "json", "jsonc":
		return "JSON"
	case "yaml", "yml":
		return "YAML"
	case "toml":
		return "TOML"
	case "markdown", "md":
		return "Markdown"
	case "sql":
		return "SQL"
	case "proto", "protobuf":
		return "Protobuf"
	case "html":
		return "HTML"
	case "css":
		return "CSS"
	case "scss":
		return "SCSS"
	case "shellscript", "sh", "bash", "zsh":
		return "Shell"
	case "xml":
		return "XML"
	case "dockerfile":
		return "Dockerfile"
	}
	ext := strings.ToLower(filepath.Ext(relPath))
	switch ext {
	case ".go":
		return "Go"
	case ".java":
		return "Java"
	case ".ts":
		return "TypeScript"
	case ".tsx":
		return "TSX"
	case ".js":
		return "JavaScript"
	case ".jsx":
		return "JSX"
	case ".py":
		return "Python"
	case ".rs":
		return "Rust"
	case ".md":
		return "Markdown"
	case ".json", ".jsonc":
		return "JSON"
	case ".yaml", ".yml":
		return "YAML"
	case ".toml":
		return "TOML"
	case ".sql":
		return "SQL"
	case ".sh", ".zsh", ".bash":
		return "Shell"
	default:
		if langID != "" && langID != "plaintext" {
			return strings.ToUpper(langID[:1]) + langID[1:]
		}
		return "Plain Text"
	}
}

// statusBarView renders Winc's 26px recessed status bar on FrameBg:
//   - Left: auto-folding clickable file breadcrumb + transient status pill
//   - Right: Worktree, Git Branch, Diagnostics, Cursor, EOL, Encoding, Tab Size,
//     Language, LSP (with loading.Arc spinner), MCP, and Quick Panel Icon Cluster
//     (Git Log / Terminal / Settings).
func (a *App) statusBarView(c *ui.Context, p theme.Palette, tab *editorTab) {
	errs, warns := a.eng.DiagnosticCounts()
	bps, _ := a.eng.ListBreakpoints(context.Background())
	dbg, _ := a.eng.DebugState(context.Background())

	ui.Row(c).Height(theme.StatusBarHeight).Padding(0, 10).Gap(6).AlignItems(ui.Center).Background(p.FrameBg).Children(func() {
		// Left: Compact auto-folding clickable file breadcrumb (root › dir › file.go)
		rootName := filepath.Base(a.eng.RootDir())
		if tab != nil && tab.doc.RelPath != "" {
			rawSegs := strings.Split(filepath.ToSlash(tab.doc.RelPath), "/")
			type crumbItem struct {
				label  string
				target string // "" for root, "__ellipsis__" for folded middle
				isFile bool
			}
			crumbs := make([]crumbItem, 0, len(rawSegs)+1)
			crumbs = append(crumbs, crumbItem{label: rootName, target: ""})
			accum := ""
			allItems := make([]crumbItem, 0, len(rawSegs))
			for i, seg := range rawSegs {
				if accum == "" {
					accum = seg
				} else {
					accum += "/" + seg
				}
				allItems = append(allItems, crumbItem{
					label:  seg,
					target: accum,
					isFile: i == len(rawSegs)-1,
				})
			}
			// Auto-fold deep paths (>4 segments) cleanly to match Winc's compact bottom bar.
			if len(allItems) > 4 {
				crumbs = append(crumbs, allItems[0], crumbItem{label: "…", target: "__ellipsis__"}, allItems[len(allItems)-2], allItems[len(allItems)-1])
			} else {
				crumbs = append(crumbs, allItems...)
			}

			ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(1).MinWidth(0).Clip().Children(func() {
				for i, item := range crumbs {
					it := item
					if i > 0 {
						ui.Text(c, "›").FontSize(10.5).TextColor(p.TextDim)
					}
					if it.target == "__ellipsis__" {
						ui.Text(c, "…").FontSize(11).TextColor(p.TextDim).Padding(0, 2).Tooltip(filepath.ToSlash(tab.doc.RelPath))
						continue
					}
					key := "crumb:root"
					if it.target != "" {
						key = "crumb:" + it.target
					}
					crumb := ui.Row(c.Key(key)).Height(20).Padding(0, 4).AlignItems(ui.Center).Radius(4).
						Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
					if crumb.Hovered() {
						crumb.Background(p.Hover)
					}
					crumb.Children(func() {
						col := p.TextMuted
						if it.isFile {
							col = p.Text
						}
						txt := ui.Text(c, it.label).FontSize(11).TextColor(col).SingleLine()
						if it.isFile {
							txt.Bold()
						}
					})
					if crumb.Clicked() {
						if it.target == "" {
							a.openProjectPicker()
						} else if it.isFile {
							a.showSidebar = true
							a.sidebarTab = 0
							a.revealFileInTree(tab.doc.RelPath)
						} else {
							a.showSidebar = true
							a.sidebarTab = 0
							a.expandAncestors(it.target + "/_")
							a.expandedDirs[it.target] = true
							a.treeSelectedDir = it.target
							a.statusMsg = a.tr("已定位目录: ", "Located folder: ") + it.target
						}
					}
				}
			})
		} else if rootName != "" {
			rootBtn := ui.Row(c.Key("crumb:root-only")).Height(20).Padding(0, 5).AlignItems(ui.Center).Radius(4).
				Cursor(ui.CursorPointer).Tooltip(a.eng.RootDir())
			if rootBtn.Hovered() {
				rootBtn.Background(p.Hover)
			}
			rootBtn.Children(func() {
				ui.Text(c, rootName).FontSize(11).TextColor(p.TextMuted)
			})
			if rootBtn.Clicked() {
				a.openProjectPicker()
			}
		}

		// Transient status message pill (dismissible on click)
		if strings.TrimSpace(a.statusMsg) != "" {
			msgPill := ui.Row(c.Key("sb-status-msg")).Height(19).Padding(0, 7).AlignItems(ui.Center).Radius(4).
				Background(p.Hover).Cursor(ui.CursorPointer).Tooltip(a.statusMsg)
			msgPill.Children(func() {
				ui.Text(c, a.statusMsg).FontSize(10.5).TextColor(p.TextMuted).MaxWidth(220).SingleLine().Ellipsis("…")
			})
			if msgPill.Clicked() {
				a.statusMsg = ""
			}
		}

		ui.Box(c).Grow(1)

		// Available Update Pill (visible when a newer GitHub Release is detected or ready to relaunch)
		if a.updateNeedsRelaunch || a.updateResult.HasUpdate {
			updBtn := ui.Row(c.Key("sb-update")).Height(20).Padding(0, 7).Gap(4).AlignItems(ui.Center).Radius(4).
				Background(p.AccentFill.Alpha(0.18)).Cursor(ui.CursorPointer).
				Tooltip(a.tr("发现新版本，点击查看更新详情", "Update available — click for details"))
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

		// Worktree chip (shown when repo has multiple Git worktrees, matching Winc `主工作树 ⌄`)
		if a.cfg.ModuleEnabled("git") && a.gitStatus.IsRepo && len(a.gitWorktrees) > 1 {
			curRoot := filepath.Clean(a.eng.RootDir())
			wtLabel := a.tr("主工作树", "Main Worktree")
			for _, wt := range a.gitWorktrees {
				if filepath.Clean(wt.Path) == curRoot {
					if !wt.Main {
						if wt.Name != "" {
							wtLabel = wt.Name
						} else {
							wtLabel = filepath.Base(wt.Path)
						}
					}
					break
				}
			}
			wtBtn := ui.Row(c.Key("sb-worktree")).Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("切换 Git 工作树（右键快速切换）", "Switch Git Worktree (right-click for list)"))
			if wtBtn.Hovered() {
				wtBtn.Background(p.Hover)
			}
			wtBtn.Children(func() {
				theme.DrawIcon(c, theme.IconFolder, 11, p.TextMuted)
				ui.Text(c, wtLabel).FontSize(11).TextColor(p.TextMuted).MaxWidth(120).SingleLine().Ellipsis("…")
				theme.DrawIcon(c, theme.IconChevD, 8.5, p.TextDim)
			})
			wtBtn.ContextMenu(func(m *ui.Menu) {
				for _, wt := range a.gitWorktrees {
					w := wt
					name := w.Name
					if w.Main {
						name = a.tr("主工作树", "Main Worktree")
					} else if name == "" {
						name = filepath.Base(w.Path)
					}
					if w.Branch != "" {
						name += " (" + w.Branch + ")"
					}
					isCur := filepath.Clean(w.Path) == curRoot
					if m.Item(name).Checked(isCur).Chosen() && !isCur {
						a.switchWorkspace(w.Path)
					}
				}
				m.Separator()
				if m.Item(a.tr("新建工作树...", "New Worktree...")).Chosen() {
					a.openNewBranchForm(true)
				}
			})
			if wtBtn.Clicked() {
				a.openBranchPickerModal()
			}
		}

		// Git Branch chip (branch name + ahead/behind + conflicts, click opens Branch Picker)
		if a.cfg.ModuleEnabled("git") && a.gitStatus.IsRepo && a.gitStatus.Branch != "" {
			brBtn := ui.Row(c.Key("sb-branch")).Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("切换 Git 分支 / 拉取 / 推送", "Switch Git Branch / Pull / Push"))
			if brBtn.Hovered() {
				brBtn.Background(p.Hover)
			}
			brBtn.Children(func() {
				theme.DrawIcon(c, theme.IconGit, 11, p.TextMuted)
				ui.Text(c, a.gitStatus.Branch).FontSize(11).TextColor(p.TextMuted).MaxWidth(170).SingleLine().Ellipsis("…")
				if a.gitStatus.Ahead > 0 {
					ui.Textf(c, "↑%d", a.gitStatus.Ahead).FontSize(10.5).TextColor(p.GitAdd)
				}
				if a.gitStatus.Behind > 0 {
					ui.Textf(c, "↓%d", a.gitStatus.Behind).FontSize(10.5).TextColor(p.Accent)
				}
				if len(a.gitStatus.Conflicts) > 0 {
					ui.Textf(c, "(!%d)", len(a.gitStatus.Conflicts)).FontSize(10.5).Bold().TextColor(p.Error)
				}
				theme.DrawIcon(c, theme.IconChevD, 8.5, p.TextDim)
			})
			brBtn.ContextMenu(func(m *ui.Menu) {
				if m.Item(a.tr("切换分支 / Worktree...", "Switch Branch / Worktree...")).Chosen() {
					a.openBranchPickerModal()
				}
				if m.Item(a.tr("新建分支...", "New Branch...")).Chosen() {
					a.openNewBranchForm(false)
				}
				m.Separator()
				if m.Item(a.tr("拉取远程 (Git Pull)", "Git Pull")).Chosen() {
					a.runGitOp("Git Pull", func(ctx context.Context) error { return a.gitRepo.Pull(ctx) })
				}
				if m.Item(a.tr("推送远程 (Git Push)", "Git Push")).Chosen() {
					a.runGitOp("Git Push", func(ctx context.Context) error { return a.gitRepo.Push(ctx) })
				}
				if m.Item(a.tr("获取更新 (Git Fetch)", "Git Fetch")).Chosen() {
					a.runGitOp("Git Fetch", func(ctx context.Context) error { return a.gitRepo.Fetch(ctx) })
				}
				m.Separator()
				if m.Item(a.tr("打开全宽 Git Log 提交历史", "Open Git Log History")).Chosen() {
					a.openGitLogPanel()
				}
				if m.Item(a.tr("复制当前分支名", "Copy Branch Name")).Chosen() {
					c.WriteClipboard(a.gitStatus.Branch)
					a.statusMsg = a.tr("已复制 ", "Copied ") + a.gitStatus.Branch
				}
			})
			if brBtn.Clicked() {
				a.openBranchPickerModal()
			}
		}

		// Diagnostics chip (error/warning counts, click opens Problems panel)
		probBtn := ui.Row(c.Key("sb-prob")).Height(20).Padding(0, 5).Gap(5).AlignItems(ui.Center).
			Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
			Tooltip(a.tr("查看编译错误与警告 (Problems)", "View Diagnostics (Problems)"))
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

		// Compact Delve Debug chip (shown when active or breakpoints exist)
		if a.cfg.ModuleEnabled("debug") && (len(bps) > 0 || (dbg != nil && (dbg.State == "paused" || dbg.State == "running"))) {
			bpBtn := ui.Row(c.Key("sb-dbg")).Height(20).Padding(0, 6).Gap(5).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("打开 Delve 调试器面板", "Open Delve Debugger Panel"))
			if bpBtn.Hovered() {
				bpBtn.Background(p.Hover)
			}
			bpBtn.Children(func() {
				dotCol := p.TextDim
				txtCol := p.TextMuted
				label := fmt.Sprintf("dlv · %d BP", len(bps))
				if dbg != nil && (dbg.State == "paused" || dbg.State == "running") {
					if dbg.State == "paused" {
						dotCol = p.Warning
						txtCol = p.Text
						if dbg.CurrentRelPath != "" {
							label = fmt.Sprintf("dlv: %s:%d", filepath.Base(dbg.CurrentRelPath), dbg.CurrentLine)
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
		}

		// Active Editor Chips: Cursor Position, EOL Toggle, Encoding, Tab Size, Language
		if tab != nil {
			pos := tab.editor.CursorPos()
			sels := tab.editor.Selections()
			var selSuffix string
			if len(sels) > 1 {
				selSuffix = fmt.Sprintf(a.tr(" · %d 光标", " · %d cursors"), len(sels))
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

			// Cursor Row/Col chip (click opens Go to Line ⌘L)
			lnBtn := ui.Row(c.Key("sb-goto-line")).Height(20).Padding(0, 5).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("跳转到指定行/列 (⌘L)", "Go to Line/Column (⌘L)"))
			if a.gotoLineOpen {
				lnBtn.Background(p.CurrentFile)
			} else if lnBtn.Hovered() {
				lnBtn.Background(p.Hover)
			}
			lnBtn.Children(func() {
				ui.Textf(c, a.tr("行 %d, 列 %d%s", "Ln %d, Col %d%s"), pos.Line+1, pos.Col+1, selSuffix).
					FontSize(11).TextColor(p.TextMuted)
			})
			if lnBtn.Clicked() {
				a.gotoLineOpen = true
				a.gotoLineInput = fmt.Sprintf("%d", pos.Line+1)
			}

			// EOL Toggle chip (LF <-> CRLF via Buffer.SetLineEnding)
			eolStr := tab.doc.Buffer.LineEnding()
			eolLabel := "LF"
			if eolStr == "\r\n" || (eolStr == "" && strings.Contains(tab.doc.Buffer.String(), "\r\n")) {
				eolLabel = "CRLF"
			}
			eolBtn := ui.Row(c.Key("sb-eol")).Height(20).Padding(0, 5).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("点击切换换行符 (LF / CRLF)", "Click to toggle line ending (LF / CRLF)"))
			if eolBtn.Hovered() {
				eolBtn.Background(p.Hover)
			}
			eolBtn.Children(func() {
				ui.Text(c, eolLabel).FontSize(11).TextColor(p.TextMuted)
			})
			if eolBtn.Clicked() {
				nextEnding := "\r\n"
				nextLbl := "CRLF"
				if eolLabel == "CRLF" {
					nextEnding = "\n"
					nextLbl = "LF"
				}
				tab.doc.Buffer.SetLineEnding(nextEnding)
				a.statusMsg = a.tr("已切换换行符为 ", "Line ending switched to ") + nextLbl
				a.notifyToast(a.tr("换行符已切换", "Line Ending Updated"), fmt.Sprintf("%s → %s", filepath.Base(tab.doc.RelPath), nextLbl), "info")
			}

			// Encoding chip (UTF-8)
			encBtn := ui.Row(c.Key("sb-enc")).Height(20).Padding(0, 4).AlignItems(ui.Center).
				Radius(4).Tooltip(a.tr("文件字符编码：UTF-8", "File encoding: UTF-8"))
			if encBtn.Hovered() {
				encBtn.Background(p.Hover)
			}
			encBtn.Children(func() {
				ui.Text(c, "UTF-8").FontSize(11).TextColor(p.TextMuted)
			})

			// Tab Size chip (click cycles 2/4/8; right-click toggles Spaces/Tabs or opens Editor settings)
			tabSz := a.cfg.TabSize
			if tabSz <= 0 {
				tabSz = 4
			}
			tabLbl := fmt.Sprintf(a.tr("制表符: %d", "Tabs: %d"), tabSz)
			if a.cfg.InsertSpaces {
				tabLbl = fmt.Sprintf(a.tr("空格: %d", "Spaces: %d"), tabSz)
			}
			tabBtn := ui.Row(c.Key("sb-tabsize")).Height(20).Padding(0, 5).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("点击循环切换缩进宽度 (2/4/8)，右键切换空格/制表符", "Click to cycle tab size (2/4/8), right-click for options"))
			if tabBtn.Hovered() {
				tabBtn.Background(p.Hover)
			}
			tabBtn.Children(func() {
				ui.Text(c, tabLbl).FontSize(11).TextColor(p.TextMuted)
			})
			tabBtn.ContextMenu(func(m *ui.Menu) {
				if m.Item(a.tr("使用空格缩进", "Indent Using Spaces")).Checked(a.cfg.InsertSpaces).Chosen() {
					a.cfg.InsertSpaces = !a.cfg.InsertSpaces
					a.persistSettings()
				}
				m.Separator()
				for _, sz := range []int{2, 4, 8} {
					v := sz
					if m.Item(fmt.Sprintf(a.tr("缩进宽度: %d", "Tab Size: %d"), v)).Checked(tabSz == v).Chosen() {
						a.cfg.TabSize = v
						a.persistSettings()
					}
				}
				m.Separator()
				if m.Item(a.tr("打开编辑器设置...", "Open Editor Settings...")).Chosen() {
					a.openSettings("editor")
				}
			})
			if tabBtn.Clicked() {
				switch tabSz {
				case 2:
					a.cfg.TabSize = 4
				case 4:
					a.cfg.TabSize = 8
				default:
					a.cfg.TabSize = 2
				}
				a.persistSettings()
			}

			// Language badge
			langLbl := displayLanguageName(tab.doc.LanguageID, tab.doc.RelPath)
			langBtn := ui.Row(c.Key("sb-lang")).Height(20).Padding(0, 5).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("当前文件语言模式（点击管理语言服务器）", "Active language mode (click for LSP settings)"))
			if langBtn.Hovered() {
				langBtn.Background(p.Hover)
			}
			langBtn.Children(func() {
				ui.Text(c, langLbl).FontSize(11).TextColor(p.TextMuted)
			})
			if langBtn.Clicked() {
				a.openSettings("lsp")
			}
		}

		// LSP Status chip (shows loading.Arc spinner when starting/indexing, green dot when ready)
		if a.cfg.ModuleEnabled("lsp") {
			lspName := "LSP"
			lspStat := a.eng.LSPStatus()
			if tab != nil && tab.doc != nil {
				if n, st := a.eng.LSPStatusForLanguage(tab.doc.LanguageID); n != "" {
					lspName = n
					lspStat = st
				}
			} else if n, st := a.eng.LSPStatusForLanguage("go"); n != "" {
				lspName = n
				lspStat = st
			}
			lspBusy := strings.Contains(lspStat, "start") || strings.Contains(lspStat, "index")
			lspDot := p.TextDim
			if strings.Contains(lspStat, "ready") || strings.Contains(lspStat, "connected") {
				lspDot = p.Success
			} else if lspBusy {
				lspDot = p.Warning
			} else if strings.Contains(lspStat, "err") || strings.Contains(lspStat, "fail") || strings.Contains(lspStat, "unavailable") || strings.Contains(lspStat, "not installed") {
				lspDot = p.Error
			}
			lspBtn := ui.Row(c.Key("sb-lsp")).Height(20).Padding(0, 5).Gap(5).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(fmt.Sprintf("%s: %s", lspName, lspStat))
			if lspBtn.Hovered() {
				lspBtn.Background(p.Hover)
			}
			lspBtn.Children(func() {
				if lspBusy {
					wincSpinner(c, 10, p.Accent)
				} else {
					ui.Box(c).Width(5).Height(5).Radius(2.5).Background(lspDot)
				}
				ui.Textf(c, "%s · %s", lspName, lspStat).FontSize(11).TextColor(p.TextMuted).MaxWidth(150).SingleLine().Ellipsis("…")
			})
			if lspBtn.Clicked() {
				a.openSettings("lsp")
			}
		}

		// Passenger MCP Mode chip
		if a.cfg.ModuleEnabled("mcp") {
			mcpActive := a.eng.CurrentAgentTool() != "" || a.eng.PendingPermission() != nil
			mcpBtn := ui.Row(c.Key("sb-mcp")).Height(20).Padding(0, 6).Gap(5).AlignItems(ui.Center).
				Radius(4).Cursor(ui.CursorPointer).Transition(theme.HoverTransition()).
				Tooltip(a.tr("打开 Passenger MCP 网关控制台（右键配置）", "Open Passenger MCP Gateway (right-click for options)"))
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
				if a.mcpLabel != "" && a.mcpLabel != "MCP" && a.mcpLabel != "MCP: ready" {
					lbl = a.mcpLabel + " · " + a.cfg.MCPMode
				}
				txt := ui.Text(c, lbl).FontSize(11).TextColor(txtCol)
				if mcpActive {
					txt.Bold()
				}
			})
			mcpBtn.ContextMenu(func(m *ui.Menu) {
				if m.Item(a.tr("打开 MCP 网关控制台", "Open MCP Console")).Chosen() {
					a.showBottom = true
					a.bottomTab = bottomMCP
				}
				if m.Item(a.tr("自动跟随 AI 跳转代码", "Follow Agent Focus")).Checked(a.cfg.FollowAgent).Chosen() {
					a.cfg.FollowAgent = !a.cfg.FollowAgent
					a.persistSettings()
				}
				m.Separator()
				if m.Item(a.tr("复制 MCP 客户端配置 JSON", "Copy MCP Client JSON")).Chosen() {
					c.WriteClipboard(a.mcpClientConfigJSON())
					a.statusMsg = a.tr("已复制 MCP 配置 JSON", "Copied MCP config JSON")
				}
				if m.Item(a.tr("MCP 安全与权限设置...", "MCP Permission Settings...")).Chosen() {
					a.openSettings("mcp")
				}
			})
			if mcpBtn.Clicked() {
				a.showBottom = true
				a.bottomTab = bottomMCP
			}
		}

		// Winc Rightmost Quick Panel Icon Cluster: Git Log (🕒) / Terminal (>_) / Settings (⚙)
		ui.Box(c).Width(1).Height(12).Background(p.Border)
		ui.Row(c.Key("sb-quick-cluster")).Gap(2).AlignItems(ui.Center).Children(func() {
			if a.cfg.ModuleEnabled("git") {
				if wincIconBtn(c, p, "sb-btn-gitlog", iconGitHistory, 20, a.showGitLog, false, a.tr("切换全宽 Git 提交历史 (Git Log)", "Toggle Full-Width Git Log")) {
					a.toggleGitLogPanel()
				}
			}
			if a.cfg.ModuleEnabled("terminal") {
				termOpen := a.showBottom && a.bottomTab == bottomTerminal
				if wincIconBtn(c, p, "sb-btn-term", theme.IconTerm, 20, termOpen, false, a.tr("切换内置终端面板", "Toggle Embedded Terminal")) {
					if termOpen {
						a.showBottom = false
					} else {
						a.openTerminalPanel()
					}
				}
			}
			if wincIconBtn(c, p, "sb-btn-settings", theme.IconGear, 20, a.settingsOpen, false, a.tr("打开设置与主题 (⌘,)", "Open Settings & Themes (⌘,)")) {
				a.openSettings("appearance")
			}
		})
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
				ui.Text(c, a.tr("跳转到行 / 列", "Go to Line / Column")).FontSize(12).Bold().TextColor(p.Text).Grow(1)
				ui.Textf(c, a.tr("共 %d 行", "%d lines"), tab.doc.Buffer.LineCount()).FontSize(10.5).TextColor(p.TextDim)
			})
			inp := ui.TextInput(c, &a.gotoLineInput).FillWidth().AutoFocus().Placeholder(a.tr("例如 120 或 120:15", "e.g. 120 or 120:15"))
			if inp.Submitted() {
				submitted = true
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, a.tr("Enter 跳转 · Esc 取消", "Enter to jump · Esc to cancel")).FontSize(10.5).TextColor(p.TextDim).Grow(1)
				if wincPillBtn(c, p, "gtl-go", a.tr("跳转", "Go"), true) {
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
				a.statusMsg = fmt.Sprintf(a.tr("已跳转到第 %d 行", "Jumped to line %d"), ln)
			}
		}
	})
}
