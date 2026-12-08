package ui

import (
	"context"
	"fmt"
	"hash/fnv"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/theme"
)

// ensureTabOutline keeps tab.outline synced with the current buffer version
// using instant pure-Go AST extraction (0ms for Go files).
func (a *App) welcomeEmptyView(c *ui.Context, p theme.Palette) {
	attached := make(map[string]bool)
	for _, r := range a.eng.WorkspaceRoots() {
		attached[filepath.Clean(r.Dir)] = true
	}
	var recents []string
	for _, dir := range a.cfg.RecentWorkspaces {
		clean := filepath.Clean(dir)
		if !config.IsUnsafeWorkspaceDir(clean) && !attached[clean] {
			recents = append(recents, clean)
		}
		if len(recents) >= 5 {
			break
		}
	}

	ui.Column(c).Grow(1).Center().Gap(16).Padding(24).Children(func() {
		ui.Column(c).Center().Gap(5).Children(func() {
			ui.Text(c, "Gode").FontSize(28).Bold().TextColor(p.Text)
			ui.Text(c, "原生多语言 IDE · Go / Java / TypeScript / Python / Rust · Passenger MCP").FontSize(12).TextColor(p.TextMuted)
		})

		openKey := keymap.DisplayStroke("⌘O")
		newWinKey := keymap.DisplayStroke("⇧⌘N")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if wincPillBtn(c, p, "empty-open-dir", "打开文件夹... "+openKey, true) {
				a.pickFolderAndSwitch()
			}
			if wincPillBtn(c, p, "empty-new-win", "新窗口打开项目 "+newWinKey, false) {
				a.pickFolderAndOpenNewWindow()
			}
			if len(a.files) > 0 {
				if wincPillBtn(c, p, "empty-quick", "快速打开 "+keymap.DisplayStroke("⌘P"), false) {
					a.openQuickOpen()
				}
			}
			if wincPillBtn(c, p, "empty-cmd", "命令面板 "+a.shortcutHint(keymap.ActionCommandPalette), false) {
				a.openCommandPalette()
			}
		})

		if len(recents) > 0 {
			ui.Column(c).Width(420).Radius(theme.RadiusBar).Background(p.GroupBg).
				BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
				ui.Row(c).Height(30).Padding(0, 12).AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Text(c, "最近项目").FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
					ui.Text(c, "点击切换 · ↗ 新窗口并行开发").FontSize(10).TextColor(p.TextDim)
				})
				ui.Column(c).Padding(4).Gap(1).Children(func() {
					for _, dir := range recents {
						target := dir
						name := filepath.Base(target)
						row := ui.Row(c.Key("wel-rec:"+target)).Height(32).Padding(0, 8).Gap(8).
							AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
							Transition(theme.HoverTransition())
						hovered := row.Hovered()
						if hovered {
							row.Background(p.Hover)
						}
						var openNew bool
						row.Children(func() {
							theme.DrawIcon(c, theme.IconFolder, 13, p.Accent)
							ui.Text(c, name).FontSize(12).Bold().TextColor(p.Text).SingleLine()
							ui.Text(c, target).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if hovered {
								if wincIconBtn(c, p, "wel-nw:"+target, theme.IconOpenExternal, 20, false, false, "在新窗口中打开") {
									openNew = true
									a.openWorkspaceInNewWindow(target)
								}
							}
						})
						if row.Clicked() && !openNew {
							a.switchWorkspace(target)
						}
					}
				})
			})
		} else {
			ui.Text(c, fmt.Sprintf("提示：按 %s 选择任意本地项目目录；按 %s 可开启多个独立窗口同时开发多个项目", openKey, newWinKey)).
				FontSize(11).TextColor(p.TextDim)
		}
	})
}

func (a *App) ensureTabOutline(tab *editorTab) []engine.SymbolEntry {
	if tab == nil {
		return nil
	}
	ver := tab.doc.Buffer.Version()
	if tab.outlineLoaded && tab.outlineVersion == ver {
		return tab.outline
	}
	tab.outline = a.eng.DocumentOutline(context.Background(), tab.doc.AbsPath)
	tab.outlineVersion = ver
	tab.outlineLoaded = true
	return tab.outline
}

// editorIslandCard renders Winc's primary floating Editor Island Card.
func (a *App) editorIslandCard(c *ui.Context, p theme.Palette, tab *editorTab) {
	ui.Column(c).Fill().Background(p.CardBg).Radius(theme.RadiusIsland).
		BorderWidth(1).BorderColor(p.Border).Clip().Children(func() {
		a.editorTopBarView(c, p, tab)
		if dt := a.activeDiffTab(); dt != nil {
			a.diffTabView(c, p, dt)
		} else if tab == nil {
			a.welcomeEmptyView(c, p)
		} else if a.page == 0 {
			if isMediaPreviewFile(tab.doc.AbsPath) {
				a.mediaPreviewPane(c, p, tab)
			} else if isMarkdownFile(tab.doc.AbsPath) {
				ms := a.mediaState()
				mdText := tab.doc.Buffer.String()
				ui.Row(c).Height(34).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
					Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Text(c, filepath.Base(tab.doc.RelPath)).FontSize(12.5).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Row(c).Height(19).Padding(0, 6).Shrink(0).Center().Radius(4).Background(p.Accent.Alpha(0.14)).Children(func() {
						ui.Text(c, "Markdown").FontSize(10).Bold().TextColor(p.Accent).SingleLine()
					})
					ui.Textf(c, a.tr("%d 行", "%d lines"), tab.doc.Buffer.LineCount()).
						FontSize(11).TextColor(p.TextDim).FontFeatures("tnum").SingleLine()
					ui.Box(c).Grow(1)
					if a.mdPreviewMode != 0 {
						if wincPillBtn(c, p, "md-toc-toggle", a.tr("目录", "Outline"), ms.mdTOCOpen) {
							ms.mdTOCOpen = !ms.mdTOCOpen
						}
						widthLbl := a.tr("居中", "Centered")
						if !a.cfg.MarkdownMaxWidth {
							widthLbl = a.tr("全宽", "Full Width")
						}
						if wincPillBtn(c, p, "md-width-toggle", widthLbl, false) {
							a.cfg.MarkdownMaxWidth = !a.cfg.MarkdownMaxWidth
							a.persistSettings()
						}
					}
					if wincPillBtn(c, p, "md-prev", a.tr("预览", "Preview"), a.mdPreviewMode == 1) {
						a.mdPreviewMode = 1
					}
					if wincPillBtn(c, p, "md-split", a.tr("分栏", "Split"), a.mdPreviewMode == 2) {
						a.mdPreviewMode = 2
					}
					if wincPillBtn(c, p, "md-src", a.tr("源码", "Source"), a.mdPreviewMode == 0) {
						a.mdPreviewMode = 0
					}
				})
				switch a.mdPreviewMode {
				case 1:
					a.markdownPreviewScroll(c, p, mdText)
				case 2:
					ui.Split(c, &a.splitWidth, func() {
						ui.Column(c).Fill().MinHeight(0).Clip().Children(func() { a.editorPane(c, p, tab) })
					}, func() {
						ui.Column(c).Fill().MinHeight(0).Clip().BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
							a.markdownPreviewScroll(c, p, mdText)
						})
					}).Grow(1).MinHeight(0).FillWidth()
				default:
					a.editorPane(c, p, tab)
				}
			} else if a.splitOpen && a.splitEditor != nil && a.splitAbs != "" {
				ui.Split(c, &a.splitWidth, func() {
					ui.Column(c).Fill().Children(func() {
						a.editorPane(c, p, tab)
					})
				}, func() {
					a.splitEditorPane(c, p)
				}).Grow(1).FillWidth()
			} else {
				a.editorPane(c, p, tab)
			}
		} else {
			a.diffPane(c, p, tab)
		}
		if len(a.navChoices) > 0 {
			a.navChoicesPane(c, p)
		}
	})
}

// stickyScrollView renders Winc's Sticky Scroll header rows (view/editor/sticky.rs):
// pins up to 2 enclosing func/type/interface declarations above the code editor
// with click-to-jump navigation and a subtle floating drop shadow edge.
func (a *App) stickyScrollView(c *ui.Context, p theme.Palette, tab *editorTab, curLine1 int) {
	if !a.cfg.StickyScroll || curLine1 <= 1 {
		return
	}
	syms := a.ensureTabOutline(tab)
	if len(syms) == 0 {
		return
	}
	var enclosing []engine.SymbolEntry
	for _, s := range syms {
		if s.StartLine < curLine1 && s.EndLine >= curLine1 {
			enclosing = append(enclosing, s)
		}
	}
	if len(enclosing) == 0 {
		return
	}
	if len(enclosing) > 2 {
		enclosing = enclosing[len(enclosing)-2:]
	}

	ui.Column(c).FillWidth().ZIndex(2).Children(func() {
		ui.Column(c).FillWidth().Background(p.CardBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			for _, sym := range enclosing {
				s := sym
				row := ui.Row(c.Key(fmt.Sprintf("sticky:%d", s.StartLine))).Height(22).Padding(0, 12, 0, 0).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ui.Row(c).Width(48).Padding(0, 10, 0, 0).Justify(ui.End).Children(func() {
						ui.Textf(c, "%d", s.StartLine).FontSize(11).TextColor(p.Gutter).FontFeatures("tnum")
					})
					ui.Text(c, strings.TrimSpace(s.Signature)).FontSize(a.cfg.FontSize - 0.5).TextColor(p.SynFunc).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(c, s.Tag).FontSize(9.5).Bold().TextColor(symbolTagColor(s.Kind, p))
				})
				if row.Clicked() {
					a.pushHistory()
					tab.editor.GoTo(editor.Pos{Line: s.StartLine - 1, Col: 0})
				}
			}
		})
		// Soft subtle gradient edge so Sticky Scroll visually floats over scrolling code.
		shadowA := float32(0.20)
		if !p.Dark {
			shadowA = 0.065
		}
		ui.Box(c).FillWidth().Height(4).Margin(0, 0, -4, 0).
			LinearGradient(ui.LinearGradient{
				From:  ui.RGBA(0, 0, 0, shadowA),
				To:    ui.Transparent,
				Angle: 180,
			})
	})
}

