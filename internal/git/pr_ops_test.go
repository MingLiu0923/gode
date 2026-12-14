package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFetchPRRefsAndMergeBaseDiffAndCommits(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "origin.git")
	seedDir := filepath.Join(tmp, "seed")
	workDir := filepath.Join(tmp, "work")

	runGitCmd(t, tmp, "init", "--bare", "-b", "main", bareDir)
	runGitCmd(t, tmp, "clone", bareDir, seedDir)
	runGitCmd(t, seedDir, "config", "user.name", "Seed Author")
	runGitCmd(t, seedDir, "config", "user.email", "seed@example.com")
	runGitCmd(t, seedDir, "checkout", "-b", "main")

	writeTestFile(t, seedDir, "app.go", "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n")
	writeTestFile(t, seedDir, "notes.txt", "base line\n")
	runGitCmd(t, seedDir, "add", ".")
	runGitCmd(t, seedDir, "commit", "-m", "init: base")
	runGitCmd(t, seedDir, "push", "-u", "origin", "main")

	// Create PR #42 branch with two commits (including UTF-8 content and whitespace change).
	runGitCmd(t, seedDir, "checkout", "-b", "feat/pr-42")
	writeTestFile(t, seedDir, "app.go", "package main\n\nfunc main() {\n\tprintln(\"你好世界 PR 42\")\n}\n")
	runGitCmd(t, seedDir, "add", "app.go")
	runGitCmd(t, seedDir, "commit", "-m", "feat: greet in Chinese")

	writeTestFile(t, seedDir, "extra.go", "package main\n\nvar version = \"v2\"\n")
	runGitCmd(t, seedDir, "add", "extra.go")
	runGitCmd(t, seedDir, "commit", "-m", "feat: add version var")
	pr42SHA := strings.TrimSpace(runGitCmd(t, seedDir, "rev-parse", "HEAD"))
	runGitCmd(t, seedDir, "push", "origin", "HEAD:refs/pull/42/head")
	runGitCmd(t, seedDir, "push", "origin", "feat/pr-42")

	// Create a branch without refs/pull/N/head to test fallback to headBranch.
	runGitCmd(t, seedDir, "checkout", "main")
	runGitCmd(t, seedDir, "checkout", "-b", "feat/no-pr-ref")
	writeTestFile(t, seedDir, "fallback.txt", "from branch fallback\n")
	runGitCmd(t, seedDir, "add", "fallback.txt")
	runGitCmd(t, seedDir, "commit", "-m", "feat: fallback commit")
	fallbackSHA := strings.TrimSpace(runGitCmd(t, seedDir, "rev-parse", "HEAD"))
	runGitCmd(t, seedDir, "push", "origin", "feat/no-pr-ref")

	// Advance main on remote after PR #42 branched off (3-dot diff must ignore main's change).
	runGitCmd(t, seedDir, "checkout", "main")
	writeTestFile(t, seedDir, "notes.txt", "base line\nmain advanced later\n")
	runGitCmd(t, seedDir, "add", "notes.txt")
	runGitCmd(t, seedDir, "commit", "-m", "chore: advance main")
	runGitCmd(t, seedDir, "push", "origin", "main")

	// Clone into local workspace and introduce dirty staged + unstaged edits.
	runGitCmd(t, tmp, "clone", "-b", "main", bareDir, workDir)
	repo := NewRepo(workDir)
	headBefore := strings.TrimSpace(runGitCmd(t, workDir, "rev-parse", "HEAD"))
	writeTestFile(t, workDir, "dirty_staged.txt", "staged local\n")
	runGitCmd(t, workDir, "add", "dirty_staged.txt")
	writeTestFile(t, workDir, "notes.txt", "dirty unstaged local edit\n")

	// Validation errors.
	if _, _, err := repo.FetchPRRefs(ctx, "", 0, "main", "feat/pr-42"); err == nil {
		t.Fatalf("expected error for PR number 0")
	}
	if _, _, err := repo.FetchPRRefs(ctx, "-bad", 42, "main", "feat/pr-42"); err == nil {
		t.Fatalf("expected error for invalid remote")
	}

	// Fetch PR #42 refs into isolated refs/gode-pr/origin/42/*.
	baseRef, headRef, err := repo.FetchPRRefs(ctx, "", 42, "main", "feat/pr-42")
	if err != nil {
		t.Fatalf("FetchPRRefs(42): %v", err)
	}
	if baseRef != "refs/gode-pr/origin/42/base" || headRef != "refs/gode-pr/origin/42/head" {
		t.Fatalf("unexpected refs: base=%q head=%q", baseRef, headRef)
	}
	if gotSHA := repo.revParseCommit(ctx, headRef); gotSHA != pr42SHA {
		t.Fatalf("fetched PR #42 head SHA = %q, want %q", gotSHA, pr42SHA)
	}

	// Verify HEAD, index, and working tree were NOT modified by FetchPRRefs.
	if headAfter := strings.TrimSpace(runGitCmd(t, workDir, "rev-parse", "HEAD")); headAfter != headBefore {
		t.Fatalf("HEAD changed during FetchPRRefs: %q -> %q", headBefore, headAfter)
	}
	if data, err := os.ReadFile(filepath.Join(workDir, "notes.txt")); err != nil || string(data) != "dirty unstaged local edit\n" {
		t.Fatalf("working tree file altered during FetchPRRefs: %q (err=%v)", string(data), err)
	}
	if staged := strings.TrimSpace(runGitCmd(t, workDir, "diff", "--cached", "--name-only")); staged != "dirty_staged.txt" {
		t.Fatalf("index altered during FetchPRRefs: staged=%q", staged)
	}

	// CompareMergeBaseDiff (3-dot) must include app.go and extra.go, NOT notes.txt (main-only change).
	diffs, err := repo.CompareMergeBaseDiff(ctx, baseRef, headRef, false)
	if err != nil {
		t.Fatalf("CompareMergeBaseDiff: %v", err)
	}
	byPath := map[string]FileDiffData{}
	for _, d := range diffs {
		byPath[d.RelPath] = d
	}
	if _, ok := byPath["app.go"]; !ok {
		t.Fatalf("expected app.go in merge-base diff, got %+v", diffs)
	}
	if _, ok := byPath["extra.go"]; !ok {
		t.Fatalf("expected extra.go in merge-base diff, got %+v", diffs)
	}
	if _, ok := byPath["notes.txt"]; ok {
		t.Fatalf("3-dot merge-base diff must not include main-only change notes.txt")
	}

	// RawMergeBaseDiff with UTF-8 safe truncation.
	fullRaw, err := repo.RawMergeBaseDiff(ctx, baseRef, headRef, 0)
	if err != nil {
		t.Fatalf("RawMergeBaseDiff(full): %v", err)
	}
	if !strings.Contains(fullRaw, "你好世界 PR 42") {
		t.Fatalf("expected Chinese text in RawMergeBaseDiff, got:\n%s", fullRaw)
	}
	idx := strings.Index(fullRaw, "你好世界")
	// Pick a byte cut right in the middle of a 3-byte UTF-8 rune.
	cut := idx + 2
	truncated, err := repo.RawMergeBaseDiff(ctx, baseRef, headRef, cut)
	if err != nil {
		t.Fatalf("RawMergeBaseDiff(truncated): %v", err)
	}
	if len(truncated) > cut {
		t.Fatalf("truncated length %d > maxBytes %d", len(truncated), cut)
	}
	if !utf8.ValidString(truncated) {
		t.Fatalf("truncated diff is not valid UTF-8: %q", truncated)
	}

	// BranchCommitsBetween returns the 2 PR commits with full metadata.
	commits, err := repo.BranchCommitsBetween(ctx, baseRef, headRef, 10)
	if err != nil {
		t.Fatalf("BranchCommitsBetween: %v", err)
	}
	if len(commits) != 2 {
		t.Fatalf("expected 2 commits between base and head, got %d: %+v", len(commits), commits)
	}
	if commits[0].Subject != "feat: add version var" || commits[1].Subject != "feat: greet in Chinese" {
		t.Fatalf("unexpected commit subjects: %+v", commits)
	}
	if commits[0].SHA == "" || commits[0].FullSHA != pr42SHA || commits[0].Author != "Tester" || commits[0].AuthorEmail != "test@example.com" || commits[0].DateISO == "" {
		t.Fatalf("missing commit metadata: %+v", commits[0])
	}
	limited, err := repo.BranchCommitsBetween(ctx, baseRef, headRef, 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("BranchCommitsBetween(limit=1) = (%d, %v), want (1, nil)", len(limited), err)
	}

	// Fallback to headBranch when refs/pull/77/head is missing, plus local baseBranch fallback.
	runGitCmd(t, workDir, "branch", "local-only-base", "main")
	fbBase, fbHead, err := repo.FetchPRRefs(ctx, "origin", 77, "local-only-base", "feat/no-pr-ref")
	if err != nil {
		t.Fatalf("FetchPRRefs(fallback): %v", err)
	}
	if fbBase != "refs/heads/local-only-base" {
		t.Fatalf("expected local base fallback refs/heads/local-only-base, got %q", fbBase)
	}
	if gotSHA := repo.revParseCommit(ctx, fbHead); gotSHA != fallbackSHA {
		t.Fatalf("fallback head SHA = %q, want %q", gotSHA, fallbackSHA)
	}
}

