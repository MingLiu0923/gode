package engine

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/editor"
)

func TestWordAtBufferOffset(t *testing.T) {
	if got := wordAtBufferOffset(nil, 0); got != "" {
		t.Fatalf("nil buffer: got %q, want empty", got)
	}
	if got := wordAtBufferOffset(editor.NewBuffer(""), 0); got != "" {
		t.Fatalf("empty buffer: got %q, want empty", got)
	}

	src := "foo bar_1\nfoo \n\nbaz.qux\n"
	buf := editor.NewBuffer(src)

	cases := []struct {
		name   string
		offset int
		want   string
	}{
		{"negative", -5, "foo"},
		{"start_line0", 0, "foo"},
		{"mid_line0", 1, "foo"},
		{"space_after_foo", 3, "foo"},
		{"ident_bar_1", 5, "bar_1"},
		{"newline_after_bar_1", 9, "bar_1"},
		{"line1_foo", 10, "foo"},
		{"line1_after_foo_space", 13, "foo"},
		{"line1_newline_after_space", 14, ""},
		{"empty_line2", 15, ""},
		{"line3_baz", 16, "baz"},
		{"line3_dot_after_baz", 19, "baz"},
		{"line3_qux", 20, "qux"},
		{"eof_after_newline", len(src), ""},
		{"past_eof", len(src) + 100, ""},
	}
	for _, tc := range cases {
		if got := wordAtBufferOffset(buf, tc.offset); got != tc.want {
			t.Errorf("%s (offset=%d): got %q, want %q", tc.name, tc.offset, got, tc.want)
		}
	}

	// Trailing identifier right at EOF without trailing newline.
	noNL := editor.NewBuffer("alpha\nbeta_2")
	if got := wordAtBufferOffset(noNL, noNL.Len()); got != "beta_2" {
		t.Fatalf("eof without newline: got %q, want %q", got, "beta_2")
	}

	// Large multi-line buffer: extracts symbol at deep line without error.
	var sb strings.Builder
	for i := 0; i < 4000; i++ {
		fmt.Fprintf(&sb, "var filler_%d = %d\n", i, i)
	}
	targetPrefix := sb.Len()
	sb.WriteString("func TargetSymbolName() {}\n")
	largeBuf := editor.NewBuffer(sb.String())
	if got := wordAtBufferOffset(largeBuf, targetPrefix+len("func Target")); got != "TargetSymbolName" {
		t.Fatalf("large buffer word: got %q, want %q", got, "TargetSymbolName")
	}
}

