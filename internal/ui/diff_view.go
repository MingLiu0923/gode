package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/git"
	"gode/internal/theme"
)

// --- Race-free bounded caches for 60fps syntax diff & expandable unchanged lines ---

type diffTokenCacheKey struct {
	lang string
	line string
}

var (
	diffTokenCacheMu sync.RWMutex
	diffTokenCache   = make(map[diffTokenCacheKey][]editor.Token, 512)
)

func tokenizeLineCached(langName string, tok editor.Tokenizer, line string) []editor.Token {
	if tok == nil || line == "" {
		return nil
	}
	key := diffTokenCacheKey{lang: langName, line: line}
	diffTokenCacheMu.RLock()
	cached, ok := diffTokenCache[key]
	diffTokenCacheMu.RUnlock()
	if ok {
		return cached
	}
	toks, _ := tok.Tokenize(line, 0, nil)
	cp := append([]editor.Token(nil), toks...)
	diffTokenCacheMu.Lock()
	if len(diffTokenCache) >= 2048 {
		clear(diffTokenCache)
	}
	diffTokenCache[key] = cp
	diffTokenCacheMu.Unlock()
	return cp
}

type diffScrollKey struct {
	app *App
	key string
}

var (
	diffScrollMu  sync.Mutex
	diffScrollMap = make(map[diffScrollKey]*ui.ScrollState, 16)
)

func (a *App) diffScrollState(key string) *ui.ScrollState {
	diffScrollMu.Lock()
	defer diffScrollMu.Unlock()
	k := diffScrollKey{app: a, key: key}
	if st, ok := diffScrollMap[k]; ok {
		return st
	}
	if len(diffScrollMap) > 48 {
		clear(diffScrollMap)
	}
	st := &ui.ScrollState{}
	diffScrollMap[k] = st
	return st
}

type diffFileLinesEntry struct {
	oldLines []string
	newLines []string
	loading  bool
	loaded   bool
}

type diffFileLinesKey struct {
	root    string
	relPath string
	staged  bool
}

var (
	diffFileLinesMu  sync.RWMutex
	diffFileLinesMap = make(map[diffFileLinesKey]*diffFileLinesEntry, 32)
)

func invalidateDiffFileLines(root, relPath string) {
	diffFileLinesMu.Lock()
	defer diffFileLinesMu.Unlock()
	rel := filepath.ToSlash(relPath)
	delete(diffFileLinesMap, diffFileLinesKey{root: root, relPath: rel, staged: false})
	delete(diffFileLinesMap, diffFileLinesKey{root: root, relPath: rel, staged: true})
}

func (a *App) peekDiffFileLines(relPath string, staged bool) (oldLines, newLines []string, loaded bool) {
	if a.gitRepo == nil || relPath == "" {
		return nil, nil, false
	}
	key := diffFileLinesKey{root: a.gitRepo.Root(), relPath: filepath.ToSlash(relPath), staged: staged}
	diffFileLinesMu.RLock()
	e := diffFileLinesMap[key]
	if e != nil && e.loaded {
		oldLines, newLines, loaded = e.oldLines, e.newLines, true
	}
	diffFileLinesMu.RUnlock()
	return oldLines, newLines, loaded
}

// requestDiffFileLines loads old (HEAD) and new (working/open buffer) lines off the UI thread
// when the user expands unchanged context bars in a Diff tab.
func (a *App) requestDiffFileLines(relPath string, staged bool) {
	if a.gitRepo == nil || relPath == "" {
		return
	}
	rel := filepath.ToSlash(relPath)
	root := a.gitRepo.Root()
	key := diffFileLinesKey{root: root, relPath: rel, staged: staged}

	diffFileLinesMu.Lock()
	if e, ok := diffFileLinesMap[key]; ok && (e.loaded || e.loading) {
		diffFileLinesMu.Unlock()
		return
	}
	if len(diffFileLinesMap) > 64 {
		clear(diffFileLinesMap)
	}
	entry := &diffFileLinesEntry{loading: true}
	diffFileLinesMap[key] = entry
	diffFileLinesMu.Unlock()

	// Snapshot open buffer text if present (instant, zero disk I/O).
	var openBufText string
	var hasOpenBuf bool
	if a.eng != nil {
		abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(rel)))
		if t, ok := a.tabs[abs]; ok && t != nil && t.doc != nil && !t.doc.BinaryFile {
			openBufText = t.doc.Buffer.String()
			hasOpenBuf = true
		}
	}
	repo := a.gitRepo
	fetch := func() ([]string, []string) {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		headText, _ := repo.ShowHEADFile(ctx, rel)
		oldLines := splitFileLines(headText)
		var newText string
		if hasOpenBuf && !staged {
			newText = openBufText
		} else {
			abs := filepath.Join(repo.Root(), filepath.FromSlash(rel))
			if data, err := os.ReadFile(abs); err == nil {
				newText = string(data)
			} else {
				newText = headText
			}
		}
		return oldLines, splitFileLines(newText)
	}

	if a.win == nil {
		oldL, newL := fetch()
		diffFileLinesMu.Lock()
		diffFileLinesMap[key] = &diffFileLinesEntry{oldLines: oldL, newLines: newL, loaded: true}
		diffFileLinesMu.Unlock()
		return
	}
	go func() {
		oldL, newL := fetch()
		diffFileLinesMu.Lock()
		diffFileLinesMap[key] = &diffFileLinesEntry{oldLines: oldL, newLines: newL, loaded: true}
		diffFileLinesMu.Unlock()
		if a.win != nil {
			a.win.Update(func() {})
		}
	}()
}

func splitFileLines(text string) []string {
	if text == "" {
		return nil
	}
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	return strings.Split(norm, "\n")
}

// --- Syntax Highlighting for Diff Lines ---

func tokenizerForPath(relPath string) (string, editor.Tokenizer) {
	if relPath == "" {
		return "", nil
	}
	lang := editor.LanguageFor(filepath.Base(relPath))
	if lang == nil || lang.Tokenizer == nil {
		return "", nil
	}
	return lang.Name, lang.Tokenizer
}

func tokenColorForKind(kind editor.TokenKind, p theme.Palette) (col ui.Color, italic bool, weight int) {
	switch kind {
	case editor.TokenKeyword, editor.TokenEscape, editor.TokenTag:
		return p.SynKeyword, false, 0
	case editor.TokenType, editor.TokenAttribute:
		return p.SynType, false, 0
	case editor.TokenFunction:
		return p.SynFunc, false, 0
	case editor.TokenString, editor.TokenRegexp, editor.TokenCode:
		return p.SynString, false, 0
	case editor.TokenNumber, editor.TokenConstant:
		return p.SynNumber, false, 0
	case editor.TokenComment:
		return p.SynComment, true, 0
	case editor.TokenOperator, editor.TokenPunctuation:
		return p.TextMuted, false, 0
	case editor.TokenHeading:
		return p.Warning, false, 600
	case editor.TokenStrong:
		return p.SynText, false, 600
	case editor.TokenEmphasis:
		return p.SynText, true, 0
	case editor.TokenLink:
		return p.Accent, false, 0
	case editor.TokenMeta:
		return p.AIViolet, false, 0
	case editor.TokenInserted:
		return p.GitAdd, false, 0
	case editor.TokenDeleted, editor.TokenInvalid:
		return p.Error, false, 0
	default:
		return p.SynText, false, 0
	}
}

// renderSyntaxDiffLine renders one line of code with MyGo Tokenizer syntax highlighting
// while preserving word-level diff background highlights in a single RichText element.
func renderSyntaxDiffLine(c *ui.Context, p theme.Palette, tok editor.Tokenizer, line string, spans []git.WordSpan, wordBg ui.Color, font ui.Font) {
	renderSyntaxDiffLineNamed(c, p, "", tok, line, spans, wordBg, font)
}

func renderSyntaxDiffLineNamed(c *ui.Context, p theme.Palette, langName string, tok editor.Tokenizer, line string, spans []git.WordSpan, wordBg ui.Color, font ui.Font) {
	fam := font.Family
	if fam == "" {
		fam = "monospace"
	}
	sz := font.Size
	if sz <= 0 {
		sz = 12.5
	}
	if line == "" {
		ui.Text(c, " ").Font(fam).FontSize(sz).TextColor(p.SynText).SingleLine()
		return
	}

	applyTextStyle := func(el ui.Element) {
		el.Font(fam).FontSize(sz).SingleLine()
		if font.Features != "" {
			el.FontFeatures(strings.Split(font.Features, ",")...)
		}
	}

	// Fast plain fallback for unknown languages or very long minified lines (>400 bytes).
	if tok == nil || len(line) > 400 {
		if len(spans) == 0 || wordBg == ui.Transparent {
			applyTextStyle(ui.Text(c, strings.ReplaceAll(line, "\t", "    ")).TextColor(p.SynText))
			return
		}
		uiSpans := make([]ui.Span, 0, len(spans))
		for _, sp := range spans {
			if sp.Text == "" {
				continue
			}
			s := ui.Span{
				Text:  strings.ReplaceAll(sp.Text, "\t", "    "),
				Color: p.SynText,
			}
			if sp.Changed {
				s.Background = wordBg
				s.Radius = 2
			}
			uiSpans = append(uiSpans, s)
		}
		if len(uiSpans) == 0 {
			applyTextStyle(ui.Text(c, " ").TextColor(p.SynText))
			return
		}
		applyTextStyle(ui.RichText(c, uiSpans...))
		return
	}

	var tokens []editor.Token
	if langName != "" {
		tokens = tokenizeLineCached(langName, tok, line)
	} else {
		tokens, _ = tok.Tokenize(line, 0, nil)
	}

	// Build normalized syntax byte segments covering [0, len(line)).
	type synSeg struct {
		start int
		end   int
		kind  editor.TokenKind
	}
	synSegs := make([]synSeg, 0, len(tokens)+1)
	prev := 0
	for _, tk := range tokens {
		end := tk.End
		if end <= prev {
			continue
		}
		if end > len(line) {
			end = len(line)
		}
		synSegs = append(synSegs, synSeg{start: prev, end: end, kind: tk.Kind})
		prev = end
		if prev >= len(line) {
			break
		}
	}
	if prev < len(line) {
		synSegs = append(synSegs, synSeg{start: prev, end: len(line), kind: editor.TokenText})
	}

	// Build word-diff highlight byte segments when spans align with line.
	type wordSeg struct {
		start   int
		end     int
		changed bool
	}
	var wordSegs []wordSeg
	if len(spans) > 0 && wordBg != ui.Transparent {
		off := 0
		for _, sp := range spans {
			n := len(sp.Text)
			if n == 0 {
				continue
			}
			wordSegs = append(wordSegs, wordSeg{start: off, end: off + n, changed: sp.Changed})
			off += n
		}
		if off != len(line) {
			wordSegs = nil
		}
	}
	if len(wordSegs) == 0 {
		wordSegs = []wordSeg{{start: 0, end: len(line), changed: false}}
	}

	// Two-pointer merge of syntax segments and word-diff highlight spans.
	uiSpans := make([]ui.Span, 0, len(synSegs)+len(wordSegs))
	si, wi, pos := 0, 0, 0
	for pos < len(line) && si < len(synSegs) && wi < len(wordSegs) {
		sSeg := synSegs[si]
		wSeg := wordSegs[wi]
		nextEnd := min(sSeg.end, wSeg.end)
		if nextEnd > pos {
			col, italic, weight := tokenColorForKind(sSeg.kind, p)
			us := ui.Span{
				Text:   strings.ReplaceAll(line[pos:nextEnd], "\t", "    "),
				Color:  col,
				Italic: italic,
				Weight: weight,
			}
			if wSeg.changed && wordBg != ui.Transparent {
				us.Background = wordBg
				us.Radius = 2
			}
			uiSpans = append(uiSpans, us)
			pos = nextEnd
		}
		if nextEnd == sSeg.end {
			si++
		}
		if nextEnd == wSeg.end {
			wi++
		}
	}
	if len(uiSpans) == 0 {
		applyTextStyle(ui.Text(c, strings.ReplaceAll(line, "\t", "    ")).TextColor(p.SynText))
		return
	}
	applyTextStyle(ui.RichText(c, uiSpans...))
}

