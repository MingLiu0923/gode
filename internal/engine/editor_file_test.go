package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"gode/internal/lsp"
)

func editorFixture(t *testing.T, data string) (*Engine, *Document) {
	t.Helper()
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(root, "sub", "example.txt")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return editorOpen(t, root, path)
}

func editorOpen(t *testing.T, root, path string) (*Engine, *Document) {
	t.Helper()
	e, err := New(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	d, err := e.GetOrOpenDocumentDeferredLSP(path)
	if err != nil {
		t.Fatal(err)
	}
	return e, d
}

func acquireEditor(t *testing.T, e *Engine, d *Document, kind string, readOnly bool) *EditorFile {
	t.Helper()
	f, err := e.AcquireEditorFile(d, kind, readOnly)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func requireEditorBytes(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("got disk bytes %q, %v; want %q", data, err, want)
	}
}

func TestEditorFileRawTextAndAtomicSave(t *testing.T) {
	const input = "\ufeff# 配置\r\nname=Alice\nkeep=♣\r\n"
	const output = "\ufeff# 配置\r\nname=Bob\nkeep=♣\r\n"
	e, d := editorFixture(t, input)
	fd, err := os.Open(d.AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	before, err := fd.Stat()
	fd.Close()
	if err != nil {
		t.Fatal(err)
	}
	f := acquireEditor(t, e, d, "text", false)
	snapshot := f.Bytes()
	if string(snapshot) != input {
		t.Fatalf("lost line endings or BOM: %q", snapshot)
	}
	snapshot[0] = 'x'
	if err := f.Check(); err != nil || string(f.Bytes()) != input {
		t.Fatalf("aliased snapshot: %v", err)
	}
	if err := f.Save([]byte{0xff}); err == nil {
		t.Fatal("accepted invalid UTF-8")
	}
	requireEditorBytes(t, d.AbsPath, input)
	saved := []byte(output)
	if err := f.Save(saved); err != nil {
		t.Fatal(err)
	}
	saved[0] = 'x'
	if err := f.Check(); err != nil || string(f.Bytes()) != output {
		t.Fatalf("stale baseline: %v", err)
	}
	after, err := os.Stat(d.AbsPath)
	if err != nil || os.SameFile(before, after) || before.Mode().Perm() != after.Mode().Perm() {
		t.Fatalf("expected atomic replacement preserving mode, %v %v", after, err)
	}
	requireEditorBytes(t, d.AbsPath, output)
	var live, original bytes.Buffer
	_, _ = d.Buffer.WriteTo(&live)
	_, _ = d.Original.WriteTo(&original)
	if live.String() != output || original.String() != output || d.Buffer.Modified() || d.SizeBytes != int64(len(output)) {
		t.Fatalf("buffers differ from disk %q, %q", live.String(), original.String())
	}
	if err := f.Save(nil); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, d.AbsPath, "")
	f.Close()
	f.Close()
	if err := f.Save([]byte("late")); err == nil || f.Bytes() != nil || f.Check() == nil {
		t.Fatal("closed lease remained usable")
	}
	if err := e.SaveFile(t.Context(), d.AbsPath); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, d.AbsPath, "")
}