func TestIsGoInterfaceLocationCachingAndInvalidation(t *testing.T) {
	ws := t.TempDir()
	goFile := filepath.Join(ws, "iface.go")
	diskSrc := strings.Join([]string{
		"package demo",
		"",
		"type Runner interface {",
		"\t// comment line",
		"\tRun(ctx string) error",
		"}",
		"",
		"type Worker struct{}",
	}, "\n")
	if err := os.WriteFile(goFile, []byte(diskSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	// Closed file: multiple queries on different lines must parse only once.
	if !eng.isGoInterfaceLocation(goFile, 3) {
		t.Fatalf("line 3 should be interface header")
	}
	if eng.isGoInterfaceLocation(goFile, 4) {
		t.Fatalf("line 4 comment should not be interface line")
	}
	if !eng.isGoInterfaceLocation(goFile, 5) {
		t.Fatalf("line 5 method should be interface line")
	}
	if eng.isGoInterfaceLocation(goFile, 6) || eng.isGoInterfaceLocation(goFile, 8) {
		t.Fatalf("lines 6 and 8 should not be interface lines")
	}
	if got := eng.goIfaceParseCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 AST parse for cached closed file, got %d", got)
	}

	// Disk change with different size/mtime must invalidate cache.
	updatedDisk := strings.Join([]string{
		"package demo",
		"",
		"type Worker struct{}",
		"",
		"type UpdatedIface interface {",
		"\tStop()",
		"}",
	}, "\n")
	if err := os.WriteFile(goFile, []byte(updatedDisk), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(goFile, future, future)

	if eng.isGoInterfaceLocation(goFile, 3) {
		t.Fatalf("updated disk line 3 is now struct, expected false")
	}
	if !eng.isGoInterfaceLocation(goFile, 5) || !eng.isGoInterfaceLocation(goFile, 6) {
		t.Fatalf("updated disk lines 5-6 should be interface")
	}
	if got := eng.goIfaceParseCount.Load(); got != 2 {
		t.Fatalf("expected 2nd AST parse after disk modification, got %d", got)
	}

	// Open doc: parses once for current Buffer.Version(), then hits cache.
	doc, err := eng.GetOrOpenDocument(goFile)
	if err != nil {
		t.Fatal(err)
	}
	if !eng.isGoInterfaceLocation(goFile, 5) || !eng.isGoInterfaceLocation(goFile, 6) {
		t.Fatalf("open doc lines 5-6 should be interface")
	}
	if got := eng.goIfaceParseCount.Load(); got != 3 {
		t.Fatalf("expected 3rd AST parse after opening doc, got %d", got)
	}

	// In-memory edit bumps Buffer.Version() -> cache invalidates and re-parses once.
	edited := "package demo\n\ntype LiveOnly interface {\n\tPing()\n}\n"
	doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: edited})
	if !eng.isGoInterfaceLocation(goFile, 3) || !eng.isGoInterfaceLocation(goFile, 4) || eng.isGoInterfaceLocation(goFile, 5) {
		t.Fatalf("unexpected open-buffer interface classification after edit")
	}
	if got := eng.goIfaceParseCount.Load(); got != 4 {
		t.Fatalf("expected 4th AST parse after buffer edit, got %d", got)
	}

	// Closing document clears cache entry.
	eng.CloseDocument(goFile)
	eng.goIfaceCacheMu.Lock()
	_, stillCached := eng.goIfaceCache[filepath.Clean(goFile)]
	eng.goIfaceCacheMu.Unlock()
	if stillCached {
		t.Fatalf("expected CloseDocument to clear goIfaceCache entry")
	}

	// Bounded cache size <= maxGoIfaceCacheEntries (64).
	for i := 0; i < maxGoIfaceCacheEntries+15; i++ {
		p := filepath.Join(ws, fmt.Sprintf("f_%03d.go", i))
		if err := os.WriteFile(p, []byte("package demo\ntype I interface{ M() }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !eng.isGoInterfaceLocation(p, 2) {
			t.Fatalf("file %s line 2 should be interface", p)
		}
	}
	eng.goIfaceCacheMu.Lock()
	cacheLen := len(eng.goIfaceCache)
	eng.goIfaceCacheMu.Unlock()
	if cacheLen > maxGoIfaceCacheEntries {
		t.Fatalf("goIfaceCache grew to %d, exceeds cap %d", cacheLen, maxGoIfaceCacheEntries)
	}
}

func TestReadLinePreviewCachedAndLargeOpenDoc(t *testing.T) {
	ws := t.TempDir()

	// 1. Closed multi-line file with streaming + geometric lookahead + EOF caching.
	closedPath := filepath.Join(ws, "many.go")
	var sb strings.Builder
	for i := 0; i < 800; i++ {
		fmt.Fprintf(&sb, "\t// closed line %d\n", i)
	}
	if err := os.WriteFile(closedPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Binary closed file must return empty preview.
	binPath := filepath.Join(ws, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x00, 0x01, 0x02, 'a', '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Large open file (> MaxLSPFileBytes).
	largePath := filepath.Join(ws, "huge.go")
	largeContent := "package huge\n" + strings.Repeat("// padding line for large file test\n", (MaxLSPFileBytes/36)+50) + "func TailMarker() {}\n"
	if err := os.WriteFile(largePath, []byte(largeContent), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	cache := map[string][]string{}
	if got := eng.readLinePreviewCached(cache, closedPath, 5); got != "// closed line 5" {
		t.Fatalf("closed line 5 = %q", got)
	}
	// Early streaming should not have read all 800 lines for a single hit at line 5.
	if n := len(cache[filepath.Clean(closedPath)]); n >= 800 {
		t.Fatalf("expected early streaming stop, got %d cached lines", n)
	}
	// Deeper hit in same closed file grows cache and succeeds.
	if got := eng.readLinePreviewCached(cache, closedPath, 750); got != "// closed line 750" {
		t.Fatalf("closed line 750 = %q", got)
	}
	if got := eng.readLinePreviewCached(cache, closedPath, 9999); got != "" {
		t.Fatalf("out-of-range closed line = %q, want empty", got)
	}
	if got := eng.readLinePreviewCached(cache, binPath, 0); got != "" {
		t.Fatalf("binary closed file preview = %q, want empty", got)
	}

	// Open large file: readFileTextForSearch guards against materializing huge strings,
	// while readLinePreviewCached and PreviewLinesAt read only target lines directly from Buffer.
	largeDoc, err := eng.GetOrOpenDocument(largePath)
	if err != nil {
		t.Fatal(err)
	}
	if !largeDoc.IsLargeFile() {
		t.Fatalf("expected largeDoc.IsLargeFile() == true")
	}
	if got := eng.readFileTextForSearch(largePath); got != "" {
		t.Fatalf("expected readFileTextForSearch to skip large open doc, got len=%d", len(got))
	}
	if got := eng.readLinePreviewCached(cache, largePath, 0); got != "package huge" {
		t.Fatalf("large open doc line 0 = %q, want %q", got, "package huge")
	}
	lastCodeLine := largeDoc.Buffer.LineCount() - 2 // trailing newline creates empty final line
	if got := eng.readLinePreviewCached(cache, largePath, lastCodeLine); got != "func TailMarker() {}" {
		t.Fatalf("large open doc tail line = %q, want %q", got, "func TailMarker() {}")
	}
	prev := eng.PreviewLinesAt(largePath, lastCodeLine+1, 1, 0)
	if len(prev) != 2 || prev[1].Text != "func TailMarker() {}" || !prev[1].IsHit {
		t.Fatalf("unexpected PreviewLinesAt on large open doc: %+v", prev)
	}
}

func TestParseGoOutlineLineSliceAt(t *testing.T) {
	src := "package demo\r\n\r\ntype (\r\n\tSvc interface {\r\n\t\tRun() error\r\n\t}\r\n\tImpl struct{}\r\n)\r\n\r\nfunc (s *Impl) Run() error {\r\n\treturn nil\r\n}\r\n\r\nfunc Top() {}\r\n"
	syms := parseGoOutline(src)
	if len(syms) != 4 {
		t.Fatalf("expected 4 symbols, got %d: %+v", len(syms), syms)
	}
	if syms[0].Name != "Svc" || syms[0].Signature != "\tSvc interface {" || syms[0].StartLine != 4 || syms[0].EndLine != 6 {
		t.Fatalf("unexpected syms[0]: %+v", syms[0])
	}
	if syms[1].Name != "Impl" || syms[1].Signature != "\tImpl struct{}" || syms[1].StartLine != 7 {
		t.Fatalf("unexpected syms[1]: %+v", syms[1])
	}
	if syms[2].Name != "(*Impl).Run" || syms[2].Signature != "func (s *Impl) Run() error {" || syms[2].StartLine != 10 || syms[2].EndLine != 12 {
		t.Fatalf("unexpected syms[2]: %+v", syms[2])
	}
	if syms[3].Name != "Top" || syms[3].Signature != "func Top() {}" || syms[3].StartLine != 14 {
		t.Fatalf("unexpected syms[3]: %+v", syms[3])
	}
}

func TestEditorConfigForCacheAndInvalidation(t *testing.T) {
	ws := t.TempDir()
	ecPath := filepath.Join(ws, ".editorconfig")
	if err := os.WriteFile(ecPath, []byte("root = true\n\n[*]\nindent_style = space\nindent_size = 2\ntrim_trailing_whitespace = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(ws, "app.txt")
	if err := os.WriteFile(targetFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Repeated queries hit cache (only 1 parse).
	ec1 := eng.EditorConfigFor(targetFile)
	if ec1.IndentSize != 2 || ec1.TrimTrailingWhitespace == nil || !*ec1.TrimTrailingWhitespace {
		t.Fatalf("unexpected initial EditorConfig: %+v", ec1)
	}
	// Mutating returned pointer must not corrupt cached entry.
	*ec1.TrimTrailingWhitespace = false

	for i := 0; i < 8; i++ {
		ec2 := eng.EditorConfigFor(targetFile)
		if ec2.IndentSize != 2 || ec2.TrimTrailingWhitespace == nil || !*ec2.TrimTrailingWhitespace {
			t.Fatalf("cached EditorConfig corrupted on call %d: %+v", i, ec2)
		}
	}
	if got := eng.editorCfgParseCount.Load(); got != 1 {
		t.Fatalf("expected 1 ParseEditorConfig call while cached, got %d", got)
	}

	// Saving .editorconfig via Engine.SaveFile invalidates cache immediately.
	ecDoc, err := eng.GetOrOpenDocument(ecPath)
	if err != nil {
		t.Fatal(err)
	}
	ecDoc.Buffer.EditRemote(editor.Edit{
		Start: 0,
		End:   ecDoc.Buffer.Len(),
		Text:  "root = true\n\n[*]\nindent_style = tab\nindent_size = 4\n",
	})
	if err := eng.SaveFile(context.Background(), ecPath); err != nil {
		t.Fatalf("SaveFile(.editorconfig): %v", err)
	}
	ecAfterSave := eng.EditorConfigFor(targetFile)
	if ecAfterSave.IndentStyle != "tab" || ecAfterSave.IndentSize != 4 {
		t.Fatalf("expected updated EditorConfig after SaveFile, got %+v", ecAfterSave)
	}
	if got := eng.editorCfgParseCount.Load(); got != 2 {
		t.Fatalf("expected 2 ParseEditorConfig calls after save invalidation, got %d", got)
	}

	// External disk edit + watcher event for .editorconfig invalidates cache.
	if err := os.WriteFile(ecPath, []byte("root = true\n\n[*]\nindent_style = space\nindent_size = 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng.processNativeFileEvents([]mygo.FileEvent{{Path: ".editorconfig", Op: mygo.FileWrite}})
	ecAfterWatch := eng.EditorConfigFor(targetFile)
	if ecAfterWatch.IndentStyle != "space" || ecAfterWatch.IndentSize != 3 {
		t.Fatalf("expected updated EditorConfig after watcher event, got %+v", ecAfterWatch)
	}
	if got := eng.editorCfgParseCount.Load(); got != 3 {
		t.Fatalf("expected 3 ParseEditorConfig calls after watcher invalidation, got %d", got)
	}

	// Cache size stays bounded at <= maxEditorConfigCacheEntries (256).
	for i := 0; i < maxEditorConfigCacheEntries+40; i++ {
		_ = eng.EditorConfigFor(filepath.Join(ws, fmt.Sprintf("file_%03d.txt", i)))
	}
	eng.editorCfgMu.Lock()
	cacheLen := len(eng.editorCfgCache)
	eng.editorCfgMu.Unlock()
	if cacheLen > maxEditorConfigCacheEntries {
		t.Fatalf("editorCfgCache grew to %d, exceeds cap %d", cacheLen, maxEditorConfigCacheEntries)
	}
}

func TestGoASTHighlighterTokensSliceReuse(t *testing.T) {
	src := strings.Join([]string{
		"package demo",
		"",
		"// plain comment without AST overlays",
		"type CustomWidget struct {",
		"\tCount int",
		"}",
		"func MakeWidget() CustomWidget {",
		"\treturn CustomWidget{Count: 1}",
		"}",
	}, "\n")
	snap, h := highlightSyncForTest(t, src)

	// Pre-sized scratch buffer (like MyGo's view.tokScratch).
	scratch := make([]editor.Token, 0, 64)
	origBacking := unsafe.SliceData(scratch[:cap(scratch)])

	// 1. Line without AST overlays (comment line 2): must reuse scratch backing array.
	plainLine := snap.Line(2)
	wantPlain, wantFinal := h.Tokens(2, plainLine, nil)
	gotPlain, gotFinal := h.Tokens(2, plainLine, scratch[:0])
	if gotFinal != wantFinal || len(gotPlain) != len(wantPlain) {
		t.Fatalf("plain line mismatch: got (%+v,%v), want (%+v,%v)", gotPlain, gotFinal, wantPlain, wantFinal)
	}
	if len(gotPlain) > 0 && unsafe.SliceData(gotPlain) != origBacking {
		t.Fatalf("expected plain line Tokens to reuse caller dst backing array")
	}

	// 2. Line WITH AST overlays (line 6: func MakeWidget() CustomWidget): must also reuse scratch backing array without aliasing.
	ovLine := snap.Line(6)
	wantOv, wantOvFinal := h.Tokens(6, ovLine, nil)
	gotOv, gotOvFinal := h.Tokens(6, ovLine, scratch[:0])
	if gotOvFinal != wantOvFinal || len(gotOv) != len(wantOv) {
		t.Fatalf("overlay line mismatch: got (%+v,%v), want (%+v,%v)", gotOv, gotOvFinal, wantOv, wantOvFinal)
	}
	for i := range wantOv {
		if gotOv[i] != wantOv[i] {
			t.Fatalf("overlay token[%d] = %+v, want %+v", i, gotOv[i], wantOv[i])
		}
	}
	if len(gotOv) > 0 && unsafe.SliceData(gotOv) != origBacking {
		t.Fatalf("expected overlay line Tokens to reuse caller dst backing array")
	}

	// 3. Repeated calls with warm scratch slice must allocate 0 times per line.
	allocsPlain := testing.AllocsPerRun(200, func() {
		scratch, _ = h.Tokens(2, plainLine, scratch[:0])
	})
	if allocsPlain != 0 {
		t.Fatalf("expected 0 allocs/op on non-overlay line with scratch reuse, got %v", allocsPlain)
	}
	allocsOv := testing.AllocsPerRun(200, func() {
		scratch, _ = h.Tokens(6, ovLine, scratch[:0])
	})
	if allocsOv != 0 {
		t.Fatalf("expected 0 allocs/op on overlay line with scratch reuse, got %v", allocsOv)
	}
}

func TestDocumentMetadataConcurrentRaceSafety(t *testing.T) {
	ws := t.TempDir()
	goPath := filepath.Join(ws, "race.go")
	if err := os.WriteFile(goPath, []byte("package demo\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	doc, err := eng.GetOrOpenDocument(goPath)
	if err != nil {
		t.Fatal(err)
	}

	// Grow buffer above MaxLSPFileBytes so syncDocToLSP exercises the LargeFile transition path concurrently.
	bigPayload := "package demo\n" + strings.Repeat("// x\n", (MaxLSPFileBytes/5)+10)
	doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: bigPayload})

	var wg sync.WaitGroup
	ctx := context.Background()

	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				switch id % 6 {
				case 0:
					eng.syncDocToLSP(doc)
				case 1:
					doc.SetRelPath(fmt.Sprintf("dir_%d/race.go", i%5))
				case 2:
					eng.refreshOpenDocRelPaths()
				case 3:
					doc.SetFileMeta(int64(i*1024), i%2 == 0)
				case 4:
					_ = doc.GetRelPath()
					_ = doc.IsLargeFile()
					_ = doc.GetSizeBytes()
					_ = doc.Meta()
				case 5:
					_, _ = eng.ActiveContext(ctx)
					_, _ = eng.QueryInterfaceGutterMarks(ctx, doc, 0, 20)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestPlanGoImportInsertMalformedPartialASTNoPanic(t *testing.T) {
	malformedInputs := []string{
		"",
		"package",
		"package ",
		"package p\nimport",
		"package p\nimport ",
		`package p` + "\n" + `import "fmt`,
		`package p` + "\n" + `import a "fmt`,
		`package p` + "\n" + `import (`,
		`package p` + "\n" + `import ("fmt`,
		`package p` + "\n" + `import ("fmt"`,
		`package p` + "\n" + `import ("os"; "fmt`,
		`package p` + "\n" + `import (` + "\n\t" + `"fmt`,
		`package p` + "\n" + `import // broken`,
		`package p` + "\n" + `import /* unterminated`,
		`package p` + "\n" + `import ""`,
		`package p` + "\n" + `import .`,
	}

	for i, src := range malformedInputs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("case %d (%q) panicked: %v", i, src, r)
				}
			}()
			start, end, _, added, _ := planGoImportInsert(src, "strings")
			if added {
				if start < 0 || end < start || end > len(src) {
					t.Fatalf("case %d (%q) produced out-of-bounds edit [%d:%d] for len=%d", i, src, start, end, len(src))
				}
			}
		}()
	}

	// Directly verify buildMergedGroupedImport guards invalid/OOB AST offsets without panicking.
	fset := token.NewFileSet()
	tf := fset.AddFile("bad.go", 1, 100)
	badSpec := &ast.ImportSpec{
		Path: &ast.BasicLit{
			ValuePos: tf.Pos(80),
			Kind:     token.STRING,
			Value:    `"os"`,
		},
	}
	shortSrc := "package p\n" // len=10, while AST Pos is 80 (> len(shortSrc))
	if _, ok := buildMergedGroupedImport(fset, shortSrc, []ast.Spec{badSpec}, "fmt", `"fmt"`, true); ok {
		t.Fatalf("expected buildMergedGroupedImport to reject OOB AST offsets cleanly")
	}
}