func (a *App) diffCodeFont() ui.Font {
	liga := "liga=0,calt=0"
	if a.cfg.Ligatures {
		liga = "liga,calt"
	}
	sz := a.cfg.FontSize - 0.5
	if sz < 10 {
		sz = 12
	}
	return ui.Font{
		Family:   a.cfg.FontFamily,
		Size:     sz,
		Features: liga,
		Thicken:  a.cfg.FontThicken,
	}
}

func (a *App) headShortSHA() string {
	for _, cm := range a.gitCommits {
		for _, d := range cm.Decorations {
			if d.IsHead || d.Kind == "head" {
				return cm.SHA
			}
		}
	}
	if len(a.gitCommits) > 0 && a.gitCommits[0].SHA != "" {
		return a.gitCommits[0].SHA
	}
	return "HEAD"
}

// --- Legacy & Tab Git Diff Loading ---

// loadGitDiff loads structured hunks (with word-level spans) for Winc's Bezier Ribbon Diff.
func (a *App) loadGitDiff(relPath string, staged bool) {
	if a.gitRepo == nil || relPath == "" {
		return
	}
	rel := filepath.ToSlash(relPath)
	a.gitDiffRelPath = rel
	a.gitDiffStaged = staged
	a.gitDiffFocusHunk = 0
	ignoreWS := a.cfg.DiffIgnoreWhitespace
	invalidateDiffFileLines(a.gitRepo.Root(), rel)

	fetch := func() (*git.FileDiffResult, []git.BlameLine, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		res, err := a.gitRepo.FileDiffWithOptions(ctx, rel, staged, git.DiffOptions{
			IgnoreWhitespace: ignoreWS,
		})
		blames, _ := a.gitRepo.BlameFile(ctx, rel)
		return res, blames, err
	}
	syncMatchingTabs := func(res *git.FileDiffResult) {
		for _, dt := range a.diffTabs {
			if dt.Kind == diffTabFile && dt.RelPath == rel && dt.Staged == staged {
				dt.Result = res
				dt.Loading = false
				dt.Err = ""
			}
		}
	}
	if a.win == nil {
		res, blames, err := fetch()
		if err == nil {
			a.gitDiffResult = res
			syncMatchingTabs(res)
		}
		a.gitBlameByFile[rel] = blames
		return
	}
	go func() {
		res, blames, err := fetch()
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if err != nil {
				a.statusMsg = a.tr("Diff 加载失败: ", "Diff load failed: ") + err.Error()
				return
			}
			a.gitDiffResult = res
			a.gitBlameByFile[rel] = blames
			syncMatchingTabs(res)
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

type diffUndoEntry struct {
	RelPath string
	Label   string
	Before  git.FileStateSnapshot
	After   git.FileStateSnapshot
}

func (a *App) latestDiffUndoFor(relPath string) (diffUndoEntry, bool) {
	if len(a.diffUndoStack) == 0 {
		return diffUndoEntry{}, false
	}
	if relPath == "" {
		return a.diffUndoStack[len(a.diffUndoStack)-1], true
	}
	want := filepath.ToSlash(relPath)
	for i := len(a.diffUndoStack) - 1; i >= 0; i-- {
		if a.diffUndoStack[i].RelPath == want {
			return a.diffUndoStack[i], true
		}
	}
	return a.diffUndoStack[len(a.diffUndoStack)-1], true
}

func (a *App) syncOpenBufferFromDisk(relPath string) {
	if a.eng == nil || relPath == "" {
		return
	}
	abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(relPath)))
	t, ok := a.tabs[abs]
	if !ok || t == nil || t.doc == nil || t.doc.BinaryFile {
		return
	}
	if data, rErr := os.ReadFile(abs); rErr == nil {
		diskText := string(data)
		if diskText != t.doc.Buffer.String() {
			t.doc.Buffer.EditRemote(editor.Edit{Start: 0, End: t.doc.Buffer.Len(), Text: diskText})
			t.doc.Buffer.MarkSaved()
		}
	}
}

func (a *App) reloadAllMatchingDiffTabs(dt *diffTab, relPath string) {
	reloaded := false
	relSlash := filepath.ToSlash(relPath)
	for _, tab := range a.diffTabs {
		if tab == nil {
			continue
		}
		if tab == dt || tab.Kind == diffTabAllChanges || (relSlash != "" && filepath.ToSlash(tab.RelPath) == relSlash) {
			if tab.SelectedLines != nil {
				clear(tab.SelectedLines)
			}
			a.loadGitDiffIntoTab(tab)
			if tab == dt {
				reloaded = true
			}
		}
	}
	if dt != nil && !reloaded {
		if dt.SelectedLines != nil {
			clear(dt.SelectedLines)
		}
		a.loadGitDiffIntoTab(dt)
	}
	if a.gitDiffRelPath != "" && (relSlash == "" || filepath.ToSlash(a.gitDiffRelPath) == relSlash) {
		a.loadGitDiff(a.gitDiffRelPath, a.gitDiffStaged)
	}
}

// undoDiffOp restores the previous file + index snapshot from a.diffUndoStack.
func (a *App) undoDiffOp(dt *diffTab) {
	if a.gitRepo == nil || len(a.diffUndoStack) == 0 {
		return
	}
	// Prefer undoing the most recent operation for the currently focused Diff file;
	// otherwise pop the global latest Diff operation.
	idx := len(a.diffUndoStack) - 1
	if dt != nil && dt.RelPath != "" {
		want := filepath.ToSlash(dt.RelPath)
		for i := len(a.diffUndoStack) - 1; i >= 0; i-- {
			if a.diffUndoStack[i].RelPath == want {
				idx = i
				break
			}
		}
	}
	entry := a.diffUndoStack[idx]
	a.diffUndoStack = append(a.diffUndoStack[:idx], a.diffUndoStack[idx+1:]...)

	repoRoot := a.gitRepo.Root()
	execFn := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return a.gitRepo.RestoreFileState(ctx, entry.Before)
	}
	afterDone := func(err error) {
		if err != nil {
			// Put entry back on failure so user does not lose the undo snapshot.
			a.diffUndoStack = append(a.diffUndoStack, entry)
			a.statusMsg = a.tr("撤回失败: ", "Undo failed: ") + err.Error()
			a.notifyToast(a.tr("撤回失败", "Undo Failed"), err.Error(), "error")
			return
		}
		a.diffRedoStack = append(a.diffRedoStack, entry)
		if len(a.diffRedoStack) > 50 {
			a.diffRedoStack = a.diffRedoStack[len(a.diffRedoStack)-50:]
		}
		invalidateDiffFileLines(repoRoot, entry.RelPath)
		a.syncOpenBufferFromDisk(entry.RelPath)
		a.reloadAllMatchingDiffTabs(dt, entry.RelPath)
		a.refreshFiles()
		a.refreshGit()
		msg := fmt.Sprintf(a.tr("已撤回「%s」", "Undid %q"), entry.Label)
		a.statusMsg = msg
		a.notifyToast(a.tr("已撤回差异操作", "Diff Action Undone"), entry.Label+" · "+filepath.Base(entry.RelPath), "info")
	}

	if a.win == nil {
		afterDone(execFn())
		return
	}
	go func() {
		err := execFn()
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			afterDone(err)
		})
	}()
}

// redoDiffOp re-applies the last undone diff operation from a.diffRedoStack.
func (a *App) redoDiffOp(dt *diffTab) {
	if a.gitRepo == nil || len(a.diffRedoStack) == 0 {
		return
	}
	idx := len(a.diffRedoStack) - 1
	if dt != nil && dt.RelPath != "" {
		want := filepath.ToSlash(dt.RelPath)
		for i := len(a.diffRedoStack) - 1; i >= 0; i-- {
			if a.diffRedoStack[i].RelPath == want {
				idx = i
				break
			}
		}
	}
	entry := a.diffRedoStack[idx]
	a.diffRedoStack = append(a.diffRedoStack[:idx], a.diffRedoStack[idx+1:]...)

	repoRoot := a.gitRepo.Root()
	execFn := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return a.gitRepo.RestoreFileState(ctx, entry.After)
	}
	afterDone := func(err error) {
		if err != nil {
			a.diffRedoStack = append(a.diffRedoStack, entry)
			a.statusMsg = a.tr("重做失败: ", "Redo failed: ") + err.Error()
			a.notifyToast(a.tr("重做失败", "Redo Failed"), err.Error(), "error")
			return
		}
		a.diffUndoStack = append(a.diffUndoStack, entry)
		if len(a.diffUndoStack) > 50 {
			a.diffUndoStack = a.diffUndoStack[len(a.diffUndoStack)-50:]
		}
		invalidateDiffFileLines(repoRoot, entry.RelPath)
		a.syncOpenBufferFromDisk(entry.RelPath)
		a.reloadAllMatchingDiffTabs(dt, entry.RelPath)
		a.refreshFiles()
		a.refreshGit()
		msg := fmt.Sprintf(a.tr("已重做「%s」", "Redid %q"), entry.Label)
		a.statusMsg = msg
		a.notifyToast(a.tr("已重做差异操作", "Diff Action Redone"), entry.Label+" · "+filepath.Base(entry.RelPath), "info")
	}

	if a.win == nil {
		afterDone(execFn())
		return
	}
	go func() {
		err := execFn()
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			afterDone(err)
		})
	}()
}

