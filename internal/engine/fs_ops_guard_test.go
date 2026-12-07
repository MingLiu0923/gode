package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestDeleteWorkspacePathRejectsMissingAndOutsidePaths guards against MCP agents being told
// a delete succeeded when nothing was removed (absolute paths used to be silently re-rooted
// under the workspace and os.RemoveAll returns nil for missing paths).
func TestDeleteWorkspacePathRejectsMissingAndOutsidePaths(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	sentinel := filepath.Join(outsideDir, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()
	ctx := context.Background()

	if err := eng.DeleteWorkspacePath(ctx, sentinel); err == nil {
		t.Fatalf("deleting absolute path outside workspace should fail")
	}
	if err := eng.DeleteWorkspacePath(ctx, "does/not/exist.go"); err == nil {
		t.Fatalf("deleting a missing workspace path should fail instead of reporting success")
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("sentinel outside workspace must survive: %v", err)
	}
}

// TestGUIDeletePathStaysIdempotentForExternallyRemovedFiles keeps the file-tree flow
// working when a file was already removed outside Gode: the GUI delete must still
// succeed and close the stale tab instead of failing with "path not found".
func TestGUIDeletePathStaysIdempotentForExternallyRemovedFiles(t *testing.T) {
	ws := t.TempDir()
	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	abs, err := eng.CreateFile("gone.go")
	if err != nil {
		t.Fatalf("CreateFile: %v", err)
	}
	if _, err := eng.GetOrOpenDocument(abs); err != nil {
		t.Fatalf("GetOrOpenDocument: %v", err)
	}
	if err := os.Remove(abs); err != nil {
		t.Fatal(err)
	}
	if err := eng.DeletePath("gone.go"); err != nil {
		t.Fatalf("GUI DeletePath of externally removed file should succeed, got %v", err)
	}
	eng.mu.RLock()
	_, stillOpen := eng.docs[abs]
	eng.mu.RUnlock()
	if stillOpen {
		t.Fatalf("stale document should be closed after GUI delete")
	}
}

// TestWorkspaceFileOpsAcceptAbsolutePathsInsideRoot ensures absolute paths that point inside
// the workspace resolve to that location instead of being nested under the root again.
func TestWorkspaceFileOpsAcceptAbsolutePathsInsideRoot(t *testing.T) {
	ws := t.TempDir()
	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()
	ctx := context.Background()

	absTarget := filepath.Join(eng.rootDir, "pkg", "a.go")
	rel, err := eng.CreateWorkspaceFile(ctx, absTarget, "package pkg\n")
	if err != nil {
		t.Fatalf("CreateWorkspaceFile(abs inside root): %v", err)
	}
	if rel != "pkg/a.go" {
		t.Fatalf("expected rel pkg/a.go, got %q", rel)
	}
	if _, err := os.Stat(absTarget); err != nil {
		t.Fatalf("file should exist at the absolute target: %v", err)
	}
	if err := eng.DeleteWorkspacePath(ctx, absTarget); err != nil {
		t.Fatalf("DeleteWorkspacePath(abs inside root): %v", err)
	}
	if _, err := os.Stat(absTarget); !os.IsNotExist(err) {
		t.Fatalf("file should be deleted, stat err=%v", err)
	}
}