func TestCompareMergeBaseDiffUnrelatedHistoriesAndIgnoreWS(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	runGitCmd(t, dir, "init", "-b", "main")
	runGitCmd(t, dir, "config", "user.name", "tester")
	runGitCmd(t, dir, "config", "user.email", "tester@example.com")

	writeTestFile(t, dir, "ws.go", "package main\n\nfunc f() { x := 1 }\n")
	runGitCmd(t, dir, "add", ".")
	runGitCmd(t, dir, "commit", "-m", "base")

	// Whitespace-only branch.
	runGitCmd(t, dir, "checkout", "-b", "ws-only")
	writeTestFile(t, dir, "ws.go", "package main\n\nfunc f() {   x   :=   1   }\n")
	runGitCmd(t, dir, "add", ".")
	runGitCmd(t, dir, "commit", "-m", "ws change")

	// Orphan unrelated branch.
	runGitCmd(t, dir, "checkout", "--orphan", "orphan-branch")
	runGitCmd(t, dir, "rm", "-rf", ".")
	writeTestFile(t, dir, "orphan.txt", "completely unrelated\n")
	runGitCmd(t, dir, "add", ".")
	runGitCmd(t, dir, "commit", "-m", "orphan root")

	repo := NewRepo(dir)

	// Without ignoreWS, ws.go shows a diff; with ignoreWS=true, it has no diff hunks.
	withWS, err := repo.CompareMergeBaseDiff(ctx, "main", "ws-only", false)
	if err != nil || len(withWS) != 1 {
		t.Fatalf("CompareMergeBaseDiff(ignoreWS=false) = (%+v, %v)", withWS, err)
	}
	noWS, err := repo.CompareMergeBaseDiff(ctx, "main", "ws-only", true)
	if err != nil || len(noWS) != 0 {
		t.Fatalf("CompareMergeBaseDiff(ignoreWS=true) = (%+v, %v), want empty", noWS, err)
	}

	// Unrelated histories: 3-dot fails, should fall back transparently to 2-dot.
	unrelated, err := repo.CompareMergeBaseDiff(ctx, "main", "orphan-branch", false)
	if err != nil {
		t.Fatalf("CompareMergeBaseDiff(unrelated histories): %v", err)
	}
	if len(unrelated) == 0 {
		t.Fatalf("expected non-empty diff on unrelated histories fallback")
	}
}