// applyEditorSettings wires all user preferences + .editorconfig rules into a MyGo editor.State.
func (a *App) applyEditorSettings(st *editor.State, p theme.Palette, absPath string) {
	if st == nil {
		return
	}
	st.SoftWrap = a.cfg.SoftWrap
	st.Theme = p.BuildEditorTheme()

	ligaFeat := "liga=0,calt=0"
	if a.cfg.Ligatures {
		ligaFeat = "liga,calt"
	}
	st.Font = ui.Font{
		Family:   a.cfg.FontFamily,
		Size:     a.cfg.FontSize,
		Features: ligaFeat,
		Thicken:  a.cfg.FontThicken,
	}

	switch a.cfg.LineNumbers {
	case "relative":
		st.LineNumbers = editor.LineNumbersRelative
	case "off":
		st.LineNumbers = editor.LineNumbersOff
	default:
		st.LineNumbers = editor.LineNumbersOn
	}

	switch a.cfg.CursorShape {
	case "block":
		st.CursorShape = editor.CursorBlock
	case "underline":
		st.CursorShape = editor.CursorUnderline
	default:
		st.CursorShape = editor.CursorBar
	}

	switch a.cfg.Whitespace {
	case "all":
		st.Whitespace = editor.WhitespaceAll
	case "selection":
		st.Whitespace = editor.WhitespaceSelection
	default:
		st.Whitespace = editor.WhitespaceNone
	}

	tabSize := a.cfg.TabSize
	if tabSize <= 0 {
		tabSize = 4
	}
	insertSpaces := a.cfg.InsertSpaces
	if a.eng != nil && absPath != "" {
		ec := a.eng.EditorConfigFor(absPath)
		tabSize = ec.EffectiveTabSize(tabSize)
		insertSpaces = ec.EffectiveInsertSpaces(insertSpaces)
	}
	st.TabSize = tabSize
	if insertSpaces {
		st.Indent = editor.IndentSpaces
	} else {
		st.Indent = editor.IndentTabs
	}
	st.Bindings = a.editorBindings()
}

var editorDirectCommands = map[keymap.ActionID]editor.Command{
	keymap.ActionDeleteLine:         editor.DeleteLine,
	keymap.ActionToggleLineComment:  editor.ToggleComment,
	keymap.ActionToggleBlockComment: editor.ToggleBlockComment,
	keymap.ActionExtendSelection:    editor.SelectLarger,
	keymap.ActionShrinkSelection:    editor.SelectSmaller,
	keymap.ActionMoveLineUp:         editor.MoveLinesUp,
	keymap.ActionMoveLineDown:       editor.MoveLinesDown,
	keymap.ActionMoveStatementUp:    editor.MoveLinesUp,
	keymap.ActionMoveStatementDown:  editor.MoveLinesDown,
	keymap.ActionStartNewLine:       editor.NewlineBelow,
	keymap.ActionStartNewLineBefore: editor.NewlineAbove,
	keymap.ActionJoinLines:          editor.JoinLines,
	keymap.ActionMoveToBracket:      editor.MoveToBracket,
	keymap.ActionCodeCompletion:     editor.ShowCompletions,
	keymap.ActionQuickDoc:           editor.ShowHover,
	keymap.ActionCollapseAll:        editor.FoldAll,
	keymap.ActionExpandAll:          editor.UnfoldAll,
}

func (a *App) editorBindings() []editor.Binding {
	sig := a.cfg.KeymapPreset
	for _, b := range a.bindings {
		sig += "|" + string(b.ID) + ":" + b.Stroke
	}
	if a.editorBindingsSig == sig && len(a.cachedEditorBindings) > 0 {
		return a.cachedEditorBindings
	}

	out := make([]editor.Binding, 0, len(a.bindings)+20)
	seen := make(map[struct {
		m ui.Modifiers
		k ui.Key
	}]bool, len(a.bindings)+20)
	add := func(mods ui.Modifiers, key ui.Key, cmd editor.Command) {
		sk := struct {
			m ui.Modifiers
			k ui.Key
		}{mods, key}
		if seen[sk] {
			return
		}
		seen[sk] = true
		out = append(out, editor.Binding{Mods: mods, Key: key, Command: cmd})
	}

	// 1. Bind every configured keymap action: direct editor.Command for pure editing actions,
	// or editor.NoCommand for app-level actions so MyGo's default Zed editor bindings never
	// intercept IDEA / Winc / VS Code shortcuts (e.g. ⌘K, ⌘L, ⌘E, ⌥⌘L, ⌘F8, ⌘D, ⌘⌫, ⌥↑/↓).
	for _, b := range a.bindings {
		mods, key, ok := keymap.ParseStroke(b.Stroke)
		if !ok {
			continue
		}
		if cmd, isDirect := editorDirectCommands[b.ID]; isDirect {
			add(mods, key, cmd)
		} else {
			add(mods, key, editor.NoCommand)
		}
	}

	// 2. Preserve global IDE shortcuts & secondary IDEA aliases from Zed default hijacking.
	isIdea := a.cfg.KeymapPreset == "" || a.cfg.KeymapPreset == "idea"
	if isIdea {
		add(ui.Cmd, ui.KeyBracketLeft, editor.NoCommand)  // Back alias (⌘[)
		add(ui.Cmd, ui.KeyBracketRight, editor.NoCommand) // Forward alias (⌘])
		add(ui.Cmd, ui.Key2, editor.NoCommand)            // Bookmarks (⌘2)
	}
	add(ui.Cmd, ui.KeyP, editor.NoCommand)          // Quick Open
	add(ui.Cmd, ui.KeyO, editor.NoCommand)          // Open Folder
	add(ui.Cmd, ui.KeyE, editor.NoCommand)          // Recent Files
	add(ui.Cmd|ui.Shift, ui.KeyE, editor.NoCommand) // Recent Locations
	add(ui.Cmd|ui.Alt, ui.KeyF, editor.NoCommand)   // Replace Bar fallback
	add(ui.Cmd|ui.Shift, ui.KeyP, editor.NoCommand) // Command Palette
	add(ui.Cmd|ui.Shift, ui.KeyA, editor.NoCommand) // Find Action
	add(ui.Cmd|ui.Shift, ui.KeyR, editor.NoCommand) // Replace in Files
	add(ui.Cmd, ui.KeyMinus, editor.NoCommand)      // Fold current block
	add(ui.Cmd, ui.KeyEqual, editor.NoCommand)      // Unfold current block
	// Multi-cursor Select Next / Select All Occurrences: ⌃G / ⌃⌘G on macOS (unless VS Code's
	// GoToLine took ⌃G), Alt+J / Ctrl+Alt+Shift+J on Linux/Windows.
	nextStroke, allStroke := keymap.OccurrenceSelectionStrokes()
	if mods, key, ok := keymap.ParseStroke(nextStroke); ok {
		add(mods, key, editor.SelectNext)
	}
	if mods, key, ok := keymap.ParseStroke(allStroke); ok {
		add(mods, key, editor.SelectAllMatches)
	}

	a.editorBindingsSig = sig
	a.cachedEditorBindings = out
	return out
}

func (a *App) binaryFilePlaceholder(c *ui.Context, p theme.Palette, tab *editorTab) {
	ui.Column(c).Grow(1).FillWidth().Center().Gap(12).Padding(28).Children(func() {
		ui.Column(c).Width(380).Padding(20, 22).Gap(10).Center().Radius(theme.RadiusBar).
			Background(p.GroupBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
			theme.DrawIcon(c, theme.IconFile, 26, p.TextMuted)
			ui.Text(c, filepath.Base(tab.doc.RelPath)).FontSize(14).Bold().TextColor(p.Text)
			ui.Textf(c, "%s · %s", a.tr("二进制文件", "Binary file"), humanFileSize(tab.doc.SizeBytes)).
				FontSize(12).TextColor(p.Accent).FontFeatures("tnum")
			ui.Text(c, a.tr("该文件包含二进制内容，已跳过文本编辑器渲染以避免损坏文件。", "This file contains binary data and is not displayed in the text editor.")).
				FontSize(11.5).TextColor(p.TextMuted).TextAlign(ui.Center)
			ui.Row(c).Gap(8).Margin(4, 0, 0, 0).Center().Children(func() {
				if wincPillBtn(c, p, "bin-open-ext", a.tr("外部打开", "Open Externally"), true) {
					openFileExternally(tab.doc.AbsPath)
				}
				if wincPillBtn(c, p, "bin-reveal", a.tr("在访达中显示", "Reveal in Finder"), false) {
					revealInOSFileManager(tab.doc.AbsPath)
				}
			})
		})
	})
}

func (a *App) largeFileBanner(c *ui.Context, p theme.Palette, tab *editorTab) {
	ui.Row(c.Key("large-file-banner")).Height(26).FillWidth().Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.Warning.Alpha(0.12)).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.28)).Children(func() {
		theme.DrawIcon(c, theme.IconAlert, 12.5, p.Warning)
		ui.Textf(c, "%s (%s) · %s",
			a.tr("大文件 (>2MB)", "Large file (>2MB)"),
			humanFileSize(tab.doc.SizeBytes),
			a.tr("已自动关闭 LSP 以保持流畅", "LSP disabled automatically for smooth performance"),
		).FontSize(11).TextColor(p.Warning).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
	})
}

