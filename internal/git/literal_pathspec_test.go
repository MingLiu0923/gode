package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regression tests: every path-taking git call must match the path literally,
// so a name such as "a[1].go" never also acts as a glob matching "a1.go", and a
// missing branch/ref name is never reinterpreted as a file path.

func porcelain(t *testing.T, repo *Repo) string {
	t.Helper()
	out, err := repo.run(context.Background(), "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStageUsesLiteralPathspec(t *testing.T) {
	repo, dir := initTestRepo(t)
	writeTestFile(t, dir, "keep.go", "x\n")
	commitAll(t, repo, "keep.go")
	writeTestFile(t, dir, "a1.go", "sibling\n")
	writeTestFile(t, dir, "a[1].go", "target\n")

	if err := repo.Stage(context.Background(), "a[1].go"); err != nil {
		t.Fatal(err)
	}
	out := porcelain(t, repo)
	if !strings.Contains(out, "A  a[1].go") || !strings.Contains(out, "?? a1.go") {
		t.Fatalf("Stage(a[1].go) touched a1.go:\n%s", out)
	}
}

// Literal pathspecs still accept "." and directories (e.g. from the MCP git_stage tool).
func TestStageDotAndDirectoryStillWork(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "keep.go", "x\n")
	commitAll(t, repo, "keep.go")
	writeTestFile(t, dir, "pkg/a.go", "a\n")
	writeTestFile(t, dir, "pkg/b.go", "b\n")
	writeTestFile(t, dir, "top.go", "t\n")

	if err := repo.Stage(ctx, "pkg"); err != nil {
		t.Fatal(err)
	}
	out := porcelain(t, repo)
	if !strings.Contains(out, "A  pkg/a.go") || !strings.Contains(out, "A  pkg/b.go") || !strings.Contains(out, "?? top.go") {
		t.Fatalf("Stage(pkg) should stage only the directory:\n%s", out)
	}
	if err := repo.Stage(ctx, "."); err != nil {
		t.Fatal(err)
	}
	if out := porcelain(t, repo); !strings.Contains(out, "A  top.go") {
		t.Fatalf("Stage(.) should stage everything:\n%s", out)
	}
}

func TestUnstageUsesLiteralPathspec(t *testing.T) {
	repo, dir := initTestRepo(t)
	writeTestFile(t, dir, "a1.go", "v1\n")
	writeTestFile(t, dir, "a[1].go", "v1\n")
	commitAll(t, repo, "a1.go", "a[1].go")
	writeTestFile(t, dir, "a1.go", "v2\n")
	writeTestFile(t, dir, "a[1].go", "v2\n")
	if _, err := repo.run(context.Background(), "add", "-A"); err != nil {
		t.Fatal(err)
	}

	if err := repo.Unstage(context.Background(), "a[1].go"); err != nil {
		t.Fatal(err)
	}
	out := porcelain(t, repo)
	if !strings.Contains(out, "M  a1.go") || !strings.Contains(out, " M a[1].go") {
		t.Fatalf("Unstage(a[1].go) touched a1.go:\n%s", out)
	}
}

func TestDiscardTrackedUsesLiteralPathspec(t *testing.T) {
	for _, discard := range []struct {
		name string
		fn   func(r *Repo, ctx context.Context, rel string) error
	}{
		{"Discard", (*Repo).Discard},
		{"DiscardFile", (*Repo).DiscardFile},
		{"DiscardFileExact", (*Repo).DiscardFileExact},
	} {
		t.Run(discard.name, func(t *testing.T) {
			repo, dir := initTestRepo(t)
			writeTestFile(t, dir, "a1.go", "v1\n")
			writeTestFile(t, dir, "a[1].go", "v1\n")
			commitAll(t, repo, "a1.go", "a[1].go")
			writeTestFile(t, dir, "a1.go", "precious edit\n")
			writeTestFile(t, dir, "a[1].go", "discard me\n")

			if err := discard.fn(repo, context.Background(), "a[1].go"); err != nil {
				t.Fatal(err)
			}
			if got := readTestFile(t, dir, "a1.go"); got != "precious edit\n" {
				t.Fatalf("%s(a[1].go) discarded a1.go edits: %q", discard.name, got)
			}
			if got := readTestFile(t, dir, "a[1].go"); got != "v1\n" {
				t.Fatalf("a[1].go not discarded: %q", got)
			}
		})
	}
}