// runDiffGitOp executes a hunk/line/file git operation off the UI thread, records a
// lossless before/after file+index snapshot for multi-step Undo/Redo (⌘Z / ⇧⌘Z),
// refreshes git status, reloads the active diffTab, and clears stale line selections.
func (a *App) runDiffGitOp(dt *diffTab, relPath string, label string, fn func(ctx context.Context) error) {
	if a.gitRepo == nil {
		return
	}
	a.statusMsg = label + "..."
	repoRoot := a.gitRepo.Root()
	relSlash := filepath.ToSlash(relPath)
	execFn := func() (*diffUndoEntry, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var before git.FileStateSnapshot
		var capturedBefore bool
		if relSlash != "" {
			if snap, err := a.gitRepo.CaptureFileState(ctx, relSlash); err == nil {
				before = snap
				capturedBefore = true
			}
		}
		if err := fn(ctx); err != nil {
			return nil, err
		}
		if capturedBefore {
			if after, err := a.gitRepo.CaptureFileState(ctx, relSlash); err == nil {
				return &diffUndoEntry{
					RelPath: relSlash,
					Label:   label,
					Before:  before,
					After:   after,
				}, nil
			}
		}
		return nil, nil
	}
	afterDone := func(undoRec *diffUndoEntry, err error) {
		if err != nil {
			a.statusMsg = label + a.tr("失败: ", " failed: ") + err.Error()
			a.notifyToast(label+a.tr("失败", " failed"), err.Error(), "error")
			return
		}
		if undoRec != nil {
			a.diffUndoStack = append(a.diffUndoStack, *undoRec)
			if len(a.diffUndoStack) > 50 {
				a.diffUndoStack = a.diffUndoStack[len(a.diffUndoStack)-50:]
			}
			a.diffRedoStack = nil
		}
		a.statusMsg = label + a.tr("完成", " complete")
		if relSlash != "" {
			invalidateDiffFileLines(repoRoot, relSlash)
			a.syncOpenBufferFromDisk(relSlash)
		}
		a.reloadAllMatchingDiffTabs(dt, relSlash)
		a.refreshFiles()
		a.refreshGit()
		if undoRec != nil && (strings.Contains(label, "还原") || strings.Contains(label, "回退") || strings.Contains(label, "放弃") ||
			strings.Contains(strings.ToLower(label), "revert") || strings.Contains(strings.ToLower(label), "discard")) {
			a.notifyToast(label+a.tr("完成", " complete"), a.tr("按 ⌘Z 或点击 Diff 栏「撤回」可恢复更改", "Press ⌘Z or click Undo in Diff bar to restore"), "info")
		}
	}

	if a.win == nil {
		rec, err := execFn()
		afterDone(rec, err)
		return
	}
	go func() {
		rec, err := execFn()
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			afterDone(rec, err)
		})
	}()
}

// --- Independent Diff Tab View (Single-File, All Changes, Stash) ---

func (a *App) diffTabView(c *ui.Context, p theme.Palette, dt *diffTab) {
	if dt == nil {
		return
	}
	if dt.ExpandedGaps == nil {
		dt.ExpandedGaps = make(map[string]bool)
	}
	if dt.SelectedLines == nil {
		dt.SelectedLines = make(map[string]map[int]bool)
	}

	if dt.Kind == diffTabAllChanges || dt.Kind == diffTabStash {
		a.renderMultiFileDiffTab(c, p, dt)
		return
	}

	// Single-file Diff Tab
	res := dt.Result
	totalHunks := 0
	if res != nil {
		totalHunks = len(res.Hunks)
	}
	if dt.FocusHunk >= totalHunks {
		dt.FocusHunk = 0
	}
	if dt.FocusHunk < 0 {
		dt.FocusHunk = 0
	}

	scrollSt := a.diffScrollState(dt.Key)
	allExpanded := dt.ExpandedGaps["fold-all"]

	// Precompute hunk Y anchors so Prev/Next hunk buttons & Right-Edge Overview Bar scroll accurately.
	var bands []diffRibbonBand
	var totalH float32
	var hunkLayouts []diffHunkPlan
	if res != nil && len(res.Hunks) > 0 {
		hunkLayouts, bands, totalH = a.planFileDiffLayout(dt, res, false)
	}

	// Single clean 28px Winc Diff Sub-Header (matches winc_diff_view.png!)
	a.renderDiffSubHeader(c, p, dt, res, len(resOrEmptyHunks(res)), bands, scrollSt, allExpanded)

	if dt.Loading && res == nil {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Text(c, a.tr("正在加载差异...", "Loading diff...")).FontSize(12.5).TextColor(p.TextMuted)
		})
		return
	}
	if dt.Err != "" {
		ui.Column(c).Grow(1).Center().Gap(6).Padding(20).Children(func() {
			ui.Text(c, a.tr("差异加载失败", "Failed to load diff")).FontSize(13.5).Bold().TextColor(p.Error)
			ui.Text(c, dt.Err).FontSize(11.5).TextColor(p.TextMuted)
		})
		return
	}
	if res == nil || (len(res.Hunks) == 0 && !res.Binary) {
		ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
			ui.Text(c, a.tr("与 HEAD 相比无差异", "No differences from HEAD")).FontSize(14).Bold().TextColor(p.Text)
			ui.Text(c, a.tr("所有更改已提交、暂存或还原，点击左侧 Git 面板的任意文件查看差异。", "No pending changes in this file.")).
				FontSize(12).TextColor(p.TextMuted)
			if lastUndo, ok := a.latestDiffUndoFor(dt.RelPath); ok {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
					lbl := fmt.Sprintf(a.tr("↩ 撤回「%s」(⌘Z)", "↩ Undo %q (⌘Z)"), lastUndo.Label)
					if wincPillBtn(c, p, "dh-empty-undo:"+dt.Key, lbl, true) {
						a.undoDiffOp(dt)
					}
				})
			}
		})
		return
	}
	if res.Binary {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			theme.DrawIcon(c, theme.IconFile, 22, p.TextDim)
			ui.Text(c, a.tr("二进制文件 · 无法按行对比差异", "Binary file — text diff unavailable")).FontSize(13).Bold().TextColor(p.Text)
			ui.Text(c, res.RelPath).FontSize(11.5).TextColor(p.TextMuted)
		})
		return
	}

	// Main diff content + Right-Edge 8px Diff Overview Bar
	ui.Row(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Scroll(c.Key("diff-scroll:" + dt.Key)).TrackScroll(scrollSt).Grow(1).MinWidth(0).FillHeight().Children(func() {
			if a.diffLayout == 1 {
				a.renderFileInlineDiff(c, p, dt, res, 0, hunkLayouts, false)
			} else {
				a.renderFileSplitBezierDiff(c, p, dt, res, 0, hunkLayouts, bands, totalH, false)
			}
		})
		a.renderDiffOverviewBar(c, p, "ov:"+dt.Key, bands, totalH, dt.FocusHunk, scrollSt)
	})
}

func resOrEmptyHunks(res *git.FileDiffResult) []git.DiffHunk {
	if res == nil {
		return nil
	}
	return res.Hunks
}