func (a *App) editorPane(c *ui.Context, p theme.Palette, tab *editorTab) {
	if tab.doc.BinaryFile {
		a.binaryFilePlaceholder(c, p, tab)
		return
	}

	st := tab.editor
	a.applyEditorSettings(st, p, tab.doc.AbsPath)

	edDiags := a.eng.EditorDiagnostics(tab.doc)
	st.SetDiagnostics(tab.doc.Buffer.Version(), edDiags)

	// Render shared breakpoints using Delve's signature red circle; AI-placed breakpoints
	// additionally receive a crisp violet AI corner badge in renderAIBreakpointBadges.
	bps := a.eng.BreakpointsForFile(tab.doc.AbsPath)
	marks := make([]editor.GutterMark, 0, len(bps)+1)
	for _, bp := range bps {
		marks = append(marks, editor.GutterMark{Line: bp.Line - 1, Color: p.Error})
	}
	for _, bmLn := range a.bookmarksForFile(tab.doc.AbsPath) {
		marks = append(marks, editor.GutterMark{Line: bmLn - 1, Color: p.Accent})
	}

	var bgs []editor.LineBackground
	var dbgInlay *editor.Inlay
	if dbg, _ := a.eng.DebugState(context.Background()); dbg != nil && dbg.State == "paused" &&
		dbg.CurrentPath == tab.doc.AbsPath && dbg.CurrentLine > 0 {
		line0 := dbg.CurrentLine - 1
		marks = append(marks, editor.GutterMark{Line: line0, Color: p.Warning})
		bgs = append(bgs, editor.LineBackground{
			First: line0,
			Last:  line0,
			Color: p.Warning.Alpha(0.18),
		})
		if a.cfg.InlineDebugVars && len(dbg.Variables) > 0 {
			var parts []string
			limit := len(dbg.Variables)
			if limit > 4 {
				limit = 4
			}
			for i := 0; i < limit; i++ {
				v := dbg.Variables[i]
				val := v.Value
				if len(val) > 28 {
					val = val[:28] + "…"
				}
				parts = append(parts, fmt.Sprintf("%s = %s", v.Name, val))
			}
			lineEnd := tab.doc.Buffer.Offset(editor.Pos{Line: line0, Col: 1 << 20})
			dbgInlay = &editor.Inlay{
				Offset:   lineEnd,
				Text:     "   " + strings.Join(parts, ", "),
				Trailing: true,
				Ellipsis: "…",
			}
		}
	}
	// Subtle lavender line highlights for unreviewed AI-edited lines
	for _, span := range a.eng.AgentEditedLineRanges(tab.doc.AbsPath) {
		bgs = append(bgs, editor.LineBackground{
			First: span[0],
			Last:  span[1],
			Color: p.AIViolet.Alpha(0.11),
		})
	}
	// Go test -coverprofile line coverage shading when toggled on
	if a.testShowCovOverlay {
		if rep := a.eng.LastTestReport(); rep != nil && len(rep.Coverage) > 0 {
			relSlash := filepath.ToSlash(tab.doc.RelPath)
			for fKey, lineMap := range rep.Coverage {
				if fKey == relSlash || strings.HasSuffix(filepath.ToSlash(fKey), "/"+relSlash) {
					for ln, cov := range lineMap {
						if ln <= 0 {
							continue
						}
						col := p.Error.Alpha(0.10)
						if cov {
							col = p.GitAdd.Alpha(0.10)
						}
						bgs = append(bgs, editor.LineBackground{First: ln - 1, Last: ln - 1, Color: col})
					}
					break
				}
			}
		}
	}
	st.GutterMarks = marks
	st.LineBackgrounds = bgs

	pos := st.CursorPos()
	if tab.doc.LargeFile {
		a.largeFileBanner(c, p, tab)
	}
	// Passenger AI-Native Edit Review Banner when an MCP Agent modified this file!
	if a.eng.IsAgentEdited(tab.doc.AbsPath) {
		a.aiEditReviewBanner(c, p, tab)
	}
	a.stickyScrollView(c, p, tab, pos.Line+1)

	// Keep code uninterrupted (GoLand renders green ▶ run buttons in the gutter, not above lines!)
	tab.editor.SetBlocks(nil)

	// Asynchronous LSP Inlay Hints (parameter names & inferred types) when enabled
	a.refreshLSPInlayHints(tab)

	// Inline Inlays: LSP parameter/type hints + paused Delve local values + Error Lens + InlineBlame
	var inlays []editor.Inlay
	if a.cfg.InlayHints && len(tab.lspInlays) > 0 {
		inlays = append(inlays, tab.lspInlays...)
	}
	occupiedEndOffsets := make(map[int]bool)
	if dbgInlay != nil {
		inlays = append(inlays, *dbgInlay)
		occupiedEndOffsets[dbgInlay.Offset] = true
	}
	// Inline Error Lens: render highest-severity diagnostic message at the end of affected lines!
	if a.cfg.ErrorLens && len(edDiags) > 0 {
		bestByLine := make(map[int]editor.Diagnostic)
		for _, d := range edDiags {
			if d.Severity != editor.SeverityError && d.Severity != editor.SeverityWarning {
				continue
			}
			ln := tab.doc.Buffer.Pos(d.Start).Line
			prev, exists := bestByLine[ln]
			if !exists || d.Severity < prev.Severity {
				bestByLine[ln] = d
			}
		}
		for ln, d := range bestByLine {
			bgCol := p.Warning.Alpha(0.06)
			prefix := "   △ "
			if d.Severity == editor.SeverityError {
				bgCol = p.Error.Alpha(0.08)
				prefix = "   ⊗ "
			}
			bgs = append(bgs, editor.LineBackground{First: ln, Last: ln, Color: bgCol})
			lineEnd := tab.doc.Buffer.Offset(editor.Pos{Line: ln, Col: 1 << 20})
			if !occupiedEndOffsets[lineEnd] {
				msg := strings.TrimSpace(strings.SplitN(d.Message, "\n", 2)[0])
				inlays = append(inlays, editor.Inlay{
					Offset:   lineEnd,
					Text:     prefix + msg,
					Trailing: true,
					Ellipsis: "…",
				})
				occupiedEndOffsets[lineEnd] = true
			}
		}
		st.LineBackgrounds = bgs
	}

	var blames []git.BlameLine
	if (a.cfg.InlineBlame || a.cfg.GutterBlame) && a.gitStatus.IsRepo {
		_, rel := a.gitRepoPathFor(tab.doc.AbsPath)
		blames = a.ensureBlameForFile(rel)
	}

	// Inline end-of-line blame is strictly controlled by a.cfg.InlineBlame (never conflated with GutterBlame).
	if a.cfg.InlineBlame && len(blames) > 0 {
		curLn := pos.Line + 1
		for i := range blames {
			if blames[i].Line == curLn {
				bl := blames[i]
				lineEnd := tab.doc.Buffer.Offset(editor.Pos{Line: pos.Line, Col: 1 << 20})
				if !occupiedEndOffsets[lineEnd] {
					txt := fmt.Sprintf("   %s, %s · %s", bl.Author, bl.TimeAgo, bl.Summary)
					inlays = append(inlays, editor.Inlay{
						Offset:   lineEnd,
						Text:     txt,
						Trailing: true,
						Ellipsis: "…",
					})
				}
				break
			}
		}
	}
	if a.fim.active && !a.hasActiveFIMGhost(tab) {
		a.fim.active = false
		a.fim.text = ""
	}
	if fimInlay := a.activeFIMGhostInlay(tab); fimInlay != nil {
		inlays = append(inlays, *fimInlay)
	}
	st.SetInlays(inlays)

	// Signature Help bar when editing inside a Go function call (...)
	a.signatureHelpBar(c, p, tab)

	tab.compSeenThisTick = false
	showGutterBlame := a.cfg.GutterBlame && a.gitStatus.IsRepo && len(blames) > 0
	showMinimap := a.cfg.Minimap && tab.doc.Buffer.LineCount() <= 15000

	ui.Row(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// Independent Gutter Blame annotation strip (strictly controlled by a.cfg.GutterBlame).
		if showGutterBlame {
			a.editorGutterBlameView(c, p, tab, st, blames)
		}
		ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			// Intercept Tab / Esc BEFORE editor.View when an opt-in AI FIM ghost suggestion is visible.
			if a.hasActiveFIMGhost(tab) && !tab.compOpen && !a.inlineAI.open && st.Focused() {
				if c.Shortcut(0, ui.KeyTab) {
					a.acceptFIMGhostCompletion(tab)
				} else if c.Shortcut(0, ui.KeyEscape) {
					a.clearFIMGhost()
				}
			}
			edEl := editor.View(c.Key(tab.doc.AbsPath), st).Fill()
			if a.pendingFocusEditorAbs == tab.doc.AbsPath {
				edEl.Focus(ui.FocusOptions{PreventScroll: true})
				a.pendingFocusEditorAbs = ""
				a.suppressAutoFocusAbs = ""
			} else if a.suppressAutoFocusAbs != tab.doc.AbsPath {
				edEl.AutoFocus()
			}
			a.renderGoLandGutterRunnersForState(c, p, tab, st, "main")
			a.renderAIBreakpointBadges(c, p, tab, st, bps, "main")
			if a.eng.IsAgentEdited(tab.doc.AbsPath) {
				a.renderInlineAIHunkControls(c, p, tab, st, "main")
			}
			if a.gutterRunMenuOpen && a.gutterRunTarget.AbsPath == tab.doc.AbsPath && a.gutterRunTarget.PaneID == "main" {
				a.renderGutterRunPopup(c, p)
			}
			if a.findBarOpen {
				a.editorFindBar(c, p, tab)
			}
			if a.inlineAI.open && a.inlineAI.absPath == tab.doc.AbsPath {
				a.inlineAIEditBar(c, p, tab)
			}
			if a.hasActiveFIMGhost(tab) {
				a.fimGhostHintPill(c, p, tab)
			}
		})
		// GPU Syntax-Colored Interactive Minimap (72px docked right strip)
		if showMinimap {
			a.editorMinimapView(c, p, tab, st, edDiags)
		}
	})

	if ver := tab.doc.Buffer.Version(); ver != tab.lastVersion {
		tab.lastVersion = ver
		if a.provisionalAbs == tab.doc.AbsPath {
			a.provisionalAbs = ""
		}
		if a.fim.active {
			a.clearFIMGhost()
		}
		a.scheduleLSPSync(tab.doc)
		a.scheduleAIFIM(tab)
		// If completion popup just closed due to an edit, resolve & apply auto-import edits!
		if tab.compOpen && !tab.compSeenThisTick && tab.compSelLabel != "" {
			lbl, det := tab.compSelLabel, tab.compSelDetail
			tab.compOpen = false
			tab.compSelLabel = ""
			tab.compSelDetail = ""
			docRef := tab.doc
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				if applied, _ := a.eng.ApplyCompletionAutoImport(ctx, docRef, lbl, det); applied && a.win != nil {
					a.win.Update(func() {
						a.statusMsg = "已自动导入补全依赖包"
					})
				}
			}()
		}
		a.refreshSignatureHelp(tab)
	} else if !tab.compSeenThisTick && tab.compOpen {
		tab.compOpen = false
	}

	pos = st.CursorPos()
	a.eng.SetActiveCursor(tab.doc.AbsPath, pos.Line+1, pos.Col+1)
}

