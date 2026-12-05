package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"

	"gode/internal/dap"
	"gode/internal/gotools"
	"gode/internal/lsp"
)

// Document holds the live editor.Buffer (shared directly with MyGo's ui/editor)
// alongside its on-disk baseline buffer for DiffView and LSP sync tracking.
type Document struct {
	AbsPath    string
	RelPath    string
	URI        string
	LanguageID string

	Original *editor.Buffer // Baseline on-disk text for gutter diff & DiffView
	Buffer   *editor.Buffer // Live editable buffer shared by GUI and MCP

	mu              sync.Mutex
	lspOpened       bool
	lspVersion      int
	lastSyncedVer   uint64
}

// Engine is the core IDE workspace engine. It can run embedded inside the MyGo
// GUI process (serving both GUI and bridged MCP clients) or standalone in
// headless `--mcp` mode.
type Engine struct {
	rootDir string
	mode    string // "gui" or "headless"

	mu          sync.RWMutex
	docs        map[string]*Document               // keyed by clean abs path
	diags       map[string][]lsp.Diagnostic        // keyed by clean abs path
	compCache   map[string][]lsp.CompletionItem    // keyed by clean abs path
	breakpoints map[string]map[int]Breakpoint      // absPath -> 1-based line -> Breakpoint
	aiEdited    map[string]bool                    // absPath -> modified by MCP AI agent
	activeFile  string
	cursorLine  int // 1-based
	cursorCol   int // 1-based

	lspMu     sync.RWMutex
	lspClient *lsp.Client
	lspStatus string

	dapMu     sync.RWMutex
	dapClient *dap.Client
	lastDebug dap.Snapshot

	toolsMu     sync.RWMutex
	lastTests   *gotools.TestReport
	lastProfile *gotools.ProfileReport

	mcpMu             sync.Mutex
	guiAttached       bool
	mcpMode           string
	mcpSessionAllowed bool
	mcpAllowedTools   map[string]bool
	agentActiveTool   string
	mcpLogs           []MCPCallRecord
	pendingPerm       *pendingPermission
	permSeq           uint64
	permTimeout       time.Duration

	listenersMu       sync.RWMutex
	onChange          func()
	onNavigate        func(absPath string, line, col int)
	onWorkspaceChange func(WorkspaceChange)

	watchMu   sync.Mutex
	watchStop chan struct{}
}

// New creates a workspace Engine rooted at rootDir.
func New(rootDir string, mode string) (*Engine, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("stat workspace root: %w", err)
	}
	if !info.IsDir() {
		absRoot = filepath.Dir(absRoot)
	}
	if mode == "" {
		mode = "headless"
	}
	return &Engine{
		rootDir:     absRoot,
		mode:        mode,
		docs:        make(map[string]*Document),
		diags:       make(map[string][]lsp.Diagnostic),
		compCache:   make(map[string][]lsp.CompletionItem),
		breakpoints: make(map[string]map[int]Breakpoint),
		aiEdited:    make(map[string]bool),
		lspStatus:   "starting",
	}, nil
}

// RootDir returns the absolute workspace root directory.
func (e *Engine) RootDir() string { return e.rootDir }

// SetHooks registers UI callbacks invoked when state changes or MCP requests navigation.
func (e *Engine) SetHooks(onChange func(), onNavigate func(absPath string, line, col int)) {
	e.listenersMu.Lock()
	e.onChange = onChange
	e.onNavigate = onNavigate
	e.listenersMu.Unlock()
}

