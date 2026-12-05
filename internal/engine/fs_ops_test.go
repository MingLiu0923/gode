package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEngineFSOpsAndAgentEditTracking(t *testing.T) {
	ws := t.TempDir()
	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	// Create dir & file
	if _, err := eng.CreateDir("app/consumer/handler"); err != nil {
		t.Fatalf("CreateDir: %v", err)
	}
	abs, err := eng.CreateFile("app/consumer/handler/event.go")
	if err != nil {
		t.Fatalf("CreateFile: %v", err)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("expected created file on disk: %v", err)
	}

	// Dotfiles should be listed by ListFiles and dotdirs by ListWorkspaceDirs
	if _, err := eng.CreateFile(".agents/rules.md"); err != nil {
		t.Fatalf("CreateFile dotdir: %v", err)
	}
	files, err := eng.ListFiles(context.Background(), "")
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	foundDot := false
	for _, f := range files {
		if f.RelPath == ".agents/rules.md" {
			foundDot = true
		}
	}
	if !foundDot {
		t.Fatalf("expected .agents/rules.md in ListFiles, got %+v", files)
	}

	// AI edit tracking & revert
	if err := os.WriteFile(abs, []byte("package handler\n\nfunc Handle() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.EditFile(context.Background(), EditRequest{
		Path:    "app/consumer/handler/event.go",
		OldText: "func Handle() {}",
		NewText: "func Handle() { /* ai */ }",
	}); err != nil {
		t.Fatalf("EditFile: %v", err)
	}
	if !eng.IsAgentEdited(abs) {
		t.Fatalf("expected IsAgentEdited == true after MCP EditFile")
	}
	if err := eng.RevertAgentEdit(abs); err != nil {
		t.Fatalf("RevertAgentEdit: %v", err)
	}
	if eng.IsAgentEdited(abs) {
		t.Fatalf("expected IsAgentEdited == false after revert")
	}
	rd, _ := eng.ReadFile(context.Background(), "app/consumer/handler/event.go", 0, 0)
	if rd.Content != "package handler\n\nfunc Handle() {}\n" {
		t.Fatalf("unexpected content after revert: %q", rd.Content)
	}

	// Rename & delete
	newAbs, err := eng.RenamePath("app/consumer/handler/event.go", "app/consumer/handler/event_v2.go")
	if err != nil {
		t.Fatalf("RenamePath: %v", err)
	}
	if filepath.Base(newAbs) != "event_v2.go" {
		t.Fatalf("unexpected renamed path: %s", newAbs)
	}
	if err := eng.DeletePath("app/consumer/handler/event_v2.go"); err != nil {
		t.Fatalf("DeletePath: %v", err)
	}
	if _, err := os.Stat(newAbs); !os.IsNotExist(err) {
		t.Fatalf("expected file deleted")
	}
}