func TestParsePRDiffPatch(t *testing.T) {
	// 1. Modified file patch starting directly at @@ ... @@.
	modPatch := "@@ -1,3 +1,4 @@\n package main\n-var a = 1\n+var a = 2\n+var b = 3\n func main() {}\n"
	mod := ParsePRDiffPatch("cmd/app.go", "", "modified", modPatch)
	if mod.RelPath != "cmd/app.go" || mod.Status != "M" || mod.Added != 2 || mod.Deleted != 1 {
		t.Fatalf("unexpected modified FileDiffData: %+v", mod)
	}
	if len(mod.Hunks) != 1 || mod.Hunks[0].Kind != "mod" || len(mod.Hunks[0].RightLines) != 2 {
		t.Fatalf("unexpected modified hunks: %+v", mod.Hunks)
	}

	// 2. Added file with CRLF patch.
	addPatch := "@@ -0,0 +1,2 @@\r\n+line1\r\n+line2"
	added := ParsePRDiffPatch("pkg/new.go", "", "added", addPatch)
	if added.RelPath != "pkg/new.go" || added.Status != "A" || added.Added != 2 || added.Deleted != 0 {
		t.Fatalf("unexpected added FileDiffData: %+v", added)
	}

	// 3. Removed file.
	delPatch := "@@ -1,2 +0,0 @@\n-old1\n-old2\n"
	deleted := ParsePRDiffPatch("pkg/old.go", "", "removed", delPatch)
	if deleted.RelPath != "pkg/old.go" || deleted.Status != "D" || deleted.Added != 0 || deleted.Deleted != 2 {
		t.Fatalf("unexpected deleted FileDiffData: %+v", deleted)
	}

	// 4. Renamed file with content change.
	renPatch := "@@ -1,2 +1,2 @@\n package p\n-const x = 1\n+const x = 2\n"
	renamed := ParsePRDiffPatch("new name.go", "old name.go", "renamed", renPatch)
	if renamed.RelPath != "new name.go" || renamed.OldPath != "old name.go" || renamed.Status != "R" || renamed.Added != 1 || renamed.Deleted != 1 {
		t.Fatalf("unexpected renamed FileDiffData: %+v", renamed)
	}

	// 5. Pure rename with empty patch (GitHub omits patch when 100% identical).
	pureRen := ParsePRDiffPatch("b.go", "a.go", "renamed", "")
	if pureRen.RelPath != "b.go" || pureRen.OldPath != "a.go" || pureRen.Status != "R" || len(pureRen.Hunks) != 0 {
		t.Fatalf("unexpected pure rename FileDiffData: %+v", pureRen)
	}
}

