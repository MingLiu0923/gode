package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func commitAll(t *testing.T, repo *Repo, paths ...string) {
	t.Helper()
	ctx := context.Background()
	args := []string{"add", "--"}
	for _, p := range paths {
		args = append(args, ":(literal)"+p)
	}
	if _, err := repo.run(ctx, args...); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "init", false); err != nil {
		t.Fatal(err)
	}
}

// A glob-looking path must snapshot its own index entry, not a file matched by the glob.
func TestCaptureFileStateUsesLiteralPathspec(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "a1.go", "OTHER FILE\n")
	writeTestFile(t, dir, "a[1].go", "target v1\n")
	commitAll(t, repo, "a1.go", "a[1].go")

	wantHash, err := repo.run(ctx, "rev-parse", ":a[1].go")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := repo.CaptureFileState(ctx, "a[1].go")
	if err != nil {
		t.Fatal(err)
	}
	if snap.IndexHash != strings.TrimSpace(wantHash) {
		t.Fatalf("captured wrong blob for a[1].go: got %s want %s", snap.IndexHash, strings.TrimSpace(wantHash))
	}
}

// An untracked glob-looking file must not be reported as tracked because a sibling matches the glob.
func TestCaptureFileStateUntrackedGlobNameIsNotInIndex(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "n1.go", "tracked\n")
	commitAll(t, repo, "n1.go")
	writeTestFile(t, dir, "n[1].go", "new untracked\n")

	before, err := repo.CaptureFileState(ctx, "n[1].go")
	if err != nil {
		t.Fatal(err)
	}
	if before.InIndex {
		t.Fatalf("untracked n[1].go misdetected as tracked (hash %s)", before.IndexHash)
	}
	if _, err := repo.run(ctx, "add", "--", ":(literal)n[1].go"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RestoreFileState(ctx, before); err != nil {
		t.Fatal(err)
	}
	out, _ := repo.run(ctx, "status", "--porcelain")
	if strings.Contains(out, "D  n1.go") {
		t.Fatalf("undo of staging n[1].go also staged deletion of n1.go:\n%s", out)
	}
	if !strings.Contains(out, "?? n[1].go") {
		t.Fatalf("expected n[1].go back to untracked, status:\n%s", out)
	}
}

// Directory snapshots cannot be restored faithfully, so CaptureFileState must refuse them.
func TestCaptureFileStateRefusesDirectory(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "keep.go", "x\n")
	commitAll(t, repo, "keep.go")
	writeTestFile(t, dir, "newdir/a.go", "precious A\n")
	writeTestFile(t, dir, "newdir/b.go", "precious B\n")

	for _, rel := range []string{"newdir", "newdir/"} {
		_, err := repo.CaptureFileState(ctx, rel)
		if !errors.Is(err, ErrSnapshotUnsupported) {
			t.Fatalf("CaptureFileState(%q) err = %v, want ErrSnapshotUnsupported", rel, err)
		}
	}
}

// A tracked directory must not be snapshotted as one of its children's index entries.
func TestCaptureFileStateRefusesTrackedDirectory(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "pkg/a.go", "package pkg\n")
	commitAll(t, repo, "pkg/a.go")

	if _, err := repo.CaptureFileState(ctx, "pkg"); !errors.Is(err, ErrSnapshotUnsupported) {
		t.Fatalf("CaptureFileState(pkg) err = %v, want ErrSnapshotUnsupported", err)
	}
}

// Undoing a discarded +x mode change must restore the executable bit on disk.
func TestRestoreFileStateRestoresExecutableMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "run.sh", "echo hi\n")
	commitAll(t, repo, "run.sh")

	abs := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(abs, []byte("echo hi\necho more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(abs, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := repo.CaptureFileState(ctx, "run.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Discard(ctx, "run.sh"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RestoreFileState(ctx, before); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode after undo = %v, want 0755", info.Mode().Perm())
	}
	if got := readTestFile(t, dir, "run.sh"); got != "echo hi\necho more\n" {
		t.Fatalf("content after undo = %q", got)
	}
}

// Symlinks must be snapshotted and restored as links, never by writing through them.
func TestCaptureRestoreSymlinkAsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need special privileges on Windows")
	}
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "target.txt", "TARGET\n")
	writeTestFile(t, dir, "other.txt", "OTHER\n")
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink("target.txt", link); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "target.txt", "other.txt", "link.txt")

	// User retargets the link, then discards it.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.txt", link); err != nil {
		t.Fatal(err)
	}
	before, err := repo.CaptureFileState(ctx, "link.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Discard(ctx, "link.txt"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RestoreFileState(ctx, before); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link.txt restored as %v, want symlink", info.Mode())
	}
	if dest, _ := os.Readlink(link); dest != "other.txt" {
		t.Fatalf("link.txt -> %q, want other.txt", dest)
	}
	if got := readTestFile(t, dir, "target.txt"); got != "TARGET\n" {
		t.Fatalf("restore wrote through the symlink: target.txt = %q", got)
	}
}