func (e *Engine) notifyChange() {
	e.listenersMu.RLock()
	fn := e.onChange
	e.listenersMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (e *Engine) notifyNavigate(absPath string, line, col int) {
	e.listenersMu.RLock()
	fn := e.onNavigate
	e.listenersMu.RUnlock()
	if fn != nil {
		fn(absPath, line, col)
	}
}

// StartLSP launches gopls (or the configured LSP server) for the workspace.
func (e *Engine) StartLSP(ctx context.Context, cfg lsp.ServerConfig) error {
	e.setLSPStatus("starting")
	client, err := lsp.Start(ctx, cfg, e.rootDir, e.handleDiagnostics, e.setLSPStatus)
	if err != nil {
		e.setLSPStatus("unavailable: " + err.Error())
		return err
	}
	// Wire server-initiated workspace/applyEdit so gopls refactors (Extract Function,
	// Extract Variable, Fill Struct, Inline Call, Add Import) take effect live!
	client.SetApplyEditHandler(func(edit lsp.WorkspaceEdit) error {
		_, applyErr := e.ApplyWorkspaceEdit(context.Background(), &edit)
		if applyErr == nil {
			e.notifyChange()
		}
		return applyErr
	})
	e.lspMu.Lock()
	e.lspClient = client
	e.lspStatus = client.ReadyStatus()
	e.lspMu.Unlock()

	// Sync any documents that were opened before gopls finished initializing.
	e.mu.RLock()
	docs := make([]*Document, 0, len(e.docs))
	for _, d := range e.docs {
		docs = append(docs, d)
	}
	e.mu.RUnlock()
	for _, d := range docs {
		e.syncDocToLSP(d)
	}
	e.notifyChange()
	return nil
}

// Close shuts down background language servers, file watcher, and debuggers.
func (e *Engine) Close() error {
	e.StopWatcher()
	e.dapMu.Lock()
	dc := e.dapClient
	e.dapClient = nil
	e.dapMu.Unlock()
	if dc != nil {
		_ = dc.Close()
	}

	e.lspMu.Lock()
	c := e.lspClient
	e.lspClient = nil
	e.lspMu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

func (e *Engine) setLSPStatus(status string) {
	e.lspMu.Lock()
	e.lspStatus = status
	e.lspMu.Unlock()
	e.notifyChange()
}

// LSPStatus returns the current human-readable status of gopls.
func (e *Engine) LSPStatus() string {
	e.lspMu.RLock()
	defer e.lspMu.RUnlock()
	return e.lspStatus
}

func (e *Engine) getLSP() *lsp.Client {
	e.lspMu.RLock()
	defer e.lspMu.RUnlock()
	return e.lspClient
}

func (e *Engine) handleDiagnostics(uri string, diags []lsp.Diagnostic) {
	absPath := filepath.Clean(lsp.URIToPath(uri))
	e.mu.Lock()
	if len(diags) == 0 {
		delete(e.diags, absPath)
	} else {
		e.diags[absPath] = slices.Clone(diags)
	}
	e.mu.Unlock()
	e.notifyChange()
}

// ResolvePath resolves either a workspace-relative or absolute path safely.
func (e *Engine) ResolvePath(path string) (string, string, error) {
	if strings.TrimSpace(path) == "" {
		return "", "", errors.New("path is empty")
	}
	var abs string
	if filepath.IsAbs(path) {
		abs = filepath.Clean(path)
	} else {
		abs = filepath.Clean(filepath.Join(e.rootDir, path))
	}
	rel, err := filepath.Rel(e.rootDir, abs)
	if err != nil {
		rel = abs
	}
	return abs, filepath.ToSlash(rel), nil
}

// SetActiveCursor records the active file and 1-based cursor position from the GUI.
func (e *Engine) SetActiveCursor(absPath string, line, col int) {
	e.mu.Lock()
	e.activeFile = filepath.Clean(absPath)
	e.cursorLine = line
	e.cursorCol = col
	e.mu.Unlock()
}

// GetOrOpenDocument loads a file into a shared Document (with editor.Buffer) and
// notifies gopls via textDocument/didOpen if applicable.
func (e *Engine) GetOrOpenDocument(path string) (*Document, error) {
	abs, rel, err := e.ResolvePath(path)
	if err != nil {
		return nil, err
	}

	e.mu.RLock()
	if doc, ok := e.docs[abs]; ok {
		e.mu.RUnlock()
		return doc, nil
	}
	e.mu.RUnlock()

	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rel, err)
	}
	text := string(data)
	orig := editor.NewBuffer(text)
	buf := editor.NewBuffer(text)
	lang := editor.LanguageForText(filepath.Base(abs), text)
	if lang != nil {
		orig.SetLanguage(lang)
		buf.SetLanguage(lang)
	}

	doc := &Document{
		AbsPath:    abs,
		RelPath:    rel,
		URI:        lsp.PathToURI(abs),
		LanguageID: detectLanguageID(abs),
		Original:   orig,
		Buffer:     buf,
	}

	e.mu.Lock()
	if existing, ok := e.docs[abs]; ok {
		e.mu.Unlock()
		return existing, nil
	}
	e.docs[abs] = doc
	if e.activeFile == "" {
		e.activeFile = abs
		e.cursorLine = 1
		e.cursorCol = 1
	}
	e.mu.Unlock()

	e.syncDocToLSP(doc)
	return doc, nil
}

// SyncDocument pushes buffer edits to gopls if the Buffer.Version() changed.
func (e *Engine) SyncDocument(doc *Document) {
	if doc == nil {
		return
	}
	e.syncDocToLSP(doc)
}

func (e *Engine) syncDocToLSP(doc *Document) {
	client := e.getLSP()
	if client == nil || (doc.LanguageID != "go" && doc.LanguageID != "go.mod" && doc.LanguageID != "go.work") {
		return
	}

	doc.mu.Lock()
	defer doc.mu.Unlock()

	ver := doc.Buffer.Version()
	if !doc.lspOpened {
		doc.lspVersion = 1
		doc.lastSyncedVer = ver
		doc.lspOpened = true
		_ = client.DidOpen(doc.URI, doc.LanguageID, doc.lspVersion, doc.Buffer.String())
		return
	}
	if ver == doc.lastSyncedVer {
		return
	}
	doc.lspVersion++
	doc.lastSyncedVer = ver
	_ = client.DidChange(doc.URI, doc.lspVersion, doc.Buffer.String())
}

// EditorDiagnostics converts cached LSP diagnostics for a document into
// MyGo ui/editor.Diagnostic slices ready for State.SetDiagnostics.
func (e *Engine) EditorDiagnostics(doc *Document) []editor.Diagnostic {
	if doc == nil {
		return nil
	}
	e.mu.RLock()
	raw := slices.Clone(e.diags[doc.AbsPath])
	e.mu.RUnlock()

	if len(raw) == 0 {
		return nil
	}
	out := make([]editor.Diagnostic, 0, len(raw))
	for _, d := range raw {
		start := lspPosToOffset(doc.Buffer, d.Range.Start)
		end := lspPosToOffset(doc.Buffer, d.Range.End)
		if end <= start {
			end = min(start+1, doc.Buffer.Len())
		}
		out = append(out, editor.Diagnostic{
			Start:    start,
			End:      end,
			Severity: mapEditorSeverity(d.Severity),
			Message:  d.Message,
			Source:   d.Source,
		})
	}
	return out
}

