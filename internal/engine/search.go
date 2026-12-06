package engine

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"gode/internal/lsp"
)

// SearchRequest configures a full-text workspace search.
type SearchRequest struct {
	Query         string `json:"query"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
	Regex         bool   `json:"regex,omitempty"`
	FileMask      string `json:"file_mask,omitempty"` // e.g. "*.go"
	MaxResults    int    `json:"max_results,omitempty"`
}

// SearchPreviewLine is a single line of surrounding context for Winc's preview pane.
type SearchPreviewLine struct {
	Line  int    `json:"line"`
	Text  string `json:"text"`
	IsHit bool   `json:"is_hit,omitempty"`
}

// SearchMatch describes one matching line in the workspace.
type SearchMatch struct {
	AbsPath  string              `json:"abs_path"`
	RelPath  string              `json:"rel_path"`
	Line     int                 `json:"line"` // 1-based
	Col      int                 `json:"col"`  // 1-based byte offset
	MatchLen int                 `json:"match_len"`
	Text     string              `json:"text"`
	Preview  []SearchPreviewLine `json:"preview,omitempty"`
}

// SymbolEntry describes an outline / sticky-scroll symbol in a source file.
type SymbolEntry struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`      // "fn", "mt", "st", "if", "ty", "co"
	Tag       string `json:"tag"`       // "F", "M", "S", "I", "T", "C"
	Signature string `json:"signature"` // first line of declaration (for Sticky Scroll)
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// WorkspaceSearch performs fast pure-Go full-text search across workspace files
// (reading live unsaved editor buffers when open).
func (e *Engine) WorkspaceSearch(ctx context.Context, req SearchRequest) ([]SearchMatch, error) {
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return nil, nil
	}
	maxRes := req.MaxResults
	if maxRes <= 0 {
		maxRes = 200
	}

	var re *regexp.Regexp
	if req.Regex {
		pat := q
		if !req.CaseSensitive {
			pat = "(?i)" + pat
		}
		var err error
		re, err = regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("invalid regex: %w", err)
		}
	}

	files, err := e.ListFiles(ctx, "")
	if err != nil {
		return nil, err
	}

	mask := strings.TrimSpace(req.FileMask)
	needle := q
	if !req.CaseSensitive {
		needle = strings.ToLower(q)
	}

	var results []SearchMatch
	for _, f := range files {
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		if mask != "" {
			if ok, _ := filepath.Match(mask, filepath.Base(f.RelPath)); !ok {
				continue
			}
		}

		content := e.readFileTextForSearch(f.AbsPath)
		if content == "" {
			continue
		}

		lines := strings.Split(content, "\n")
		for idx, rawLine := range lines {
			line := strings.TrimRight(rawLine, "\r")
			col, matchLen := findInLine(line, needle, req.CaseSensitive, re)
			if col < 0 {
				continue
			}
			ln := idx + 1
			preview := buildPreviewLines(lines, idx, 4, 5)
			results = append(results, SearchMatch{
				AbsPath:  f.AbsPath,
				RelPath:  f.RelPath,
				Line:     ln,
				Col:      col + 1,
				MatchLen: matchLen,
				Text:     strings.TrimSpace(line),
				Preview:  preview,
			})
			if len(results) >= maxRes {
				return results, nil
			}
		}
	}
	return results, nil
}

// WorkspaceReplace performs safe global search-and-replace across open editor buffers
// (in-memory with undo) and closed workspace files (written to disk + synced to gopls).
// When onlyAbsPath is non-empty, only that file is updated.
func (e *Engine) WorkspaceReplace(ctx context.Context, req SearchRequest, replacement, onlyAbsPath string) (filesChanged, totalReplaced int, err error) {
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return 0, 0, nil
	}
	var re *regexp.Regexp
	if req.Regex {
		pat := q
		if !req.CaseSensitive {
			pat = "(?i)" + pat
		}
		re, err = regexp.Compile(pat)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid regex: %w", err)
		}
	} else {
		pat := regexp.QuoteMeta(q)
		if !req.CaseSensitive {
			pat = "(?i)" + pat
		}
		re = regexp.MustCompile(pat)
	}

	files, err := e.ListFiles(ctx, "")
	if err != nil {
		return 0, 0, err
	}
	mask := strings.TrimSpace(req.FileMask)
	onlyClean := ""
	if onlyAbsPath != "" {
		onlyClean = filepath.Clean(onlyAbsPath)
	}

	for _, f := range files {
		if ctx.Err() != nil {
			return filesChanged, totalReplaced, ctx.Err()
		}
		abs := filepath.Clean(f.AbsPath)
		if onlyClean != "" && abs != onlyClean {
			continue
		}
		if mask != "" {
			if ok, _ := filepath.Match(mask, filepath.Base(f.RelPath)); !ok {
				continue
			}
		}
		content := e.readFileTextForSearch(abs)
		if content == "" {
			continue
		}
		matches := re.FindAllStringIndex(content, -1)
		if len(matches) == 0 {
			continue
		}
		var updated string
		if req.Regex {
			updated = re.ReplaceAllString(content, replacement)
		} else {
			updated = re.ReplaceAllLiteralString(content, replacement)
		}
		if updated == content {
			continue
		}

		e.mu.RLock()
		doc, isOpen := e.docs[abs]
		e.mu.RUnlock()
		if isOpen && doc != nil {
			wasDirty := doc.Buffer.Modified()
			doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: updated})
			if !wasDirty {
				_ = e.saveDocument(doc)
			}
			e.syncDocToLSP(doc)
		} else {
			if wErr := os.WriteFile(abs, []byte(updated), 0o644); wErr != nil {
				return filesChanged, totalReplaced, wErr
			}
			if client := e.getLSP(); client != nil {
				_ = client.DidChangeWatchedFiles([]lsp.FileEvent{{
					URI:  lsp.PathToURI(abs),
					Type: lsp.FileChanged,
				}})
			}
		}
		filesChanged++
		totalReplaced += len(matches)
	}
	if filesChanged > 0 {
		e.notifyChange()
	}
	return filesChanged, totalReplaced, nil
}

