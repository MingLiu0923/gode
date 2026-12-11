package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gode/internal/lsp"
)

func TestWorkspaceEditFollowsOnlyLinksIntoMountedRoots(t *testing.T) {
	primary, attached, outside := t.TempDir(), t.TempDir(), t.TempDir()
	e, err := New(primary, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, _, err = e.AddWorkspaceRoot(attached); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{primary, attached, outside} {
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	good := filepath.Join(primary, "local-link.txt")
	if err := os.Symlink(filepath.Join(attached, "a.txt"), good); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	bad := filepath.Join(primary, "external-link.txt")
	if err := os.Symlink(filepath.Join(outside, "a.txt"), bad); err != nil {
		t.Fatal(err)
	}
	edit := []lsp.TextEdit{{Range: lsp.Range{End: lsp.Position{Character: 8}}, NewText: "changed"}}
	changes := map[string][]lsp.TextEdit{lsp.PathToURI(good): edit, lsp.PathToURI(bad): edit}
	if _, err := e.ApplyWorkspaceEdit(context.Background(), &lsp.WorkspaceEdit{Changes: changes}); err == nil {
		t.Fatal("expected external symlink to be refused")
	}
	for _, dir := range []string{primary, attached, outside} {
		if b, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(b) != "original" {
			t.Fatalf("partial write in %s: %s %v", dir, b, err)
		}
	}
	delete(changes, lsp.PathToURI(bad))
	if _, err := e.ApplyWorkspaceEdit(context.Background(), &lsp.WorkspaceEdit{Changes: changes}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(attached, "a.txt")); err != nil || string(b) != "changed" {
		t.Fatalf("valid mounted target: %s %v", b, err)
	}
}