// Complete queries gopls for code completion at a byte offset in doc and maps
// the result directly to MyGo editor.Completion items.
func (e *Engine) Complete(ctx context.Context, doc *Document, offset int) ([]editor.Completion, error) {
	client := e.getLSP()
	if client == nil {
		return nil, errors.New("lsp not ready")
	}
	e.syncDocToLSP(doc)
	pos := offsetToLSPPos(doc.Buffer, offset)
	items, err := client.Completion(ctx, doc.URI, pos)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.compCache[doc.AbsPath] = slices.Clone(items)
	e.mu.Unlock()

	out := make([]editor.Completion, 0, len(items))
	for _, it := range items {
		comp := editor.Completion{
			Label:         it.Label,
			Detail:        it.Detail,
			Kind:          mapCompletionKind(it.Kind),
			Documentation: it.DocumentationText(),
			FilterText:    it.FilterText,
		}
		insert := it.InsertText
		if it.TextEdit != nil && it.TextEdit.NewText != "" {
			insert = it.TextEdit.NewText
		}
		if it.InsertTextFormat == 2 && insert != "" {
			if snip, err := editor.ParseSnippet(insert); err == nil {
				comp.Snippet = snip
			} else {
				comp.Insert = insert
			}
		} else if insert != "" {
			comp.Insert = insert
		}
		out = append(out, comp)
	}
	return out, nil
}

// HoverAtOffset queries gopls hover at a byte offset for GUI display.
func (e *Engine) HoverAtOffset(ctx context.Context, doc *Document, offset int) (text string, start, end int, err error) {
	client := e.getLSP()
	if client == nil {
		return "", 0, 0, errors.New("lsp not ready")
	}
	e.syncDocToLSP(doc)
	pos := offsetToLSPPos(doc.Buffer, offset)
	h, err := client.Hover(ctx, doc.URI, pos)
	if err != nil || h == nil {
		return "", 0, 0, err
	}
	txt := h.PlainText()
	if txt == "" {
		return "", 0, 0, nil
	}
	if h.Range != nil {
		start = lspPosToOffset(doc.Buffer, h.Range.Start)
		end = lspPosToOffset(doc.Buffer, h.Range.End)
	} else {
		start, end = offset, min(offset+1, doc.Buffer.Len())
	}
	return txt, start, end, nil
}

// DefinitionAtOffset queries gopls definition at a byte offset for Cmd+Click/F12.
func (e *Engine) DefinitionAtOffset(ctx context.Context, doc *Document, offset int) ([]LocationInfo, error) {
	pos := offsetToLSPPos(doc.Buffer, offset)
	return e.Definition(ctx, doc.AbsPath, pos.Line+1, pos.Character+1)
}

// ImplementationsAtOffset queries gopls implementations at a byte offset.
func (e *Engine) ImplementationsAtOffset(ctx context.Context, doc *Document, offset int) ([]LocationInfo, error) {
	pos := offsetToLSPPos(doc.Buffer, offset)
	return e.Implementations(ctx, doc.AbsPath, pos.Line+1, pos.Character+1)
}

// SmartDefinitionAtOffset performs Winc/GoLand-style smart navigation:
//   - For concrete funcs/methods/types/vars: jumps directly to definition.
//   - For Go interface types or interface methods: queries implementations,
//     filters out the interface declaration itself, prioritizes production
//     implementations over *_test.go / mocks, and jumps straight to the
//     implementation when unambiguous (or returns Choices when multiple exist).
func (e *Engine) SmartDefinitionAtOffset(ctx context.Context, doc *Document, offset int) (*SmartNavResult, error) {
	pos := offsetToLSPPos(doc.Buffer, offset)
	line, col := pos.Line+1, pos.Character+1

	defs, err := e.Definition(ctx, doc.AbsPath, line, col)
	if err != nil {
		return nil, err
	}
	if len(defs) == 0 {
		return &SmartNavResult{}, nil
	}

	def := defs[0]
	isSelfDef := filepath.Clean(def.Path) == filepath.Clean(doc.AbsPath) && def.Line == line
	if doc.LanguageID != "go" || !e.isGoInterfaceLocation(def.Path, def.Line) {
		return &SmartNavResult{Direct: &def, IsSelfDeclaration: isSelfDef}, nil
	}

	impls, implErr := e.Implementations(ctx, doc.AbsPath, line, col)
	if implErr != nil || len(impls) == 0 {
		return &SmartNavResult{Direct: &def, IsSelfDeclaration: isSelfDef}, nil
	}

	var prodImpls []LocationInfo
	var testImpls []LocationInfo
	seen := make(map[string]bool)
	defKey := fmt.Sprintf("%s:%d", filepath.Clean(def.Path), def.Line)
	seen[defKey] = true

	for _, loc := range impls {
		key := fmt.Sprintf("%s:%d", filepath.Clean(loc.Path), loc.Line)
		if seen[key] {
			continue
		}
		seen[key] = true
		// Skip other interface declarations (e.g. embedded super-interfaces).
		if e.isGoInterfaceLocation(loc.Path, loc.Line) {
			continue
		}
		if isTestOrMockPath(loc.RelPath) {
			testImpls = append(testImpls, loc)
		} else {
			prodImpls = append(prodImpls, loc)
		}
	}

	// Single unambiguous production implementation -> jump directly!
	if len(prodImpls) == 1 {
		target := prodImpls[0]
		return &SmartNavResult{Direct: &target, ResolvedToImpl: true}, nil
	}
	// No production impls, single test impl -> jump directly!
	if len(prodImpls) == 0 && len(testImpls) == 1 {
		target := testImpls[0]
		return &SmartNavResult{Direct: &target, ResolvedToImpl: true}, nil
	}
	// No concrete implementations found -> fall back to interface definition.
	if len(prodImpls) == 0 && len(testImpls) == 0 {
		return &SmartNavResult{Direct: &def}, nil
	}

	// Multiple implementations -> return ordered choices for picker UI.
	choices := make([]NavChoice, 0, len(prodImpls)+len(testImpls)+1)
	for _, loc := range prodImpls {
		choices = append(choices, NavChoice{Location: loc, Kind: "impl"})
	}
	for _, loc := range testImpls {
		choices = append(choices, NavChoice{Location: loc, Kind: "test"})
	}
	choices = append(choices, NavChoice{Location: def, Kind: "interface"})
	return &SmartNavResult{Choices: choices, ResolvedToImpl: true}, nil
}