// editorGutterBlameView renders a dedicated left-docked Git Blame annotation column
// aligned pixel-for-pixel with visible editor lines (independent of InlineBlame).
func (a *App) editorGutterBlameView(c *ui.Context, p theme.Palette, tab *editorTab, st *editor.State, blames []git.BlameLine) {
	byLine := make(map[int]git.BlameLine, len(blames))
	for _, bl := range blames {
		byLine[bl.Line] = bl
	}
	visFirst, visLast := st.VisibleLines()
	lineCount := tab.doc.Buffer.LineCount()
	if visLast >= lineCount {
		visLast = lineCount - 1
	}
	if visFirst < 0 {
		visFirst = 0
	}
	viewH := float32(st.ViewportHeight())
	curLine0 := st.CursorPos().Line

	ui.Box(c.Key("ed-gblame:"+tab.doc.AbsPath)).Width(128).FillHeight().Shrink(0).
		Background(p.GroupBg).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Clip().Children(func() {
		prevSHA := ""
		for ln := visFirst; ln <= visLast; ln++ {
			bl, ok := byLine[ln+1]
			if !ok {
				prevSHA = ""
				continue
			}
			off := tab.doc.Buffer.Offset(editor.Pos{Line: ln, Col: 0})
			rect, hasRect := st.Rect(off)
			if !hasRect {
				continue
			}
			if viewH > 0 && (rect.Y+rect.H < 0 || rect.Y > viewH) {
				continue
			}
			sameGroup := bl.SHA != "" && bl.SHA == prevSHA
			prevSHA = bl.SHA

			ageCol := p.Accent
			if bl.AgeBucket == 1 {
				ageCol = p.GitAdd
			} else if bl.AgeBucket == 2 {
				ageCol = p.TextDim
			}
			row := ui.Row(c.Key(fmt.Sprintf("gb:%d", ln))).Absolute().Left(0).Right(0).
				Top(rect.Y).Height(rect.H).Padding(0, 6, 0, 4).Gap(4).AlignItems(ui.Center).
				Cursor(ui.CursorPointer)
			if ln == curLine0 {
				row.Background(p.CurrentLine)
			} else if row.Hovered() {
				row.Background(p.Hover)
			}
			if bl.Summary != "" {
				row.Label(fmt.Sprintf("%s · %s (%s): %s", bl.SHA, bl.Author, bl.TimeAgo, bl.Summary))
			}
			row.Children(func() {
				barCol := ageCol
				if sameGroup {
					barCol = ageCol.Alpha(0.35)
				}
				ui.Box(c).Width(2).Height(max(float32(10), rect.H-4)).Background(barCol)
				if !sameGroup || ln == curLine0 {
					ui.Text(c, bl.Author).FontSize(10).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(c, bl.TimeAgo).FontSize(9.5).TextColor(p.TextDim).SingleLine()
				}
			})
			if row.Clicked() && bl.SHA != "" {
				a.gitSelectedSHA = bl.SHA
				a.showBottom = true
				a.bottomTab = bottomGitLog
				a.statusMsg = fmt.Sprintf("Blame %s · %s: %s", bl.SHA, bl.Author, bl.Summary)
			}
		}
	})
}

// --- GPU Syntax-Colored Interactive Minimap ---

type minimapSeg struct {
	startCol uint16
	endCol   uint16
	kind     editor.TokenKind
}

type minimapCacheEntry struct {
	version uint64
	lang    string
	lines   map[int][]minimapSeg
}

type minimapDiffCacheEntry struct {
	bufVer  uint64
	baseVer uint64
	changed map[int]byte // 'A' added, 'M' modified
}

var (
	minimapCacheMu  sync.Mutex
	minimapCacheMap = make(map[string]*minimapCacheEntry, 16)
	minimapDiffMap  = make(map[string]*minimapDiffCacheEntry, 16)
)

func minimapTokenizeLine(buf *editor.Buffer, absPath, langName string, tok editor.Tokenizer, ver uint64, ln int) []minimapSeg {
	minimapCacheMu.Lock()
	entry := minimapCacheMap[absPath]
	if entry == nil || entry.version != ver || entry.lang != langName {
		if len(minimapCacheMap) > 24 {
			clear(minimapCacheMap)
		}
		entry = &minimapCacheEntry{
			version: ver,
			lang:    langName,
			lines:   make(map[int][]minimapSeg, 256),
		}
		minimapCacheMap[absPath] = entry
	}
	if cached, ok := entry.lines[ln]; ok {
		minimapCacheMu.Unlock()
		return cached
	}
	minimapCacheMu.Unlock()

	raw := buf.Line(ln)
	if len(raw) > 160 {
		raw = raw[:160]
	}
	var segs []minimapSeg
	if strings.TrimSpace(raw) != "" {
		if tok != nil {
			toks, _ := tok.Tokenize(raw, 0, nil)
			col := 0
			prevByte := 0
			flushRun := func(chunk string, kind editor.TokenKind) {
				runStart := -1
				for i := 0; i < len(chunk); i++ {
					ch := chunk[i]
					if ch == '\t' {
						if runStart >= 0 {
							segs = append(segs, minimapSeg{startCol: uint16(runStart), endCol: uint16(col), kind: kind})
							runStart = -1
						}
						col += 4
						continue
					}
					if ch == ' ' || ch == '\r' {
						if runStart >= 0 {
							segs = append(segs, minimapSeg{startCol: uint16(runStart), endCol: uint16(col), kind: kind})
							runStart = -1
						}
						col++
						continue
					}
					if runStart < 0 {
						runStart = col
					}
					col++
				}
				if runStart >= 0 {
					segs = append(segs, minimapSeg{startCol: uint16(runStart), endCol: uint16(col), kind: kind})
				}
			}
			for _, tk := range toks {
				end := tk.End
				if end <= prevByte {
					continue
				}
				if end > len(raw) {
					end = len(raw)
				}
				flushRun(raw[prevByte:end], tk.Kind)
				prevByte = end
			}
			if prevByte < len(raw) {
				flushRun(raw[prevByte:], editor.TokenText)
			}
		} else {
			col := 0
			runStart := -1
			for i := 0; i < len(raw); i++ {
				ch := raw[i]
				if ch == '\t' {
					if runStart >= 0 {
						segs = append(segs, minimapSeg{startCol: uint16(runStart), endCol: uint16(col), kind: editor.TokenText})
						runStart = -1
					}
					col += 4
				} else if ch == ' ' || ch == '\r' {
					if runStart >= 0 {
						segs = append(segs, minimapSeg{startCol: uint16(runStart), endCol: uint16(col), kind: editor.TokenText})
						runStart = -1
					}
					col++
				} else {
					if runStart < 0 {
						runStart = col
					}
					col++
				}
			}
			if runStart >= 0 {
				segs = append(segs, minimapSeg{startCol: uint16(runStart), endCol: uint16(col), kind: editor.TokenText})
			}
		}
	}

	minimapCacheMu.Lock()
	if cur := minimapCacheMap[absPath]; cur != nil && cur.version == ver && cur.lang == langName {
		cur.lines[ln] = segs
	}
	minimapCacheMu.Unlock()
	return segs
}

func hashTrimmedLine(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.TrimSpace(s)))
	return h.Sum64()
}

func minimapChangedLines(absPath string, buf, base *editor.Buffer) map[int]byte {
	if buf == nil || base == nil {
		return nil
	}
	bufVer := buf.Version()
	baseVer := base.Version()

	minimapCacheMu.Lock()
	if cur := minimapDiffMap[absPath]; cur != nil && cur.bufVer == bufVer && cur.baseVer == baseVer {
		res := cur.changed
		minimapCacheMu.Unlock()
		return res
	}
	minimapCacheMu.Unlock()

	nCur := buf.LineCount()
	nBase := base.LineCount()
	if nCur > 15000 || nBase > 15000 {
		return nil
	}
	baseCounts := make(map[uint64]int, nBase)
	for i := 0; i < nBase; i++ {
		baseCounts[hashTrimmedLine(base.Line(i))]++
	}
	changed := make(map[int]byte)
	sameLen := nCur == nBase
	for i := 0; i < nCur; i++ {
		h := hashTrimmedLine(buf.Line(i))
		if cnt := baseCounts[h]; cnt > 0 {
			baseCounts[h] = cnt - 1
			continue
		}
		if sameLen && i < nBase {
			changed[i] = 'M'
		} else {
			changed[i] = 'A'
		}
	}

	minimapCacheMu.Lock()
	if len(minimapDiffMap) > 24 {
		clear(minimapDiffMap)
	}
	minimapDiffMap[absPath] = &minimapDiffCacheEntry{
		bufVer:  bufVer,
		baseVer: baseVer,
		changed: changed,
	}
	minimapCacheMu.Unlock()
	return changed
}

