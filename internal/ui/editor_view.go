package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/theme"
)

// ensureTabOutline keeps tab.outline synced with the current buffer version
// using instant pure-Go AST extraction (0ms for Go files).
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
		if tab == nil {
			ui.Column(c).Grow(1).Center().Gap(14).Children(func() {
				ui.Text(c, "Gode").FontSize(26).Bold().TextColor(p.Text)
				ui.Text(c, "Go · Winc 岛式设计 · Passenger MCP AI 协作").FontSize(12.5).TextColor(p.TextMuted)
				ui.Row(c).Gap(8).Children(func() {
					if wincPillBtn(c, p, "empty-quick", "快速打开 ⌘P", true) {
						a.openQuickOpen()
					}
					if wincPillBtn(c, p, "empty-search", "全局搜索 ⌘⇧F", false) {
						a.openSearchDialog("")
					}
					if wincPillBtn(c, p, "empty-cmd", "命令面板 ⇧⌘P", false) {
						a.openCommandPalette()
					}
				})
			})
		} else if a.page == 0 {
			if isMediaPreviewFile(tab.doc.AbsPath) {
				a.mediaPreviewPane(c, p, tab)
			} else if isMarkdownFile(tab.doc.AbsPath) {
				ui.Row(c).Height(28).Padding(0, 12).Gap(6).AlignItems(ui.Center).
					Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Text(c, "Markdown").FontSize(11).Bold().TextColor(p.TextDim)
					ui.Box(c).Grow(1)
					if wincPillBtn(c, p, "md-src", "源码", a.mdPreviewMode == 0) {
						a.mdPreviewMode = 0
					}
					if wincPillBtn(c, p, "md-prev", "预览", a.mdPreviewMode == 1) {
						a.mdPreviewMode = 1
					}
					if wincPillBtn(c, p, "md-split", "分栏", a.mdPreviewMode == 2) {
						a.mdPreviewMode = 2
					}
				})
				switch a.mdPreviewMode {
				case 1:
					a.markdownPreviewScroll(c, p, tab.doc.Buffer.String())
				case 2:
					ui.Split(c, &a.splitWidth, func() {
						ui.Column(c).Fill().Children(func() { a.editorPane(c, p, tab) })
					}, func() {
						ui.Column(c).Fill().BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
							a.markdownPreviewScroll(c, p, tab.doc.Buffer.String())
						})
					}).Grow(1).FillWidth()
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
// with click-to-jump navigation.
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

	ui.Column(c).FillWidth().Background(p.CardBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		for _, sym := range enclosing {
			s := sym
			row := ui.Row(c.Key(fmt.Sprintf("sticky:%d", s.StartLine))).Height(22).Padding(0, 12, 0, 0).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Row(c).Width(48).Padding(0, 10, 0, 0).Justify(ui.End).Children(func() {
					ui.Textf(c, "%d", s.StartLine).FontSize(11).TextColor(p.Gutter)
				})
				ui.Text(c, strings.TrimSpace(s.Signature)).FontSize(a.cfg.FontSize - 0.5).TextColor(p.SynFunc).Grow(1)
				ui.Text(c, s.Tag).FontSize(9.5).Bold().TextColor(symbolTagColor(s.Kind, p))
			})
			if row.Clicked() {
				a.pushHistory()
				tab.editor.GoTo(editor.Pos{Line: s.StartLine - 1, Col: 0})
			}
		}
	})
}