// renderDiffSubHeader renders Winc's signature single clean 28px Diff Sub-Header:
// Left pane: 🔒 HEAD · <shortSHA> <relPath> (or 暂存区 / 所有更改 / 储藏)
// Right pane: 工作区 + 1/N + +Added −Deleted + crisp borderless icon toolbar.
func (a *App) renderDiffSubHeader(
	c *ui.Context,
	p theme.Palette,
	dt *diffTab,
	res *git.FileDiffResult,
	totalHunks int,
	bands []diffRibbonBand,
	scrollSt *ui.ScrollState,
	allExpanded bool,
) {
	rel := dt.RelPath
	if rel == "" && res != nil {
		rel = res.RelPath
	}
	added, deleted := 0, 0
	if res != nil {
		added, deleted = res.Added, res.Deleted
	}
	shortSHA := a.headShortSHA()

	ui.Row(c.Key("diff-subhdr:"+dt.Key)).Height(28).FillWidth().Padding(0, 10).Gap(8).
		AlignItems(ui.Center).Background(p.CardBg).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		// Left half: 🔒 HEAD · <sha> <relPath>
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "🔒").FontSize(10.5).TextColor(p.TextDim)
			if dt.Staged {
				ui.Text(c, a.tr("暂存区", "Staged")).FontSize(11.5).Bold().TextColor(p.Text)
			} else {
				ui.Text(c, "HEAD").FontSize(11.5).Bold().TextColor(p.Text)
			}
			if shortSHA != "" && shortSHA != "HEAD" {
				ui.Text(c, "· "+shortSHA).FontSize(11).TextColor(p.TextMuted).FontFeatures("tnum")
			}
			if rel != "" {
				ui.Text(c, rel).FontSize(11).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			}
		})

		// Right half: 工作区 + hunk index + stats + borderless action icons
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			rightLabel := a.tr("工作区", "Working Tree")
			if dt.Staged {
				rightLabel = a.tr("暂存区", "Index")
			}
			ui.Text(c, rightLabel).FontSize(11.5).Bold().TextColor(p.Text)
			ui.Box(c).Grow(1)

			if totalHunks > 0 {
				ui.Textf(c, "%d/%d", dt.FocusHunk+1, totalHunks).FontSize(11).TextColor(p.TextMuted).FontFeatures("tnum")
			}
			if res != nil {
				ui.Textf(c, "+%d", added).FontSize(11).Bold().TextColor(p.GitAdd).FontFeatures("tnum")
				ui.Textf(c, "−%d", deleted).FontSize(11).Bold().TextColor(p.Error).FontFeatures("tnum")
			}

			// Undo / Redo diff operations (works even after the last hunk is reverted/staged!)
			if lastUndo, ok := a.latestDiffUndoFor(rel); ok {
				tip := fmt.Sprintf(a.tr("撤回「%s」(⌘Z)", "Undo %q (⌘Z)"), lastUndo.Label)
				if diffMicroTextBtn(c, p, "dh-undo:"+dt.Key, "↩ "+a.tr("撤回", "Undo"), true, tip) {
					a.undoDiffOp(dt)
				}
			}
			if len(a.diffRedoStack) > 0 {
				if diffMicroTextBtn(c, p, "dh-redo:"+dt.Key, "↪ "+a.tr("重做", "Redo"), false, a.tr("重做上次撤回的差异操作 (⇧⌘Z)", "Redo last undone diff action (⇧⌘Z)")) {
					a.redoDiffOp(dt)
				}
			}

			// Jump to source file
			if rel != "" && a.eng != nil {
				if wincIconBtn(c, p, "dh-open:"+dt.Key, theme.IconOpenExternal, 22, false, false, a.tr("跳转到源文件", "Open source file")) {
					abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(rel)))
					a.openFileTab(abs)
				}
			}

			// Prev / Next hunk
			if totalHunks > 0 {
				if diffMicroTextBtn(c, p, "dh-prev:"+dt.Key, "↑", false, a.tr("上一处改动", "Previous hunk")) {
					dt.FocusHunk = (dt.FocusHunk - 1 + totalHunks) % totalHunks
					if dt.FocusHunk < len(bands) {
						scrollSt.Y = max(0, bands[dt.FocusHunk].ry0-36)
					}
				}
				if diffMicroTextBtn(c, p, "dh-next:"+dt.Key, "↓", false, a.tr("下一处改动", "Next hunk")) {
					dt.FocusHunk = (dt.FocusHunk + 1) % totalHunks
					if dt.FocusHunk < len(bands) {
						scrollSt.Y = max(0, bands[dt.FocusHunk].ry0-36)
					}
				}
			}

			// Fold / Expand unchanged lines toggle
			if wincIconBtn(c, p, "dh-fold:"+dt.Key, theme.IconCollapseAll, 22, allExpanded, false, a.tr("展开/折叠未更改代码", "Expand / collapse unchanged lines")) {
				next := !allExpanded
				dt.ExpandedGaps["fold-all"] = next
				if next && rel != "" {
					a.requestDiffFileLines(rel, dt.Staged)
				}
			}

			// Ignore Whitespace toggle (persists & reloads diff!)
			if diffMicroTextBtn(c, p, "dh-ws:"+dt.Key, "WS", a.cfg.DiffIgnoreWhitespace, a.tr("忽略空白差异 (-w)", "Ignore whitespace (-w)")) {
				a.cfg.DiffIgnoreWhitespace = !a.cfg.DiffIgnoreWhitespace
				a.persistSettings()
				if dt.Key == "__legacy__" {
					a.loadGitDiff(rel, dt.Staged)
				} else {
					a.loadGitDiffIntoTab(dt)
				}
			}

			// Split / Inline toggle (persists a.cfg.DiffStyle!)
			if wincIconBtn(c, p, "dh-split:"+dt.Key, theme.IconSplit, 22, a.diffLayout == 0, false, a.tr("切换并排 / 行内视图", "Toggle Split / Inline view")) {
				if a.diffLayout == 0 {
					a.diffLayout = 1
					a.cfg.DiffStyle = "inline"
				} else {
					a.diffLayout = 0
					a.cfg.DiffStyle = "split"
				}
				a.persistSettings()
			}

			// Blame toggle (persists a.cfg.GutterBlame!)
			if diffMicroTextBtn(c, p, "dh-blame:"+dt.Key, "Blame", a.cfg.GutterBlame, a.tr("在 Diff 左侧显示 Git Blame", "Toggle Git Blame in Diff")) {
				a.cfg.GutterBlame = !a.cfg.GutterBlame
				a.persistSettings()
				if a.cfg.GutterBlame && rel != "" {
					a.ensureBlameForFile(rel)
				}
			}

			// Refresh
			if wincIconBtn(c, p, "dh-ref:"+dt.Key, theme.IconRefresh, 22, false, false, a.tr("刷新差异", "Refresh diff")) {
				if rel != "" && a.gitRepo != nil {
					invalidateDiffFileLines(a.gitRepo.Root(), rel)
				}
				if dt.Key == "__legacy__" {
					a.loadGitDiff(rel, dt.Staged)
				} else {
					a.loadGitDiffIntoTab(dt)
				}
			}

			// Stage / Unstage whole file
			if rel != "" && res != nil && (len(res.Hunks) > 0 || res.Binary) {
				if dt.Staged {
					if diffMicroTextBtn(c, p, "dh-unstage-file:"+dt.Key, a.tr("取消暂存", "Unstage"), false, a.tr("取消暂存此文件", "Unstage file")) {
						targetRel := rel
						var opTab *diffTab
						if dt.Key != "__legacy__" {
							opTab = dt
						}
						a.runDiffGitOp(opTab, targetRel, a.tr("取消暂存 ", "Unstage ")+filepath.Base(targetRel), func(ctx context.Context) error {
							return a.gitRepo.Unstage(ctx, targetRel)
						})
					}
				} else {
					if diffMicroAccentBtn(c, p, "dh-stage-file:"+dt.Key, a.tr("暂存", "Stage"), a.tr("暂存此文件", "Stage file")) {
						targetRel := rel
						var opTab *diffTab
						if dt.Key != "__legacy__" {
							opTab = dt
						}
						a.runDiffGitOp(opTab, targetRel, a.tr("暂存 ", "Stage ")+filepath.Base(targetRel), func(ctx context.Context) error {
							return a.gitRepo.Stage(ctx, targetRel)
						})
					}
				}
			}
		})
	})
}

// --- Multi-File Diff View (All Changes & Stash) ---