func (a *App) editorMinimapView(c *ui.Context, p theme.Palette, tab *editorTab, st *editor.State, diags []editor.Diagnostic) {
	buf := tab.doc.Buffer
	totalLines := buf.LineCount()
	if totalLines <= 0 || totalLines > 15000 {
		return
	}

	const mmWidth float32 = 96
	const pitch float32 = 3.0
	const barH float32 = 2.0

	mm := ui.Box(c.Key("ed-minimap:"+tab.doc.AbsPath)).Width(mmWidth).FillHeight().Shrink(0).
		Background(p.CardBg).BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Cursor(ui.CursorPointer)

	bounds := mm.Bounds()
	availH := bounds.H
	if availH <= 0 {
		availH = float32(st.ViewportHeight())
	}
	if availH <= 0 {
		availH = 600
	}

	visFirst, visLast := st.VisibleLines()
	if visLast < visFirst {
		visLast = visFirst
	}
	visSpan := max(1, visLast-visFirst+1)
	contentFullH := float32(totalLines) * pitch
	proportional := contentFullH > availH

	lineToY := func(ln int) float32 {
		if proportional {
			return (float32(ln) / float32(totalLines)) * availH
		}
		return float32(ln) * pitch
	}
	yToLine := func(py float32) int {
		if py < 0 {
			py = 0
		}
		if bounds.H > 0 && py > bounds.H {
			py = bounds.H
		}
		var ln int
		if proportional && bounds.H > 0 {
			ln = int((py / bounds.H) * float32(totalLines))
		} else {
			ln = int(py / pitch)
		}
		if ln < 0 {
			ln = 0
		}
		if ln >= totalLines {
			ln = totalLines - 1
		}
		return ln
	}

	// Interactive click & drag-to-scrub inside Code Navigation Map!
	pressed := mm.Pressed()
	dragging := mm.Dragging()
	_, _, dragged := mm.Dragged()
	clicked := mm.Clicked()
	hovered := mm.Hovered()
	a.minimapDragging = pressed || dragging || dragged

	var hoverLine = -1
	var hoverY float32
	if (hovered || a.minimapDragging) && bounds.H > 0 {
		if _, py, ok := mm.PointerPosition(); ok {
			hoverLine = yToLine(py)
			hoverY = py
		}
	}

	if (clicked || pressed || dragging || dragged) && bounds.H > 0 {
		_, py, _ := mm.PointerPosition()
		targetLine := yToLine(py)
		scrollTarget := targetLine - visSpan/2
		if scrollTarget < 0 {
			scrollTarget = 0
		}
		if maxScroll := max(0, totalLines-visSpan); scrollTarget > maxScroll {
			scrollTarget = maxScroll
		}
		st.ScrollTo(scrollTarget)
	}

	// Context menu for quick actions on the Code Navigation Map
	mm.ContextMenu(func(m *ui.Menu) {
		if m.Item(a.tr("跳转到符号大纲", "Go to Symbol")).Trailing(a.shortcutHint(keymap.ActionFileStructure)).Chosen() {
			a.symbolPickerOpen = true
			a.symbolPickerQuery = ""
			a.symbolPickerIdx = 0
		}
		if m.Item(a.tr("在侧边栏展开大纲", "Show Outline in Sidebar")).Chosen() {
			a.showSidebar = true
			a.sidebarTab = 0
			a.outlineOpen = true
		}
		m.Separator()
		if m.Item(a.tr("隐藏代码导航地图", "Hide Code Navigation Map")).Chosen() {
			a.cfg.Minimap = false
			a.persistSettings()
		}
	})

	// Build pure value draw lists (zero Element/Context capture inside Draw!).
	type drawSeg struct {
		x   float32
		w   float32
		col ui.Color
	}
	type drawRow struct {
		y    float32
		segs []drawSeg
	}
	type drawTick struct {
		y   float32
		col ui.Color
	}
	type symbolLandmark struct {
		name  string
		line0 int
		y     float32
		col   ui.Color
	}

	langName, tok := tokenizerForPath(tab.doc.RelPath)
	ver := buf.Version()
	maxRows := min(int(availH/pitch), 420)
	if maxRows < 1 {
		maxRows = 1
	}

	var rows []drawRow
	if !proportional {
		rows = make([]drawRow, 0, totalLines)
		for ln := 0; ln < totalLines; ln++ {
			segs := minimapTokenizeLine(buf, tab.doc.AbsPath, langName, tok, ver, ln)
			if len(segs) == 0 {
				continue
			}
			ds := make([]drawSeg, 0, len(segs))
			for _, s := range segs {
				x := 7 + float32(s.startCol)*0.76
				if x >= mmWidth-8 {
					break
				}
				w := max(float32(1.5), float32(s.endCol-s.startCol)*0.76)
				if x+w > mmWidth-8 {
					w = mmWidth - 8 - x
				}
				col, _, _ := tokenColorForKind(s.kind, p)
				ds = append(ds, drawSeg{x: x, w: w, col: col.Alpha(0.50)})
			}
			if len(ds) > 0 {
				rows = append(rows, drawRow{y: float32(ln) * pitch, segs: ds})
			}
		}
	} else {
		rows = make([]drawRow, 0, maxRows)
		for rIdx := 0; rIdx < maxRows; rIdx++ {
			ln := int((float32(rIdx) / float32(maxRows)) * float32(totalLines))
			if ln >= totalLines {
				ln = totalLines - 1
			}
			segs := minimapTokenizeLine(buf, tab.doc.AbsPath, langName, tok, ver, ln)
			if len(segs) == 0 {
				continue
			}
			ds := make([]drawSeg, 0, len(segs))
			for _, s := range segs {
				x := 7 + float32(s.startCol)*0.76
				if x >= mmWidth-8 {
					break
				}
				w := max(float32(1.5), float32(s.endCol-s.startCol)*0.76)
				if x+w > mmWidth-8 {
					w = mmWidth - 8 - x
				}
				col, _, _ := tokenColorForKind(s.kind, p)
				ds = append(ds, drawSeg{x: x, w: w, col: col.Alpha(0.50)})
			}
			if len(ds) > 0 {
				rows = append(rows, drawRow{y: float32(rIdx) * pitch, segs: ds})
			}
		}
	}

	// Symbol landmarks (func, method, struct, interface, type, class, Markdown headings)
	syms := a.ensureTabOutline(tab)
	var landmarks []symbolLandmark
	var lastLandmarkY float32 = -100
	for _, s := range syms {
		if s.StartLine <= 0 || s.StartLine > totalLines {
			continue
		}
		switch s.Kind {
		case "fn", "mt", "st", "if", "ty", "type", "iface", "struct", "method", "class", "heading":
		default:
			continue
		}
		y := lineToY(s.StartLine - 1)
		if y < lastLandmarkY+14 {
			if len(syms) <= 12 && lastLandmarkY+14 <= availH-14 {
				y = lastLandmarkY + 14
			} else {
				continue
			}
		}
		if y > availH-14 {
			continue
		}
		lbl := strings.TrimSpace(s.Name)
		if dot := strings.LastIndex(lbl, "."); dot >= 0 && dot+1 < len(lbl) {
			lbl = lbl[dot+1:]
		}
		if len(lbl) > 13 {
			lbl = lbl[:12] + "…"
		}
		landmarks = append(landmarks, symbolLandmark{
			name:  lbl,
			line0: s.StartLine - 1,
			y:     y,
			col:   symbolTagColor(s.Kind, p),
		})
		lastLandmarkY = y
		if len(landmarks) >= 28 {
			break
		}
	}

	// Find enclosing symbol for the hovered line HUD pill (e.g. "L73 · Draft")
	hoverLabel := ""
	if hoverLine >= 0 {
		hoverLine1 := hoverLine + 1
		hoverSym := ""
		for _, s := range syms {
			if s.StartLine <= hoverLine1 && (s.EndLine >= hoverLine1 || s.EndLine == 0) {
				hoverSym = s.Name
			}
		}
		if hoverSym != "" {
			if dot := strings.LastIndex(hoverSym, "."); dot >= 0 && dot+1 < len(hoverSym) {
				hoverSym = hoverSym[dot+1:]
			}
			if len(hoverSym) > 14 {
				hoverSym = hoverSym[:13] + "…"
			}
			hoverLabel = fmt.Sprintf("L%d · %s", hoverLine1, hoverSym)
		} else {
			hoverLabel = fmt.Sprintf("L%d", hoverLine1)
		}
	}

	// Git-changed line ticks along left edge of map
	var gitTicks []drawTick
	if chMap := minimapChangedLines(tab.doc.AbsPath, buf, st.DiffBase); len(chMap) > 0 {
		seenBucket := make(map[int]bool, min(len(chMap), 200))
		for ln, kind := range chMap {
			y := lineToY(ln)
			bkt := int(y / 3)
			if seenBucket[bkt] {
				continue
			}
			seenBucket[bkt] = true
			col := p.GitAdd
			if kind == 'M' {
				col = p.GitMod
			}
			gitTicks = append(gitTicks, drawTick{y: y, col: col.Alpha(0.85)})
		}
	}

	// Breakpoint & Bookmark ticks along left/inner edge
	var bpTicks []drawTick
	for _, bp := range a.eng.BreakpointsForFile(tab.doc.AbsPath) {
		if bp.Line <= 0 || bp.Line > totalLines {
			continue
		}
		col := p.Error
		if bp.Source == "ai" {
			col = p.AIViolet
		}
		bpTicks = append(bpTicks, drawTick{y: lineToY(bp.Line - 1), col: col})
	}
	var bmTicks []drawTick
	for _, bmLn := range a.bookmarksForFile(tab.doc.AbsPath) {
		if bmLn <= 0 || bmLn > totalLines {
			continue
		}
		bmTicks = append(bmTicks, drawTick{y: lineToY(bmLn - 1), col: p.Accent})
	}

	// Active debug paused line marker
	var pausedY float32 = -1
	if dbg, _ := a.eng.DebugState(context.Background()); dbg != nil && dbg.State == "paused" &&
		dbg.CurrentPath == tab.doc.AbsPath && dbg.CurrentLine > 0 && dbg.CurrentLine <= totalLines {
		pausedY = lineToY(dbg.CurrentLine - 1)
	}

	// Diagnostic error/warning ticks along right edge of map
	var diagTicks []drawTick
	for _, d := range diags {
		if d.Severity != editor.SeverityError && d.Severity != editor.SeverityWarning {
			continue
		}
		ln := buf.Pos(d.Start).Line
		col := p.Warning
		if d.Severity == editor.SeverityError {
			col = p.Error
		}
		diagTicks = append(diagTicks, drawTick{y: lineToY(ln), col: col})
	}

	sliderY0 := lineToY(visFirst)
	sliderY1 := lineToY(min(totalLines, visLast+1))
	sliderH := max(float32(18), sliderY1-sliderY0)
	cursorY := lineToY(st.CursorPos().Line)
	sliderAlpha := float32(0.14)
	if hovered || a.minimapDragging {
		sliderAlpha = 0.22
	}
	sliderFill := p.Accent.Alpha(sliderAlpha)
	sliderBorder := p.Accent.Alpha(0.32)
	cursorCol := p.Accent.Alpha(0.65)
	hoverBarCol := p.Text.Alpha(0.28)
	pausedCol := p.Warning.Alpha(0.75)

	mm.Children(func() {
		canvas := ui.Box(c.Key("mm-canvas")).Fill()
		canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
			if r.H <= 0 || r.W <= 0 {
				return
			}
			// 1. Translucent viewport slider box
			sy := r.Y + sliderY0
			sh := sliderH
			if sy+sh > r.Y+r.H {
				sy = max(r.Y, r.Y+r.H-sh)
			}
			sliderRect := ui.Rect{X: r.X + 1, Y: sy, W: r.W - 2, H: sh}
			pt.Fill(sliderRect, sliderFill, 3)
			pt.Stroke(sliderRect, sliderBorder, 3, 1)

			// 2. Syntax-colored micro-bars
			for _, row := range rows {
				ry := r.Y + row.y
				if ry+barH > r.Y+r.H {
					break
				}
				for _, s := range row.segs {
					pt.Fill(ui.Rect{X: r.X + s.x, Y: ry, W: s.w, H: barH}, s.col, 0.5)
				}
			}

			// 3. Subtle landmark divider tick for top-level symbols
			for _, lm := range landmarks {
				ly := r.Y + lm.y
				if ly >= r.Y && ly <= r.Y+r.H-2 {
					pt.Fill(ui.Rect{X: r.X + 5, Y: ly, W: 2, H: 8}, lm.col.Alpha(0.75), 1)
				}
			}

			// 4. Paused debug execution bar
			if pausedY >= 0 {
				py := r.Y + pausedY
				if py >= r.Y && py <= r.Y+r.H-2 {
					pt.Fill(ui.Rect{X: r.X + 2, Y: py, W: r.W - 4, H: 2.5}, pausedCol, 1)
				}
			}

			// 5. Active cursor line indicator
			cy := r.Y + cursorY
			if cy >= r.Y && cy <= r.Y+r.H-2 {
				pt.Fill(ui.Rect{X: r.X + 3, Y: cy, W: r.W - 6, H: 1.5}, cursorCol, 0.5)
			}

			// 6. Hover guide line
			if hoverLine >= 0 && hoverY >= 0 && hoverY <= r.H {
				pt.Fill(ui.Rect{X: r.X + 2, Y: r.Y + hoverY, W: r.W - 4, H: 1}, hoverBarCol, 0)
			}

			// 7. Git-changed line ticks (left edge)
			for _, gt := range gitTicks {
				gy := r.Y + gt.y
				if gy >= r.Y && gy <= r.Y+r.H-2 {
					pt.Fill(ui.Rect{X: r.X + 1, Y: gy, W: 2, H: 3}, gt.col, 0.5)
				}
			}

			// 8. Breakpoint dots & Bookmark ticks
			for _, bp := range bpTicks {
				by := r.Y + bp.y
				if by >= r.Y && by <= r.Y+r.H-4 {
					pt.Fill(ui.Rect{X: r.X + 3, Y: by - 1, W: 4, H: 4}, bp.col, 2)
				}
			}
			for _, bm := range bmTicks {
				by := r.Y + bm.y
				if by >= r.Y && by <= r.Y+r.H-3 {
					pt.Fill(ui.Rect{X: r.X + 3, Y: by, W: 3, H: 3}, bm.col, 1)
				}
			}

			// 9. Diagnostic ticks (right edge)
			for _, dt := range diagTicks {
				dy := r.Y + dt.y
				if dy >= r.Y && dy <= r.Y+r.H-2 {
					pt.Fill(ui.Rect{X: r.X + r.W - 5, Y: dy, W: 4, H: 3}, dt.col, 1)
				}
			}
		})

		// Overlay crisp clickable symbol landmark micro-tags + hover line/symbol HUD pill!
		for _, lm := range landmarks {
			item := lm
			tag := ui.Row(c.Key(fmt.Sprintf("mm-sym:%d", item.line0))).
				Absolute().Left(8).Top(max(float32(1), item.y-1)).MaxWidth(mmWidth-14).Height(13).
				Padding(0, 3).AlignItems(ui.Center).Radius(2.5).
				Background(p.CardBg.Alpha(0.84)).Cursor(ui.CursorPointer)
			if tag.Hovered() {
				tag.Background(p.Selected)
			}
			tag.Children(func() {
				ui.Text(c, item.name).FontSize(8.5).Bold().TextColor(item.col.Alpha(0.92)).SingleLine().Ellipsis("…")
			})
			if tag.Clicked() {
				a.pushHistory()
				st.GoTo(editor.Pos{Line: item.line0, Col: 0})
			}
		}

		if hoverLabel != "" {
			pillTop := hoverY - 11
			if pillTop < 4 {
				pillTop = 4
			}
			if availH > 26 && pillTop > availH-24 {
				pillTop = availH - 24
			}
			ui.Row(c.Key("mm-hover-hud")).Absolute().Left(4).Right(4).Top(pillTop).Height(18).
				Padding(0, 5).Center().Radius(4).Background(p.PopupBg.Alpha(0.96)).
				BorderWidth(1).BorderColor(p.PopupBorder).Children(func() {
				ui.Text(c, hoverLabel).FontSize(9).Bold().TextColor(p.Text).SingleLine().Ellipsis("…")
			})
		}
	})
}

func humanFileSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func openFileExternally(absPath string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", absPath).Start()
	case "linux":
		_ = exec.Command("xdg-open", absPath).Start()
	case "windows":
		_ = exec.Command("cmd", "/c", "start", "", absPath).Start()
	}
}

func isPackageMainFile(tab *editorTab) bool {
	if tab == nil || tab.doc == nil || tab.doc.LanguageID != "go" {
		return false
	}
	n := min(tab.doc.Buffer.LineCount(), 40)
	for i := 0; i < n; i++ {
		line := strings.TrimSpace(tab.doc.Buffer.Line(i))
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "*") {
			continue
		}
		if strings.HasPrefix(line, "package ") {
			fields := strings.Fields(line)
			return len(fields) >= 2 && fields[1] == "main"
		}
		return false
	}
	return false
}

type gutterRunnable struct {
	Kind    string // "main", "test", "bench"
	Name    string
	Pkg     string
	Line0   int
	AbsPath string
	PaneID  string // "main" or "split"
	MenuX   float32
	MenuY   float32
}

// collectGutterRunnables extracts all GoLand-style runnable entry points
// (func main, func Test*, func Benchmark*, func Fuzz*, func Example*) from tab.
func (a *App) collectGutterRunnables(tab *editorTab) []gutterRunnable {
	if tab == nil || tab.doc == nil || !a.cfg.TestCodeLens || tab.doc.LanguageID != "go" {
		return nil
	}
	isTestFile := strings.HasSuffix(tab.doc.RelPath, "_test.go")
	isMainFile := !isTestFile && isPackageMainFile(tab)
	if !isTestFile && !isMainFile {
		return nil
	}
	syms := a.ensureTabOutline(tab)
	_, localRel := a.gitRepoPathFor(tab.doc.AbsPath)
	pkgDir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(localRel)))
	pkgPattern := "."
	if pkgDir != "." && pkgDir != "" {
		pkgPattern = "./" + pkgDir
	}

	var out []gutterRunnable
	for _, s := range syms {
		if s.Kind != "fn" {
			continue
		}
		var kind string
		switch {
		case isMainFile && s.Name == "main":
			kind = "main"
		case isTestFile && (strings.HasPrefix(s.Name, "Test") || strings.HasPrefix(s.Name, "Example") || strings.HasPrefix(s.Name, "Fuzz")):
			kind = "test"
		case isTestFile && strings.HasPrefix(s.Name, "Benchmark"):
			kind = "bench"
		default:
			continue
		}
		out = append(out, gutterRunnable{
			Kind:    kind,
			Name:    s.Name,
			Pkg:     pkgPattern,
			Line0:   max(0, s.StartLine-1),
			AbsPath: tab.doc.AbsPath,
		})
	}
	return out
}

// renderGoLandGutterRunnersForState draws GoLand's signature emerald-green ▶ play buttons
// right inside any editor pane gutter (primary or right split pane) beside `func main()`
// and every `func Test/Benchmark`, using MyGo's native State.TextX() and State.Rect(offset).
func (a *App) renderGoLandGutterRunnersForState(c *ui.Context, p theme.Palette, tab *editorTab, st *editor.State, paneID string) {
	items := a.collectGutterRunnables(tab)
	if len(items) == 0 || st == nil {
		return
	}
	textX := st.TextX()
	if textX <= 0 {
		return
	}
	viewH := float32(st.ViewportHeight())

	// Index last test run status so failed/passed tests tint their gutter ▶ icon like GoLand!
	testStatus := map[string]string{}
	if rep := a.eng.LastTestReport(); rep != nil {
		for _, tc := range rep.Cases {
			testStatus[tc.Name] = tc.Status
		}
	}

	const btnSize float32 = 16
	// Place cleanly in the right gutter slot between the line number/diff bar and `func`.
	btnLeft := max(float32(2), textX-btnSize-5)

	for _, item := range items {
		r := item
		r.PaneID = paneID
		off := tab.doc.Buffer.Offset(editor.Pos{Line: r.Line0, Col: 0})
		rect, ok := st.Rect(off)
		if !ok {
			continue
		}
		if viewH > 0 && (rect.Y+rect.H < 0 || rect.Y > viewH) {
			continue
		}
		btnTop := rect.Y + (rect.H-btnSize)/2

		icCol := ui.Hex("#59A869") // GoLand emerald run green
		if !p.Dark {
			icCol = ui.Hex("#369650")
		}
		if r.Kind == "test" {
			if testStatus[r.Name] == "fail" {
				icCol = p.Error
			}
		} else if r.Kind == "bench" {
			icCol = p.Warning
		}

		activeMenu := a.gutterRunMenuOpen && a.gutterRunTarget.AbsPath == r.AbsPath &&
			a.gutterRunTarget.Line0 == r.Line0 && a.gutterRunTarget.PaneID == paneID
		tip := fmt.Sprintf("Run / Debug '%s'", r.Name)
		btn := ui.Row(c.Key(fmt.Sprintf("gl-run:%s:%s:%d", paneID, r.Name, r.Line0))).
			Absolute().Left(btnLeft).Top(btnTop).Width(btnSize).Height(btnSize).
			Center().Radius(4).Cursor(ui.CursorPointer).KeepFocus().Label(tip)
		if activeMenu {
			btn.Background(p.CurrentFile)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			theme.DrawIcon(c, theme.IconPlay, 10, icCol)
		})
		if btn.Clicked() {
			if activeMenu {
				a.gutterRunMenuOpen = false
			} else {
				r.MenuX = textX - 2
				r.MenuY = rect.Y + rect.H + 3
				a.gutterRunTarget = r
				a.gutterRunMenuOpen = true
			}
		}
	}
}

// renderAIBreakpointBadges overlays a crisp violet AI corner badge onto the
// red Delve breakpoint gutter marker so AI-placed breakpoints are visually
// unmistakable from both user breakpoints and file-tree AI badges.
func (a *App) renderAIBreakpointBadges(c *ui.Context, p theme.Palette, tab *editorTab, st *editor.State, bps []engine.Breakpoint, paneID string) {
	if st == nil || len(bps) == 0 {
		return
	}
	viewH := float32(st.ViewportHeight())
	lineCount := tab.doc.Buffer.LineCount()
	for _, bp := range bps {
		if bp.Source != "ai" || bp.Line < 1 || bp.Line > lineCount {
			continue
		}
		off := tab.doc.Buffer.Offset(editor.Pos{Line: bp.Line - 1, Col: 0})
		rect, ok := st.Rect(off)
		if !ok {
			continue
		}
		if viewH > 0 && (rect.Y+rect.H < 0 || rect.Y > viewH) {
			continue
		}
		ui.Box(c.Key(fmt.Sprintf("ai-bp-badge:%s:%d", paneID, bp.Line))).
			Absolute().Left(11).Top(rect.Y + 2).Width(7).Height(7).Radius(3.5).
			Background(p.AIViolet).BorderWidth(1).BorderColor(p.CardBg).
			Tooltip(a.tr("AI 调试断点", "AI Breakpoint"))
	}
}