func (e *Engine) isGoInterfaceLocation(absPath string, oneBasedLine int) bool {
	if strings.ToLower(filepath.Ext(absPath)) != ".go" || oneBasedLine < 1 {
		return false
	}
	var lines []string
	e.mu.RLock()
	doc, ok := e.docs[filepath.Clean(absPath)]
	e.mu.RUnlock()
	if ok {
		lines = strings.Split(doc.Buffer.String(), "\n")
	} else {
		data, err := os.ReadFile(absPath)
		if err != nil {
			return false
		}
		lines = strings.Split(string(data), "\n")
	}
	if oneBasedLine > len(lines) {
		return false
	}
	trimmed := strings.TrimSpace(lines[oneBasedLine-1])
	if trimmed == "" ||
		strings.HasPrefix(trimmed, "func ") ||
		strings.HasPrefix(trimmed, "var ") ||
		strings.HasPrefix(trimmed, "const ") ||
		strings.HasPrefix(trimmed, "package ") ||
		strings.HasPrefix(trimmed, "import ") {
		return false
	}
	if strings.HasPrefix(trimmed, "type ") {
		return strings.Contains(trimmed, " interface")
	}
	// Interface method declaration sits inside an enclosing `interface {` block.
	depth := 0
	for i := oneBasedLine - 2; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if idx := strings.Index(l, "//"); idx >= 0 {
			l = strings.TrimSpace(l[:idx])
		}
		depth += strings.Count(l, "}")
		depth -= strings.Count(l, "{")
		if depth < 0 {
			return strings.Contains(l, "interface")
		}
	}
	return false
}

func isTestOrMockPath(relPath string) bool {
	lower := strings.ToLower(relPath)
	base := filepath.Base(lower)
	if strings.HasSuffix(base, "_test.go") {
		return true
	}
	if strings.Contains(lower, "/mock/") || strings.Contains(lower, "/mocks/") ||
		strings.HasPrefix(base, "mock_") || strings.HasSuffix(base, "_mock.go") ||
		strings.HasPrefix(base, "fake_") || strings.HasSuffix(base, "_fake.go") {
		return true
	}
	return false
}

// BreakpointsForFile returns breakpoints for a given absolute file path.
func (e *Engine) BreakpointsForFile(absPath string) []Breakpoint {
	absPath = filepath.Clean(absPath)
	e.mu.RLock()
	defer e.mu.RUnlock()
	m := e.breakpoints[absPath]
	if len(m) == 0 {
		return nil
	}
	out := make([]Breakpoint, 0, len(m))
	for _, bp := range m {
		out = append(out, bp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

// DiagnosticCounts returns total (errors, warnings) across the workspace.
func (e *Engine) DiagnosticCounts() (errs, warns int) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, list := range e.diags {
		for _, d := range list {
			switch d.Severity {
			case lsp.SeverityError:
				errs++
			case lsp.SeverityWarning:
				warns++
			}
		}
	}
	return errs, warns
}

// --- engine.Service implementation ---

func (e *Engine) ListFiles(_ context.Context, pattern string) ([]FileEntry, error) {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	var entries []FileEntry

	e.mu.RLock()
	docs := make(map[string]*Document, len(e.docs))
	for k, v := range e.docs {
		docs[k] = v
	}
	diags := make(map[string][]lsp.Diagnostic, len(e.diags))
	for k, v := range e.diags {
		diags[k] = v
	}
	e.mu.RUnlock()

	err := filepath.WalkDir(e.rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" {
				return filepath.SkipDir
			}
			// Do not recurse into huge dependency/artifact directories,
			// though top-level entries are still surfaced via ListWorkspaceDirs.
			if name == "node_modules" || name == ".codegraph" {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".DS_Store" {
			return nil
		}
		if isIgnoredBinaryExt(filepath.Ext(name)) {
			return nil
		}
		rel, err := filepath.Rel(e.rootDir, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if pattern != "" && !strings.Contains(strings.ToLower(relSlash), pattern) {
			return nil
		}
		cleanAbs := filepath.Clean(path)
		entry := FileEntry{
			RelPath: relSlash,
			AbsPath: cleanAbs,
		}
		if doc, ok := docs[cleanAbs]; ok {
			entry.Modified = doc.Buffer.Modified()
		}
		for _, dg := range diags[cleanAbs] {
			if dg.Severity == lsp.SeverityError {
				entry.Errors++
			} else if dg.Severity == lsp.SeverityWarning {
				entry.Warnings++
			}
		}
		entries = append(entries, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RelPath < entries[j].RelPath })
	return entries, nil
}

func (e *Engine) ActiveContext(ctx context.Context) (*ActiveContext, error) {
	bps, _ := e.ListBreakpoints(ctx)
	e.mu.RLock()
	openFiles := make([]string, 0, len(e.docs))
	for _, d := range e.docs {
		openFiles = append(openFiles, d.RelPath)
	}
	sort.Strings(openFiles)
	activeRel := ""
	if e.activeFile != "" {
		if rel, err := filepath.Rel(e.rootDir, e.activeFile); err == nil {
			activeRel = filepath.ToSlash(rel)
		} else {
			activeRel = e.activeFile
		}
	}
	line, col := e.cursorLine, e.cursorCol
	e.mu.RUnlock()

	return &ActiveContext{
		RootDir:     e.rootDir,
		ActiveFile:  activeRel,
		CursorLine:  line,
		CursorCol:   col,
		OpenFiles:   openFiles,
		LSPStatus:   e.LSPStatus(),
		Breakpoints: bps,
		Mode:        e.mode,
	}, nil
}

func (e *Engine) OpenFile(_ context.Context, path string, line, col int) (*ReadResult, error) {
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	e.SetActiveCursor(doc.AbsPath, line, col)
	e.notifyNavigate(doc.AbsPath, line, col)
	e.notifyChange()
	return &ReadResult{
		Path:      doc.AbsPath,
		RelPath:   doc.RelPath,
		Content:   doc.Buffer.String(),
		LineCount: doc.Buffer.LineCount(),
		Modified:  doc.Buffer.Modified(),
		Version:   doc.Buffer.Version(),
	}, nil
}

func (e *Engine) ReadFile(_ context.Context, path string, startLine, endLine int) (*ReadResult, error) {
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	total := doc.Buffer.LineCount()
	content := doc.Buffer.String()
	if startLine > 0 || endLine > 0 {
		if startLine < 1 {
			startLine = 1
		}
		if endLine < 1 || endLine > total {
			endLine = total
		}
		if startLine > endLine {
			content = ""
		} else {
			lines := make([]string, 0, endLine-startLine+1)
			for i := startLine - 1; i < endLine && i < total; i++ {
				lines = append(lines, doc.Buffer.Line(i))
			}
			content = strings.Join(lines, "\n")
		}
	}
	return &ReadResult{
		Path:      doc.AbsPath,
		RelPath:   doc.RelPath,
		Content:   content,
		LineCount: total,
		Modified:  doc.Buffer.Modified(),
		Version:   doc.Buffer.Version(),
	}, nil
}

func (e *Engine) EditFile(_ context.Context, req EditRequest) (*EditResult, error) {
	doc, err := e.GetOrOpenDocument(req.Path)
	if err != nil {
		return nil, err
	}

	if req.FullFile {
		doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: req.NewText})
	} else {
		if req.OldText == "" {
			return nil, errors.New("old_text is required unless full_file is true")
		}
		cur := doc.Buffer.String()
		idx := strings.Index(cur, req.OldText)
		if idx < 0 {
			return nil, fmt.Errorf("old_text not found in %s", doc.RelPath)
		}
		doc.Buffer.EditRemote(editor.Edit{
			Start: idx,
			End:   idx + len(req.OldText),
			Text:  req.NewText,
		})
	}

	e.syncDocToLSP(doc)
	e.MarkAgentEdited(doc.AbsPath)
	saved := false
	if req.Save {
		if err := e.saveDocument(doc); err != nil {
			return nil, err
		}
		saved = true
	}
	e.notifyChange()
	return &EditResult{
		Path:     doc.AbsPath,
		RelPath:  doc.RelPath,
		Modified: doc.Buffer.Modified(),
		Saved:    saved,
		Version:  doc.Buffer.Version(),
	}, nil
}

func (e *Engine) SaveFile(_ context.Context, path string) error {
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return err
	}
	if err := e.saveDocument(doc); err != nil {
		return err
	}
	e.notifyChange()
	return nil
}