func (a *App) renderMultiFileDiffTab(c *ui.Context, p theme.Palette, dt *diffTab) {
	files := dt.MultiFiles
	totalAdded, totalDeleted, totalHunks := 0, 0, 0
	for i := range files {
		totalAdded += files[i].Added
		totalDeleted += files[i].Deleted
		totalHunks += len(files[i].Hunks)
	}
	readOnly := dt.Kind == diffTabStash
	scrollSt := a.diffScrollState(dt.Key)
	allExpanded := dt.ExpandedGaps["fold-all"]

	// Clean 28px Multi-File Diff Sub-Header
	ui.Row(c.Key("diff-multi-hdr:"+dt.Key)).Height(28).FillWidth().Padding(0, 10).Gap(8).
		AlignItems(ui.Center).Background(p.CardBg).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if dt.Kind == diffTabStash {
				theme.DrawIcon(c, theme.IconStash, 12, p.Accent)
				ui.Textf(c, "%s · %s (%d %s)", a.tr("储藏", "Stash"), dt.StashRef, len(files), a.tr("个文件", "files")).
					FontSize(11.5).Bold().TextColor(p.Text)
			} else if dt.Staged {
				theme.DrawIcon(c, theme.IconDiff, 12, p.GitAdd)
				ui.Textf(c, "%s (%d %s)", a.tr("已暂存更改", "Staged Changes"), len(files), a.tr("个文件", "files")).
					FontSize(11.5).Bold().TextColor(p.Text)
			} else {
				theme.DrawIcon(c, theme.IconDiff, 12, p.Accent)
				ui.Textf(c, "%s (%d %s)", a.tr("所有更改", "All Changes"), len(files), a.tr("个文件", "files")).
					FontSize(11.5).Bold().TextColor(p.Text)
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if totalHunks > 0 {
				ui.Textf(c, "%d %s", totalHunks, a.tr("处改动", "hunks")).FontSize(11).TextColor(p.TextMuted).FontFeatures("tnum")
			}
			ui.Textf(c, "+%d", totalAdded).FontSize(11).Bold().TextColor(p.GitAdd).FontFeatures("tnum")
			ui.Textf(c, "−%d", totalDeleted).FontSize(11).Bold().TextColor(p.Error).FontFeatures("tnum")

			if wincIconBtn(c, p, "dm-fold:"+dt.Key, theme.IconCollapseAll, 22, allExpanded, false, a.tr("展开/折叠未更改代码", "Expand / collapse unchanged lines")) {
				next := !allExpanded
				dt.ExpandedGaps["fold-all"] = next
				if next {
					for i := range files {
						a.requestDiffFileLines(files[i].RelPath, dt.Staged)
					}
				}
			}
			if !readOnly {
				if diffMicroTextBtn(c, p, "dm-ws:"+dt.Key, "WS", a.cfg.DiffIgnoreWhitespace, a.tr("忽略空白差异 (-w)", "Ignore whitespace (-w)")) {
					a.cfg.DiffIgnoreWhitespace = !a.cfg.DiffIgnoreWhitespace
					a.persistSettings()
					a.loadGitDiffIntoTab(dt)
				}
			}
			if wincIconBtn(c, p, "dm-split:"+dt.Key, theme.IconSplit, 22, a.diffLayout == 0, false, a.tr("切换并排 / 行内视图", "Toggle Split / Inline view")) {
				if a.diffLayout == 0 {
					a.diffLayout = 1
					a.cfg.DiffStyle = "inline"
				} else {
					a.diffLayout = 0
					a.cfg.DiffStyle = "split"
				}
				a.persistSettings()
			}
			if len(a.diffUndoStack) > 0 {
				last := a.diffUndoStack[len(a.diffUndoStack)-1]
				tip := fmt.Sprintf(a.tr("撤回「%s」(⌘Z)", "Undo %q (⌘Z)"), last.Label)
				if diffMicroTextBtn(c, p, "dm-undo:"+dt.Key, "↩ "+a.tr("撤回", "Undo"), true, tip) {
					a.undoDiffOp(dt)
				}
			}
			if len(a.diffRedoStack) > 0 {
				if diffMicroTextBtn(c, p, "dm-redo:"+dt.Key, "↪ "+a.tr("重做", "Redo"), false, a.tr("重做 (⇧⌘Z)", "Redo (⇧⌘Z)")) {
					a.redoDiffOp(dt)
				}
			}
			if wincIconBtn(c, p, "dm-ref:"+dt.Key, theme.IconRefresh, 22, false, false, a.tr("刷新差异", "Refresh diff")) {
				a.loadGitDiffIntoTab(dt)
			}
			if dt.Kind == diffTabAllChanges && len(files) > 0 {
				if dt.Staged {
					if diffMicroTextBtn(c, p, "dm-unstage-all:"+dt.Key, a.tr("全部取消暂存", "Unstage All"), false, a.tr("取消暂存所有文件", "Unstage all files")) {
						a.runDiffGitOp(dt, "", a.tr("全部取消暂存", "Unstage all"), func(ctx context.Context) error {
							return a.gitRepo.UnstageAll(ctx)
						})
					}
				} else {
					if diffMicroAccentBtn(c, p, "dm-stage-all:"+dt.Key, a.tr("全部暂存", "Stage All"), a.tr("暂存所有更改", "Stage all changes")) {
						a.runDiffGitOp(dt, "", a.tr("全部暂存", "Stage all"), func(ctx context.Context) error {
							return a.gitRepo.StageAll(ctx)
						})
					}
				}
			}
		})
	})

	if dt.Loading && len(files) == 0 {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, a.tr("正在加载所有更改...", "Loading all changes...")).FontSize(12.5).TextColor(p.TextMuted)
		})
		return
	}
	if dt.Err != "" {
		ui.Column(c).Grow(1).Center().Gap(6).Padding(20).Children(func() {
			ui.Text(c, a.tr("差异加载失败", "Failed to load diff")).FontSize(13.5).Bold().TextColor(p.Error)
			ui.Text(c, dt.Err).FontSize(11.5).TextColor(p.TextMuted)
		})
		return
	}
	if len(files) == 0 {
		ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
			ui.Text(c, a.tr("工作区干净，暂无更改", "Working tree is clean")).FontSize(14).Bold().TextColor(p.Text)
			ui.Text(c, a.tr("修改任意文件后，此处将统一汇总展示所有文件差异。", "Modified files will appear here as a unified diff stream.")).
				FontSize(12).TextColor(p.TextMuted)
			if len(a.diffUndoStack) > 0 {
				last := a.diffUndoStack[len(a.diffUndoStack)-1]
				lbl := fmt.Sprintf(a.tr("↩ 撤回「%s」(⌘Z)", "↩ Undo %q (⌘Z)"), last.Label)
				if wincPillBtn(c, p, "dm-empty-undo:"+dt.Key, lbl, true) {
					a.undoDiffOp(dt)
				}
			}
		})
		return
	}

	// Precompute aggregate overview bands across all expanded files.
	type fileEntryPlan struct {
		file      git.FileDiffData
		collapsed bool
		layouts   []diffHunkPlan
		bands     []diffRibbonBand
		height    float32
	}
	plans := make([]fileEntryPlan, len(files))
	var aggBands []diffRibbonBand
	var aggY float32
	for fi := range files {
		f := files[fi]
		collapseKey := "collapse-file:" + f.RelPath
		collapsed := dt.ExpandedGaps[collapseKey]
		aggY += 30 // collapsible file header bar
		ep := fileEntryPlan{file: f, collapsed: collapsed}
		if !collapsed && !f.Binary && len(f.Hunks) > 0 {
			ep.layouts, ep.bands, ep.height = a.planFileDiffLayout(dt, &f, readOnly)
			for _, b := range ep.bands {
				aggBands = append(aggBands, diffRibbonBand{
					hunkIdx: b.hunkIdx,
					kind:    b.kind,
					ly0:     aggY + b.ly0,
					ly1:     aggY + b.ly1,
					ry0:     aggY + b.ry0,
					ry1:     aggY + b.ry1,
				})
			}
			aggY += ep.height
		} else if !collapsed {
			aggY += 28
		}
		plans[fi] = ep
	}
	if aggY < 40 {
		aggY = 40
	}

	ui.Row(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Scroll(c.Key("diff-mscroll:" + dt.Key)).TrackScroll(scrollSt).Grow(1).MinWidth(0).FillHeight().Children(func() {
			ui.Column(c).FillWidth().Padding(0, 0, 28, 0).Children(func() {
				for fi := range plans {
					ep := plans[fi]
					f := ep.file
					collapseKey := "collapse-file:" + f.RelPath

					// Collapsible file header bar
					hdr := ui.Row(c.Key(fmt.Sprintf("mf-hdr-%d:%s", fi, f.RelPath))).
						Height(30).FillWidth().Padding(0, 10).Gap(7).AlignItems(ui.Center).
						Background(p.GroupBg).BorderWidth(1, 0, 1, 0).BorderColor(p.Border).
						Cursor(ui.CursorPointer)
					if hdr.Hovered() {
						hdr.Background(p.Hover)
					}
					var actClicked bool
					hdr.Children(func() {
						chev := theme.IconChevD
						if ep.collapsed {
							chev = theme.IconChevR
						}
						theme.DrawIcon(c, chev, 10, p.TextDim)

						statusCode := f.Status
						if statusCode == "" {
							statusCode = "M"
						}
						statusCol := a.treeGitColor(p, statusCode, false)
						ui.Text(c, statusCode).FontSize(10.5).Bold().TextColor(statusCol).Width(12)
						theme.DrawFileIcon(c, filepath.Base(f.RelPath), p)
						ui.Text(c, f.RelPath).FontSize(11.5).Bold().TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						ui.Textf(c, "+%d", f.Added).FontSize(10.5).Bold().TextColor(p.GitAdd).FontFeatures("tnum")
						ui.Textf(c, "−%d", f.Deleted).FontSize(10.5).Bold().TextColor(p.Error).FontFeatures("tnum")

						if a.eng != nil {
							if wincIconBtn(c, p, fmt.Sprintf("mf-open-%d:%s", fi, f.RelPath), theme.IconOpenExternal, 20, false, false, a.tr("跳转到源文件", "Open source file")) {
								actClicked = true
								abs := filepath.Clean(filepath.Join(a.eng.RootDir(), filepath.FromSlash(f.RelPath)))
								a.openFileTab(abs)
							}
						}
						if dt.Kind == diffTabAllChanges {
							relCopy := f.RelPath
							if dt.Staged {
								if diffMicroTextBtn(c, p, fmt.Sprintf("mf-unstg-%d:%s", fi, f.RelPath), a.tr("取消暂存", "Unstage"), false, a.tr("取消暂存此文件", "Unstage file")) {
									actClicked = true
									a.runDiffGitOp(dt, relCopy, a.tr("取消暂存 ", "Unstage ")+filepath.Base(relCopy), func(ctx context.Context) error {
										return a.gitRepo.Unstage(ctx, relCopy)
									})
								}
							} else {
								if diffMicroAccentBtn(c, p, fmt.Sprintf("mf-stg-%d:%s", fi, f.RelPath), a.tr("暂存", "Stage"), a.tr("暂存此文件", "Stage file")) {
									actClicked = true
									a.runDiffGitOp(dt, relCopy, a.tr("暂存 ", "Stage ")+filepath.Base(relCopy), func(ctx context.Context) error {
										return a.gitRepo.Stage(ctx, relCopy)
									})
								}
							}
						}
					})
					if hdr.Clicked() && !actClicked {
						dt.ExpandedGaps[collapseKey] = !ep.collapsed
					}

					if ep.collapsed {
						continue
					}
					if f.Binary {
						ui.Row(c).Height(28).FillWidth().Padding(0, 16).AlignItems(ui.Center).Background(p.CardBg).Children(func() {
							ui.Text(c, a.tr("二进制文件 · 无法按行显示文本差异", "Binary file — text diff unavailable")).
								FontSize(11).TextColor(p.TextDim)
						})
						continue
					}
					if len(f.Hunks) == 0 {
						continue
					}
					fCopy := f
					if a.diffLayout == 1 {
						a.renderFileInlineDiff(c, p, dt, &fCopy, fi, ep.layouts, readOnly)
					} else {
						a.renderFileSplitBezierDiff(c, p, dt, &fCopy, fi, ep.layouts, ep.bands, ep.height, readOnly)
					}
				}
			})
		})
		a.renderDiffOverviewBar(c, p, "ov:"+dt.Key, aggBands, aggY, -1, scrollSt)
	})
}

// --- Shared Pixel-Exact Layout Planner & Split/Inline Renderers ---

type diffRibbonBand struct {
	hunkIdx int
	kind    string
	ly0     float32
	ly1     float32
	ry0     float32
	ry1     float32
}

type diffGapSpec struct {
	key       string
	count     int
	oldFrom   int // 1-based inclusive
	newFrom   int // 1-based inclusive
	expanded  bool
	oldLines  []string
	newLines  []string
	showLines int
}

type diffHunkPlan struct {
	gapBefore diffGapSpec
	selKey    string
	selCount  int
	selBarH   float32
}

func (a *App) planFileDiffLayout(dt *diffTab, res *git.FileDiffResult, readOnly bool) ([]diffHunkPlan, []diffRibbonBand, float32) {
	const lh = theme.CodeLineHeight
	const selBarH float32 = 28

	allExpanded := dt != nil && dt.ExpandedGaps["fold-all"]
	oldFileLines, newFileLines, linesLoaded := a.peekDiffFileLines(res.RelPath, res.Staged)

	plans := make([]diffHunkPlan, len(res.Hunks))
	bands := make([]diffRibbonBand, 0, len(res.Hunks))
	var lY, rY float32

	for hi, h := range res.Hunks {
		curOldStart := h.OldStart - len(h.CtxBefore)
		curNewStart := h.NewStart - len(h.CtxBefore)
		if curOldStart < 1 {
			curOldStart = 1
		}
		if curNewStart < 1 {
			curNewStart = 1
		}

		var gap diffGapSpec
		if hi == 0 {
			gapCount := min(curOldStart-1, curNewStart-1)
			if gapCount > 0 {
				gap = diffGapSpec{
					key:     fmt.Sprintf("gap:%s:0", res.RelPath),
					count:   gapCount,
					oldFrom: 1,
					newFrom: 1,
				}
			}
		} else {
			prevH := res.Hunks[hi-1]
			prevOldEnd := prevH.OldStart + len(prevH.LeftLines) + len(prevH.CtxAfter) - 1
			prevNewEnd := prevH.NewStart + len(prevH.RightLines) + len(prevH.CtxAfter) - 1
			oldGap := curOldStart - prevOldEnd - 1
			newGap := curNewStart - prevNewEnd - 1
			gapCount := min(oldGap, newGap)
			if gapCount > 0 {
				gap = diffGapSpec{
					key:     fmt.Sprintf("gap:%s:%d", res.RelPath, hi),
					count:   gapCount,
					oldFrom: prevOldEnd + 1,
					newFrom: prevNewEnd + 1,
				}
			}
		}

		if gap.count > 0 {
			isExp := allExpanded || (dt != nil && dt.ExpandedGaps[gap.key])
			gap.expanded = isExp
			if isExp && linesLoaded {
				show := min(gap.count, 500) // safety cap for huge files
				gap.showLines = show
				gap.oldLines = sliceLinesRange(oldFileLines, gap.oldFrom, show)
				gap.newLines = sliceLinesRange(newFileLines, gap.newFrom, show)
				// 1 collapse header row + expanded unchanged lines
				lY += lh + float32(show)*lh
				rY += lh + float32(show)*lh
			} else {
				// Collapsed fold bar row (exact 1 row height)
				lY += lh
				rY += lh
			}
		}

		ctxBeforeH := float32(len(h.CtxBefore)) * lh
		lY += ctxBeforeH
		rY += ctxBeforeH

		selKey := fmt.Sprintf("%s#%d", res.RelPath, hi)
		selCount := 0
		if !readOnly && dt != nil && dt.SelectedLines != nil {
			for _, v := range dt.SelectedLines[selKey] {
				if v {
					selCount++
				}
			}
		}
		var barH float32
		if selCount > 0 {
			barH = selBarH
			lY += barH
			rY += barH
		}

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
		bands = append(bands, diffRibbonBand{
			hunkIdx: hi,
			kind:    h.Kind,
			ly0:     ly0,
			ly1:     lY,
			ry0:     ry0,
			ry1:     rY,
		})

		ctxAfterH := float32(len(h.CtxAfter)) * lh
		lY += ctxAfterH
		rY += ctxAfterH

		plans[hi] = diffHunkPlan{
			gapBefore: gap,
			selKey:    selKey,
			selCount:  selCount,
			selBarH:   barH,
		}
	}

	totalH := max(lY, rY) + 24
	return plans, bands, totalH
}

