package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"gode/internal/lsp"
)

func TestLSPRenameAndAutoImportWithRealGopls(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/refdemo\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "greeter.go"), []byte(`package main

func Greet(name string) string {
	return "hi " + name
}
`), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "main.go"), []byte(`package main

func main() {
	fmt.Println(Greet("gode"))
}
`), 0o644)

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := eng.StartLSP(ctx, lsp.GoplsConfig()); err != nil {
		t.Skipf("gopls unavailable in test env: %v", err)
	}

	// 1. Auto-import missing "fmt" via OrganizeImports!
	mainDoc, err := eng.GetOrOpenDocument("main.go")
	if err != nil {
		t.Fatalf("open main.go: %v", err)
	}
	// Wait briefly for gopls initial workspace load
	var imported bool
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		ok, _ := eng.OrganizeImports(ctx, mainDoc)
		if ok && strings.Contains(mainDoc.Buffer.String(), `"fmt"`) {
			imported = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !imported {
		t.Fatalf("expected OrganizeImports to auto-add \"fmt\", got:\n%s", mainDoc.Buffer.String())
	}
	if err := eng.SaveFile(ctx, mainDoc.AbsPath); err != nil {
		t.Fatalf("SaveFile main.go: %v", err)
	}

	// 2. Cross-file Rename: open greeter.go (keep main.go open) and rename Greet -> SayHello
	greetDoc, err := eng.GetOrOpenDocument("greeter.go")
	if err != nil {
		t.Fatalf("open greeter.go: %v", err)
	}
	offset := strings.Index(greetDoc.Buffer.String(), "Greet")
	name, err := eng.PrepareRenameAtOffset(ctx, greetDoc, offset)
	if err != nil {
		t.Fatalf("PrepareRenameAtOffset: %v", err)
	}
	if name != "Greet" {
		t.Fatalf("expected placeholder Greet, got %q", name)
	}

	touched, err := eng.RenameAtOffset(ctx, greetDoc, offset, "SayHello")
	if err != nil {
		t.Fatalf("RenameAtOffset: %v", err)
	}
	if len(touched) < 2 {
		t.Fatalf("expected 2 files renamed, got %v", touched)
	}
	if !strings.Contains(greetDoc.Buffer.String(), "func SayHello(") {
		t.Fatalf("expected greeter.go renamed, got:\n%s", greetDoc.Buffer.String())
	}
	if !strings.Contains(mainDoc.Buffer.String(), `SayHello("gode")`) {
		t.Fatalf("expected main.go callsite renamed, got:\n%s", mainDoc.Buffer.String())
	}
}

func TestFSWatcherHotReloadsCleanBufferAndPreservesDirty(t *testing.T) {
	ws := t.TempDir()
	cleanPath := filepath.Join(ws, "clean.go")
	dirtyPath := filepath.Join(ws, "dirty.go")
	_ = os.WriteFile(cleanPath, []byte("package demo\n// v1\n"), 0o644)
	_ = os.WriteFile(dirtyPath, []byte("package demo\n// orig\n"), 0o644)

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cleanDoc, err := eng.GetOrOpenDocument(cleanPath)
	if err != nil {
		t.Fatal(err)
	}
	dirtyDoc, err := eng.GetOrOpenDocument(dirtyPath)
	if err != nil {
		t.Fatal(err)
	}
	// Make dirtyDoc have unsaved user edits
	dirtyDoc.Buffer.EditRemote(editor.Edit{Start: 0, End: dirtyDoc.Buffer.Len(), Text: "package demo\n// unsaved user edit\n"})
	if !dirtyDoc.Buffer.Modified() {
		t.Fatalf("expected dirtyDoc to be Modified()")
	}

	var mu sync.Mutex
	var gotTree bool
	var reloaded []string
	eng.SetWorkspaceChangeHook(func(ch WorkspaceChange) {
		mu.Lock()
		if ch.TreeChanged {
			gotTree = true
		}
		reloaded = append(reloaded, ch.ReloadedFiles...)
		mu.Unlock()
	})
	eng.StartWatcher(50 * time.Millisecond)

	// Give watcher one cycle to record initial snapshot, then modify disk externally
	time.Sleep(80 * time.Millisecond)
	_ = os.WriteFile(cleanPath, []byte("package demo\n// v2 from external cli\n"), 0o644)
	_ = os.WriteFile(dirtyPath, []byte("package demo\n// external overwrite attempt\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "added.go"), []byte("package demo\n"), 0o644)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := gotTree && len(reloaded) > 0
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	if got := cleanDoc.Buffer.String(); !strings.Contains(got, "v2 from external cli") {
		t.Fatalf("expected clean buffer hot-reloaded, got %q", got)
	}
	if cleanDoc.Buffer.Modified() {
		t.Fatalf("expected hot-reloaded clean buffer to stay unmodified")
	}
	if got := dirtyDoc.Buffer.String(); !strings.Contains(got, "unsaved user edit") {
		t.Fatalf("expected dirty user buffer NOT to be clobbered, got %q", got)
	}
	mu.Lock()
	if !gotTree {
		mu.Unlock()
		t.Fatalf("expected watcher to report TreeChanged for added.go")
	}
	mu.Unlock()
}

func TestBatch3SandboxCRLFAndUnicodeIdentHardening(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	crlfFile := filepath.Join(ws, "crlf.go")
	if err := os.WriteFile(crlfFile, []byte("package demo\r\nfunc hi() {}\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	if _, err := eng.EditFile(ctx, EditRequest{Path: outsideFile, FullFile: true, NewText: "pwned"}); err == nil {
		t.Fatalf("expected EditFile to reject path outside workspace")
	}
	if err := eng.SaveFile(ctx, outsideFile); err == nil {
		t.Fatalf("expected SaveFile to reject path outside workspace")
	}
	if _, err := eng.ApplyWorkspaceEdit(ctx, &lsp.WorkspaceEdit{
		Changes: map[string][]lsp.TextEdit{
			lsp.PathToURI(outsideFile): {{NewText: "pwned"}},
		},
	}); err == nil {
		t.Fatalf("expected ApplyWorkspaceEdit to reject URI outside workspace")
	}
	if _, err := eng.RunGoCheck(ctx, "build", "-toolexec=sh -c echo", ""); err == nil {
		t.Fatalf("expected RunGoCheck to reject leading '-' package flag injection")
	}

	// Clean CRLF file must not trigger spurious reload in hotReloadCleanBuffer.
	doc, err := eng.GetOrOpenDocument(crlfFile)
	if err != nil {
		t.Fatalf("GetOrOpenDocument: %v", err)
	}
	verBefore := doc.Buffer.Version()
	if rel := eng.hotReloadCleanBuffer(crlfFile); rel != "" {
		t.Fatalf("expected CRLF file not to spuriously reload, got %q", rel)
	}
	if doc.Buffer.Version() != verBefore {
		t.Fatalf("expected buffer version unchanged on clean CRLF check")
	}

	// identifierAtOffset must stay UTF-8 safe next to Chinese comments.
	src := "// 中文注释\nfunc 计算Total() {}"
	off := strings.Index(src, "Total")
	if got := identifierAtOffset(src, off); got != "计算Total" {
		t.Fatalf("identifierAtOffset UTF-8 = %q, want %q", got, "计算Total")
	}
}