func TestDiscardUntrackedUsesLiteralPathspec(t *testing.T) {
	for _, discard := range []struct {
		name string
		fn   func(r *Repo, ctx context.Context, rel string) error
	}{
		{"DiscardUntracked", (*Repo).DiscardUntracked},
		{"Discard", (*Repo).Discard},
		{"DiscardFile", (*Repo).DiscardFile},
	} {
		t.Run(discard.name, func(t *testing.T) {
			repo, dir := initTestRepo(t)
			writeTestFile(t, dir, "keep.go", "x\n")
			commitAll(t, repo, "keep.go")
			writeTestFile(t, dir, "n1.go", "precious untracked\n")
			writeTestFile(t, dir, "n[1].go", "doomed\n")

			if err := discard.fn(repo, context.Background(), "n[1].go"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "n1.go")); err != nil {
				t.Fatalf("%s(n[1].go) deleted n1.go: %v", discard.name, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "n[1].go")); !os.IsNotExist(err) {
				t.Fatalf("n[1].go not removed: %v", err)
			}
		})
	}
}

// mergeConflictOnBoth leaves a1.go and a[1].go both in conflict.
func mergeConflictOnBoth(t *testing.T) (*Repo, string) {
	t.Helper()
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "a1.go", "base\n")
	writeTestFile(t, dir, "a[1].go", "base\n")
	commitAll(t, repo, "a1.go", "a[1].go")
	if _, err := repo.run(ctx, "checkout", "-b", "other"); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "a1.go", "theirs\n")
	writeTestFile(t, dir, "a[1].go", "theirs\n")
	commitAll(t, repo, "a1.go", "a[1].go")
	if _, err := repo.run(ctx, "checkout", "main"); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "a1.go", "ours\n")
	writeTestFile(t, dir, "a[1].go", "ours\n")
	commitAll(t, repo, "a1.go", "a[1].go")
	if _, err := repo.run(ctx, "merge", "other"); err == nil {
		t.Fatal("expected merge conflict")
	}
	return repo, dir
}

func TestResolveSideQuicklyUsesLiteralPathspec(t *testing.T) {
	repo, dir := mergeConflictOnBoth(t)
	ctx := context.Background()

	if err := repo.ResolveSideQuickly(ctx, "a[1].go", "theirs"); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, dir, "a[1].go"); got != "theirs\n" {
		t.Fatalf("a[1].go not resolved to theirs: %q", got)
	}
	if got := readTestFile(t, dir, "a1.go"); !strings.Contains(got, "<<<<<<<") {
		t.Fatalf("resolving a[1].go also overwrote conflicted a1.go: %q", got)
	}
	if out := porcelain(t, repo); !strings.Contains(out, "UU a1.go") {
		t.Fatalf("a1.go should still be unmerged:\n%s", out)
	}
}

func TestSaveResolvedUsesLiteralPathspec(t *testing.T) {
	repo, _ := mergeConflictOnBoth(t)

	if err := repo.SaveResolved(context.Background(), "a[1].go", "merged\n"); err != nil {
		t.Fatal(err)
	}
	if out := porcelain(t, repo); !strings.Contains(out, "UU a1.go") {
		t.Fatalf("saving a[1].go also marked conflicted a1.go as resolved:\n%s", out)
	}
}

func TestBlameFileGlobLikeName(t *testing.T) {
	repo, dir := initTestRepo(t)
	writeTestFile(t, dir, "a1.go", "other\n")
	writeTestFile(t, dir, "a[1].go", "target line\n")
	commitAll(t, repo, "a1.go", "a[1].go")

	lines, err := repo.BlameFile(context.Background(), "a[1].go")
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 {
		t.Fatalf("expected 1 blame line for a[1].go, got %d", len(lines))
	}
}