func sliceLinesRange(lines []string, start1, count int) []string {
	out := make([]string, count)
	for i := 0; i < count; i++ {
		idx := start1 - 1 + i
		if idx >= 0 && idx < len(lines) {
			out[i] = lines[idx]
		}
	}
	return out
}

func (a *App) renderFileSplitBezierDiff(
	c *ui.Context,
	p theme.Palette,
	dt *diffTab,
	res *git.FileDiffResult,
	fileIdx int,
	plans []diffHunkPlan,
	bands []diffRibbonBand,
	totalH float32,
	readOnly bool,
) {
	rel := res.RelPath
	langName, tok := tokenizerForPath(rel)
	font := a.diffCodeFont()
	blames := a.gitBlameByFile[rel]
	blameAt := func(ln int) *git.BlameLine {
		for i := range blames {
			if blames[i].Line == ln {
				return &blames[i]
			}
		}
		return nil
	}

	toggleGap := func(g diffGapSpec) {
		if dt == nil {
			return
		}
		next := !g.expanded
		if !next && dt.ExpandedGaps["fold-all"] {
			dt.ExpandedGaps["fold-all"] = false
		}
		dt.ExpandedGaps[g.key] = next
		if next {
			a.requestDiffFileLines(rel, res.Staged)
		}
	}

	toggleLineSel := func(selKey string, lineIdx int) {
		if dt == nil || readOnly {
			return
		}
		if dt.SelectedLines == nil {
			dt.SelectedLines = make(map[string]map[int]bool)
		}
		m := dt.SelectedLines[selKey]
		if m == nil {
			m = make(map[int]bool)
			dt.SelectedLines[selKey] = m
		}
		if m[lineIdx] {
			delete(m, lineIdx)
		} else {
			m[lineIdx] = true
		}
	}

	selectedSorted := func(selKey string) []int {
		if dt == nil || dt.SelectedLines == nil {
			return nil
		}
		var out []int
		for idx, on := range dt.SelectedLines[selKey] {
			if on {
				out = append(out, idx)
			}
		}
		sort.Ints(out)
		return out
	}

	isLineSelected := func(selKey string, lineIdx int) bool {
		if dt == nil || dt.SelectedLines == nil {
			return false
		}
		return dt.SelectedLines[selKey][lineIdx]
	}

	const centerW float32 = 52
	prefix := fmt.Sprintf("f%d:", fileIdx)

	ui.Row(c.Key(prefix + "split-row")).FillWidth().AlignItems(ui.Start).Children(func() {
		// LEFT PANE (HEAD / Old) — code on left, line number + mini checkbox facing center!
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			for hi, h := range res.Hunks {
				pl := plans[hi]
				if pl.gapBefore.count > 0 {
					a.renderDiffGapRows(c, p, prefix+"lgap", hi, pl.gapBefore, true, langName, tok, font, toggleGap)
				}
				oldCtxStart := max(1, h.OldStart-len(h.CtxBefore))
				for ci, cl := range h.CtxBefore {
					dl := cl
					dl.Num = oldCtxStart + ci
					a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%slcb-%d-%d", prefix, hi, ci),
						dl, "", true, a.cfg.GutterBlame, blameAt(dl.Num), langName, tok, font, false, false, nil)
				}
				if pl.selCount > 0 {
					a.renderDiffSelectionBarLeft(c, p, fmt.Sprintf("%slsel-%d", prefix, hi), dt, pl.selKey, h, pl.selCount)
				}
				if len(h.LeftLines) > 0 {
					for li, ll := range h.LeftLines {
						lineIdx := li
						selKey := pl.selKey
						checked := isLineSelected(selKey, lineIdx)
						a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%sll-%d-%d", prefix, hi, li),
							ll, h.Kind, true, a.cfg.GutterBlame, blameAt(ll.Num), langName, tok, font,
							!readOnly, checked, func() { toggleLineSel(selKey, lineIdx) })
					}
				} else {
					ui.Box(c).Height(2).FillWidth().Background(p.DiffAddEdge)
				}
				oldAfterStart := h.OldStart + len(h.LeftLines)
				for ci, cl := range h.CtxAfter {
					dl := cl
					dl.Num = oldAfterStart + ci
					a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%slca-%d-%d", prefix, hi, ci),
						dl, "", true, a.cfg.GutterBlame, blameAt(dl.Num), langName, tok, font, false, false, nil)
				}
			}
		})

		// CENTER GPU BEZIER RIBBON (52px wide) + » Revert & □/☑ Stage/Unstage Hunk controls!
		ui.Box(c.Key(prefix+"ribbon")).Width(centerW).Height(totalH).Shrink(0).Background(p.CardBg).
			BorderWidth(0, 1, 0, 1).BorderColor(p.Border).Children(func() {
			bandsCopy := append([]diffRibbonBand(nil), bands...)
			canvas := ui.Box(c).Fill()
			canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
				for _, b := range bandsCopy {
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

			if !readOnly {
				for _, b := range bands {
					h := res.Hunks[b.hunkIdx]
					hIdx := b.hunkIdx
					cy := (b.ly0+b.ly1+b.ry0+b.ry1)/4 - 9
					if cy < 2 {
						cy = 2
					}
					ui.Row(c.Key(fmt.Sprintf("%sribctrl-%d", prefix, hIdx))).Absolute().Left(5).Top(cy).Gap(4).Children(func() {
						var opTab *diffTab
						if dt != nil && dt.Key != "__legacy__" {
							opTab = dt
						}
						if !res.Staged {
							// » Revert whole hunk button
							revBtn := ui.Row(c.Key(fmt.Sprintf("%srev-%d", prefix, hIdx))).Width(19).Height(19).Center().
								Radius(4).Background(p.PopupBg).BorderWidth(1).BorderColor(p.PopupBorder).
								Cursor(ui.CursorPointer).Label(a.tr("» 还原此块改动", "» Revert hunk"))
							if revBtn.Hovered() {
								revBtn.BorderColor(p.Accent).Background(p.Hover)
							}
							revBtn.Children(func() {
								ui.Text(c, "»").FontSize(11).Bold().TextColor(p.Accent)
							})
							if revBtn.Clicked() {
								hCopy := h
								a.runDiffGitOp(opTab, rel, a.tr("还原改动块", "Revert hunk"), func(ctx context.Context) error {
									return a.gitRepo.RevertHunk(ctx, rel, hCopy)
								})
							}

							// □/☑ Stage whole hunk button
							stgBtn := ui.Row(c.Key(fmt.Sprintf("%sstgh-%d", prefix, hIdx))).Width(19).Height(19).Center().
								Radius(4).Background(p.PopupBg).BorderWidth(1).BorderColor(p.PopupBorder).
								Cursor(ui.CursorPointer).Label(a.tr("暂存此块改动 (Stage Hunk)", "Stage hunk"))
							if stgBtn.Hovered() {
								stgBtn.BorderColor(p.GitAdd).Background(p.DiffAddBg)
							}
							stgBtn.Children(func() {
								ui.Text(c, "□").FontSize(11).Bold().TextColor(p.GitAdd)
							})
							if stgBtn.Clicked() {
								hCopy := h
								a.runDiffGitOp(opTab, rel, a.tr("暂存改动块", "Stage hunk"), func(ctx context.Context) error {
									return a.gitRepo.StageHunk(ctx, rel, hCopy)
								})
							}
						} else {
							// ☑ Unstage whole hunk button
							unstgBtn := ui.Row(c.Key(fmt.Sprintf("%sunstgh-%d", prefix, hIdx))).Width(20).Height(19).Center().
								Radius(4).Background(p.DiffAddBg).BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.5)).
								Cursor(ui.CursorPointer).Label(a.tr("取消暂存此块 (Unstage Hunk)", "Unstage hunk"))
							if unstgBtn.Hovered() {
								unstgBtn.BorderColor(p.Error).Background(p.DiffDelBg)
							}
							unstgBtn.Children(func() {
								ui.Text(c, "☑").FontSize(11).Bold().TextColor(p.GitAdd)
							})
							if unstgBtn.Clicked() {
								a.runDiffGitOp(opTab, rel, a.tr("取消暂存改动块", "Unstage hunk"), func(ctx context.Context) error {
									return a.gitRepo.UnstageHunk(ctx, rel, hIdx)
								})
							}
						}
					})
				}
			}
		})

		// RIGHT PANE (Working Tree / New) — mini checkbox + line number facing center, code on right!
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			for hi, h := range res.Hunks {
				pl := plans[hi]
				if pl.gapBefore.count > 0 {
					a.renderDiffGapRows(c, p, prefix+"rgap", hi, pl.gapBefore, false, langName, tok, font, toggleGap)
				}
				newCtxStart := max(1, h.NewStart-len(h.CtxBefore))
				for ci, cl := range h.CtxBefore {
					dl := cl
					dl.Num = newCtxStart + ci
					a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%srcb-%d-%d", prefix, hi, ci),
						dl, "", false, false, nil, langName, tok, font, false, false, nil)
				}
				if pl.selCount > 0 {
					a.renderDiffSelectionBarRight(c, p, fmt.Sprintf("%srsel-%d", prefix, hi), dt, rel, hi, res.Staged, pl.selKey, pl.selCount, selectedSorted)
				}
				if len(h.RightLines) > 0 {
					for ri, rl := range h.RightLines {
						lineIdx := len(h.LeftLines) + ri
						selKey := pl.selKey
						checked := isLineSelected(selKey, lineIdx)
						a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%srl-%d-%d", prefix, hi, ri),
							rl, h.Kind, false, false, nil, langName, tok, font,
							!readOnly, checked, func() { toggleLineSel(selKey, lineIdx) })
					}
				} else {
					ui.Box(c).Height(2).FillWidth().Background(p.DiffDelEdge)
				}
				newAfterStart := h.NewStart + len(h.RightLines)
				for ci, cl := range h.CtxAfter {
					dl := cl
					dl.Num = newAfterStart + ci
					a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%srca-%d-%d", prefix, hi, ci),
						dl, "", false, false, nil, langName, tok, font, false, false, nil)
				}
			}
		})
	})
}