func TestEditorFileBinaryIsNeverSavedThroughTextBuffer(t *testing.T) {
	e, d := editorFixture(t, "\x00\xffabc")
	if _, err := e.AcquireEditorFile(d, "text", false); err == nil {
		t.Fatal("accepted binary as text")
	}
	f := acquireEditor(t, e, d, "bytes", false)
	if string(f.Bytes()) != "\x00\xffabc" {
		t.Fatal("used text preview in place of binary source")
	}
	if err := f.Save([]byte("\x00\xffnew")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if !d.BinaryFile || d.Buffer.Len() != 0 || e.SaveFile(t.Context(), d.AbsPath) == nil {
		t.Fatal("binary became writable text")
	}
	requireEditorBytes(t, d.AbsPath, "\x00\xffnew")
}

func TestEditorFileConflictDoesNotOverwriteAndCopyIsExclusive(t *testing.T) {
	for _, sameBytes := range []bool{false, true} {
		t.Run(map[bool]string{false: "digest", true: "identity"}[sameBytes], func(t *testing.T) {
			e, d := editorFixture(t, "old")
			original, err := os.Stat(d.AbsPath)
			if err != nil {
				t.Fatal(err)
			}
			f := acquireEditor(t, e, d, "text", false)
			content := "ext"
			if sameBytes {
				content = "old"
				tmp := filepath.Join(e.RootDir(), "tmp")
				if err := os.WriteFile(tmp, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(tmp, d.AbsPath); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(d.AbsPath, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(d.AbsPath, original.ModTime(), original.ModTime()); err != nil {
				t.Fatal(err)
			}
			if !errors.Is(f.Check(), ErrEditorFileConflict) || !errors.Is(f.Save([]byte("mine")), ErrEditorFileConflict) {
				t.Fatal("missed external conflict")
			}
			requireEditorBytes(t, d.AbsPath, content)
			if reloaded := e.hotReloadCleanBuffer(d.AbsPath); reloaded != "" || d.Buffer.String() != "old" {
				t.Fatal("watcher overwrote a leased buffer")
			}
			dst := filepath.Join(e.RootDir(), "copy.txt")
			if err := f.SaveCopy(dst, []byte("mine")); err != nil {
				t.Fatal(err)
			}
			if err := f.SaveCopy(dst, []byte("replace")); err == nil {
				t.Fatal("overwrote existing copy")
			}
			if err := f.SaveCopy(filepath.Join(t.TempDir(), "escaped.txt"), []byte("outside")); err == nil {
				t.Fatal("export outside root")
			}
			requireEditorBytes(t, dst, "mine")
			if string(f.Bytes()) != "old" || !errors.Is(f.Check(), ErrEditorFileConflict) {
				t.Fatal("export moved the save point")
			}
			f.Close()
			fresh := acquireEditor(t, e, d, "text", false)
			if string(fresh.Bytes()) != content || d.Buffer.String() != content || d.Buffer.Modified() {
				t.Fatal("reopen failed to refresh the clean source")
			}
		})
	}
}

func TestEditorFileReadOnlyDirtyAndStaleHandles(t *testing.T) {
	e, d := editorFixture(t, "abc")
	d.Buffer.Set("unsaved")
	if _, err := e.AcquireEditorFile(d, "text", false); err == nil || d.Buffer.String() != "unsaved" {
		t.Fatal("took dirty buffer")
	}
	d.Buffer.Reset("abc")
	if _, err := e.AcquireEditorFile(d, "other", false); err == nil {
		t.Fatal("unknown source kind")
	}
	f := acquireEditor(t, e, d, "text", true)
	if f.Save([]byte("new")) == nil || f.SaveCopy("copy", []byte("new")) == nil || f.Backup([]byte("new"), "a/b", "1", "s") == nil {
		t.Fatal("read-only session wrote data")
	}
	f.Close()
	f = acquireEditor(t, e, d, "text", false)
	d.Buffer.Set("concurrent")
	if f.Save([]byte("new")) == nil || d.Buffer.String() != "concurrent" {
		t.Fatal("overwrote an unexpected local edit")
	}
	d.Buffer.Reset("abc")
	e.CloseDocument(d.AbsPath)
	if f.Save([]byte("new")) == nil || e.EditorFileOwned(d.AbsPath) {
		t.Fatal("close did not release lease")
	}
	if _, err := e.AcquireEditorFile(d, "text", false); err == nil {
		t.Fatal("accepted stale document")
	}
	requireEditorBytes(t, d.AbsPath, "abc")
}

func TestEditorFileRejectsPermissionLossAndOversize(t *testing.T) {
	e, d := editorFixture(t, "abc")
	f := acquireEditor(t, e, d, "text", false)
	if err := os.Chmod(d.AbsPath, 0400); err != nil {
		t.Fatal(err)
	}
	if err := f.Save([]byte("abc")); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("write after permission loss: %v", err)
	}
	f.Close()
	if _, err := e.AcquireEditorFile(d, "text", false); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("write lease for read-only file: %v", err)
	}
	read := acquireEditor(t, e, d, "text", true)
	if string(read.Bytes()) != "abc" {
		t.Fatal("read-only failed")
	}
	read.Close()
	if err := os.Chmod(d.AbsPath, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(d.AbsPath, MaxEditorFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.AcquireEditorFile(d, "bytes", true); err == nil {
		t.Fatal("unbounded source")
	}
}

func TestEditorFileRejectsEscapesAndDetachedRoot(t *testing.T) {
	e, d := editorFixture(t, "inside")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	external, err := e.GetOrOpenDocumentDeferredLSP(outside)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.AcquireEditorFile(external, "text", true); err == nil {
		t.Fatal("read external file")
	}
	if _, _, err = e.AddWorkspaceRoot(filepath.Dir(outside)); err != nil {
		t.Fatal(err)
	}
	e.CloseDocument(outside)
	attached, err := e.GetOrOpenDocumentDeferredLSP(outside)
	if err != nil {
		t.Fatal(err)
	}
	f := acquireEditor(t, e, attached, "text", false)
	if err = e.RemoveWorkspaceRoot(filepath.Dir(outside)); err != nil {
		t.Fatal(err)
	}
	if f.Save([]byte("detached")) == nil || f.Check() == nil {
		t.Fatal("retained detached root")
	}
	f = acquireEditor(t, e, d, "text", false)
	if err = os.Remove(d.AbsPath); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, d.AbsPath); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	if f.Save([]byte("outside write")) == nil {
		t.Fatal("saved through retargeted link")
	}
	f.Close()
	if _, err = e.AcquireEditorFile(d, "text", true); err == nil {
		t.Fatal("read symlink outside workspace")
	}
	requireEditorBytes(t, outside, "outside")
}

func TestEditorFileOwnershipCoversOtherEnginesAndEditRoutes(t *testing.T) {
	e, d := editorFixture(t, "hello")
	other, alias := editorOpen(t, filepath.Dir(d.AbsPath), d.AbsPath)
	f := acquireEditor(t, e, d, "text", false)
	ctx := context.Background()
	if !other.EditorFileOwned(alias.AbsPath) {
		t.Fatal("other window saw file as writable")
	}
	if _, err := other.AcquireEditorFile(alias, "text", false); !errors.Is(err, ErrEditorFileOwned) {
		t.Fatalf("second writer: %v", err)
	}
	ro := acquireEditor(t, other, alias, "text", true)
	if string(ro.Bytes()) != "hello" {
		t.Fatal("read-only snapshot unavailable")
	}
	ro.Close()
	edit := &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{d.URI: {{NewText: "change"}}}}
	for name, write := range map[string]func() error{
		"check": func() error { return e.CheckWorkspaceFileWrite(d.AbsPath) },
		"AI": func() error {
			_, err := other.EditFile(ctx, EditRequest{Path: alias.AbsPath, FullFile: true, NewText: "AI", Save: true})
			return err
		},
		"text":   func() error { return other.SaveFile(ctx, alias.AbsPath) },
		"format": func() error { _, err := e.FormatDocument(ctx, d); return err },
		"replace": func() error {
			_, _, err := other.WorkspaceReplace(ctx, SearchRequest{Query: "hello"}, "bye", alias.AbsPath)
			return err
		},
		"refactor":     func() error { _, err := other.ApplyWorkspaceEdit(ctx, edit); return err },
		"agent revert": func() error { return e.RevertAgentEdit(d.AbsPath) },
		"delete":       func() error { return e.DeletePath("sub") },
		"rename":       func() error { _, err := e.RenamePath("sub", "new"); return err },
	} {
		if err := write(); !errors.Is(err, ErrEditorFileOwned) {
			t.Errorf("%s not blocked: %v", name, err)
		}
	}
	requireEditorBytes(t, d.AbsPath, "hello")
	if d.Buffer.Modified() || alias.Buffer.Modified() || other.IsAgentEdited(alias.AbsPath) {
		t.Fatal("blocked edits changed state")
	}
	if err := f.Save([]byte("hello plugin")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if other.EditorFileOwned(alias.AbsPath) {
		t.Fatal("failed to release ownership")
	}
	if err := other.SaveFile(ctx, alias.AbsPath); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, d.AbsPath, "hello plugin")
}

func TestEditorFileSymlinkAndHardlinkAliases(t *testing.T) {
	e, d := editorFixture(t, "hello")
	link := filepath.Join(e.RootDir(), "alias")
	if err := os.Symlink(d.AbsPath, link); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	alias, err := e.GetOrOpenDocumentDeferredLSP(link)
	if err != nil {
		t.Fatal(err)
	}
	f := acquireEditor(t, e, alias, "text", false)
	if !e.EditorFileOwned(d.AbsPath) {
		t.Fatal("symlink bypassed lease")
	}
	if err = f.Save([]byte("edited")); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Readlink(link); err != nil {
		t.Fatal("atomic replacement destroyed symlink")
	}
	requireEditorBytes(t, d.AbsPath, "edited")
	if runtime.GOOS != "windows" {
		hard := filepath.Join(e.RootDir(), "same")
		if err = os.Link(d.AbsPath, hard); err != nil {
			t.Fatal(err)
		}
		if !e.EditorFileOwned(hard) {
			t.Fatal("hard link bypassed lease")
		}
	}
}

func TestEditorFileReadSnapshotDuringSave(t *testing.T) {
	e, d := editorFixture(t, "a\nb")
	f := acquireEditor(t, e, d, "text", false)
	if err := f.Backup([]byte("unconfirmed"), "a/b", "1", "s"); err != nil {
		t.Fatal(err)
	}
	r, err := e.OpenFile(t.Context(), d.AbsPath, 1, 1)
	if err != nil || !r.EditorSnapshot || r.Content != "a\nb" || r.Modified {
		t.Fatalf("open result %+v, %v", r, err)
	}
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 10; i++ {
			if err := f.Save([]byte([]string{"first\nother", "a\nb"}[i%2])); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 0; i < 100; i++ {
		r, err := e.ReadFile(t.Context(), d.AbsPath, 1, 2)
		if err != nil || !r.EditorSnapshot || r.Modified || r.LineCount != 2 || int64(len(r.Content)) != r.SizeBytes || (r.Content != "a\nb" && r.Content != "first\nother") {
			t.Errorf("inconsistent result %+v, %v", r, err)
			break
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.Close()
	r, err = e.ReadFile(t.Context(), d.AbsPath, 0, 0)
	if err != nil || r.EditorSnapshot {
		t.Fatalf("snapshot flag after close: %+v %v", r, err)
	}
}

func TestEditorFileCheckpointSurvivesRefusedRestore(t *testing.T) {
	e, d := editorFixture(t, "original")
	id := e.BeginCheckpointTurn("s", "t", "baseline")
	if _, err := e.EditFile(t.Context(), EditRequest{Path: d.AbsPath, FullFile: true, NewText: "saved", Save: true}); err != nil {
		t.Fatal(err)
	}
	e.EndCheckpointTurn(id)
	f := acquireEditor(t, e, d, "text", false)
	if _, err := e.RestoreToCheckpoint(id); !errors.Is(err, ErrEditorFileOwned) || !e.HasCheckpoint(id) {
		t.Fatalf("lost checkpoint: %v", err)
	}
	if err := e.RejectAgentHunk(d.AbsPath, 0); !errors.Is(err, ErrEditorFileOwned) {
		t.Fatalf("unprotected diff: %v", err)
	}
	if _, err := e.RevertAllAgentEdits(); !errors.Is(err, ErrEditorFileOwned) || !e.IsAgentEdited(d.AbsPath) {
		t.Fatalf("lost review: %v", err)
	}
	requireEditorBytes(t, d.AbsPath, "saved")
	f.Close()
	if _, err := e.RestoreToCheckpoint(id); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, d.AbsPath, "original")
}

func TestEditorFileCloseAfterConflictDoesNotLeaveStaleSource(t *testing.T) {
	e, d := editorFixture(t, "before")
	f := acquireEditor(t, e, d, "text", false)
	info, err := os.Stat(d.AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.AbsPath, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(d.AbsPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(f.Check(), ErrEditorFileConflict) {
		t.Fatal("conflict missed")
	}
	f.Close()
	if err := e.SaveFile(t.Context(), d.AbsPath); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, d.AbsPath, "edited")
}

func TestEditorFileDirtyAliasPreventsHandoff(t *testing.T) {
	e, d := editorFixture(t, "before")
	_, alias := editorOpen(t, filepath.Dir(d.AbsPath), d.AbsPath)
	alias.Buffer.Set("dirty")
	if _, err := e.AcquireEditorFile(d, "text", false); err == nil {
		t.Fatal("granted writer despite unsaved source in another window")
	}
	if e.EditorFileOwned(d.AbsPath) || alias.Buffer.String() != "dirty" {
		t.Fatal("failed handoff mutated another window")
	}
}

func TestEditorFileExclusiveAcrossProcesses(t *testing.T) {
	const key = "GODE_TEST_EDITOR_LEASE_TARGET"
	if path := os.Getenv(key); path != "" {
		dir := filepath.Dir(path)
		e, d := editorOpen(t, filepath.Dir(dir), path)
		if _, err := e.AcquireEditorFile(d, "text", false); !errors.Is(err, ErrEditorFileOwned) {
			t.Fatalf("writer from second process: %v", err)
		}
		if _, err := e.EditFile(t.Context(), EditRequest{Path: path, FullFile: true, NewText: "unexpected"}); !errors.Is(err, ErrEditorFileOwned) {
			t.Fatalf("native edit from second process: %v", err)
		}
		alias := path + ".alias"
		if _, err := os.Lstat(alias); err == nil {
			if _, err := e.EditFile(t.Context(), EditRequest{Path: alias, FullFile: true, NewText: "unexpected"}); !errors.Is(err, ErrEditorFileOwned) {
				t.Fatalf("symlink edit from second process: %v", err)
			}
		}
		ro := acquireEditor(t, e, d, "text", true)
		if len(ro.Bytes()) == 0 {
			t.Fatal("read-only access unexpectedly blocked")
		}
		if r, err := e.EditorRecovery(d); err != nil {
			t.Fatal(err)
		} else if r != nil && !errors.Is(e.DiscardEditorRecovery(d, r), ErrEditorFileOwned) {
			t.Fatal("second process discarded the live writer's recovery copy")
		}
		if _, err := e.RenamePath(dir, dir+".moved"); !errors.Is(err, ErrEditorFileOwned) {
			t.Fatalf("renamed leased parent: %v", err)
		}
		if err := e.DeletePath(dir); !errors.Is(err, ErrEditorFileOwned) {
			t.Fatalf("deleted leased parent: %v", err)
		}
		return
	}
	e, d := editorFixture(t, "first")
	if err := os.Symlink(d.AbsPath, d.AbsPath+".alias"); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	f := acquireEditor(t, e, d, "text", false)
	for _, step := range []string{"initial", "save", "external"} {
		if step == "save" {
			if err := f.Save([]byte("second")); err != nil {
				t.Fatal(err)
			}
		} else if step == "external" {
			if err := f.Backup([]byte("preserve"), "a/b", "1", "s"); err != nil {
				t.Fatal(err)
			}
			tmp := filepath.Join(e.RootDir(), "external")
			if err := os.WriteFile(tmp, []byte("replacement"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, d.AbsPath); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestEditorFileExclusiveAcrossProcesses$")
		cmd.Env = append(os.Environ(), key+"="+d.AbsPath, "GORACE=atexit_sleep_ms=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", step, err, out)
		}
	}
	if r, err := f.Recovery(); err != nil || r == nil || !r.Conflict || string(r.Data) != "preserve" {
		t.Fatalf("backup lost: %+v, %v", r, err)
	}
	f.Close()
	if _, err := e.RenamePath("sub", "available"); err != nil {
		t.Fatal(err)
	}
}

func TestEditorFileRevocationAtPublicationPreservesOriginalAndPriorBackup(t *testing.T) {
	e, d := editorFixture(t, "original")
	f := acquireEditor(t, e, d, "text", false)
	if err := f.Backup([]byte("previous"), "p/e", "1", "s"); err != nil {
		t.Fatal(err)
	}
	f.SetCommitCheck(func() error { return context.Canceled })
	if err := f.Save([]byte("blocked")); !errors.Is(err, context.Canceled) {
		t.Fatalf("save: %v", err)
	}
	if err := f.SaveCopy("blocked.txt", []byte("blocked")); !errors.Is(err, context.Canceled) {
		t.Fatalf("copy: %v", err)
	}
	if err := f.Backup([]byte("blocked"), "p/e", "1", "s2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("backup: %v", err)
	}
	requireEditorBytes(t, d.AbsPath, "original")
	for _, dir := range []string{e.RootDir(), filepath.Dir(d.AbsPath)} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("uncommitted output leaked: %v %v", entries, err)
		}
	}
	if r, err := f.Recovery(); err != nil || r == nil || string(r.Data) != "previous" {
		t.Fatalf("lost backup: %+v %v", r, err)
	}
	f.SetCommitCheck(nil)
	if err := f.Save([]byte("accepted")); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, d.AbsPath, "accepted")
}

func TestEditorFileDetachedSymlinkTargetCannotRegainOwnership(t *testing.T) {
	e, d := editorFixture(t, "base")
	dir := t.TempDir()
	target := filepath.Join(dir, "other")
	if err := os.WriteFile(target, []byte("attached"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.AddWorkspaceRoot(dir); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(filepath.Dir(d.AbsPath), "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	doc, err := e.GetOrOpenDocumentDeferredLSP(alias)
	if err != nil {
		t.Fatal(err)
	}
	f := acquireEditor(t, e, doc, "text", false)
	if err = e.RemoveWorkspaceRoot(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.AddWorkspaceRoot(dir); err != nil {
		t.Fatal(err)
	}
	if err = f.Save([]byte("expired")); err == nil || f.Bytes() != nil || e.EditorFileOwned(alias) {
		t.Fatal("detached lease revived after reattach")
	}
	requireEditorBytes(t, target, "attached")
}

func TestEditorFileNoMountEscapeAfterRootRetarget(t *testing.T) {
	first, second, parent := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte(dir), 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(parent, "root")
	if err := os.Symlink(first, link); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	e, d := editorOpen(t, link, filepath.Join(link, "file"))
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(second, link); err != nil {
		t.Fatal(err)
	}
	if _, err := e.AcquireEditorFile(d, "text", true); err == nil {
		t.Fatal("authorized a different root after a symlink change")
	}
}

func TestEditorFileMetadataDuringCrossWindowCommit(t *testing.T) {
	e, d := editorFixture(t, "before")
	other, alias := editorOpen(t, filepath.Dir(d.AbsPath), d.AbsPath)
	f := acquireEditor(t, e, d, "bytes", false)
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 4; i++ {
			if err := f.Save([]byte([]string{"\x00\x01", "after"}[i%2])); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
			for _, doc := range []*Document{d, alias} {
				m := doc.Meta()
				if m.LargeFile || m.BinaryFile != (m.SizeBytes == 2) {
					t.Errorf("torn document metadata: %+v", m)
				}
			}
			other.ActiveLSPDocStats()
			runtime.Gosched()
		}
	}
}

func TestEditorFileCloseCancelsStagedPublication(t *testing.T) {
	for _, purpose := range []string{"save", "copy", "backup"} {
		t.Run(purpose, func(t *testing.T) {
			e, d := editorFixture(t, "before")
			f := acquireEditor(t, e, d, "text", false)
			entered := make(chan struct{})
			f.SetCommitCheck(func() error {
				close(entered)
				// Synchronize exactly at close's cancellation point.
				for !f.closing.Load() {
					runtime.Gosched()
				}
				return nil
			})
			done := make(chan error, 1)
			go func() {
				switch purpose {
				case "save":
					done <- f.Save([]byte("late"))
				case "copy":
					done <- f.SaveCopy("late", []byte("late"))
				case "backup":
					done <- f.Backup([]byte("late"), "p/e", "1", "s")
				}
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("never reached commit: %v", err)
			}
			f.Close()
			if err := <-done; !errors.Is(err, os.ErrClosed) {
				t.Fatalf("late publication: %v", err)
			}
			requireEditorBytes(t, d.AbsPath, "before")
			if _, err := os.Stat(filepath.Join(e.RootDir(), "late")); !os.IsNotExist(err) {
				t.Fatal("late export")
			}
			if r, err := e.EditorRecovery(d); r != nil || err != nil {
				t.Fatalf("late recovery: %+v, %v", r, err)
			}
		})
	}
}

func TestEditorFileExternalWriteWhileCheckingGrant(t *testing.T) {
	e, d := editorFixture(t, "before")
	f := acquireEditor(t, e, d, "text", false)
	st, err := os.Stat(d.AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	f.SetCommitCheck(func() error {
		if err := os.WriteFile(d.AbsPath, []byte("edited"), 0600); err != nil {
			return err
		}
		return os.Chtimes(d.AbsPath, st.ModTime(), st.ModTime())
	})
	if err := f.Save([]byte("plugin")); !errors.Is(err, ErrEditorFileConflict) {
		t.Fatalf("overwrote a competing save: %v", err)
	}
	requireEditorBytes(t, d.AbsPath, "edited")
}

func TestEditorFileSaveCopyToRemovedDirectoryIsAborted(t *testing.T) {
	e, d := editorFixture(t, "before")
	f := acquireEditor(t, e, d, "text", false)
	parent := filepath.Join(e.RootDir(), "exports")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	f.SetCommitCheck(func() error {
		if err := os.Rename(parent, parent+".old"); err != nil {
			return err
		}
		return os.Mkdir(parent, 0700)
	})
	if err := f.SaveCopy(filepath.Join(parent, "copy"), []byte("output")); err == nil {
		t.Fatal("export survived parent replacement")
	}
	for _, dir := range []string{parent, parent + ".old"} {
		if _, err := os.Stat(filepath.Join(dir, "copy")); !os.IsNotExist(err) {
			t.Fatalf("copy leaked to %s: %v", dir, err)
		}
	}
}

func TestEditorFileBytesSkipsTextSyncEvenForValidUTF8(t *testing.T) {
	e, _ := editorFixture(t, "unused")
	path := filepath.Join(e.RootDir(), "data.go")
	if err := os.WriteFile(path, []byte("package demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := e.GetOrOpenDocumentDeferredLSP(path)
	if err != nil {
		t.Fatal(err)
	}
	f := acquireEditor(t, e, d, "bytes", false)
	t.Setenv("GODE_LIFECYCLE_LSP_LOG", filepath.Join(t.TempDir(), "lsp.log"))
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	if err = e.StartLSP(t.Context(), lsp.ServerConfig{Name: "fake-go", Command: os.Args[0], Args: []string{"-test.run=^TestHelperLifecycleFakeLSPServer$"}, LanguageID: "go"}); err != nil {
		t.Fatal(err)
	}
	e.SyncDocument(d)
	if _, active, _, _ := e.ActiveLSPDocStats(); active != 0 {
		t.Fatal("byte source was sent to the text server")
	}
	f.Close()
	ro := acquireEditor(t, e, d, "bytes", true)
	e.SyncDocument(d)
	if _, active, _, _ := e.ActiveLSPDocStats(); active != 0 {
		t.Fatal("read-only byte source was sent to the text server")
	}
	ro.Close()
	e.SyncDocument(d)
	if _, active, _, _ := e.ActiveLSPDocStats(); active != 1 {
		t.Fatal("source handoff did not re-enable LSP")
	}
}

func TestEditorFileStaleSourceCannotOverwriteRetargetedLink(t *testing.T) {
	e, d := editorFixture(t, "old")
	second := filepath.Join(e.RootDir(), "second")
	if err := os.WriteFile(second, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(e.RootDir(), "alias")
	if err := os.Symlink(d.AbsPath, alias); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	other, doc := editorOpen(t, e.RootDir(), alias)
	f := acquireEditor(t, other, doc, "text", false)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(second, alias); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(f.Check(), ErrEditorFileConflict) {
		t.Fatal("missed link retarget")
	}
	f.Close()
	if err := other.SaveFile(t.Context(), alias); err == nil && doc.Buffer.String() != "new" {
		t.Fatal("stale buffer was writable")
	}
	requireEditorBytes(t, second, "new")
	requireEditorBytes(t, d.AbsPath, "old")
}

func TestEditorFileOversizeConflictBlocksStaleSourceUntilReopen(t *testing.T) {
	e, d := editorFixture(t, "old")
	f := acquireEditor(t, e, d, "text", false)
	if err := os.Truncate(d.AbsPath, MaxEditorFileBytes+1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := e.SaveFile(t.Context(), d.AbsPath); !errors.Is(err, ErrEditorFileConflict) {
		t.Fatalf("allowed save of stale buffer: %v", err)
	}
	info, err := os.Stat(d.AbsPath)
	if err != nil || info.Size() != MaxEditorFileBytes+1 {
		t.Fatal("truncated external content")
	}
}

func TestEditorFileFinalGrantCheckedAfterSourceComparison(t *testing.T) {
	e, d := editorFixture(t, "old")
	f := acquireEditor(t, e, d, "text", false)
	approved := false
	f.SetCommitCheck(func() error {
		if approved {
			return context.Canceled
		}
		approved = true
		return nil
	})
	if err := f.Save([]byte("rejected")); !errors.Is(err, context.Canceled) {
		t.Fatalf("missed final grant check: %v", err)
	}
	requireEditorBytes(t, d.AbsPath, "old")
}

func TestEditorFileNativeOperationsWithoutPrivateStorage(t *testing.T) {
	e, d := editorFixture(t, "before")
	t.Setenv("HOME", d.AbsPath)
	t.Setenv("USERPROFILE", d.AbsPath)
	if _, err := e.EditFile(t.Context(), EditRequest{Path: d.AbsPath, FullFile: true, NewText: "after", Save: true}); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, d.AbsPath, "after")
	if _, err := e.RenamePath("sub", "moved"); err != nil {
		t.Fatal(err)
	}
	if err := e.DeletePath("moved"); err != nil {
		t.Fatal(err)
	}
}