func TestApplySuggestionToFile(t *testing.T) {
	dir := t.TempDir()
	runGitCmd(t, dir, "init", "-b", "main")
	repo := NewRepo(dir)

	// 1. LF single-line and multi-line replacement preserving trailing newline.
	writeTestFile(t, dir, "src/main.go", "line1\nline2\nline3\nline4\n")
	if err := repo.ApplySuggestionToFile("src/main.go", 2, 3, "new2a\nnew2b\n"); err != nil {
		t.Fatalf("ApplySuggestionToFile(LF): %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "src", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "line1\nnew2a\nnew2b\nline4\n" {
		t.Fatalf("LF result = %q, want %q", string(got), "line1\nnew2a\nnew2b\nline4\n")
	}
	// Verify atomic write left no temporary files behind.
	entries, err := os.ReadDir(filepath.Join(dir, "src"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "main.go" {
		t.Fatalf("unexpected files in src/ after atomic write: %v (err=%v)", entries, err)
	}

	// 2. Empty suggestion deletes target lines cleanly.
	if err := repo.ApplySuggestionToFile("src/main.go", 2, 3, ""); err != nil {
		t.Fatalf("ApplySuggestionToFile(delete): %v", err)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "src", "main.go"))
	if string(got) != "line1\nline4\n" {
		t.Fatalf("delete result = %q, want %q", string(got), "line1\nline4\n")
	}

	// 3. CRLF line endings preserved even when suggestion uses LF.
	writeTestFile(t, dir, "win.txt", "a\r\nb\r\nc\r\n")
	if err := repo.ApplySuggestionToFile("win.txt", 2, 2, "x\ny"); err != nil {
		t.Fatalf("ApplySuggestionToFile(CRLF): %v", err)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "win.txt"))
	if string(got) != "a\r\nx\r\ny\r\nc\r\n" {
		t.Fatalf("CRLF result = %q, want %q", string(got), "a\r\nx\r\ny\r\nc\r\n")
	}

	// 4. File without trailing newline preserves no-trailing-newline.
	writeTestFile(t, dir, "nonl.txt", "first\nsecond")
	if err := repo.ApplySuggestionToFile("nonl.txt", 2, 2, "updated"); err != nil {
		t.Fatalf("ApplySuggestionToFile(no-nl): %v", err)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "nonl.txt"))
	if string(got) != "first\nupdated" {
		t.Fatalf("no-nl result = %q, want %q", string(got), "first\nupdated")
	}

	// 5. Bounds & path traversal safety checks.
	if err := repo.ApplySuggestionToFile("nonl.txt", 0, 1, "bad"); err == nil {
		t.Fatalf("expected error for startLine=0")
	}
	if err := repo.ApplySuggestionToFile("nonl.txt", 2, 1, "bad"); err == nil {
		t.Fatalf("expected error for endLine < startLine")
	}
	if err := repo.ApplySuggestionToFile("nonl.txt", 1, 5, "bad"); err == nil {
		t.Fatalf("expected error for endLine out of bounds")
	}
	writeTestFile(t, dir, "empty.txt", "")
	if err := repo.ApplySuggestionToFile("empty.txt", 1, 1, "x"); err == nil {
		t.Fatalf("expected error on empty file")
	}
	if err := repo.ApplySuggestionToFile("../escape.txt", 1, 1, "x"); err == nil {
		t.Fatalf("expected error on escaping relative path")
	}
	if err := repo.ApplySuggestionToFile("/etc/hosts", 1, 1, "x"); err == nil {
		t.Fatalf("expected error on absolute path")
	}

	// Symlink escaping repo root must be rejected.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "escape-link.txt")
	if err := os.Symlink(outside, linkPath); err == nil {
		if err := repo.ApplySuggestionToFile("escape-link.txt", 1, 1, "pwned"); err == nil {
			t.Fatalf("expected error for symlink escaping repo root")
		}
		if after, _ := os.ReadFile(outside); string(after) != "secret\n" {
			t.Fatalf("outside symlink target was modified: %q", string(after))
		}
	}
}