// commitTouching commits a change to rel and returns the commit subject.
func commitTouching(t *testing.T, repo *Repo, dir, rel, body, subject string) {
	t.Helper()
	writeTestFile(t, dir, rel, body)
	if _, err := repo.run(context.Background(), "add", "--", ":(literal)"+rel); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(context.Background(), subject, false); err != nil {
		t.Fatal(err)
	}
}

func subjects(commits []Commit) []string {
	out := make([]string, 0, len(commits))
	for _, c := range commits {
		out = append(out, c.Subject)
	}
	return out
}

func TestLogPathFilterIsLiteral(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	commitTouching(t, repo, dir, "a[1].go", "v1\n", "add target")
	commitTouching(t, repo, dir, "a1.go", "v1\n", "touch sibling")
	commitTouching(t, repo, dir, "a[1].go", "v2\n", "edit target")
	commitTouching(t, repo, dir, "pkg/x.go", "v1\n", "add pkg file")

	got := subjects(repo.LogFiltered(ctx, LogFilter{Path: "a[1].go"}))
	if strings.Join(got, ",") != "edit target,add target" {
		t.Fatalf("LogFiltered(Path=a[1].go) = %v", got)
	}
	got = subjects(repo.FileHistory(ctx, "a[1].go", 20))
	if strings.Join(got, ",") != "edit target,add target" {
		t.Fatalf("FileHistory(a[1].go) = %v", got)
	}
	// A directory filter ("当前目录") still matches everything below it.
	got = subjects(repo.LogFiltered(ctx, LogFilter{Path: "pkg"}))
	if strings.Join(got, ",") != "add pkg file" {
		t.Fatalf("LogFiltered(Path=pkg) = %v", got)
	}
}

// A branch name that does not exist must never be reinterpreted as a path
// (`git checkout name` would silently discard that file's edits).
func TestCheckoutMissingBranchNeverTouchesSameNamedFile(t *testing.T) {
	repo, dir := initTestRepo(t)
	writeTestFile(t, dir, "feature", "v1\n")
	commitAll(t, repo, "feature")
	writeTestFile(t, dir, "feature", "precious edit\n")

	if err := repo.Checkout(context.Background(), "feature"); err == nil {
		t.Fatal("expected an error checking out a branch that does not exist")
	}
	if got := readTestFile(t, dir, "feature"); got != "precious edit\n" {
		t.Fatalf("Checkout(feature) discarded file edits: %q", got)
	}
}

func TestCheckoutBranchStillWorks(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "f.go", "v1\n")
	commitAll(t, repo, "f.go")
	if err := repo.CreateBranch(ctx, "topic", "", false); err != nil {
		t.Fatal(err)
	}
	if err := repo.Checkout(ctx, "topic"); err != nil {
		t.Fatal(err)
	}
	if head, _ := repo.run(ctx, "rev-parse", "--abbrev-ref", "HEAD"); strings.TrimSpace(head) != "topic" {
		t.Fatalf("HEAD = %q, want topic", head)
	}
}

// A ref that does not exist must never be reinterpreted as a path to reset.
func TestResetMissingRefNeverTouchesSameNamedFile(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()
	writeTestFile(t, dir, "feature", "v1\n")
	commitAll(t, repo, "feature")
	writeTestFile(t, dir, "feature", "staged edit\n")
	if err := repo.Stage(ctx, "feature"); err != nil {
		t.Fatal(err)
	}

	if err := repo.Reset(ctx, "feature", "mixed"); err == nil {
		t.Fatal("expected an error resetting to a ref that does not exist")
	}
	if out := porcelain(t, repo); !strings.Contains(out, "M  feature") {
		t.Fatalf("Reset(feature) unstaged the same-named file:\n%s", out)
	}
}
