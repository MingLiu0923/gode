package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseEditorConfigPrecedenceAndRootStop(t *testing.T) {
	outer := t.TempDir()
	ws := filepath.Join(outer, "repo")
	sub := filepath.Join(ws, "web", "src")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	// Outer .editorconfig outside repo root (should be ignored because repo has root = true).
	_ = os.WriteFile(filepath.Join(outer, ".editorconfig"), []byte(`
[*]
indent_size = 8
end_of_line = crlf
`), 0o644)

	// Repo root .editorconfig with root = true.
	_ = os.WriteFile(filepath.Join(ws, ".editorconfig"), []byte(`
root = true

[*]
indent_style = space
indent_size = 4
end_of_line = lf
trim_trailing_whitespace = true
insert_final_newline = true

[*.go]
indent_style = tab
tab_width = 4

[*.{ts,tsx}]
indent_size = 2

[Makefile]
indent_style = tab
trim_trailing_whitespace = false
`), 0o644)

	// Subdirectory .editorconfig overriding *.tsx only.
	_ = os.WriteFile(filepath.Join(ws, "web", ".editorconfig"), []byte(`
[*.tsx]
indent_size = 3
end_of_line = crlf
`), 0o644)

	goCfg := ParseEditorConfig(ws, filepath.Join(ws, "main.go"))
	if goCfg.IndentStyle != "tab" || goCfg.TabWidth != 4 || goCfg.EndOfLine != "lf" {
		t.Fatalf("unexpected Go editorconfig: %+v", goCfg)
	}
	if goCfg.TrimTrailingWhitespace == nil || !*goCfg.TrimTrailingWhitespace {
		t.Fatalf("expected trim_trailing_whitespace=true for Go, got %+v", goCfg)
	}
	if goCfg.InsertFinalNewline == nil || !*goCfg.InsertFinalNewline {
		t.Fatalf("expected insert_final_newline=true for Go, got %+v", goCfg)
	}

	tsCfg := ParseEditorConfig(ws, filepath.Join(sub, "app.ts"))
	if tsCfg.IndentStyle != "space" || tsCfg.IndentSize != 2 || tsCfg.EndOfLine != "lf" {
		t.Fatalf("unexpected TS editorconfig: %+v", tsCfg)
	}

	tsxCfg := ParseEditorConfig(ws, filepath.Join(sub, "App.tsx"))
	if tsxCfg.IndentSize != 3 || tsxCfg.EndOfLine != "crlf" {
		t.Fatalf("expected subdirectory .editorconfig override for .tsx, got %+v", tsxCfg)
	}

	makeCfg := ParseEditorConfig(ws, filepath.Join(ws, "Makefile"))
	if makeCfg.IndentStyle != "tab" || makeCfg.TrimTrailingWhitespace == nil || *makeCfg.TrimTrailingWhitespace {
		t.Fatalf("unexpected Makefile editorconfig: %+v", makeCfg)
	}
}

func TestApplyEditorConfigNormalization(t *testing.T) {
	cfg := EditorConfig{
		EndOfLine:              "lf",
		TrimTrailingWhitespace: BoolPtr(true),
		InsertFinalNewline:     BoolPtr(true),
	}
	got := ApplyEditorConfig("hello   \r\nworld\t \r\nend  ", cfg)
	want := "hello\nworld\nend\n"
	if got != want {
		t.Fatalf("ApplyEditorConfig LF = %q, want %q", got, want)
	}

	crlfCfg := EditorConfig{
		EndOfLine:          "crlf",
		InsertFinalNewline: BoolPtr(false),
	}
	gotCRLF := ApplyEditorConfig("a\nb\n", crlfCfg)
	wantCRLF := "a\r\nb"
	if gotCRLF != wantCRLF {
		t.Fatalf("ApplyEditorConfig CRLF = %q, want %q", gotCRLF, wantCRLF)
	}
}

