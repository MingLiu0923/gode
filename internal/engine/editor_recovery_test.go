package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEditorRecoveryRestartPreservesDirtyOutputAndDiskBaseline(t *testing.T) {
	e, d := editorFixture(t, "original")
	f := acquireEditor(t, e, d, "text", false)
	if r, err := f.Recovery(); r != nil || err != nil {
		t.Fatalf("spurious backup: %+v, %v", r, err)
	}
	if err := f.Backup([]byte("edit1"), "publisher/editor", "1.0", "a"); err != nil {
		t.Fatal(err)
	}
	if err := f.Backup([]byte("edit2\r\n"), "publisher/editor", "1.0", "b"); err != nil {
		t.Fatal(err)
	}
	if err := f.Backup([]byte{0xff}, "publisher/editor", "1.0", "bad"); err == nil {
		t.Fatal("invalid backup replaced last good snapshot")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if f.Check() == nil || f.DiscardBackup() == nil {
		t.Fatal("retired handle retained recovery rights")
	}
	other, doc := editorOpen(t, e.RootDir(), d.AbsPath)
	r, err := other.EditorRecovery(doc)
	if err != nil || r == nil || r.Provider != "publisher/editor" || r.Version != "1.0" || r.StateID != "b" || r.Kind != "text" || r.SavedAt.IsZero() || r.Conflict || string(r.Data) != "edit2\r\n" {
		t.Fatalf("invalid recovered output: %+v, %v", r, err)
	}
	f = acquireEditor(t, other, doc, "text", false)
	if string(f.Bytes()) != "original" || doc.Buffer.Modified() {
		t.Fatal("recovery replaced disk baseline")
	}
	requireEditorBytes(t, doc.AbsPath, "original")
	if err = f.Save(r.Data); err != nil {
		t.Fatal(err)
	}
	if r, err = f.Recovery(); r != nil || err != nil {
		t.Fatalf("stale backup after save: %+v, %v", r, err)
	}
	requireEditorBytes(t, doc.AbsPath, "edit2\r\n")
}

func TestEditorRecoveryConflictCanExportOrDiscard(t *testing.T) {
	e, d := editorFixture(t, "original")
	f := acquireEditor(t, e, d, "text", false)
	if err := os.WriteFile(d.AbsPath, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.Backup([]byte("ours"), "p/e", "1", "s"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	f = acquireEditor(t, e, d, "text", false)
	r, err := f.Recovery()
	if err != nil || r == nil || !r.Conflict || string(r.Data) != "ours" {
		t.Fatalf("unsafe recovery: %+v, %v", r, err)
	}
	if err = f.SaveCopy("recovered.txt", r.Data); err != nil {
		t.Fatal(err)
	}
	requireEditorBytes(t, filepath.Join(e.RootDir(), "recovered.txt"), "ours")
	requireEditorBytes(t, d.AbsPath, "external")
	if err = f.DiscardBackup(); err != nil {
		t.Fatal(err)
	}
	if r, err = f.Recovery(); r != nil || err != nil {
		t.Fatalf("retained discarded backup: %+v, %v", r, err)
	}
}

func TestEditorRecoveryPrivateAndChecksummed(t *testing.T) {
	e, d := editorFixture(t, "source")
	f := acquireEditor(t, e, d, "text", false)
	if err := f.Backup([]byte("do not truncate"), "p/e", "1", "s"); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config", "gode", "editor-recovery")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected private single-file recovery: %v %v", entries, err)
	}
	path := filepath.Join(dir, entries[0].Name())
	if runtime.GOOS != "windows" {
		for _, p := range []string{dir, path} {
			st, err := os.Stat(p)
			if err != nil || st.Mode().Perm()&0077 != 0 {
				t.Fatalf("non-private recovery: %s %v %v", p, st, err)
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		t.Fatalf("empty backup: %v", err)
	}
	if bytes.Contains(data, []byte(d.AbsPath)) {
		t.Fatal("private path embedded in recovery")
	}
	data[len(data)/2] ^= 1
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := f.Recovery(); err == nil || r != nil {
		t.Fatal("corrupt backup offered")
	}
	requireEditorBytes(t, d.AbsPath, "source")
}

func TestEditorRecoveryCleanupFailureDoesNotReplayCommittedSave(t *testing.T) {
	e, d := editorFixture(t, "original")
	f := acquireEditor(t, e, d, "text", false)
	if err := f.Backup([]byte("dirty"), "p/e", "1", "s"); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config", "gode", "editor-recovery")
	if err = os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dir, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.Save([]byte("committed")); err != nil {
		t.Fatalf("reported a failed save after replacement: %v", err)
	}
	requireEditorBytes(t, d.AbsPath, "committed")
	if logs := e.Logs(); len(logs) == 0 || logs[0].Level != "warn" {
		t.Fatal("backup cleanup failed silently")
	}
}

func TestEditorRecoveryHostExportAndDiscardWithoutSourceWriteAccess(t *testing.T) {
	e, d := editorFixture(t, "initial")
	f := acquireEditor(t, e, d, "text", false)
	if err := f.Backup([]byte("survivor\r\n"), "p/e", "1", "state"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.WriteFile(d.AbsPath, []byte("\x00\xff"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d.AbsPath, 0400); err != nil {
		t.Fatal(err)
	}
	r, err := e.EditorRecovery(d)
	if err != nil || r == nil || !r.Conflict {
		t.Fatalf("discovery: %+v %v", r, err)
	}
	if err = e.ExportEditorRecovery(d, r, filepath.Join(t.TempDir(), "outside")); err == nil {
		t.Fatal("export escaped workspace")
	}
	if err = e.ExportEditorRecovery(d, r, d.AbsPath); err == nil {
		t.Fatal("exported onto source")
	}
	if err = e.ExportEditorRecovery(d, r, "new"); err != nil {
		t.Fatal(err)
	}
	if err = e.ExportEditorRecovery(d, r, "new"); err == nil {
		t.Fatal("replaced existing output")
	}
	requireEditorBytes(t, filepath.Join(e.RootDir(), "new"), "survivor\r\n")
	if err = e.DiscardEditorRecovery(d, r); err != nil {
		t.Fatal(err)
	}
	if r, err = e.EditorRecovery(d); r != nil || err != nil {
		t.Fatalf("backup retained %+v, %v", r, err)
	}
	requireEditorBytes(t, d.AbsPath, "\x00\xff")
}

func TestEditorRecoveryHostActionsRejectStaleModifiedAndActiveSelections(t *testing.T) {
	e, d := editorFixture(t, "start")
	f := acquireEditor(t, e, d, "text", false)
	if err := f.Backup([]byte("first"), "p/e", "1", "one"); err != nil {
		t.Fatal(err)
	}
	old, err := e.EditorRecovery(d)
	if err != nil || old == nil {
		t.Fatalf("discover: %v", err)
	}
	if err = e.DiscardEditorRecovery(d, old); !errors.Is(err, ErrEditorFileOwned) {
		t.Fatalf("discarded an owned backup: %v", err)
	}
	if err = f.Backup([]byte("second"), "p/e", "1", "two"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err = e.ExportEditorRecovery(d, old, "copy"); !errors.Is(err, ErrEditorFileConflict) {
		t.Fatalf("exported newer snapshot: %v", err)
	}
	if err = e.DiscardEditorRecovery(d, old); !errors.Is(err, ErrEditorFileConflict) {
		t.Fatalf("discarded newer snapshot: %v", err)
	}
	fresh, err := e.EditorRecovery(d)
	if err != nil || fresh == nil || string(fresh.Data) != "second" {
		t.Fatalf("lost newer snapshot %+v %v", fresh, err)
	}
	fresh.Data[0] = 'x'
	if err = e.ExportEditorRecovery(d, fresh, "wrong"); err == nil {
		t.Fatal("accepted mutated bytes")
	}
	if err = e.DiscardEditorRecovery(d, fresh); err == nil {
		t.Fatal("accepted mutated selection")
	}
}