// renderInlineAIHunkControls draws floating per-hunk [✓ 接受] [✕ 撤销] pill bars
// aligned to each AI-edited hunk inside the editor viewport (Reviewer #4).
func (a *App) renderInlineAIHunkControls(c *ui.Context, p theme.Palette, tab *editorTab, st *editor.State, paneID string) {
	if st == nil || tab == nil || tab.doc == nil {
		return
	}
	hunks := a.eng.AgentFileHunks(tab.doc.AbsPath)
	if len(hunks) == 0 {
		return
	}
	viewH := float32(st.ViewportHeight())
	lineCount := tab.doc.Buffer.LineCount()

	for _, h := range hunks {
		hunk := h
		line0 := hunk.NewStart
		if line0 < 0 {
			line0 = 0
		}
		if line0 >= lineCount {
			line0 = max(0, lineCount-1)
		}
		off := tab.doc.Buffer.Offset(editor.Pos{Line: line0, Col: 0})
		rect, ok := st.Rect(off)
		if !ok {
			continue
		}
		if viewH > 0 && (rect.Y+rect.H < 0 || rect.Y > viewH) {
			continue
		}
		topY := rect.Y
		if topY < 2 {
			topY = 2
		}
		barKey := fmt.Sprintf("ai-hunk:%s:%d:%d", paneID, hunk.Index, line0)
		ui.Row(c.Key(barKey)).Absolute().Right(12).Top(topY).Height(20).Padding(0, 4).Gap(3).
			AlignItems(ui.Center).Radius(5).Background(p.PopupBg.Alpha(0.92)).
			BorderWidth(1).BorderColor(p.AIViolet.Alpha(0.38)).Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.16)).Children(func() {
			if hunk.NewCount > 0 {
				ui.Textf(c, "+%d", hunk.NewCount).FontSize(9.5).Bold().TextColor(p.GitAdd)
			}
			if hunk.OldCount > 0 {
				ui.Textf(c, "-%d", hunk.OldCount).FontSize(9.5).Bold().TextColor(p.GitDel)
			}
			acc := ui.Row(c.Key(barKey+":acc")).Height(16).Padding(0, 5).Center().Radius(3).
				Background(p.Success.Alpha(0.18)).Cursor(ui.CursorPointer)
			if acc.Hovered() {
				acc.Background(p.Success.Alpha(0.30))
			}
			acc.Children(func() {
				ui.Text(c, a.tr("✓ 接受", "✓ Accept")).FontSize(9.5).Bold().TextColor(p.Success).SingleLine()
			})
			if acc.Clicked() {
				if err := a.eng.AcceptAgentHunk(tab.doc.AbsPath, hunk.Index); err == nil {
					a.statusMsg = fmt.Sprintf(a.tr("已接受改动块 #%d", "Accepted hunk #%d"), hunk.Index+1)
					a.requestFilesRefresh()
				}
			}

			rej := ui.Row(c.Key(barKey+":rej")).Height(16).Padding(0, 5).Center().Radius(3).
				Background(p.Error.Alpha(0.14)).Cursor(ui.CursorPointer)
			if rej.Hovered() {
				rej.Background(p.Error.Alpha(0.26))
			}
			rej.Children(func() {
				ui.Text(c, a.tr("✕ 撤销", "✕ Reject")).FontSize(9.5).Bold().TextColor(p.Error).SingleLine()
			})
			if rej.Clicked() {
				if err := a.eng.RejectAgentHunk(tab.doc.AbsPath, hunk.Index); err == nil {
					a.scheduleLSPSync(tab.doc)
					a.statusMsg = fmt.Sprintf(a.tr("已撤销改动块 #%d", "Reverted hunk #%d"), hunk.Index+1)
					a.requestFilesRefresh()
				}
			}
		})
	}
}

// renderGutterRunPopup renders GoLand's sleek inline Run/Debug action popup right beside
// the clicked gutter ▶ icon.
func (a *App) renderGutterRunPopup(c *ui.Context, p theme.Palette) {
	r := a.gutterRunTarget
	// Click-outside transparent backdrop to dismiss popup smoothly.
	dismiss := ui.Box(c.Key("gl-run-dismiss")).Absolute().Top(0).Left(0).Right(0).Bottom(0)
	if dismiss.Clicked() {
		a.gutterRunMenuOpen = false
		return
	}

	shadowA := float32(0.42)
	if !p.Dark {
		shadowA = 0.15
	}
	menuItem := func(key string, ic theme.IconSpec, icCol ui.Color, label string) bool {
		row := ui.Row(c.Key(key)).Height(28).Padding(0, 10).Gap(8).AlignItems(ui.Center).
			Radius(theme.RadiusRow).Cursor(ui.CursorPointer)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			theme.DrawIcon(c, ic, 11.5, icCol)
			ui.Text(c, label).FontSize(12).TextColor(p.Text)
		})
		return row.Clicked()
	}

	runGreen := ui.Hex("#59A869")
	if !p.Dark {
		runGreen = ui.Hex("#369650")
	}

	ui.Column(c.Key("gl-run-popup")).Absolute().Left(r.MenuX).Top(r.MenuY).MinWidth(232).
		Padding(4).Gap(2).Radius(theme.RadiusBar).Background(p.PopupBg).
		BorderWidth(1).BorderColor(p.PopupBorder).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, shadowA)).Children(func() {
		switch r.Kind {
		case "main":
			if menuItem("gl-act-run-main", theme.IconPlay, runGreen, fmt.Sprintf("Run 'go run %s'", r.Pkg)) {
				a.gutterRunMenuOpen = false
				a.runMainInTerminal(r.Pkg)
			}
			if menuItem("gl-act-dbg-main", theme.IconDebug, p.Accent, fmt.Sprintf("Debug '%s'", r.Pkg)) {
				a.gutterRunMenuOpen = false
				if rc := a.findMatchingRunConfig(r.Pkg, "debug"); rc != nil {
					a.debugRunConfig(*rc)
				} else {
					a.launchDebugPackage("debug", r.Pkg)
				}
			}
			ui.Box(c).FillWidth().Height(1).Margin(2, 4).Background(p.Border)
			if menuItem("gl-act-cfg-main", theme.IconGear, p.TextMuted, "Modify Run Configuration…") {
				a.gutterRunMenuOpen = false
				a.openRunConfigModal(&config.RunConfig{
					Name:    "go run " + r.Pkg,
					Mode:    "debug",
					Package: r.Pkg,
				})
			}
		case "test":
			if menuItem("gl-act-run-test", theme.IconPlay, runGreen, fmt.Sprintf("Run '%s'", r.Name)) {
				a.gutterRunMenuOpen = false
				a.runTestsFiltered(r.Pkg, "^"+r.Name+"$")
			}
			if menuItem("gl-act-dbg-test", theme.IconDebug, p.Accent, fmt.Sprintf("Debug '%s'", r.Name)) {
				a.gutterRunMenuOpen = false
				a.debugSingleTest(r.Pkg, r.Name)
			}
			if menuItem("gl-act-cov-test", theme.IconTest, p.GitAdd, fmt.Sprintf("Run '%s' with Coverage", r.Name)) {
				a.gutterRunMenuOpen = false
				a.testCoverage = true
				a.runTestsFiltered(r.Pkg, "^"+r.Name+"$")
			}
		case "bench":
			if menuItem("gl-act-prof-bench", theme.IconProfiler, p.Warning, fmt.Sprintf("Profile '%s' (CPU)", r.Name)) {
				a.gutterRunMenuOpen = false
				a.showBottom = true
				a.bottomTab = bottomProfiler
				a.runCurrentPkgProfile("cpu")
			}
			if menuItem("gl-act-run-bench", theme.IconPlay, runGreen, fmt.Sprintf("Run '%s'", r.Name)) {
				a.gutterRunMenuOpen = false
				a.runTestsFiltered(r.Pkg, "^"+r.Name+"$")
			}
		}
	})
}

func (a *App) refreshLSPInlayHints(tab *editorTab) {
	if tab == nil || tab.doc == nil || !a.cfg.InlayHints || a.win == nil {
		return
	}
	ver := tab.doc.Buffer.Version()
	if tab.lspInlaysVer == ver || tab.lspInlaysLoading {
		return
	}
	if !a.eng.IsLSPReadyForDoc(tab.doc) {
		return
	}
	tab.lspInlaysLoading = true
	docRef := tab.doc
	lineCount := docRef.Buffer.LineCount()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		hints, err := a.eng.InlayHintsForRange(ctx, docRef, 0, min(lineCount, 400))
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			tab.lspInlaysLoading = false
			if err == nil && docRef.Buffer.Version() == ver {
				tab.lspInlays = hints
				tab.lspInlaysVer = ver
			}
		})
	}()
}

func (a *App) refreshSignatureHelp(tab *editorTab) {
	if tab == nil || tab.doc == nil || !a.eng.IsLSPReadyForDoc(tab.doc) {
		return
	}
	off := tab.editor.Cursor()
	// Check whether cursor is inside an open '(' on the current line.
	pos := tab.editor.CursorPos()
	line := tab.doc.Buffer.Line(pos.Line)
	prefix := line
	if pos.Col < len(line) {
		prefix = line[:pos.Col]
	}
	openParens := strings.Count(prefix, "(") - strings.Count(prefix, ")")
	if openParens <= 0 {
		tab.sigHelp = nil
		return
	}
	ver := tab.doc.Buffer.Version()
	if tab.sigHelpVer == ver && tab.sigHelpOff == off {
		return
	}
	tab.sigHelpVer = ver
	tab.sigHelpOff = off
	if a.win == nil {
		return
	}
	docRef := tab.doc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		sh, err := a.eng.SignatureHelpAtOffset(ctx, docRef, off)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err == nil && docRef.Buffer.Version() == ver {
				tab.sigHelp = sh
			}
		})
	}()
}

func (a *App) signatureHelpBar(c *ui.Context, p theme.Palette, tab *editorTab) {
	if tab == nil || tab.sigHelp == nil || tab.sigHelp.Label == "" {
		return
	}
	ui.Row(c).Height(24).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Text(c, "ƒ").FontSize(11).Bold().TextColor(p.Accent)
		ui.Text(c, tab.sigHelp.Label).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if tab.sigHelp.ParamCount > 0 {
			ui.Textf(c, "参数 %d/%d", tab.sigHelp.ActiveParameter+1, tab.sigHelp.ParamCount).FontSize(10.5).TextColor(p.TextDim)
		}
		if wincIconBtn(c, p, "sig-close", theme.IconClose, 18, false, false, "关闭参数提示") {
			tab.sigHelp = nil
		}
	})
}

