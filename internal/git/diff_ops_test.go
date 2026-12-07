package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) (*Repo, string) {
	t.Helper()
	dir := t.TempDir()
	r := NewRepo(dir)
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "tester"},
		{"config", "user.email", "tester@example.com"},
	} {
		if _, err := r.run(ctx, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	return r, dir
}

func writeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	abs := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func readTestFile(t *testing.T, dir, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

func TestNumStat_And_AllChangesDiff_And_IgnoreWhitespace(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	writeTestFile(t, dir, "a.go", "package p\n\nfunc A() {\n\tx := 1\n\t_ = x\n}\n")
	writeTestFile(t, dir, "b.go", "package p\n\nfunc B() {}\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "init", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Stage modification to b.go (+2 -1).
	writeTestFile(t, dir, "b.go", "package p\n\nfunc B() {\n\treturn\n}\n")
	if err := repo.Stage(ctx, "b.go"); err != nil {
		t.Fatalf("Stage b.go: %v", err)
	}

	// Unstaged whitespace-only change on a.go.
	writeTestFile(t, dir, "a.go", "package p\n\nfunc A() {\n    x := 1\n\t_ = x\n}\n")
	// Untracked text file (3 lines) + untracked binary file.
	writeTestFile(t, dir, "new.txt", "u1\nu2\nu3\n")
	writeTestFile(t, dir, "bin.dat", string([]byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01, 0x02}))

	staged, unstaged, err := repo.NumStat(ctx)
	if err != nil {
		t.Fatalf("NumStat: %v", err)
	}
	if s := staged["b.go"]; s.Added != 3 || s.Deleted != 1 {
		t.Fatalf("unexpected staged numstat for b.go: %+v", s)
	}
	if s := unstaged["a.go"]; s.Added != 1 || s.Deleted != 1 {
		t.Fatalf("unexpected unstaged numstat for a.go: %+v", s)
	}
	if s := unstaged["new.txt"]; s.Added != 3 || s.Deleted != 0 || s.Binary {
		t.Fatalf("unexpected untracked numstat for new.txt: %+v", s)
	}
	if s := unstaged["bin.dat"]; !s.Binary {
		t.Fatalf("expected bin.dat to be marked Binary, got %+v", s)
	}

	// FileDiffWithOptions: IgnoreWhitespace hides whitespace-only change on a.go.
	dNorm, err := repo.FileDiffWithOptions(ctx, "a.go", false, DiffOptions{IgnoreWhitespace: false})
	if err != nil || len(dNorm.Hunks) != 1 {
		t.Fatalf("expected 1 hunk without ignore-ws, err=%v hunks=%d", err, len(dNorm.Hunks))
	}
	dIgnoreWS, err := repo.FileDiffWithOptions(ctx, "a.go", false, DiffOptions{IgnoreWhitespace: true})
	if err != nil || len(dIgnoreWS.Hunks) != 0 {
		t.Fatalf("expected 0 hunks with ignore-ws, err=%v hunks=%d", err, len(dIgnoreWS.Hunks))
	}

	// AllChangesDiff (unstaged) includes a.go, new.txt, bin.dat; with ignoreWS skips a.go!
	allUnstaged, err := repo.AllChangesDiff(ctx, false, false)
	if err != nil {
		t.Fatalf("AllChangesDiff unstaged: %v", err)
	}
	paths := map[string]FileDiffData{}
	for _, f := range allUnstaged {
		paths[f.RelPath] = f
	}
	if _, ok := paths["a.go"]; !ok {
		t.Fatalf("missing a.go in AllChangesDiff unstaged: %+v", allUnstaged)
	}
	if f, ok := paths["new.txt"]; !ok || f.Added != 3 || f.Status != "U" {
		t.Fatalf("unexpected new.txt in AllChangesDiff: %+v", f)
	}
	if f, ok := paths["bin.dat"]; !ok || !f.Binary {
		t.Fatalf("unexpected bin.dat in AllChangesDiff: %+v", f)
	}

	allStaged, err := repo.AllChangesDiff(ctx, true, false)
	if err != nil || len(allStaged) != 1 || allStaged[0].RelPath != "b.go" {
		t.Fatalf("unexpected AllChangesDiff staged: err=%v files=%+v", err, allStaged)
	}
}

func TestLineLevel_Stage_Unstage_Revert_And_UnstageHunk(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	// Build a file with two distinct separated hunks so hunk 0 changes line count
	// and hunk 1 tests line-number offset accuracy!
	orig := strings.Join([]string{
		"h0_ctx1",
		"h0_old",
		"h0_ctx2",
		"sep1", "sep2", "sep3", "sep4", "sep5", "sep6", "sep7",
		"h1_ctx1",
		"h1_old_a",
		"h1_old_b",
		"h1_ctx2",
	}, "\n") + "\n"
	writeTestFile(t, dir, "code.txt", orig)
	if err := repo.Stage(ctx, "code.txt"); err != nil {
		t.Fatalf("Stage init: %v", err)
	}
	if err := repo.Commit(ctx, "init code.txt", false); err != nil {
		t.Fatalf("Commit init: %v", err)
	}

	// Modify hunk 0 (adds 2 extra lines, shifting hunk 1's NewStart by +2)
	// and hunk 1 (2 deletions -> 3 additions).
	modified := strings.Join([]string{
		"h0_ctx1",
		"h0_new1",
		"h0_new2",
		"h0_new3",
		"h0_ctx2",
		"sep1", "sep2", "sep3", "sep4", "sep5", "sep6", "sep7",
		"h1_ctx1",
		"h1_new_1",
		"h1_new_2",
		"h1_new_3",
		"h1_ctx2",
	}, "\n") + "\n"
	writeTestFile(t, dir, "code.txt", modified)

	diff, err := repo.FileDiff(ctx, "code.txt", false)
	if err != nil || len(diff.Hunks) != 2 {
		t.Fatalf("expected 2 hunks, err=%v hunks=%d", err, len(diff.Hunks))
	}

	// 1. StageLines on hunk 1 (shifted by hunk 0!):
	// Hunk 1 has LeftLines=[0: h1_old_a, 1: h1_old_b], RightLines=[2: h1_new_1, 3: h1_new_2, 4: h1_new_3].
	// Select ONLY idx 0 (-h1_old_a) and idx 2 (+h1_new_1)!
	if err := repo.StageLines(ctx, "code.txt", 1, []int{0, 2}); err != nil {
		t.Fatalf("StageLines hunk 1: %v", err)
	}
	indexed, err := repo.run(ctx, "show", ":code.txt")
	if err != nil {
		t.Fatalf("git show :code.txt: %v", err)
	}
	wantIndexed := strings.Join([]string{
		"h0_ctx1",
		"h0_old", // hunk 0 NOT staged!
		"h0_ctx2",
		"sep1", "sep2", "sep3", "sep4", "sep5", "sep6", "sep7",
		"h1_ctx1",
		"h1_old_b", // unselected "-" stayed!
		"h1_new_1", // selected "+" added!
		"h1_ctx2",
	}, "\n") + "\n"
	if indexed != wantIndexed {
		t.Fatalf("StageLines produced unexpected index:\nwant:\n%s\ngot:\n%s", wantIndexed, indexed)
	}
	// Working tree must remain completely untouched.
	if wt := readTestFile(t, dir, "code.txt"); wt != modified {
		t.Fatalf("StageLines unexpectedly altered working tree")
	}

	// 2. Stage everything and test UnstageLines on a subset of hunk 1!
	if err := repo.Stage(ctx, "code.txt"); err != nil {
		t.Fatalf("Stage all: %v", err)
	}
	// Now staged diff has 2 hunks matching orig -> modified.
	// In hunk 1, unstage ONLY idx 0 (-h1_old_a) and idx 2 (+h1_new_1):
	// Index should restore h1_old_a, remove h1_new_1, and KEEP h1_new_2 & h1_new_3 (and h1_old_b stays deleted)!
	if err := repo.UnstageLines(ctx, "code.txt", 1, []int{0, 2}); err != nil {
		t.Fatalf("UnstageLines hunk 1: %v", err)
	}
	indexed2, err := repo.run(ctx, "show", ":code.txt")
	if err != nil {
		t.Fatalf("git show :code.txt: %v", err)
	}
	wantIndexed2 := strings.Join([]string{
		"h0_ctx1",
		"h0_new1",
		"h0_new2",
		"h0_new3",
		"h0_ctx2",
		"sep1", "sep2", "sep3", "sep4", "sep5", "sep6", "sep7",
		"h1_ctx1",
		"h1_old_a",
		"h1_new_2",
		"h1_new_3",
		"h1_ctx2",
	}, "\n") + "\n"
	if indexed2 != wantIndexed2 {
		t.Fatalf("UnstageLines produced unexpected index:\nwant:\n%s\ngot:\n%s", wantIndexed2, indexed2)
	}

	// 3. Re-stage all, then UnstageHunk on hunk 1: hunk 0 stays staged, hunk 1 reverts to HEAD in index!
	if err := repo.Stage(ctx, "code.txt"); err != nil {
		t.Fatalf("Stage all: %v", err)
	}
	if err := repo.UnstageHunk(ctx, "code.txt", 1); err != nil {
		t.Fatalf("UnstageHunk 1: %v", err)
	}
	indexed3, err := repo.run(ctx, "show", ":code.txt")
	if err != nil {
		t.Fatalf("git show :code.txt: %v", err)
	}
	wantIndexed3 := strings.Join([]string{
		"h0_ctx1",
		"h0_new1",
		"h0_new2",
		"h0_new3",
		"h0_ctx2",
		"sep1", "sep2", "sep3", "sep4", "sep5", "sep6", "sep7",
		"h1_ctx1",
		"h1_old_a",
		"h1_old_b",
		"h1_ctx2",
	}, "\n") + "\n"
	if indexed3 != wantIndexed3 {
		t.Fatalf("UnstageHunk produced unexpected index:\nwant:\n%s\ngot:\n%s", wantIndexed3, indexed3)
	}

	// 4. Reset index back to HEAD so both hunks are unstaged, then test RevertLines on hunk 1!
	if err := repo.UnstageAll(ctx); err != nil {
		t.Fatalf("UnstageAll: %v", err)
	}
	// Revert ONLY idx 0 (-h1_old_a) and idx 3 (+h1_new_2) in working tree!
	if err := repo.RevertLines(ctx, "code.txt", 1, []int{0, 3}); err != nil {
		t.Fatalf("RevertLines hunk 1: %v", err)
	}
	wtAfter := readTestFile(t, dir, "code.txt")
	wantWT := strings.Join([]string{
		"h0_ctx1",
		"h0_new1",
		"h0_new2",
		"h0_new3",
		"h0_ctx2",
		"sep1", "sep2", "sep3", "sep4", "sep5", "sep6", "sep7",
		"h1_ctx1",
		"h1_old_a",
		"h1_new_1",
		"h1_new_3",
		"h1_ctx2",
	}, "\n") + "\n"
	if wtAfter != wantWT {
		t.Fatalf("RevertLines produced unexpected working tree:\nwant:\n%s\ngot:\n%s", wantWT, wtAfter)
	}
}

func TestStageLines_UntrackedAndUnstageHunkNewFile(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	writeTestFile(t, dir, "base.txt", "base\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "init", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Untracked file: stage only lines 0 and 2!
	writeTestFile(t, dir, "fresh.txt", "L1\nL2\nL3\n")
	if err := repo.StageLines(ctx, "fresh.txt", 0, []int{0, 2}); err != nil {
		t.Fatalf("StageLines untracked: %v", err)
	}
	stagedContent, err := repo.run(ctx, "show", ":fresh.txt")
	if err != nil {
		t.Fatalf("show :fresh.txt: %v", err)
	}
	if stagedContent != "L1\nL3\n" {
		t.Fatalf("expected L1\\nL3\\n staged, got %q", stagedContent)
	}

	// UnstageHunk on the newly added staged file should remove it from the index.
	if err := repo.UnstageHunk(ctx, "fresh.txt", 0); err != nil {
		t.Fatalf("UnstageHunk new file: %v", err)
	}
	if ls, _ := repo.run(ctx, "ls-files", "--", "fresh.txt"); strings.TrimSpace(ls) != "" {
		t.Fatalf("expected fresh.txt removed from index, got %q", ls)
	}

	// RevertLines on untracked file: partial revert removes only chosen line; full removes file.
	if err := repo.RevertLines(ctx, "fresh.txt", 0, []int{1}); err != nil {
		t.Fatalf("RevertLines partial untracked: %v", err)
	}
	if got := readTestFile(t, dir, "fresh.txt"); got != "L1\nL3\n" {
		t.Fatalf("expected L1\\nL3\\n after partial untracked revert, got %q", got)
	}
	if err := repo.RevertLines(ctx, "fresh.txt", 0, []int{0, 1}); err != nil {
		t.Fatalf("RevertLines full untracked: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fresh.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected fresh.txt deleted after full untracked revert")
	}

	// File without trailing newline: StageLines on added line after EOF works cleanly.
	writeTestFile(t, dir, "nonl.txt", "line1\nlast_no_nl")
	if err := repo.Stage(ctx, "nonl.txt"); err != nil {
		t.Fatalf("Stage nonl: %v", err)
	}
	if err := repo.Commit(ctx, "add nonl", false); err != nil {
		t.Fatalf("Commit nonl: %v", err)
	}
	writeTestFile(t, dir, "nonl.txt", "line1\nlast_no_nl\nextra1\nextra2")
	// Diff has LeftLines=[0: "last_no_nl" (no nl)], RightLines=[1: "last_no_nl", 2: "extra1", 3: "extra2" (no nl)].
	// Stage only extra1 (idx 2) while leaving last_no_nl unselected (triggers no-newline conversion).
	if err := repo.StageLines(ctx, "nonl.txt", 0, []int{2}); err != nil {
		t.Fatalf("StageLines no-newline EOF: %v", err)
	}
	stagedNonl, err := repo.run(ctx, "show", ":nonl.txt")
	if err != nil {
		t.Fatalf("show :nonl.txt: %v", err)
	}
	if stagedNonl != "line1\nlast_no_nl\nextra1\n" {
		t.Fatalf("unexpected staged nonl.txt: %q", stagedNonl)
	}
}

func TestStashDiff_IncludesTrackedAndUntracked(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	writeTestFile(t, dir, "tracked.go", "package p\nvar X = 1\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "init", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	writeTestFile(t, dir, "tracked.go", "package p\nvar X = 42\n")
	writeTestFile(t, dir, "untracked.go", "package p\nvar Y = 99\n")
	if err := repo.StashSave(ctx, "wip stash"); err != nil {
		t.Fatalf("StashSave: %v", err)
	}

	raw, files, err := repo.StashDiff(ctx, "stash@{0}")
	if err != nil {
		t.Fatalf("StashDiff: %v", err)
	}
	if !strings.Contains(raw, "var X = 42") || !strings.Contains(raw, "var Y = 99") {
		t.Fatalf("StashDiff raw missing expected changes:\n%s", raw)
	}
	foundTracked, foundUntracked := false, false
	for _, f := range files {
		if f.RelPath == "tracked.go" && f.Added == 1 && f.Deleted == 1 {
			foundTracked = true
		}
		if f.RelPath == "untracked.go" && f.Added == 2 {
			foundUntracked = true
		}
	}
	if !foundTracked || !foundUntracked {
		t.Fatalf("expected both tracked.go and untracked.go in StashDiff files, got %+v", files)
	}
}