// RestoreIndexState must only touch the index (used to undo stage/unstage).
func TestRestoreIndexStateLeavesWorktreeUntouched(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "demo.go", "v1\n")
	commitAll(t, repo, "demo.go")
	writeTestFile(t, dir, "demo.go", "v2\n")

	before, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Stage(ctx, "demo.go"); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "demo.go", "v3 later edit\n")
	if err := repo.RestoreIndexState(ctx, before); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, dir, "demo.go"); got != "v3 later edit\n" {
		t.Fatalf("RestoreIndexState rewrote the worktree: %q", got)
	}
	now, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatal(err)
	}
	if !now.IndexEqual(before) {
		t.Fatalf("index not restored: got %+v want %+v", now, before)
	}
}

func TestFileStateSnapshotEquality(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "demo.go", "v1\n")
	commitAll(t, repo, "demo.go")

	a, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatal(err)
	}
	b, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Equal(b) || !a.WorkEqual(b) || !a.IndexEqual(b) {
		t.Fatalf("identical captures compare unequal")
	}
	writeTestFile(t, dir, "demo.go", "v2\n")
	c, err := repo.CaptureFileState(ctx, "demo.go")
	if err != nil {
		t.Fatal(err)
	}
	if a.Equal(c) || a.WorkEqual(c) || !a.IndexEqual(c) {
		t.Fatalf("worktree edit not detected: Equal=%v WorkEqual=%v IndexEqual=%v", a.Equal(c), a.WorkEqual(c), a.IndexEqual(c))
	}
}

// FileDiff for a glob-looking name must not pick up a sibling matched by the glob.
func TestFileDiffUsesLiteralPathspec(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "a1.go", "other v1\n")
	writeTestFile(t, dir, "a[1].go", "target v1\n")
	commitAll(t, repo, "a1.go", "a[1].go")
	writeTestFile(t, dir, "a1.go", "other v2\n")
	writeTestFile(t, dir, "a[1].go", "target v2\n")

	res, err := repo.FileDiff(ctx, "a[1].go", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.RelPath != "a[1].go" {
		t.Fatalf("FileDiff(a[1].go) returned diff for %q", res.RelPath)
	}
	for _, h := range res.Hunks {
		for _, l := range h.RightLines {
			if strings.Contains(l.Text, "other") {
				t.Fatalf("FileDiff(a[1].go) contains a1.go content: %q", l.Text)
			}
		}
	}
}

// Reverting all lines of an untracked glob-looking file must not delete a sibling the glob matches.
func TestRevertLinesUntrackedUsesLiteralPathspec(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "keep.go", "x\n")
	commitAll(t, repo, "keep.go")
	writeTestFile(t, dir, "n1.go", "untracked sibling\n")
	writeTestFile(t, dir, "n[1].go", "doomed\n")

	res, err := repo.FileDiff(ctx, "n[1].go", false)
	if err != nil || len(res.Hunks) != 1 {
		t.Fatalf("expected 1 synthesized hunk, err=%v res=%+v", err, res)
	}
	if err := repo.RevertLines(ctx, "n[1].go", 0, allHunkLineIndices(res.Hunks[0])); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "n[1].go")); !os.IsNotExist(err) {
		t.Fatalf("n[1].go should be removed, stat err=%v", err)
	}
	if got := readTestFile(t, dir, "n1.go"); got != "untracked sibling\n" {
		t.Fatalf("sibling n1.go damaged: %q", got)
	}
}

// Staging/unstaging all lines of a glob-looking file must not affect siblings.
func TestStageUnstageLinesUseLiteralPathspec(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "keep.go", "x\n")
	commitAll(t, repo, "keep.go")
	writeTestFile(t, dir, "s1.go", "sibling\n")
	writeTestFile(t, dir, "s[1].go", "new file\n")
	if _, err := repo.run(ctx, "add", "--", ":(literal)s1.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.run(ctx, "add", "--", ":(literal)s[1].go"); err != nil {
		t.Fatal(err)
	}

	staged, err := repo.FileDiff(ctx, "s[1].go", true)
	if err != nil || len(staged.Hunks) != 1 {
		t.Fatalf("expected 1 staged hunk, err=%v res=%+v", err, staged)
	}
	if err := repo.UnstageLines(ctx, "s[1].go", 0, allHunkLineIndices(staged.Hunks[0])); err != nil {
		t.Fatal(err)
	}
	out, _ := repo.run(ctx, "status", "--porcelain")
	if !strings.Contains(out, "A  s1.go") {
		t.Fatalf("unstaging s[1].go also unstaged s1.go:\n%s", out)
	}
	if !strings.Contains(out, "?? s[1].go") {
		t.Fatalf("s[1].go should be untracked after unstage:\n%s", out)
	}
}
