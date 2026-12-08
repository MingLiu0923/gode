package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
)

func TestNavRequestCancellationAndFriendlyTimeout(t *testing.T) {
	if lspNavTimeout < 30*time.Second {
		t.Fatalf("lspNavTimeout = %v, want >= 30s for large workspaces", lspNavTimeout)
	}
	if lspUsagesTimeout < 30*time.Second {
		t.Fatalf("lspUsagesTimeout = %v, want >= 30s for large workspaces", lspUsagesTimeout)
	}
	if lspPeekTimeout < 20*time.Second {
		t.Fatalf("lspPeekTimeout = %v, want >= 20s for large workspaces", lspPeekTimeout)
	}

	ws := t.TempDir()
	goFile := filepath.Join(ws, "main.go")
	if err := os.WriteFile(goFile, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	app := NewApp(eng, "MCP", filepath.Join(t.TempDir(), "settings.json"))
	doc, err := eng.GetOrOpenDocument(goFile)
	if err != nil {
		t.Fatalf("GetOrOpenDocument: %v", err)
	}

	ctx1, cancel1, seq1 := app.beginNavRequest(doc, "查找定义", "definition")
	defer cancel1()
	if seq1 == 0 {
		t.Fatalf("expected non-zero navSeq")
	}
	if app.statusMsg == "" {
		t.Fatalf("expected immediate statusMsg feedback when navigation starts")
	}

	// A second navigation request cancels the first and advances navSeq.
	ctx2, cancel2, seq2 := app.beginNavRequest(doc, "查找实现", "implementations")
	defer cancel2()
	if seq2 <= seq1 {
		t.Fatalf("expected seq2 (%d) > seq1 (%d)", seq2, seq1)
	}
	if ctx1.Err() != context.Canceled {
		t.Fatalf("expected first navigation ctx to be canceled, got %v", ctx1.Err())
	}
	if ctx2.Err() != nil {
		t.Fatalf("expected active navigation ctx to remain live, got %v", ctx2.Err())
	}

	// stopAllTimers cancels active navigation requests cleanly.
	app.stopAllTimers()
	if ctx2.Err() != context.Canceled {
		t.Fatalf("expected stopAllTimers to cancel active nav ctx, got %v", ctx2.Err())
	}

	// Timeout error message should be user-friendly instead of raw "context deadline exceeded".
	prevLocale := UILocale()
	t.Cleanup(func() { SetUILocale(prevLocale) })

	SetUILocale("zh-Hans")
	zhMsg := app.formatNavError(doc, context.DeadlineExceeded)
	if strings.Contains(zhMsg, "context deadline exceeded") || !strings.Contains(zhMsg, "超时") {
		t.Fatalf("unexpected zh timeout message: %q", zhMsg)
	}

	SetUILocale("en")
	enMsg := app.formatNavError(doc, context.DeadlineExceeded)
	if strings.Contains(enMsg, "context deadline exceeded") || !strings.Contains(strings.ToLower(enMsg), "timed out") {
		t.Fatalf("unexpected en timeout message: %q", enMsg)
	}
}