func (e *Engine) saveDocument(doc *Document) error {
	var sb strings.Builder
	if _, err := doc.Buffer.WriteTo(&sb); err != nil {
		return err
	}
	if err := os.WriteFile(doc.AbsPath, []byte(sb.String()), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", doc.RelPath, err)
	}
	doc.Buffer.MarkSaved()
	doc.Original.Reset(doc.Buffer.String())
	if client := e.getLSP(); client != nil && doc.LanguageID == "go" {
		_ = client.DidSave(doc.URI, doc.Buffer.String())
	}
	return nil
}

func (e *Engine) Diagnostics(_ context.Context, path string) ([]DiagnosticInfo, error) {
	var filterAbs string
	if strings.TrimSpace(path) != "" {
		doc, err := e.GetOrOpenDocument(path)
		if err != nil {
			return nil, err
		}
		e.syncDocToLSP(doc)
		filterAbs = doc.AbsPath
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	var out []DiagnosticInfo
	for abs, list := range e.diags {
		if filterAbs != "" && abs != filterAbs {
			continue
		}
		rel, err := filepath.Rel(e.rootDir, abs)
		if err != nil {
			rel = abs
		}
		rel = filepath.ToSlash(rel)
		for _, d := range list {
			out = append(out, DiagnosticInfo{
				Path:     abs,
				RelPath:  rel,
				Line:     d.Range.Start.Line + 1,
				Col:      d.Range.Start.Character + 1,
				EndLine:  d.Range.End.Line + 1,
				EndCol:   d.Range.End.Character + 1,
				Severity: severityName(d.Severity),
				Source:   d.Source,
				Message:  d.Message,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RelPath != out[j].RelPath {
			return out[i].RelPath < out[j].RelPath
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Col < out[j].Col
	})
	return out, nil
}

func (e *Engine) Hover(ctx context.Context, path string, line, col int) (*HoverInfo, error) {
	client := e.getLSP()
	if client == nil {
		return nil, errors.New("gopls is not running")
	}
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	e.syncDocToLSP(doc)
	pos := lsp.Position{Line: max(0, line-1), Character: max(0, col-1)}
	h, err := client.Hover(ctx, doc.URI, pos)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return &HoverInfo{Text: "", Line: line, Col: col}, nil
	}
	return &HoverInfo{Text: h.PlainText(), Line: line, Col: col}, nil
}

func (e *Engine) Definition(ctx context.Context, path string, line, col int) ([]LocationInfo, error) {
	return e.queryLocations(ctx, path, line, col, func(c *lsp.Client, uri string, pos lsp.Position) ([]lsp.Location, error) {
		return c.Definition(ctx, uri, pos)
	})
}

func (e *Engine) References(ctx context.Context, path string, line, col int, includeDecl bool) ([]LocationInfo, error) {
	return e.queryLocations(ctx, path, line, col, func(c *lsp.Client, uri string, pos lsp.Position) ([]lsp.Location, error) {
		return c.References(ctx, uri, pos, includeDecl)
	})
}

func (e *Engine) Implementations(ctx context.Context, path string, line, col int) ([]LocationInfo, error) {
	return e.queryLocations(ctx, path, line, col, func(c *lsp.Client, uri string, pos lsp.Position) ([]lsp.Location, error) {
		return c.Implementation(ctx, uri, pos)
	})
}

func (e *Engine) queryLocations(ctx context.Context, path string, line, col int, fn func(*lsp.Client, string, lsp.Position) ([]lsp.Location, error)) ([]LocationInfo, error) {
	client := e.getLSP()
	if client == nil {
		return nil, errors.New("gopls is not running")
	}
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	e.syncDocToLSP(doc)
	pos := lsp.Position{Line: max(0, line-1), Character: max(0, col-1)}
	locs, err := fn(client, doc.URI, pos)
	if err != nil {
		return nil, err
	}
	out := make([]LocationInfo, 0, len(locs))
	for _, l := range locs {
		abs := filepath.Clean(lsp.URIToPath(l.URI))
		rel, err := filepath.Rel(e.rootDir, abs)
		if err != nil {
			rel = abs
		}
		out = append(out, LocationInfo{
			Path:    abs,
			RelPath: filepath.ToSlash(rel),
			Line:    l.Range.Start.Line + 1,
			Col:     l.Range.Start.Character + 1,
			Preview: readLinePreview(abs, l.Range.Start.Line),
		})
	}
	return out, nil
}

func (e *Engine) DocumentSymbols(ctx context.Context, path string) ([]SymbolInfo, error) {
	client := e.getLSP()
	if client == nil {
		return nil, errors.New("gopls is not running")
	}
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	e.syncDocToLSP(doc)
	syms, err := client.DocumentSymbols(ctx, doc.URI)
	if err != nil {
		return nil, err
	}
	return convertSymbols(syms), nil
}

func (e *Engine) FormatFile(ctx context.Context, path string) (*EditResult, error) {
	client := e.getLSP()
	if client == nil {
		return nil, errors.New("gopls is not running")
	}
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	e.syncDocToLSP(doc)
	// Organize imports first (GoLand-style auto-import & prune unused imports on format/save).
	_, _ = e.OrganizeImports(ctx, doc)
	edits, err := client.Formatting(ctx, doc.URI, 4, false)
	if err != nil {
		return nil, err
	}
	if len(edits) > 0 {
		bufEdits := make([]editor.Edit, 0, len(edits))
		for _, ed := range edits {
			bufEdits = append(bufEdits, editor.Edit{
				Start: lspPosToOffset(doc.Buffer, ed.Range.Start),
				End:   lspPosToOffset(doc.Buffer, ed.Range.End),
				Text:  ed.NewText,
			})
		}
		// Apply from bottom to top so earlier offsets remain valid.
		sort.Slice(bufEdits, func(i, j int) bool { return bufEdits[i].Start > bufEdits[j].Start })
		doc.Buffer.Transact(func() {
			for _, be := range bufEdits {
				doc.Buffer.EditRemote(be)
			}
		})
		e.syncDocToLSP(doc)
		e.notifyChange()
	}
	return &EditResult{
		Path:     doc.AbsPath,
		RelPath:  doc.RelPath,
		Modified: doc.Buffer.Modified(),
		Version:  doc.Buffer.Version(),
	}, nil
}

func (e *Engine) ToggleBreakpoint(_ context.Context, path string, line int, condition, source string) (bool, error) {
	abs, rel, err := e.ResolvePath(path)
	if err != nil {
		return false, err
	}
	if line < 1 {
		return false, errors.New("line must be >= 1")
	}
	if source == "" {
		source = "user"
	}

	e.mu.Lock()
	m, ok := e.breakpoints[abs]
	if !ok {
		m = make(map[int]Breakpoint)
		e.breakpoints[abs] = m
	}
	var added bool
	if _, exists := m[line]; exists {
		delete(m, line)
		if len(m) == 0 {
			delete(e.breakpoints, abs)
		}
		added = false
	} else {
		m[line] = Breakpoint{
			Path:      abs,
			RelPath:   rel,
			Line:      line,
			Condition: condition,
			Source:    source,
		}
		added = true
	}
	e.mu.Unlock()

	// Sync updated file breakpoints to active Delve session if one is running.
	e.syncFileBreakpointsToDAP(abs)

	e.notifyChange()
	return added, nil
}

func (e *Engine) ListBreakpoints(_ context.Context) ([]Breakpoint, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []Breakpoint
	for _, m := range e.breakpoints {
		for _, bp := range m {
			out = append(out, bp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RelPath != out[j].RelPath {
			return out[i].RelPath < out[j].RelPath
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

// --- Shared Delve DAP Debugging, Test Runner & Profiler ---

func (e *Engine) usesModReadonly() bool {
	return strings.Contains(e.LSPStatus(), "-mod=readonly")
}

func (e *Engine) snapshotBreakpointsByFile() map[string][]dap.BreakpointSpec {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string][]dap.BreakpointSpec, len(e.breakpoints))
	for abs, m := range e.breakpoints {
		specs := make([]dap.BreakpointSpec, 0, len(m))
		for _, bp := range m {
			specs = append(specs, dap.BreakpointSpec{Line: bp.Line, Condition: bp.Condition})
		}
		sort.Slice(specs, func(i, j int) bool { return specs[i].Line < specs[j].Line })
		out[abs] = specs
	}
	return out
}

func (e *Engine) syncFileBreakpointsToDAP(absPath string) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return
	}
	bps := e.BreakpointsForFile(absPath)
	specs := make([]dap.BreakpointSpec, 0, len(bps))
	for _, bp := range bps {
		specs = append(specs, dap.BreakpointSpec{Line: bp.Line, Condition: bp.Condition})
	}
	go func() {
		_ = dc.SetBreakpoints(context.Background(), absPath, specs)
	}()
}

// DebugLaunch starts a new Delve DAP session with all shared user + AI breakpoints.
func (e *Engine) DebugLaunch(ctx context.Context, cfg dap.LaunchConfig) (*dap.Snapshot, error) {
	// Close any previous session first.
	e.dapMu.Lock()
	prev := e.dapClient
	e.dapClient = nil
	e.dapMu.Unlock()
	if prev != nil {
		_ = prev.Close()
	}

	if cfg.BuildFlags == "" && e.usesModReadonly() {
		cfg.BuildFlags = "-mod=readonly"
	}

	bps := e.snapshotBreakpointsByFile()
	dc, err := dap.Start(ctx, e.rootDir, cfg, bps, func(snap dap.Snapshot) {
		e.dapMu.Lock()
		prevLine := e.lastDebug.CurrentLine
		prevPath := e.lastDebug.CurrentPath
		e.lastDebug = snap
		e.dapMu.Unlock()

		if snap.State == "paused" && snap.CurrentPath != "" && (snap.CurrentPath != prevPath || snap.CurrentLine != prevLine) {
			e.notifyNavigate(snap.CurrentPath, snap.CurrentLine, 1)
		}
		e.notifyChange()
	})
	if err != nil {
		return nil, err
	}

	snap := dc.Snapshot()
	e.dapMu.Lock()
	e.dapClient = dc
	e.lastDebug = snap
	e.dapMu.Unlock()
	e.notifyChange()
	return &snap, nil
}

// DebugState returns the latest snapshot of the shared debug session.
func (e *Engine) DebugState(_ context.Context) (*dap.Snapshot, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	last := e.lastDebug
	e.dapMu.RUnlock()

	if dc != nil {
		snap := dc.Snapshot()
		return &snap, nil
	}
	if last.State == "" {
		last.State = "idle"
	}
	return &last, nil
}

// DebugControl executes continue / step_over / step_in / step_out / pause / stop.
func (e *Engine) DebugControl(ctx context.Context, action string) (*dap.Snapshot, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return nil, errors.New("no active debug session")
	}

	var err error
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "continue", "c":
		err = dc.Continue(ctx)
	case "step_over", "next", "n":
		err = dc.StepOver(ctx)
	case "step_in", "step", "s":
		err = dc.StepIn(ctx)
	case "step_out", "out":
		err = dc.StepOut(ctx)
	case "pause":
		err = dc.Pause(ctx)
	case "stop", "terminate", "disconnect":
		e.dapMu.Lock()
		e.dapClient = nil
		e.dapMu.Unlock()
		err = dc.Close()
	default:
		return nil, fmt.Errorf("unknown debug action %q (use continue, step_over, step_in, step_out, pause, stop)", action)
	}
	if err != nil {
		return nil, err
	}
	snap := dc.Snapshot()
	return &snap, nil
}

// DebugEval evaluates an expression in the paused stack frame.
func (e *Engine) DebugEval(ctx context.Context, expr string, frameID int) (*EvalResult, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return nil, errors.New("no active debug session")
	}
	val, typ, err := dc.Evaluate(ctx, expr, frameID)
	if err != nil {
		return nil, err
	}
	return &EvalResult{Expression: expr, Result: val, Type: typ}, nil
}

// DebugSelectFrame switches the active stack frame and loads its locals.
func (e *Engine) DebugSelectFrame(ctx context.Context, frameID int) (*dap.Snapshot, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return nil, errors.New("no active debug session")
	}
	if err := dc.SelectFrame(ctx, frameID); err != nil {
		return nil, err
	}
	snap := dc.Snapshot()
	if snap.CurrentPath != "" {
		e.notifyNavigate(snap.CurrentPath, snap.CurrentLine, 1)
	}
	return &snap, nil
}