func TestCreatePRWorktreeSameRepoCheckedOutAndFork(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "origin.git")
	seedDir := filepath.Join(tmp, "seed")
	workDir := filepath.Join(tmp, "work")

	runGitCmd(t, tmp, "init", "--bare", "-b", "main", bareDir)
	runGitCmd(t, tmp, "clone", bareDir, seedDir)
	runGitCmd(t, seedDir, "config", "user.name", "Seed")
	runGitCmd(t, seedDir, "config", "user.email", "seed@example.com")
	runGitCmd(t, seedDir, "checkout", "-b", "main")
	writeTestFile(t, seedDir, "app.txt", "base\n")
	runGitCmd(t, seedDir, "add", ".")
	runGitCmd(t, seedDir, "commit", "-m", "initial")
	runGitCmd(t, seedDir, "push", "-u", "origin", "main")

	// PR #10: same-repo branch feat/pr-10.
	runGitCmd(t, seedDir, "checkout", "-b", "feat/pr-10")
	writeTestFile(t, seedDir, "pr10.txt", "pr 10 content\n")
	runGitCmd(t, seedDir, "add", ".")
	runGitCmd(t, seedDir, "commit", "-m", "feat: pr 10")
	pr10SHA := strings.TrimSpace(runGitCmd(t, seedDir, "rev-parse", "HEAD"))
	runGitCmd(t, seedDir, "push", "origin", "feat/pr-10")
	runGitCmd(t, seedDir, "push", "origin", "HEAD:refs/pull/10/head")

	// PR #20: fork PR whose headBranch does NOT exist on origin (only refs/pull/20/head).
	runGitCmd(t, seedDir, "checkout", "main")
	runGitCmd(t, seedDir, "checkout", "-b", "fork-only-fix")
	writeTestFile(t, seedDir, "fork20.txt", "from fork\n")
	runGitCmd(t, seedDir, "add", ".")
	runGitCmd(t, seedDir, "commit", "-m", "fix: from fork")
	pr20SHA := strings.TrimSpace(runGitCmd(t, seedDir, "rev-parse", "HEAD"))
	runGitCmd(t, seedDir, "push", "origin", "HEAD:refs/pull/20/head")

	// PR #30: fork PR whose branch name "main" collides with origin/main (different commit!).
	runGitCmd(t, seedDir, "checkout", "main")
	runGitCmd(t, seedDir, "checkout", "-b", "fork-main-collision")
	writeTestFile(t, seedDir, "collision30.txt", "fork main commit\n")
	runGitCmd(t, seedDir, "add", ".")
	runGitCmd(t, seedDir, "commit", "-m", "fix: fork main collision")
	pr30SHA := strings.TrimSpace(runGitCmd(t, seedDir, "rev-parse", "HEAD"))
	runGitCmd(t, seedDir, "push", "origin", "HEAD:refs/pull/30/head")

	runGitCmd(t, tmp, "clone", "-b", "main", bareDir, workDir)
	repo := NewRepo(workDir)

	// 1. Same-repo PR #10 (relative dirPath): should create tracking branch feat/pr-10.
	wt10, err := repo.CreatePRWorktree(ctx, "../wt-pr-10", "origin", 10, "feat/pr-10")
	if err != nil {
		t.Fatalf("CreatePRWorktree(10): %v", err)
	}
	if !SamePath(wt10, filepath.Join(tmp, "wt-pr-10")) {
		t.Fatalf("wt10 canonical path = %q, want %q", wt10, filepath.Join(tmp, "wt-pr-10"))
	}
	br10 := strings.TrimSpace(runGitCmd(t, wt10, "symbolic-ref", "--short", "HEAD"))
	if br10 != "feat/pr-10" {
		t.Fatalf("wt10 branch = %q, want feat/pr-10", br10)
	}
	if sha10 := strings.TrimSpace(runGitCmd(t, wt10, "rev-parse", "HEAD")); sha10 != pr10SHA {
		t.Fatalf("wt10 SHA = %q, want %q", sha10, pr10SHA)
	}

	// 2. Same-repo PR #10 opened in a SECOND worktree while feat/pr-10 is already checked out:
	// must cleanly fall back to detached worktree at pr10SHA!
	wt10b, err := repo.CreatePRWorktree(ctx, filepath.Join(tmp, "wt-pr-10-second"), "origin", 10, "feat/pr-10")
	if err != nil {
		t.Fatalf("CreatePRWorktree(10 second): %v", err)
	}
	if sha := strings.TrimSpace(runGitCmd(t, wt10b, "rev-parse", "HEAD")); sha != pr10SHA {
		t.Fatalf("wt10b SHA = %q, want %q", sha, pr10SHA)
	}
	if sym := strings.TrimSpace(runGitCmd(t, wt10b, "rev-parse", "--abbrev-ref", "HEAD")); sym != "HEAD" {
		t.Fatalf("expected wt10b to be detached HEAD, got %q", sym)
	}

	// 3. Fork PR #20 (branch absent on origin): detached at pr20SHA.
	wt20, err := repo.CreatePRWorktree(ctx, filepath.Join(tmp, "wt-pr-20-fork"), "origin", 20, "fork-only-fix")
	if err != nil {
		t.Fatalf("CreatePRWorktree(20 fork): %v", err)
	}
	if sha := strings.TrimSpace(runGitCmd(t, wt20, "rev-parse", "HEAD")); sha != pr20SHA {
		t.Fatalf("wt20 SHA = %q, want %q", sha, pr20SHA)
	}
	if sym := strings.TrimSpace(runGitCmd(t, wt20, "rev-parse", "--abbrev-ref", "HEAD")); sym != "HEAD" {
		t.Fatalf("expected wt20 fork PR to be detached HEAD, got %q", sym)
	}

	// 4. Fork PR #30 whose branch name "main" collides with origin/main: detached at pr30SHA (NOT origin/main!).
	wt30, err := repo.CreatePRWorktree(ctx, filepath.Join(tmp, "wt-pr-30-collision"), "origin", 30, "main")
	if err != nil {
		t.Fatalf("CreatePRWorktree(30 collision): %v", err)
	}
	if sha := strings.TrimSpace(runGitCmd(t, wt30, "rev-parse", "HEAD")); sha != pr30SHA {
		t.Fatalf("wt30 SHA = %q, want fork PR commit %q", sha, pr30SHA)
	}
	if sym := strings.TrimSpace(runGitCmd(t, wt30, "rev-parse", "--abbrev-ref", "HEAD")); sym != "HEAD" {
		t.Fatalf("expected wt30 colliding fork PR to be detached HEAD, got %q", sym)
	}
}