func TestFormatWithExternalToolAndEngineFormatDocument(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, ".editorconfig"), []byte(`
root = true

[*]
end_of_line = lf
trim_trailing_whitespace = true
insert_final_newline = true

[*.txt]
end_of_line = crlf
trim_trailing_whitespace = true
insert_final_newline = true
`), 0o644)

	unformattedGo := "package demo\n\nfunc   Add(a int,b int)int{\nreturn a+b\n}\n"
	goPath := filepath.Join(ws, "calc.go")
	_ = os.WriteFile(goPath, []byte(unformattedGo), 0o644)

	txtPath := filepath.Join(ws, "notes.txt")
	_ = os.WriteFile(txtPath, []byte("line one   \nline two\t"), 0o644)

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	// 1. FormatWithExternalTool on Go source (uses gofumpt/goimports/gofmt or go/format fallback).
	formatted, tool, err := FormatWithExternalTool(context.Background(), ws, goPath, unformattedGo)
	if err != nil {
		t.Fatalf("FormatWithExternalTool(go): %v", err)
	}
	if tool == "" {
		t.Fatalf("expected non-empty formatter tool name")
	}
	if !strings.Contains(formatted, "func Add(a int, b int) int {") {
		t.Fatalf("unexpected formatted Go output from %s:\n%s", tool, formatted)
	}

	// 2. Engine.FormatDocument works for Go even with no LSP running!
	doc, err := eng.GetOrOpenDocument(goPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.FormatDocument(context.Background(), doc); err != nil {
		t.Fatalf("Engine.FormatDocument(go): %v", err)
	}
	if !strings.Contains(doc.Buffer.String(), "func Add(a int, b int) int {") {
		t.Fatalf("expected buffer formatted, got:\n%s", doc.Buffer.String())
	}

	// 3. Engine.FormatDocument applies .editorconfig normalization for plaintext files.
	txtDoc, err := eng.GetOrOpenDocument(txtPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.FormatDocument(context.Background(), txtDoc); err != nil {
		t.Fatalf("Engine.FormatDocument(txt): %v", err)
	}
	if got := txtDoc.Buffer.String(); got != "line one\nline two\n" {
		t.Fatalf("expected trimmed+final-newline buffer text, got %q", got)
	}
	if gotEOL := txtDoc.Buffer.LineEnding(); gotEOL != "\r\n" {
		t.Fatalf("expected buffer LineEnding=CRLF, got %q", gotEOL)
	}
	var savedBuf strings.Builder
	if _, err := txtDoc.Buffer.WriteTo(&savedBuf); err != nil {
		t.Fatal(err)
	}
	if got := savedBuf.String(); got != "line one\r\nline two\r\n" {
		t.Fatalf("expected WriteTo CRLF output, got %q", got)
	}

	// 4. Engine.EditorConfigFor returns detected config.
	ec := eng.EditorConfigFor("notes.txt")
	if ec.EndOfLine != "crlf" {
		t.Fatalf("expected EndOfLine=crlf from EditorConfigFor, got %+v", ec)
	}
}

func TestEngineFormatterConfigSelection(t *testing.T) {
	ws := t.TempDir()
	unformatted := "package demo\n\nfunc  Foo(x   int)int{\nreturn x+1\n}\n"
	goPath := filepath.Join(ws, "foo.go")
	if err := os.WriteFile(goPath, []byte(unformatted), 0o644); err != nil {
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

	// 1. "none" skips formatting without altering the buffer.
	eng.SetFormatterConfig(FormatterConfig{Formatters: map[string]string{"go": "none"}})
	res, err := eng.FormatDocument(context.Background(), doc)
	if err != nil {
		t.Fatalf("FormatDocument(none): %v", err)
	}
	if res.Formatter != "none" || doc.Buffer.String() != unformatted {
		t.Fatalf("expected formatter=none to leave source untouched, got tool=%q src=%q", res.Formatter, doc.Buffer.String())
	}

	// 2. Explicit "gofmt" formats Go source cleanly.
	eng.SetFormatterConfig(FormatterConfig{Formatters: map[string]string{"go": "gofmt"}})
	res, err = eng.FormatDocument(context.Background(), doc)
	if err != nil {
		t.Fatalf("FormatDocument(gofmt): %v", err)
	}
	if !strings.Contains(doc.Buffer.String(), "func Foo(x int) int {") {
		t.Fatalf("expected gofmt output, got:\n%s", doc.Buffer.String())
	}
	if res.Formatter != "gofmt" && res.Formatter != "go/format" {
		t.Fatalf("expected formatter=gofmt or go/format, got %q", res.Formatter)
	}

	// 3. DetectFormatterTool reports gofmt installed.
	if _, ok := DetectFormatterTool(ws, "gofmt"); !ok {
		t.Fatalf("expected gofmt to be reported installed")
	}
}