func (e *Engine) readFileTextForSearch(absPath string) string {
	e.mu.RLock()
	doc, ok := e.docs[absPath]
	e.mu.RUnlock()
	if ok && doc != nil && doc.Buffer != nil {
		return doc.Buffer.String()
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() > 1<<20 {
		return ""
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return ""
	}
	// Skip binary files.
	probe := data
	if len(probe) > 512 {
		probe = probe[:512]
	}
	if bytes.IndexByte(probe, 0) >= 0 {
		return ""
	}
	return string(data)
}

func findInLine(line, needle string, caseSensitive bool, re *regexp.Regexp) (int, int) {
	if re != nil {
		loc := re.FindStringIndex(line)
		if loc == nil {
			return -1, 0
		}
		return loc[0], loc[1] - loc[0]
	}
	hay := line
	if !caseSensitive {
		hay = strings.ToLower(line)
	}
	at := strings.Index(hay, needle)
	if at < 0 {
		return -1, 0
	}
	return at, len(needle)
}

func buildPreviewLines(lines []string, hitIdx, before, after int) []SearchPreviewLine {
	start := hitIdx - before
	if start < 0 {
		start = 0
	}
	end := hitIdx + after + 1
	if end > len(lines) {
		end = len(lines)
	}
	out := make([]SearchPreviewLine, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, SearchPreviewLine{
			Line:  i + 1,
			Text:  strings.TrimRight(lines[i], "\r"),
			IsHit: i == hitIdx,
		})
	}
	return out
}

// DocumentOutline extracts symbols with [StartLine, EndLine] ranges for Outline
// and Sticky Scroll. Go files use instant go/parser AST extraction (0ms, works
// even before gopls warms up); other files query the LSP server.
func (e *Engine) DocumentOutline(ctx context.Context, path string) []SymbolEntry {
	abs, _, err := e.ResolvePath(path)
	if err != nil {
		return nil
	}
	text := e.readFileTextForSearch(abs)
	if strings.HasSuffix(strings.ToLower(abs), ".go") && text != "" {
		if syms := parseGoOutline(text); len(syms) > 0 {
			return syms
		}
	}
	client := e.getLSP()
	if client == nil {
		return nil
	}
	lspSyms, err := client.DocumentSymbols(ctx, lsp.PathToURI(abs))
	if err != nil || len(lspSyms) == 0 {
		return nil
	}
	lines := strings.Split(text, "\n")
	out := make([]SymbolEntry, 0, len(lspSyms))
	for _, s := range lspSyms {
		sl := s.Range.Start.Line + 1
		el := s.Range.End.Line + 1
		sig := s.Name
		if sl >= 1 && sl <= len(lines) {
			sig = strings.TrimRight(lines[sl-1], "\r")
		}
		kind, tag := mapLSPSymbolKind(s.Kind)
		out = append(out, SymbolEntry{
			Name:      s.Name,
			Kind:      kind,
			Tag:       tag,
			Signature: sig,
			StartLine: sl,
			EndLine:   el,
		})
	}
	return out
}

