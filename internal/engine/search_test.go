package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestWorkspaceSearchAndGoOutline(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	src := `package demo

type StreamSvc interface {
	StartOnboarding(id string) error
}

type StreamSvcImpl struct {
	name string
}

func (s *StreamSvcImpl) StartOnboarding(id string) error {
	return nil
}

func Helper() {}
`
	goFile := filepath.Join(ws, "stream.go")
	_ = os.WriteFile(goFile, []byte(src), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "README.md"), []byte("StartOnboarding docs\n"), 0o644)

	eng, err := New(ws, "test")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	// 1. Plain search across all files
	hits, err := eng.WorkspaceSearch(context.Background(), SearchRequest{Query: "startonboarding"})
	if err != nil {
		t.Fatalf("WorkspaceSearch: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("expected 3 hits (2 in stream.go + 1 in README.md), got %d: %+v", len(hits), hits)
	}

	// 2. File mask + case-sensitive + regex search
	goHits, err := eng.WorkspaceSearch(context.Background(), SearchRequest{
		Query:         `StartOnb\w+`,
		CaseSensitive: true,
		Regex:         true,
		FileMask:      "*.go",
	})
	if err != nil {
		t.Fatalf("WorkspaceSearch regex: %v", err)
	}
	if len(goHits) != 2 {
		t.Fatalf("expected 2 *.go regex hits, got %d", len(goHits))
	}
	if len(goHits[0].Preview) == 0 {
		t.Fatalf("expected preview context lines on hit")
	}

	// 3. Instant Go AST Outline & Sticky Scroll ranges
	syms := eng.DocumentOutline(context.Background(), goFile)
	if len(syms) != 4 {
		t.Fatalf("expected 4 Go symbols (StreamSvc, StreamSvcImpl, (*StreamSvcImpl).StartOnboarding, Helper), got %d: %+v", len(syms), syms)
	}
	if syms[0].Tag != "I" || syms[1].Tag != "S" || syms[2].Tag != "M" || syms[3].Tag != "F" {
		t.Fatalf("unexpected symbol tags: %+v", syms)
	}
	if syms[2].StartLine != 11 || syms[2].EndLine != 13 {
		t.Fatalf("expected method range [11,13], got [%d,%d]", syms[2].StartLine, syms[2].EndLine)
	}
}