func (a *App) renderDiffGapRows(
	c *ui.Context,
	p theme.Palette,
	prefix string,
	hunkIdx int,
	g diffGapSpec,
	isLeft bool,
	langName string,
	tok editor.Tokenizer,
	font ui.Font,
	onToggle func(diffGapSpec),
) {
	label := fmt.Sprintf("%d %s", g.count, a.tr("行未更改", "unchanged lines"))
	if g.expanded {
		label = a.tr("收起 ", "Collapse ") + label
	}
	bar := ui.Row(c.Key(fmt.Sprintf("%s-%d", prefix, hunkIdx))).
		Height(theme.CodeLineHeight).FillWidth().Padding(0, 10).Gap(6).AlignItems(ui.Center).
		Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).
		Cursor(ui.CursorPointer)
	if bar.Hovered() {
		bar.Background(p.Hover)
	}
	bar.Children(func() {
		if isLeft {
			ui.Text(c, label).FontSize(10.5).TextColor(p.TextDim).Grow(1)
			ui.Text(c, "↕").FontSize(11).TextColor(p.TextDim)
		} else {
			ui.Text(c, "↕").FontSize(11).TextColor(p.TextDim)
			ui.Text(c, label).FontSize(10.5).TextColor(p.TextDim).Grow(1)
		}
	})
	if bar.Clicked() && onToggle != nil {
		onToggle(g)
	}

	if g.expanded && g.showLines > 0 {
		lines := g.newLines
		startNum := g.newFrom
		if isLeft {
			lines = g.oldLines
			startNum = g.oldFrom
		}
		for i := 0; i < g.showLines; i++ {
			txt := ""
			if i < len(lines) {
				txt = lines[i]
			}
			dl := git.DiffLine{Num: startNum + i, Text: txt}
			a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%s-exp-%d-%d", prefix, hunkIdx, i),
				dl, "", isLeft, false, nil, langName, tok, font, false, false, nil)
		}
	}
}

func (a *App) renderDiffSelectionBarLeft(c *ui.Context, p theme.Palette, key string, dt *diffTab, selKey string, h git.DiffHunk, selCount int) {
	ui.Row(c.Key(key)).Height(28).FillWidth().Padding(0, 10).Gap(6).AlignItems(ui.Center).
		Background(p.Accent.Alpha(0.10)).BorderWidth(1, 0, 1, 0).BorderColor(p.Accent.Alpha(0.26)).Children(func() {
		ui.Textf(c, a.tr("已选 %d 行", "%d selected"), selCount).FontSize(11).Bold().TextColor(p.Accent).FontFeatures("tnum")
		ui.Box(c).Grow(1)
		total := len(h.LeftLines) + len(h.RightLines)
		if selCount < total {
			if diffMicroTextBtn(c, p, key+"-all", a.tr("全选此块", "Select hunk"), false, "") {
				if dt.SelectedLines[selKey] == nil {
					dt.SelectedLines[selKey] = make(map[int]bool, total)
				}
				for i := 0; i < total; i++ {
					dt.SelectedLines[selKey][i] = true
				}
			}
		}
		if diffMicroTextBtn(c, p, key+"-clr", a.tr("清除", "Clear"), false, "") {
			delete(dt.SelectedLines, selKey)
		}
	})
}

func (a *App) renderDiffSelectionBarRight(
	c *ui.Context,
	p theme.Palette,
	key string,
	dt *diffTab,
	rel string,
	hunkIdx int,
	staged bool,
	selKey string,
	selCount int,
	selectedSorted func(string) []int,
) {
	var opTab *diffTab
	if dt != nil && dt.Key != "__legacy__" {
		opTab = dt
	}
	ui.Row(c.Key(key)).Height(28).FillWidth().Padding(0, 10).Gap(6).AlignItems(ui.Center).
		Background(p.Accent.Alpha(0.10)).BorderWidth(1, 0, 1, 0).BorderColor(p.Accent.Alpha(0.26)).Children(func() {
		if staged {
			if diffMicroAccentBtn(c, p, key+"-unstg", fmt.Sprintf("%s (%d)", a.tr("取消暂存选中", "Unstage Selected"), selCount), "") {
				idxs := selectedSorted(selKey)
				a.runDiffGitOp(opTab, rel, a.tr("取消暂存选中行", "Unstage selected lines"), func(ctx context.Context) error {
					return a.gitRepo.UnstageLines(ctx, rel, hunkIdx, idxs)
				})
			}
		} else {
			if diffMicroAccentBtn(c, p, key+"-stg", fmt.Sprintf("%s (%d)", a.tr("暂存选中", "Stage Selected"), selCount), "") {
				idxs := selectedSorted(selKey)
				a.runDiffGitOp(opTab, rel, a.tr("暂存选中行", "Stage selected lines"), func(ctx context.Context) error {
					return a.gitRepo.StageLines(ctx, rel, hunkIdx, idxs)
				})
			}
			if diffMicroDangerBtn(c, p, key+"-rev", a.tr("回退选中", "Revert Selected")) {
				idxs := selectedSorted(selKey)
				a.runDiffGitOp(opTab, rel, a.tr("回退选中行", "Revert selected lines"), func(ctx context.Context) error {
					return a.gitRepo.RevertLines(ctx, rel, hunkIdx, idxs)
				})
			}
		}
		ui.Box(c).Grow(1)
	})
}

// renderFileInlineDiff renders syntax-highlighted inline (unified) diff with expandable gaps
// and line-level & hunk-level staging/revert controls.
func (a *App) renderFileInlineDiff(
	c *ui.Context,
	p theme.Palette,
	dt *diffTab,
	res *git.FileDiffResult,
	fileIdx int,
	plans []diffHunkPlan,
	readOnly bool,
) {
	rel := res.RelPath
	langName, tok := tokenizerForPath(rel)
	font := a.diffCodeFont()
	prefix := fmt.Sprintf("uf%d:", fileIdx)

	toggleGap := func(g diffGapSpec) {
		if dt == nil {
			return
		}
		next := !g.expanded
		if !next && dt.ExpandedGaps["fold-all"] {
			dt.ExpandedGaps["fold-all"] = false
		}
		dt.ExpandedGaps[g.key] = next
		if next {
			a.requestDiffFileLines(rel, res.Staged)
		}
	}
	toggleLineSel := func(selKey string, lineIdx int) {
		if dt == nil || readOnly {
			return
		}
		if dt.SelectedLines == nil {
			dt.SelectedLines = make(map[string]map[int]bool)
		}
		m := dt.SelectedLines[selKey]
		if m == nil {
			m = make(map[int]bool)
			dt.SelectedLines[selKey] = m
		}
		if m[lineIdx] {
			delete(m, lineIdx)
		} else {
			m[lineIdx] = true
		}
	}
	selectedSorted := func(selKey string) []int {
		if dt == nil || dt.SelectedLines == nil {
			return nil
		}
		var out []int
		for idx, on := range dt.SelectedLines[selKey] {
			if on {
				out = append(out, idx)
			}
		}
		sort.Ints(out)
		return out
	}

	var opTab *diffTab
	if dt != nil && dt.Key != "__legacy__" {
		opTab = dt
	}

	ui.Column(c.Key(prefix+"col")).FillWidth().Padding(0, 0, 20, 0).Children(func() {
		for hi, h := range res.Hunks {
			pl := plans[hi]
			if pl.gapBefore.count > 0 {
				a.renderDiffGapRows(c, p, prefix+"gap", hi, pl.gapBefore, false, langName, tok, font, toggleGap)
			}
			// Compact inline hunk header with hunk-level actions
			if !readOnly {
				ui.Row(c.Key(fmt.Sprintf("%shhdr-%d", prefix, hi))).Height(24).FillWidth().
					Padding(0, 10).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
					BorderWidth(1, 0, 1, 0).BorderColor(p.Border).Children(func() {
					hdrTxt := h.Header
					if hdrTxt == "" {
						hdrTxt = fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldCount, h.NewStart, h.NewCount)
					}
					ui.Text(c, hdrTxt).FontSize(10.5).TextColor(p.TextDim).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if pl.selCount > 0 {
						if res.Staged {
							if diffMicroAccentBtn(c, p, fmt.Sprintf("%sustgsel-%d", prefix, hi), fmt.Sprintf("%s (%d)", a.tr("取消暂存选中", "Unstage Selected"), pl.selCount), "") {
								idxs := selectedSorted(pl.selKey)
								hIdx := hi
								a.runDiffGitOp(opTab, rel, a.tr("取消暂存选中行", "Unstage selected lines"), func(ctx context.Context) error {
									return a.gitRepo.UnstageLines(ctx, rel, hIdx, idxs)
								})
							}
						} else {
							if diffMicroAccentBtn(c, p, fmt.Sprintf("%sstgsel-%d", prefix, hi), fmt.Sprintf("%s (%d)", a.tr("暂存选中", "Stage Selected"), pl.selCount), "") {
								idxs := selectedSorted(pl.selKey)
								hIdx := hi
								a.runDiffGitOp(opTab, rel, a.tr("暂存选中行", "Stage selected lines"), func(ctx context.Context) error {
									return a.gitRepo.StageLines(ctx, rel, hIdx, idxs)
								})
							}
							if diffMicroDangerBtn(c, p, fmt.Sprintf("%srevsel-%d", prefix, hi), a.tr("回退选中", "Revert Selected")) {
								idxs := selectedSorted(pl.selKey)
								hIdx := hi
								a.runDiffGitOp(opTab, rel, a.tr("回退选中行", "Revert selected lines"), func(ctx context.Context) error {
									return a.gitRepo.RevertLines(ctx, rel, hIdx, idxs)
								})
							}
						}
					}
					if res.Staged {
						if diffMicroTextBtn(c, p, fmt.Sprintf("%suh-%d", prefix, hi), a.tr("取消暂存块", "Unstage Hunk"), false, "") {
							hIdx := hi
							a.runDiffGitOp(opTab, rel, a.tr("取消暂存改动块", "Unstage hunk"), func(ctx context.Context) error {
								return a.gitRepo.UnstageHunk(ctx, rel, hIdx)
							})
						}
					} else {
						if diffMicroTextBtn(c, p, fmt.Sprintf("%srh-%d", prefix, hi), "» "+a.tr("还原块", "Revert"), false, "") {
							hCopy := h
							a.runDiffGitOp(opTab, rel, a.tr("还原改动块", "Revert hunk"), func(ctx context.Context) error {
								return a.gitRepo.RevertHunk(ctx, rel, hCopy)
							})
						}
						if diffMicroTextBtn(c, p, fmt.Sprintf("%ssh-%d", prefix, hi), "+ "+a.tr("暂存块", "Stage"), false, "") {
							hCopy := h
							a.runDiffGitOp(opTab, rel, a.tr("暂存改动块", "Stage hunk"), func(ctx context.Context) error {
								return a.gitRepo.StageHunk(ctx, rel, hCopy)
							})
						}
					}
				})
			}

			for ci, cl := range h.CtxBefore {
				a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%sucb-%d-%d", prefix, hi, ci),
					cl, "", false, false, nil, langName, tok, font, false, false, nil)
			}
			for li, ll := range h.LeftLines {
				lineIdx := li
				selKey := pl.selKey
				checked := dt != nil && dt.SelectedLines != nil && dt.SelectedLines[selKey][lineIdx]
				a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%sul-%d-%d", prefix, hi, li),
					ll, "del", false, false, nil, langName, tok, font,
					!readOnly, checked, func() { toggleLineSel(selKey, lineIdx) })
			}
			for ri, rl := range h.RightLines {
				lineIdx := len(h.LeftLines) + ri
				selKey := pl.selKey
				checked := dt != nil && dt.SelectedLines != nil && dt.SelectedLines[selKey][lineIdx]
				a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%sur-%d-%d", prefix, hi, ri),
					rl, "add", false, false, nil, langName, tok, font,
					!readOnly, checked, func() { toggleLineSel(selKey, lineIdx) })
			}
			for ci, cl := range h.CtxAfter {
				a.diffSyntaxCodeRow(c, p, fmt.Sprintf("%suca-%d-%d", prefix, hi, ci),
					cl, "", false, false, nil, langName, tok, font, false, false, nil)
			}
		}
	})
}