// DebugSelectThread switches the active Goroutine and reloads its stack trace & locals.
func (e *Engine) DebugSelectThread(ctx context.Context, threadID int) (*dap.Snapshot, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return nil, errors.New("no active debug session")
	}
	if err := dc.SelectThread(ctx, threadID); err != nil {
		return nil, err
	}
	snap := dc.Snapshot()
	if snap.CurrentPath != "" {
		e.notifyNavigate(snap.CurrentPath, snap.CurrentLine, 1)
	}
	return &snap, nil
}

// DebugExpandVariable lazily expands child fields/elements of a compound variable ref.
func (e *Engine) DebugExpandVariable(ctx context.Context, varRef int) ([]dap.Variable, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return nil, errors.New("no active debug session")
	}
	return dc.ExpandVariable(ctx, varRef)
}

// DebugStepInTargets queries DAP stepInTargets for GoLand-style Smart Step Into (⇧F7).
func (e *Engine) DebugStepInTargets(ctx context.Context, frameID int) ([]dap.StepInTarget, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return nil, errors.New("no active debug session")
	}
	return dc.StepInTargets(ctx, frameID)
}

// DebugStepInTarget steps directly into targetID returned by DebugStepInTargets.
func (e *Engine) DebugStepInTarget(ctx context.Context, targetID int) (*dap.Snapshot, error) {
	e.dapMu.RLock()
	dc := e.dapClient
	e.dapMu.RUnlock()
	if dc == nil {
		return nil, errors.New("no active debug session")
	}
	if err := dc.StepInTarget(ctx, targetID); err != nil {
		return nil, err
	}
	snap := dc.Snapshot()
	return &snap, nil
}

