package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// symlinkEscapeFixture builds a workspace containing `link -> <outside dir>` and
// `flink -> <outside file>` plus a regular file, returning the engine and paths.
func symlinkEscapeFixture(t *testing.T) (eng *Engine, ws, outside, victim string) {
	t.Helper()
	ws = t.TempDir()
	outside = t.TempDir()
	victim = filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("outside data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "inside.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "link")); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}
	if err := os.Symlink(victim, filepath.Join(ws, "flink")); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}
	eng, err := New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng, ws, outside, victim
}

func assertOutsideIntact(t *testing.T, outside, victim string) {
	t.Helper()
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "outside data" {
		t.Fatalf("file outside the workspace was modified: data=%q err=%v", data, err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("outside dir: %v", err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("outside dir must only contain victim.txt, got %v", names)
	}
}

// TestFSOpsRejectSymlinkEscapeOutsideWorkspace guards against a workspace symlink
// (link -> /outside/dir) letting MCP agents or the GUI create, rename or delete
// files outside the workspace through a lexically "inside" path like link/victim.txt.
func TestFSOpsRejectSymlinkEscapeOutsideWorkspace(t *testing.T) {
	eng, ws, outside, victim := symlinkEscapeFixture(t)
	ctx := context.Background()

	if err := eng.DeleteWorkspacePath(ctx, "link/victim.txt"); err == nil {
		t.Errorf("MCP DeleteWorkspacePath through symlinked dir must fail")
	}
	assertOutsideIntact(t, outside, victim)

	if err := eng.DeletePath("link/victim.txt"); err == nil {
		t.Errorf("GUI DeletePath through symlinked dir must fail")
	}
	assertOutsideIntact(t, outside, victim)

	if err := eng.DeleteWorkspacePath(ctx, filepath.Join(ws, "link", "victim.txt")); err == nil {
		t.Errorf("absolute path through symlinked dir must fail")
	}
	assertOutsideIntact(t, outside, victim)

	if _, err := eng.CreateWorkspaceFile(ctx, "link/created.txt", "x"); err == nil {
		t.Errorf("CreateWorkspaceFile through symlinked dir must fail")
	}
	if _, err := eng.CreateFile("link/deeper/created.txt"); err == nil {
		t.Errorf("CreateFile under a missing dir inside a symlinked dir must fail")
	}
	if _, err := eng.CreateDir("link/newdir"); err == nil {
		t.Errorf("CreateDir through symlinked dir must fail")
	}
	assertOutsideIntact(t, outside, victim)

	if _, err := eng.RenameWorkspacePath(ctx, "inside.txt", "link/moved.txt"); err == nil {
		t.Errorf("renaming into a symlinked dir must fail")
	}
	if _, err := os.Stat(filepath.Join(ws, "inside.txt")); err != nil {
		t.Errorf("inside.txt must stay in place after rejected rename: %v", err)
	}
	if _, err := eng.RenamePath("link/victim.txt", "stolen.txt"); err == nil {
		t.Errorf("renaming out of a symlinked dir must fail")
	}
	assertOutsideIntact(t, outside, victim)

	if _, err := eng.DuplicateFile("link/victim.txt"); err == nil {
		t.Errorf("DuplicateFile through symlinked dir must fail")
	}
	assertOutsideIntact(t, outside, victim)
}

// TestFSOpsCreateRefusesDanglingSymlinkTarget ensures creating a file whose final
// path element is a dangling symlink does not follow it and write outside the workspace.
func TestFSOpsCreateRefusesDanglingSymlinkTarget(t *testing.T) {
	eng, ws, outside, victim := symlinkEscapeFixture(t)
	if err := os.Symlink(filepath.Join(outside, "planted.txt"), filepath.Join(ws, "dangling")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := eng.CreateWorkspaceFile(context.Background(), "dangling", "payload"); err == nil {
		t.Errorf("creating over a dangling symlink must fail")
	}
	if _, err := os.Lstat(filepath.Join(outside, "planted.txt")); !os.IsNotExist(err) {
		t.Errorf("CreateFile followed a dangling symlink outside the workspace (err=%v)", err)
	}
	assertOutsideIntact(t, outside, victim)
}

// TestFSOpsOnSymlinkEntryAffectOnlyTheLink keeps deleting/renaming the symlink entry
// itself working, without touching what the link points to.
func TestFSOpsOnSymlinkEntryAffectOnlyTheLink(t *testing.T) {
	eng, ws, outside, victim := symlinkEscapeFixture(t)
	ctx := context.Background()

	renamed, err := eng.RenameWorkspacePath(ctx, "link", "link2")
	if err != nil {
		t.Fatalf("renaming the symlink entry itself should work: %v", err)
	}
	if renamed != "link2" {
		t.Fatalf("expected rel link2, got %q", renamed)
	}
	if fi, err := os.Lstat(filepath.Join(ws, "link2")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link2 should be a symlink after rename: fi=%v err=%v", fi, err)
	}
	assertOutsideIntact(t, outside, victim)

	if err := eng.DeleteWorkspacePath(ctx, "link2"); err != nil {
		t.Fatalf("deleting the dir symlink entry itself should work: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(ws, "link2")); !os.IsNotExist(err) {
		t.Fatalf("link2 should be gone, err=%v", err)
	}
	assertOutsideIntact(t, outside, victim)

	if err := eng.DeletePath("flink"); err != nil {
		t.Fatalf("GUI deleting the file symlink entry itself should work: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(ws, "flink")); !os.IsNotExist(err) {
		t.Fatalf("flink should be gone, err=%v", err)
	}
	assertOutsideIntact(t, outside, victim)
}

// TestFSOpsAllowSymlinksResolvingInsideWorkspace keeps symlinks that stay inside the
// workspace usable, including when the workspace root itself sits behind a symlink
// (macOS /var -> /private/var temp dirs).
func TestFSOpsAllowSymlinksResolvingInsideWorkspace(t *testing.T) {
	realWS := t.TempDir()
	if err := os.MkdirAll(filepath.Join(realWS, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realWS, "real", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(realWS, "real"), filepath.Join(realWS, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	rootLink := filepath.Join(t.TempDir(), "ws-link")
	if err := os.Symlink(realWS, rootLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, root := range []string{realWS, rootLink} {
		eng, err := New(root, "headless")
		if err != nil {
			t.Fatalf("engine.New(%s): %v", root, err)
		}
		ctx := context.Background()
		rel, err := eng.CreateWorkspaceFile(ctx, "alias/b.txt", "b")
		if err != nil {
			t.Fatalf("root=%s: create through in-workspace symlink should work: %v", root, err)
		}
		if rel != "alias/b.txt" {
			t.Fatalf("root=%s: unexpected rel %q", root, rel)
		}
		if err := eng.DeleteWorkspacePath(ctx, "alias/b.txt"); err != nil {
			t.Fatalf("root=%s: delete through in-workspace symlink should work: %v", root, err)
		}
		if _, err := eng.CreateDir("fresh/nested"); err != nil {
			t.Fatalf("root=%s: CreateDir in symlinked root should work: %v", root, err)
		}
		if err := eng.DeleteWorkspacePath(ctx, "fresh"); err != nil {
			t.Fatalf("root=%s: delete in symlinked root should work: %v", root, err)
		}
		_ = eng.Close()
	}
	if _, err := os.Stat(filepath.Join(realWS, "real", "a.txt")); err != nil {
		t.Fatalf("real/a.txt must be untouched: %v", err)
	}
}