func (a *App) editorPane(c *ui.Context, p theme.Palette, tab *editorTab) {
	st := tab.editor
	st.SoftWrap = a.cfg.SoftWrap
	st.Theme = p.BuildEditorTheme()
	st.Font = ui.Font{Family: a.cfg.FontFamily, Size: a.cfg.FontSize}

	st.SetDiagnostics(tab.doc.Buffer.Version(), a.eng.EditorDiagnostics(tab.doc))

	// Render shared breakpoints (red = user, violet = AI) + amber execution marker when paused.
	bps := a.eng.BreakpointsForFile(tab.doc.AbsPath)
	marks := make([]editor.GutterMark, 0, len(bps)+1)
	for _, bp := range bps {
		col := p.Error
		if bp.Source == "ai" {
			col = p.AIViolet
		}
		marks = append(marks, editor.GutterMark{Line: bp.Line - 1, Color: col})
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
	// Passenger AI-Native Edit Review Banner when an MCP Agent modified this file!
	if a.eng.IsAgentEdited(tab.doc.AbsPath) {
		a.aiEditReviewBanner(c, p, tab)
	}
	a.stickyScrollView(c, p, tab, pos.Line+1)

	// Keep code uninterrupted (GoLand renders green ▶ run buttons in the gutter, not above lines!)
	tab.editor.SetBlocks(nil)

	// Asynchronous LSP Inlay Hints (parameter names & inferred types) when enabled
	a.refreshLSPInlayHints(tab)

	// Inline Inlays: LSP parameter/type hints + paused Delve local values + Error Lens + current-line Git Blame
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
	if a.cfg.ErrorLens {
		edDiags := a.eng.EditorDiagnostics(tab.doc)
		if len(edDiags) > 0 {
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
	}
	if (a.cfg.InlineBlame || a.cfg.GutterBlame) && a.gitStatus.IsRepo {
		rel := filepath.ToSlash(tab.doc.RelPath)
		blames := a.ensureBlameForFile(rel)
		curLn := pos.Line + 1
		for i := range blames {
			if blames[i].Line == curLn {
				bl := blames[i]
				lineEnd := tab.doc.Buffer.Offset(editor.Pos{Line: pos.Line, Col: 1 << 20})
				if !occupiedEndOffsets[lineEnd] {
					txt := fmt.Sprintf("   %s, %s · %s", bl.Author, bl.TimeAgo, bl.Summary)
					if a.cfg.GutterBlame && !a.cfg.InlineBlame {
						txt = fmt.Sprintf("   %s · %s", bl.Author, bl.TimeAgo)
					}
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
	st.SetInlays(inlays)

	// Signature Help bar when editing inside a Go function call (...)
	a.signatureHelpBar(c, p, tab)

	tab.compSeenThisTick = false
	ui.Box(c).Grow(1).FillWidth().Children(func() {
		editor.View(c.Key(tab.doc.AbsPath), st).Fill().AutoFocus()
		a.renderGoLandGutterRunnersForState(c, p, tab, st, "main")
		if a.gutterRunMenuOpen && a.gutterRunTarget.AbsPath == tab.doc.AbsPath && a.gutterRunTarget.PaneID == "main" {
			a.renderGutterRunPopup(c, p)
		}
		if a.findBarOpen {
			a.editorFindBar(c, p, tab)
		}
	})

	if ver := tab.doc.Buffer.Version(); ver != tab.lastVersion {
		tab.lastVersion = ver
		if a.provisionalAbs == tab.doc.AbsPath {
			a.provisionalAbs = ""
		}
		a.scheduleLSPSync(tab.doc)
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
	pkgDir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(tab.doc.RelPath)))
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
				a.launchDebugPackage("debug", r.Pkg)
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
	if tab == nil || tab.doc == nil || !a.cfg.InlayHints || tab.doc.LanguageID != "go" || a.win == nil {
		return
	}
	ver := tab.doc.Buffer.Version()
	if tab.lspInlaysVer == ver || tab.lspInlaysLoading {
		return
	}
	if !strings.Contains(a.eng.LSPStatus(), "ready") {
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
	if tab == nil || tab.doc == nil || tab.doc.LanguageID != "go" {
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
	st.SoftWrap = a.cfg.SoftWrap
	st.Theme = p.BuildEditorTheme()
	st.Font = ui.Font{Family: a.cfg.FontFamily, Size: a.cfg.FontSize}
	st.DiffBase = splitTab.editor.DiffBase
	st.SetDiagnostics(splitTab.doc.Buffer.Version(), a.eng.EditorDiagnostics(splitTab.doc))

	// Full parity with primary editor: breakpoints, bookmarks, paused debug marker, AI line highlights & coverage
	bps := a.eng.BreakpointsForFile(splitTab.doc.AbsPath)
	marks := make([]editor.GutterMark, 0, len(bps)+2)
	for _, bp := range bps {
		col := p.Error
		if bp.Source == "ai" {
			col = p.AIViolet
		}
		marks = append(marks, editor.GutterMark{Line: bp.Line - 1, Color: col})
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
		ui.Row(c).Height(28).Padding(0, 8, 0, 10).Gap(6).AlignItems(ui.Center).
			Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			base := filepath.Base(splitTab.doc.RelPath)
			theme.DrawFileIcon(c, base, p)
			ui.Text(c, base).FontSize(11.5).Bold().TextColor(p.Text)
			if splitTab.doc.Buffer.Modified() {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Accent)
			}
			dir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(splitTab.doc.RelPath)))
			if dir != "." && dir != "" {
				ui.Text(c, dir).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			} else {
				ui.Box(c).Grow(1)
			}
			if wincIconBtn(c, p, "split-swap", theme.IconLocate, 20, false, false, "切为主编辑区标签") {
				a.openFileTab(splitTab.doc.AbsPath)
			}
			if wincIconBtn(c, p, "split-close", theme.IconClose, 20, false, false, "关闭右侧分屏 (⌘\\)") {
				a.splitOpen = false
			}
		})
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
	d.Font = ui.Font{Family: a.cfg.FontFamily, Size: a.cfg.FontSize}

	// Compact Winc Diff sub-header
	ui.Row(c).Height(32).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		added, deleted := d.Stats()
		ui.Text(c, tab.doc.RelPath).FontSize(11.5).Bold().TextColor(p.Text)
		ui.Textf(c, "+%d", added).FontSize(11).Bold().TextColor(p.GitAdd)
		ui.Textf(c, "−%d", deleted).FontSize(11).Bold().TextColor(p.Error)
		ui.Box(c).Grow(1)
		wincModeSeg(c, p, "diff-layout-seg", &a.diffLayout, "并排", "单栏")
		if wincPillBtn(c, p, "diff-save", "保存修改", true) {
			if err := a.eng.SaveFile(context.Background(), tab.doc.AbsPath); err == nil {
				a.statusMsg = "已保存 " + tab.doc.RelPath
				a.refreshFiles()
			}
		}
	})

	if len(d.Hunks()) == 0 && !d.Comparing() {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Text(c, "暂无未保存改动").FontSize(14).Bold().TextColor(p.Text)
			ui.Text(c, "你或 AI Agent 通过 MCP 修改的代码会实时显示在此处供并排审阅。").FontSize(12).TextColor(p.TextMuted)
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