func parseGoOutline(src string) []SymbolEntry {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "file.go", src, parser.SkipObjectResolution)
	if file == nil {
		_ = err
		return nil
	}
	lines := strings.Split(src, "\n")
	lineAt := func(ln int) string {
		if ln >= 1 && ln <= len(lines) {
			return strings.TrimRight(lines[ln-1], "\r")
		}
		return ""
	}

	var out []SymbolEntry
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			start := fset.Position(d.Pos()).Line
			end := fset.Position(d.End()).Line
			name := d.Name.Name
			kind, tag := "fn", "F"
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind, tag = "mt", "M"
				if recvName := exprShortName(d.Recv.List[0].Type); recvName != "" {
					name = fmt.Sprintf("(%s).%s", recvName, d.Name.Name)
				}
			}
			out = append(out, SymbolEntry{
				Name:      name,
				Kind:      kind,
				Tag:       tag,
				Signature: lineAt(start),
				StartLine: start,
				EndLine:   end,
			})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				start := fset.Position(ts.Pos()).Line
				end := fset.Position(ts.End()).Line
				kind, tag := "ty", "T"
				switch ts.Type.(type) {
				case *ast.StructType:
					kind, tag = "st", "S"
				case *ast.InterfaceType:
					kind, tag = "if", "I"
				}
				out = append(out, SymbolEntry{
					Name:      ts.Name.Name,
					Kind:      kind,
					Tag:       tag,
					Signature: lineAt(start),
					StartLine: start,
					EndLine:   end,
				})
			}
		}
	}
	return out
}

func exprShortName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + exprShortName(t.X)
	case *ast.IndexExpr:
		return exprShortName(t.X)
	default:
		return ""
	}
}

func mapLSPSymbolKind(k int) (string, string) {
	switch k {
	case 11:
		return "if", "I"
	case 23, 5:
		return "st", "S"
	case 6:
		return "mt", "M"
	case 12:
		return "fn", "F"
	default:
		return "ty", "T"
	}
}

// ReferencesAtOffset queries gopls textDocument/references for the symbol at
// offset, classifies each hit ("call" / "test" / "decl"), orders production
// callers first, and attaches surrounding context lines for live preview.
func (e *Engine) ReferencesAtOffset(ctx context.Context, doc *Document, offset int, includeDecl bool) (*UsageResult, error) {
	pos := offsetToLSPPos(doc.Buffer, offset)
	line, col := pos.Line+1, pos.Character+1
	sym := wordAtOffset(doc.Buffer.String(), offset)

	locs, err := e.References(ctx, doc.AbsPath, line, col, includeDecl)
	if err != nil {
		return nil, err
	}

	// Also locate definition(s) so we can badge declaration rows clearly as "decl".
	defKeys := map[string]bool{}
	if defs, dErr := e.Definition(ctx, doc.AbsPath, line, col); dErr == nil {
		for _, d := range defs {
			defKeys[fmt.Sprintf("%s:%d", filepath.Clean(d.Path), d.Line)] = true
		}
	}

	var calls, tests, decls []UsageItem
	seen := map[string]bool{}
	for _, loc := range locs {
		key := fmt.Sprintf("%s:%d:%d", filepath.Clean(loc.Path), loc.Line, loc.Col)
		if seen[key] {
			continue
		}
		seen[key] = true

		text := e.readFileTextForSearch(loc.Path)
		var preview []SearchPreviewLine
		if text != "" && loc.Line >= 1 {
			lines := strings.Split(text, "\n")
			if loc.Line-1 < len(lines) {
				preview = buildPreviewLines(lines, loc.Line-1, 4, 5)
				if loc.Preview == "" {
					loc.Preview = strings.TrimSpace(strings.TrimRight(lines[loc.Line-1], "\r"))
				}
			}
		}

		defKey := fmt.Sprintf("%s:%d", filepath.Clean(loc.Path), loc.Line)
		item := UsageItem{Location: loc, Preview: preview}
		switch {
		case defKeys[defKey]:
			item.Kind = "decl"
			decls = append(decls, item)
		case isTestOrMockPath(loc.RelPath):
			item.Kind = "test"
			tests = append(tests, item)
		default:
			item.Kind = "call"
			calls = append(calls, item)
		}
	}

	items := make([]UsageItem, 0, len(calls)+len(tests)+len(decls))
	items = append(items, calls...)
	items = append(items, tests...)
	items = append(items, decls...)
	return &UsageResult{Symbol: sym, Items: items}, nil
}

func wordAtOffset(src string, offset int) string {
	if len(src) == 0 {
		return ""
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(src) {
		offset = len(src) - 1
	}
	isIdent := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
	}
	if !isIdent(src[offset]) && offset > 0 && isIdent(src[offset-1]) {
		offset--
	}
	if !isIdent(src[offset]) {
		return ""
	}
	start, end := offset, offset
	for start > 0 && isIdent(src[start-1]) {
		start--
	}
	for end < len(src) && isIdent(src[end]) {
		end++
	}
	return src[start:end]
}