func TestWorkspaceSearchGitIgnoreAndNestedRules(t *testing.T) {
	ws := t.TempDir()
	// Set up root .gitignore, nested .gitignore, .git/info/exclude, and default skipped dirs.
	_ = os.MkdirAll(filepath.Join(ws, ".git", "info"), 0o755)
	_ = os.MkdirAll(filepath.Join(ws, "sub"), 0o755)
	_ = os.MkdirAll(filepath.Join(ws, "secret"), 0o755)
	_ = os.MkdirAll(filepath.Join(ws, "node_modules", "pkg"), 0o755)
	_ = os.MkdirAll(filepath.Join(ws, "dist"), 0o755)

	_ = os.WriteFile(filepath.Join(ws, ".gitignore"), []byte(`
# comment line
*.log
!important.log
secret/
/anchored.txt
`), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "sub", ".gitignore"), []byte("local.txt\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, ".git", "info", "exclude"), []byte("*.excluded\n"), 0o644)

	_ = os.WriteFile(filepath.Join(ws, "keep.go"), []byte("package demo // NEEDLE\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "debug.log"), []byte("NEEDLE in ignored log\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "important.log"), []byte("NEEDLE in negated log\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "anchored.txt"), []byte("NEEDLE in anchored root\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "sub", "anchored.txt"), []byte("NEEDLE in nested anchored\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "sub", "local.txt"), []byte("NEEDLE in nested gitignore\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "secret", "keys.txt"), []byte("NEEDLE in secret dir\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "skip.excluded"), []byte("NEEDLE in git exclude\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "node_modules", "pkg", "index.js"), []byte("NEEDLE in node_modules\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "dist", "bundle.js"), []byte("NEEDLE in dist\n"), 0o644)

	eng, err := New(ws, "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	// Default search respects .gitignore & .git/info/exclude & default skipped dirs.
	hits, err := eng.WorkspaceSearch(context.Background(), SearchRequest{Query: "NEEDLE"})
	if err != nil {
		t.Fatalf("WorkspaceSearch: %v", err)
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.RelPath] = true
	}
	want := []string{"keep.go", "important.log", "sub/anchored.txt"}
	if len(got) != len(want) {
		t.Fatalf("expected exactly %v, got %v", want, got)
	}
	for _, w := range want {
		if !got[w] {
			t.Fatalf("missing expected file %q in %v", w, got)
		}
	}

	// RespectGitIgnore = false searches ignored files too (while still skipping .git/node_modules).
	allHits, err := eng.WorkspaceSearch(context.Background(), SearchRequest{
		Query:            "NEEDLE",
		RespectGitIgnore: BoolPtr(false),
	})
	if err != nil {
		t.Fatalf("WorkspaceSearch unignored: %v", err)
	}
	gotAll := map[string]bool{}
	for _, h := range allHits {
		gotAll[h.RelPath] = true
	}
	for _, must := range []string{"debug.log", "anchored.txt", "secret/keys.txt", "sub/local.txt", "skip.excluded"} {
		if !gotAll[must] {
			t.Fatalf("expected %q when RespectGitIgnore=false, got %v", must, gotAll)
		}
	}
}

func TestWorkspaceSearchWholeWordPathGlobAndMultiMatch(t *testing.T) {
	ws := t.TempDir()
	_ = os.MkdirAll(filepath.Join(ws, "internal", "core"), 0o755)
	_ = os.WriteFile(filepath.Join(ws, "internal", "core", "app.go"), []byte("foo bar foo baz foobar foo\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "internal", "core", "app_test.go"), []byte("foo test\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "README.md"), []byte("foo docs\n"), 0o644)

	eng, err := New(ws, "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	// 1. Multi-match-per-line WITH WholeWord: skips "foobar", finds cols 1, 9, 24 on line 1.
	hits, err := eng.WorkspaceSearch(context.Background(), SearchRequest{
		Query:     "foo",
		WholeWord: true,
		PathGlob:  "internal/**/*.go,!*_test.go",
	})
	if err != nil {
		t.Fatalf("WorkspaceSearch whole word + glob: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("expected 3 whole-word matches in app.go, got %d: %+v", len(hits), hits)
	}
	wantCols := []int{1, 9, 24}
	for i, col := range wantCols {
		if hits[i].Line != 1 || hits[i].Col != col || hits[i].MatchLen != 3 {
			t.Fatalf("hit[%d] = line:%d col:%d len:%d, want line:1 col:%d len:3", i, hits[i].Line, hits[i].Col, hits[i].MatchLen, col)
		}
	}

	// 2. Multi-match-per-line WITHOUT WholeWord: finds all 4 occurrences in app.go.
	subHits, err := eng.WorkspaceSearch(context.Background(), SearchRequest{
		Query:    "foo",
		PathGlob: "internal/core/app.go",
	})
	if err != nil {
		t.Fatalf("WorkspaceSearch multi-match: %v", err)
	}
	if len(subHits) != 4 {
		t.Fatalf("expected 4 substring matches on line 1, got %d: %+v", len(subHits), subHits)
	}

	// 3. Comma-separated multi-glob including README.md.
	multiGlob, err := eng.WorkspaceSearch(context.Background(), SearchRequest{
		Query:    "foo",
		PathGlob: "*.md, internal/**/*.go",
	})
	if err != nil {
		t.Fatalf("WorkspaceSearch multi-glob: %v", err)
	}
	// 4 in app.go + 1 in app_test.go + 1 in README.md = 6
	if len(multiGlob) != 6 {
		t.Fatalf("expected 6 hits across *.md and internal/**/*.go, got %d", len(multiGlob))
	}
}

func TestPreviewLinesAtAndOpenBufferCache(t *testing.T) {
	ws := t.TempDir()
	src := "package demo\n\nfunc Alpha() {\n\tprintln(\"line4\")\n\tprintln(\"line5\")\n\tprintln(\"line6\")\n}\n"
	goFile := filepath.Join(ws, "alpha.go")
	if err := os.WriteFile(goFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	// Closed file: lazy PreviewLinesAt reads context lines around line 4.
	if v := eng.OpenDocVersion(goFile); v != 0 {
		t.Fatalf("expected OpenDocVersion=0 for closed file, got %d", v)
	}
	prev := eng.PreviewLinesAt(goFile, 4, 1, 1)
	if len(prev) != 3 || prev[1].Line != 4 || !prev[1].IsHit || prev[1].Text != "\tprintln(\"line4\")" {
		t.Fatalf("unexpected PreviewLinesAt for closed file: %+v", prev)
	}

	// Open & mutate in memory without saving: both readLinePreviewCached and PreviewLinesAt read the live buffer.
	doc, err := eng.GetOrOpenDocument(goFile)
	if err != nil {
		t.Fatalf("GetOrOpenDocument: %v", err)
	}
	v0 := eng.OpenDocVersion(goFile)
	doc.Buffer.EditRemote(editor.Edit{
		Start: 0,
		End:   doc.Buffer.Len(),
		Text:  "package demo\n\nfunc Alpha() {\n\tprintln(\"edited4\")\n\tprintln(\"line5\")\n}\n",
	})
	v1 := eng.OpenDocVersion(goFile)
	if v1 <= v0 || doc.Buffer.Version() != v1 {
		t.Fatalf("expected OpenDocVersion to advance after EditFile (%d -> %d)", v0, v1)
	}

	lineCache := map[string][]string{}
	if got := eng.readLinePreviewCached(lineCache, goFile, 3); got != `println("edited4")` {
		t.Fatalf("expected readLinePreviewCached to use live open buffer, got %q", got)
	}
	prevEdited := eng.PreviewLinesAt(goFile, 4, 1, 1)
	if len(prevEdited) != 3 || prevEdited[1].Text != "\tprintln(\"edited4\")" || !prevEdited[1].IsHit {
		t.Fatalf("expected PreviewLinesAt to reflect live open buffer, got %+v", prevEdited)
	}
}
