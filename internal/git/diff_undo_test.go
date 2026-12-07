package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureAndRestoreAfterRevertHunkToZeroDiff(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	writeTestFile(t, dir, "demo.go", "package demo\n\nfunc A() int {\n\treturn 1\n}\n")
	if err := repo.Stage(ctx, "demo.go"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "initial", false); err != nil {
		t.Fatal(err)
	}

	// Modify demo.go
	modified := "package demo\n\nfunc A() int {\n\treturn 42\n}\n"
	writeTestFile(t, dir, "demo.go", modified)

	diffBefore, err := repo.FileDiff(ctx, "demo.go", false)
	if err != nil || len(diffBefore.Hunks) != 1 {
		t.Fatalf("expected 1 hunk before revert, got err=%v hunks=%d", err, len(diffBefore.Hunks))
	}

	// Capture snapshot -> RevertHunk -> verify zero diff -> RestoreFileState -> verify exact diff is back!
	snapBefore, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatalf("CaptureFileState before: %v", err)
	}
	if err := repo.RevertHunk(ctx, "demo.go", diffBefore.Hunks[0]); err != nil {
		t.Fatalf("RevertHunk: %v", err)
	}
	diffAfterRevert, err := repo.FileDiff(ctx, "demo.go", false)
	if err != nil || len(diffAfterRevert.Hunks) != 0 {
		t.Fatalf("expected 0 hunks after revert, got err=%v hunks=%d", err, len(diffAfterRevert.Hunks))
	}
	snapAfter, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatalf("CaptureFileState after: %v", err)
	}

	// Undo!
	if err := repo.RestoreFileState(ctx, snapBefore); err != nil {
		t.Fatalf("RestoreFileState(undo): %v", err)
	}
	gotBytes, _ := os.ReadFile(filepath.Join(dir, "demo.go"))
	if string(gotBytes) != modified {
		t.Fatalf("undo did not restore exact content:\ngot:  %q\nwant: %q", string(gotBytes), modified)
	}
	diffRestored, err := repo.FileDiff(ctx, "demo.go", false)
	if err != nil || len(diffRestored.Hunks) != 1 {
		t.Fatalf("expected 1 hunk after undo, got err=%v hunks=%d", err, len(diffRestored.Hunks))
	}

	// Redo!
	if err := repo.RestoreFileState(ctx, snapAfter); err != nil {
		t.Fatalf("RestoreFileState(redo): %v", err)
	}
	diffRedone, err := repo.FileDiff(ctx, "demo.go", false)
	if err != nil || len(diffRedone.Hunks) != 0 {
		t.Fatalf("expected 0 hunks after redo, got err=%v hunks=%d", err, len(diffRedone.Hunks))
	}
}

func TestCaptureAndRestoreStageHunkAndUntracked(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	writeTestFile(t, dir, "demo.go", "package demo\n\nfunc A() int {\n\treturn 1\n}\n")
	if err := repo.Stage(ctx, "demo.go"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "initial", false); err != nil {
		t.Fatal(err)
	}

	// 1. StageHunk -> Undo restores both index and unstaged diff
	writeTestFile(t, dir, "demo.go", "package demo\n\nfunc A() int {\n\treturn 99\n}\n")
	d1, err := repo.FileDiff(ctx, "demo.go", false)
	if err != nil || len(d1.Hunks) != 1 {
		t.Fatalf("expected 1 unstaged hunk, got %v / %d", err, len(d1.Hunks))
	}
	beforeStage, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.StageHunk(ctx, "demo.go", d1.Hunks[0]); err != nil {
		t.Fatalf("StageHunk: %v", err)
	}
	if dUnstaged, _ := repo.FileDiff(ctx, "demo.go", false); len(dUnstaged.Hunks) != 0 {
		t.Fatalf("expected 0 unstaged hunks after StageHunk")
	}
	if dStaged, _ := repo.FileDiff(ctx, "demo.go", true); len(dStaged.Hunks) != 1 {
		t.Fatalf("expected 1 staged hunk after StageHunk")
	}
	if err := repo.RestoreFileState(ctx, beforeStage); err != nil {
		t.Fatalf("RestoreFileState(unstage undo): %v", err)
	}
	if dStaged, _ := repo.FileDiff(ctx, "demo.go", true); len(dStaged.Hunks) != 0 {
		t.Fatalf("expected 0 staged hunks after undo")
	}
	if dUnstaged, _ := repo.FileDiff(ctx, "demo.go", false); len(dUnstaged.Hunks) != 1 {
		t.Fatalf("expected 1 unstaged hunk restored after undo")
	}

	// 2. Untracked file -> Discard -> Undo recreates exact untracked file
	newPath := filepath.Join(dir, "notes.txt")
	writeTestFile(t, dir, "notes.txt", "hello undo\n")
	beforeDiscard, err := repo.CaptureFileState(ctx, "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if beforeDiscard.InIndex || !beforeDiscard.WorkExists {
		t.Fatalf("expected untracked snapshot, got %+v", beforeDiscard)
	}
	if err := repo.DiscardUntracked(ctx, "notes.txt"); err != nil {
		t.Fatalf("DiscardUntracked: %v", err)
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("expected notes.txt deleted after discard")
	}
	if err := repo.RestoreFileState(ctx, beforeDiscard); err != nil {
		t.Fatalf("RestoreFileState(untracked undo): %v", err)
	}
	restored, err := os.ReadFile(newPath)
	if err != nil || strings.TrimSpace(string(restored)) != "hello undo" {
		t.Fatalf("expected notes.txt restored, err=%v got=%q", err, string(restored))
	}
}