// renderDiffOverviewBar paints Winc's 8px vertical Diff Overview Bar docked to the right edge
// with proportional green/blue/red hunk ticks and click-to-scroll.
func (a *App) renderDiffOverviewBar(
	c *ui.Context,
	p theme.Palette,
	key string,
	bands []diffRibbonBand,
	totalH float32,
	focusHunk int,
	scrollSt *ui.ScrollState,
) {
	bar := ui.Box(c.Key(key)).Width(8).FillHeight().Shrink(0).Background(p.CardBg).Cursor(ui.CursorPointer)
	bounds := bar.Bounds()
	if (bar.Clicked() || bar.Pressed()) && bounds.H > 0 && scrollSt != nil {
		if _, py, ok := bar.PointerPosition(); ok {
			ratio := py / bounds.H
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
			if scrollSt.MaxY > 0 {
				scrollSt.Y = ratio * scrollSt.MaxY
			} else if totalH > 0 {
				scrollSt.Y = ratio * totalH
			}
		}
	}

	type tick struct {
		y0   float32
		y1   float32
		col  ui.Color
		bold bool
	}
	ticks := make([]tick, 0, len(bands))
	if totalH > 0 {
		for _, b := range bands {
			y0 := min(b.ly0, b.ry0) / totalH
			y1 := max(b.ly1, b.ry1) / totalH
			col := p.GitMod
			switch b.kind {
			case "add":
				col = p.GitAdd
			case "del":
				col = p.GitDel
			}
			ticks = append(ticks, tick{
				y0:   y0,
				y1:   y1,
				col:  col,
				bold: b.hunkIdx == focusHunk,
			})
		}
	}

	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		if r.H <= 0 || len(ticks) == 0 {
			return
		}
		for _, tk := range ticks {
			ty := r.Y + tk.y0*r.H
			th := max(float32(4), (tk.y1-tk.y0)*r.H)
			if ty+th > r.Y+r.H {
				th = max(2, r.Y+r.H-ty)
			}
			cDraw := tk.col.Alpha(0.78)
			w := float32(3)
			x := r.X + 2.5
			if tk.bold {
				cDraw = tk.col
				w = 4
				x = r.X + 2
			}
			pt.Fill(ui.Rect{X: x, Y: ty, W: w, H: th}, cDraw, 1.5)
		}
	})
}

// --- Legacy Entry Point (a.page == 1 && a.activeDiffKey == "") ---

var (
	legacyDiffTabMu  sync.Mutex
	legacyDiffTabMap = make(map[*App]*diffTab, 8)
)

func (a *App) legacyDiffTabState(rel string, staged bool) *diffTab {
	legacyDiffTabMu.Lock()
	defer legacyDiffTabMu.Unlock()
	dt := legacyDiffTabMap[a]
	if dt == nil || dt.RelPath != rel || dt.Staged != staged {
		if len(legacyDiffTabMap) > 32 {
			clear(legacyDiffTabMap)
		}
		dt = &diffTab{
			Key:           "__legacy__",
			Kind:          diffTabFile,
			Title:         filepath.Base(rel),
			RelPath:       rel,
			Staged:        staged,
			ExpandedGaps:  make(map[string]bool),
			SelectedLines: make(map[string]map[int]bool),
		}
		legacyDiffTabMap[a] = dt
	}
	dt.Result = a.gitDiffResult
	dt.FocusHunk = a.gitDiffFocusHunk
	return dt
}

// wincBezierDiffView renders Winc's signature Side-by-Side Bezier Ribbon Git Diff
// even when triggered via legacy a.page == 1 without an explicit diffTab entry.
func (a *App) wincBezierDiffView(c *ui.Context, p theme.Palette, tab *editorTab) {
	rel := a.gitDiffRelPath
	if tab != nil {
		tabRel := filepath.ToSlash(tab.doc.RelPath)
		if rel != tabRel {
			rel = tabRel
			a.loadGitDiff(rel, false)
		}
	}
	dt := a.legacyDiffTabState(rel, a.gitDiffStaged)
	a.diffTabView(c, p, dt)
	a.gitDiffFocusHunk = dt.FocusHunk
}

// --- Syntax-Highlighted Diff Code Row + Mini Line Checkbox ---

func (a *App) diffSyntaxCodeRow(
	c *ui.Context,
	p theme.Palette,
	key string,
	dl git.DiffLine,
	kind string,
	numOnRight bool,
	showBlame bool,
	bl *git.BlameLine,
	langName string,
	tok editor.Tokenizer,
	font ui.Font,
	selectable bool,
	checked bool,
	onToggleCheck func(),
) {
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
	if checked {
		row.Background(p.Accent.Alpha(0.18))
	}

	renderCheckbox := func() {
		ui.Row(c).Width(16).Shrink(0).Center().Children(func() {
			if !selectable {
				return
			}
			cb := ui.Row(c.Key(key + ":chk")).Width(13).Height(13).Center().Radius(3).
				BorderWidth(1).Cursor(ui.CursorPointer)
			if checked {
				cb.Background(p.AccentFill).BorderColor(p.Accent)
			} else if cb.Hovered() {
				cb.Background(p.Hover).BorderColor(p.Accent)
			} else {
				cb.BorderColor(p.TextDim.Alpha(0.65))
			}
			cb.Children(func() {
				if checked {
					theme.DrawIcon(c, theme.IconCheck, 8.5, p.OnAccent)
				}
			})
			if cb.Clicked() && onToggleCheck != nil {
				onToggleCheck()
			}
		})
	}

	renderNum := func() {
		ui.Row(c).Width(36).Shrink(0).Padding(0, 5).Justify(ui.End).Children(func() {
			if dl.Num > 0 {
				numCol := p.Gutter
				if kind != "" {
					numCol = p.GutterCur
				}
				ui.Textf(c, "%d", dl.Num).FontSize(10.5).TextColor(numCol).FontFeatures("tnum")
			}
		})
	}

	renderCode := func() {
		ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8).AlignItems(ui.Center).Clip().Children(func() {
			renderSyntaxDiffLineNamed(c, p, langName, tok, dl.Text, dl.Spans, wordBg, font)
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
					ui.Text(c, bl.Author).FontSize(10).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(c, bl.TimeAgo).FontSize(10).TextColor(p.TextDim).SingleLine()
				}
			})
		}
		if numOnRight {
			renderCode()
			renderNum()
			renderCheckbox()
		} else {
			renderCheckbox()
			renderNum()
			renderCode()
		}
	})
}

// diffCodeRow preserved for backward compatibility with any external caller.
func (a *App) diffCodeRow(c *ui.Context, p theme.Palette, key string, dl git.DiffLine, kind string, numOnRight bool, showBlame bool, bl *git.BlameLine) {
	langName, tok := tokenizerForPath(a.gitDiffRelPath)
	a.diffSyntaxCodeRow(c, p, key, dl, kind, numOnRight, showBlame, bl, langName, tok, a.diffCodeFont(), false, false, nil)
}

func wincDiffFoldRow(c *ui.Context, p theme.Palette, key string) {
	ui.Row(c.Key(key)).Height(theme.CodeLineHeight).FillWidth().Center().Background(p.GroupBg).
		BorderWidth(1, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Text(c, "↕  "+tr("已折叠未变更代码", "Collapsed unchanged lines")).FontSize(10.5).TextColor(p.TextDim)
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

func diffMicroTextBtn(c *ui.Context, p theme.Palette, key, label string, active bool, tip string) bool {
	btn := ui.Row(c.Key(key)).Height(20).Padding(0, 6).Center().Radius(theme.RadiusRow).
		Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if tip != "" {
		btn.Label(tip)
	}
	fg := p.TextMuted
	if active {
		btn.Background(p.CurrentFile)
		fg = p.Accent
	} else if btn.Hovered() {
		btn.Background(p.Hover)
		fg = p.Text
	}
	btn.Children(func() {
		t := ui.Text(c, label).FontSize(10.5).TextColor(fg).SingleLine()
		if active {
			t.Bold()
		}
	})
	return btn.Clicked()
}

func diffMicroAccentBtn(c *ui.Context, p theme.Palette, key, label, tip string) bool {
	btn := ui.Row(c.Key(key)).Height(20).Padding(0, 8).Center().Radius(theme.RadiusRow).
		Background(p.AccentFill).Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if tip != "" {
		btn.Label(tip)
	}
	if btn.Hovered() {
		btn.Background(p.Accent)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(10.5).Bold().TextColor(p.OnAccent).SingleLine()
	})
	return btn.Clicked()
}

func diffMicroDangerBtn(c *ui.Context, p theme.Palette, key, label string) bool {
	btn := ui.Row(c.Key(key)).Height(20).Padding(0, 8).Center().Radius(theme.RadiusRow).
		Background(p.Error.Alpha(0.14)).BorderWidth(1).BorderColor(p.Error.Alpha(0.38)).
		Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
	if btn.Hovered() {
		btn.Background(p.Error.Alpha(0.24))
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(10.5).Bold().TextColor(p.Error).SingleLine()
	})
	return btn.Clicked()
}