func (a *App) splitEditorPane(c *ui.Context, p theme.Palette) {
	st := a.splitEditor
	splitTab, ok := a.tabs[a.splitAbs]
	if !ok || splitTab == nil || st == nil {
		a.splitOpen = false
		return
	}
	if !slices.Contains(a.splitOpenOrder, a.splitAbs) {
		a.splitOpenOrder = append(a.splitOpenOrder, a.splitAbs)
	}

	a.applyEditorSettings(st, p, splitTab.doc.AbsPath)
	st.DiffBase = splitTab.editor.DiffBase
	st.SetDiagnostics(splitTab.doc.Buffer.Version(), a.eng.EditorDiagnostics(splitTab.doc))

	// Full parity with primary editor: breakpoints, bookmarks, paused debug marker, AI line highlights & coverage
	bps := a.eng.BreakpointsForFile(splitTab.doc.AbsPath)
	marks := make([]editor.GutterMark, 0, len(bps)+2)
	for _, bp := range bps {
		marks = append(marks, editor.GutterMark{Line: bp.Line - 1, Color: p.Error})
	}
	for _, bmLn := range a.bookmarksForFile(splitTab.doc.AbsPath) {
		marks = append(marks, editor.GutterMark{Line: bmLn - 1, Color: p.Accent})
	}
	var bgs []editor.LineBackground
	if dbg, _ := a.eng.DebugState(context.Background()); dbg != nil && dbg.State == "paused" &&
		dbg.CurrentPath == splitTab.doc.AbsPath && dbg.CurrentLine > 0 {
		line0 := dbg.CurrentLine - 1
		marks = append(marks, editor.GutterMark{Line: line0, Color: p.Warning})
		bgs = append(bgs, editor.LineBackground{First: line0, Last: line0, Color: p.Warning.Alpha(0.18)})
	}
	for _, span := range a.eng.AgentEditedLineRanges(splitTab.doc.AbsPath) {
		bgs = append(bgs, editor.LineBackground{First: span[0], Last: span[1], Color: p.AIViolet.Alpha(0.11)})
	}
	st.GutterMarks = marks
	st.LineBackgrounds = bgs

	ui.Column(c).Fill().BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
		// Compact 30px Multi-Tab Strip for Right Split Pane
		ui.Row(c.Key("split-tab-bar")).Height(30).FillWidth().Padding(0, 6).Gap(4).AlignItems(ui.Center).
			Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.ScrollHorizontal(c).Grow(1).MinWidth(0).FillHeight().Gap(3).AlignItems(ui.Center).Children(func() {
				for _, abs := range a.splitOpenOrder {
					t, exists := a.tabs[abs]
					if !exists || t == nil || t.doc == nil {
						continue
					}
					active := abs == a.splitAbs
					base := filepath.Base(t.doc.RelPath)
					pill := ui.Row(c.Key("stab:"+abs)).Height(22).Shrink(0).Padding(0, 5, 0, 7).Gap(4).
						AlignItems(ui.Center).Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
						Transition(theme.HoverTransition())
					hovered := pill.Hovered()
					if active {
						pill.Background(p.TabFill).BorderWidth(1).BorderColor(p.TabEdge)
					} else if hovered {
						pill.Background(p.Hover)
					}
					var closed bool
					pill.Children(func() {
						theme.DrawFileIcon(c, base, p)
						lbl := ui.Text(c, base).FontSize(11).SingleLine()
						if active {
							lbl.Bold().TextColor(p.Text)
						} else {
							lbl.TextColor(p.TextMuted)
						}
						dirty := t.doc.Buffer.Modified()
						cBtn := ui.Row(c.Key("stab-close:" + abs)).Width(14).Height(14).Center().Radius(3)
						if cBtn.Hovered() {
							cBtn.Background(p.Hover)
						}
						cBtn.Children(func() {
							if dirty && !hovered && !cBtn.Hovered() {
								ui.Box(c).Width(5).Height(5).Radius(3).Background(p.Accent)
							} else if active || hovered || cBtn.Hovered() {
								col := p.TextMuted
								if cBtn.Hovered() {
									col = p.Text
								}
								theme.DrawIcon(c, theme.IconClose, 8.5, col)
							}
						})
						if cBtn.Clicked() {
							closed = true
						}
					})
					if closed {
						a.closeSplitTab(abs)
						return
					}
					if pill.Clicked() && abs != a.splitAbs {
						a.openInSplit(abs)
						return
					}
				}
			})

			if a.activeAbs != "" && !slices.Contains(a.splitOpenOrder, a.activeAbs) {
				if wincIconBtn(c, p, "split-add-cur", theme.IconPlus, 20, false, false, a.tr("将当前文件加入右侧分屏", "Add active file to split pane")) {
					a.openInSplit(a.activeAbs)
				}
			}
			if wincIconBtn(c, p, "split-swap", theme.IconLocate, 20, false, false, a.tr("切为主编辑区标签", "Open in primary editor")) {
				a.openFileTab(splitTab.doc.AbsPath)
			}
			if wincIconBtn(c, p, "split-close", theme.IconClose, 20, false, false, fmt.Sprintf(a.tr("关闭右侧分屏 (%s)", "Close split pane (%s)"), keymap.DisplayStroke("⌘\\"))) {
				a.splitOpen = false
			}
		})

		if splitTab.doc.BinaryFile {
			a.binaryFilePlaceholder(c, p, splitTab)
			return
		}
		if splitTab.doc.LargeFile {
			a.largeFileBanner(c, p, splitTab)
		}
		ui.Box(c).Grow(1).FillWidth().Children(func() {
			editor.View(c.Key("split:"+splitTab.doc.AbsPath), st).Fill()
			a.renderGoLandGutterRunnersForState(c, p, splitTab, st, "split")
			if a.gutterRunMenuOpen && a.gutterRunTarget.AbsPath == splitTab.doc.AbsPath && a.gutterRunTarget.PaneID == "split" {
				a.renderGutterRunPopup(c, p)
			}
		})
	})

	if ver := splitTab.doc.Buffer.Version(); ver != splitTab.lastVersion {
		splitTab.lastVersion = ver
		a.scheduleLSPSync(splitTab.doc)
	}
}

func (a *App) closeSplitTab(absPath string) {
	idx := slices.Index(a.splitOpenOrder, absPath)
	if idx >= 0 {
		a.splitOpenOrder = slices.Delete(a.splitOpenOrder, idx, idx+1)
	}
	if a.splitAbs == absPath {
		if len(a.splitOpenOrder) > 0 {
			nextIdx := idx
			if nextIdx >= len(a.splitOpenOrder) {
				nextIdx = len(a.splitOpenOrder) - 1
			}
			next := a.splitOpenOrder[nextIdx]
			a.splitAbs = ""
			a.splitEditor = nil
			a.openInSplit(next)
		} else {
			a.splitOpen = false
			a.splitAbs = ""
			a.splitEditor = nil
		}
	}
}

func (a *App) diffPane(c *ui.Context, p theme.Palette, tab *editorTab) {
	if a.gitStatus.IsRepo {
		a.wincBezierDiffView(c, p, tab)
		return
	}
	d := tab.diff
	d.Wrap = a.cfg.SoftWrap
	d.Layout = editor.DiffLayout(a.diffLayout)
	d.Inline = editor.DiffInlineWordAlt
	d.Theme = p.BuildEditorTheme()
	ligaFeat := "liga=0,calt=0"
	if a.cfg.Ligatures {
		ligaFeat = "liga,calt"
	}
	d.Font = ui.Font{Family: a.cfg.FontFamily, Size: a.cfg.FontSize, Features: ligaFeat, Thicken: a.cfg.FontThicken}

	// Compact Winc Diff sub-header
	ui.Row(c).Height(32).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		added, deleted := d.Stats()
		ui.Text(c, tab.doc.RelPath).FontSize(11.5).Bold().TextColor(p.Text)
		ui.Textf(c, "+%d", added).FontSize(11).Bold().TextColor(p.GitAdd)
		ui.Textf(c, "−%d", deleted).FontSize(11).Bold().TextColor(p.Error)
		ui.Box(c).Grow(1)
		prevLayout := a.diffLayout
		wincModeSeg(c, p, "diff-layout-seg", &a.diffLayout, a.tr("并排", "Split"), a.tr("单栏", "Inline"))
		if a.diffLayout != prevLayout {
			if a.diffLayout == 1 {
				a.cfg.DiffStyle = "inline"
			} else {
				a.cfg.DiffStyle = "split"
			}
			a.persistSettings()
		}
		if wincPillBtn(c, p, "diff-save", a.tr("保存修改", "Save"), true) {
			if err := a.eng.SaveFile(context.Background(), tab.doc.AbsPath); err == nil {
				a.statusMsg = a.tr("已保存 ", "Saved ") + tab.doc.RelPath
				a.refreshFiles()
			}
		}
	})

	if len(d.Hunks()) == 0 && !d.Comparing() {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Text(c, a.tr("暂无未保存改动", "No unsaved changes")).FontSize(14).Bold().TextColor(p.Text)
			ui.Text(c, a.tr("你或 AI Agent 通过 MCP 修改的代码会实时显示在此处供并排审阅。", "Unsaved edits from you or an MCP agent appear here side by side.")).FontSize(12).TextColor(p.TextMuted)
		})
		return
	}
	editor.DiffView(c.Key("diff:"+tab.doc.AbsPath), d).Grow(1).FillWidth()
}

func (a *App) navChoicesPane(c *ui.Context, p theme.Palette) {
	ui.Column(c).Height(190).Shrink(0).Background(p.GroupBg).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).Height(30).Padding(0, 12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Textf(c, "发现 %d 个接口实现 — 点击跳转，Esc 关闭", len(a.navChoices)).FontSize(11).Bold().TextColor(p.TextMuted).Grow(1)
			if wincIconBtn(c, p, "navch-close", theme.IconClose, 20, false, false, "关闭") {
				a.navChoices = nil
			}
		})
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).Padding(4, 8).Gap(2).Children(func() {
				for i, ch := range a.navChoices {
					row := ui.Row(c.Key(i)).Height(26).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusRow)
					if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						badgeColor := p.GitAdd
						switch ch.Kind {
						case "test":
							badgeColor = p.Warning
						case "interface":
							badgeColor = p.Accent
						}
						ui.Text(c, strings.ToUpper(ch.Kind)).FontSize(10).Bold().TextColor(badgeColor)
						ui.Textf(c, "%s:%d", ch.Location.RelPath, ch.Location.Line).FontSize(11).TextColor(p.TextMuted)
						ui.Text(c, ch.Location.Preview).FontSize(12).TextColor(p.Text).Grow(1)
					})
					if row.Clicked() {
						a.pushHistory()
						a.navigateTo(ch.Location.Path, ch.Location.Line, ch.Location.Col)
						a.statusMsg = fmt.Sprintf("跳转到 %s:%d", ch.Location.RelPath, ch.Location.Line)
						a.navChoices = nil
					}
				}
			})
		})
	})
}

func symbolTagColor(kind string, p theme.Palette) ui.Color {
	switch kind {
	case "if":
		return p.AIViolet
	case "st", "ty":
		return p.SynType
	case "mt", "fn":
		return p.SynFunc
	default:
		return p.TextMuted
	}
}