// RunTests executes `go test -json` and caches the latest report for the GUI.
func (e *Engine) RunTests(ctx context.Context, req gotools.TestRequest) (*gotools.TestReport, error) {
	if !req.ModReadonly && e.usesModReadonly() {
		req.ModReadonly = true
	}
	rep, err := gotools.RunTests(ctx, e.rootDir, req)
	if err != nil {
		return nil, err
	}
	e.toolsMu.Lock()
	e.lastTests = rep
	e.toolsMu.Unlock()
	e.notifyChange()
	return rep, nil
}

// LastTestReport returns the most recent test run report.
func (e *Engine) LastTestReport() *gotools.TestReport {
	e.toolsMu.RLock()
	defer e.toolsMu.RUnlock()
	return e.lastTests
}

// RunProfile captures a CPU/Mem pprof report and caches it for the GUI.
func (e *Engine) RunProfile(ctx context.Context, req gotools.ProfileRequest) (*gotools.ProfileReport, error) {
	if !req.ModReadonly && e.usesModReadonly() {
		req.ModReadonly = true
	}
	rep, err := gotools.RunProfile(ctx, e.rootDir, req)
	if err != nil {
		return nil, err
	}
	e.toolsMu.Lock()
	e.lastProfile = rep
	e.toolsMu.Unlock()
	e.notifyChange()
	return rep, nil
}

