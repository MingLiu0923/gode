package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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