// LastProfileReport returns the most recent pprof hotspot report.
func (e *Engine) LastProfileReport() *gotools.ProfileReport {
	e.toolsMu.RLock()
	defer e.toolsMu.RUnlock()
	return e.lastProfile
}

// --- Helpers ---

func convertSymbols(in []lsp.DocumentSymbol) []SymbolInfo {
	out := make([]SymbolInfo, 0, len(in))
	for _, s := range in {
		out = append(out, SymbolInfo{
			Name:     s.Name,
			Kind:     lsp.SymbolKindName(s.Kind),
			Detail:   s.Detail,
			Line:     s.SelectionRange.Start.Line + 1,
			EndLine:  s.Range.End.Line + 1,
			Children: convertSymbols(s.Children),
		})
	}
	return out
}

func readLinePreview(absPath string, zeroLine int) string {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if zeroLine < 0 || zeroLine >= len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[zeroLine])
}

func isIgnoredBinaryExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".exe", ".dll", ".so", ".dylib", ".a", ".o", ".zip", ".tar", ".gz", ".png", ".jpg", ".jpeg", ".gif", ".ico", ".pdf", ".wasm", ".db", ".sqlite":
		return true
	default:
		return false
	}
}

func detectLanguageID(path string) string {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "go.mod":
		return "go.mod"
	case "go.work":
		return "go.work"
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".rs":
		return "rust"
	case ".py":
		return "python"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx":
		return "javascript"
	case ".json":
		return "json"
	case ".md":
		return "markdown"
	case ".yaml", ".yml":
		return "yaml"
	default:
		return "plaintext"
	}
}

func severityName(s lsp.DiagnosticSeverity) string {
	switch s {
	case lsp.SeverityError:
		return "error"
	case lsp.SeverityWarning:
		return "warning"
	case lsp.SeverityInformation:
		return "info"
	case lsp.SeverityHint:
		return "hint"
	default:
		return "info"
	}
}

func mapEditorSeverity(s lsp.DiagnosticSeverity) editor.Severity {
	switch s {
	case lsp.SeverityError:
		return editor.SeverityError
	case lsp.SeverityWarning:
		return editor.SeverityWarning
	case lsp.SeverityInformation:
		return editor.SeverityInfo
	default:
		return editor.SeverityHint
	}
}

func mapCompletionKind(k int) editor.CompletionKind {
	switch k {
	case 2:
		return editor.CompletionMethod
	case 3, 4:
		return editor.CompletionFunction
	case 5:
		return editor.CompletionField
	case 6:
		return editor.CompletionVariable
	case 7, 8, 22, 23, 25:
		return editor.CompletionType
	case 9:
		return editor.CompletionModule
	case 14:
		return editor.CompletionKeyword
	case 15:
		return editor.CompletionSnippet
	case 21:
		return editor.CompletionConstant
	default:
		return editor.CompletionText
	}
}

// lspPosToOffset converts an LSP (0-based line, UTF-16 code units) position to a
// UTF-8 byte offset inside buf.
func lspPosToOffset(buf *editor.Buffer, pos lsp.Position) int {
	lineCount := buf.LineCount()
	if lineCount == 0 {
		return 0
	}
	line := max(0, min(pos.Line, lineCount-1))
	lineText := buf.Line(line)
	colBytes := utf16UnitsToByteCol(lineText, pos.Character)
	return buf.Offset(editor.Pos{Line: line, Col: colBytes})
}

// offsetToLSPPos converts a UTF-8 byte offset inside buf into an LSP Position.
func offsetToLSPPos(buf *editor.Buffer, offset int) lsp.Position {
	p := buf.Pos(max(0, min(offset, buf.Len())))
	lineText := buf.Line(p.Line)
	u16 := byteColToUTF16Units(lineText, p.Col)
	return lsp.Position{Line: p.Line, Character: u16}
}

func utf16UnitsToByteCol(line string, u16Col int) int {
	if u16Col <= 0 {
		return 0
	}
	units := 0
	byteIdx := 0
	for byteIdx < len(line) && units < u16Col {
		r, size := utf8.DecodeRuneInString(line[byteIdx:])
		if r == utf8.RuneError && size == 1 {
			units++
		} else {
			units += utf16.RuneLen(r)
		}
		byteIdx += size
	}
	return byteIdx
}

func byteColToUTF16Units(line string, byteCol int) int {
	if byteCol > len(line) {
		byteCol = len(line)
	}
	units := 0
	for i := 0; i < byteCol; {
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == utf8.RuneError && size == 1 {
			units++
		} else {
			units += utf16.RuneLen(r)
		}
		i += size
	}
	return units
}
