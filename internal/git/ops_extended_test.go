package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommitAndPush_AutoUpstreamAndSubsequentPush(t *testing.T) {
	ctx := context.Background()
	bareDir := t.TempDir()
	bare := NewRepo(bareDir)
	if _, err := bare.run(ctx, "init", "--bare", "-b", "main"); err != nil {
		t.Fatalf("init bare: %v", err)
	}

	repo, dir := initTestRepo(t)
	if _, err := repo.run(ctx, "remote", "add", "origin", bareDir); err != nil {
		t.Fatalf("remote add: %v", err)
	}

	// First CommitAndPush with no upstream yet -> auto-sets -u origin main!
	writeTestFile(t, dir, "hello.txt", "v1\n")
	if err := repo.Stage(ctx, "hello.txt"); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := repo.CommitAndPush(ctx, "first push", false); err != nil {
		t.Fatalf("CommitAndPush (no upstream): %v", err)
	}
	st := repo.Status(ctx)
	if st.Upstream != "origin/main" || st.Ahead != 0 {
		t.Fatalf("expected upstream origin/main with ahead=0, got upstream=%q ahead=%d", st.Upstream, st.Ahead)
	}

	// Second CommitAndPush on a new branch without upstream -> auto-sets -u origin feat/push!
	if err := repo.CreateBranch(ctx, "feat/push", "main", true); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	writeTestFile(t, dir, "hello.txt", "v2\n")
	if err := repo.Stage(ctx, "hello.txt"); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := repo.CommitAndPush(ctx, "feat push", false); err != nil {
		t.Fatalf("CommitAndPush (new branch): %v", err)
	}
	st2 := repo.Status(ctx)
	if st2.Upstream != "origin/feat/push" {
		t.Fatalf("expected upstream origin/feat/push, got %q", st2.Upstream)
	}

	// Third CommitAndPush with existing upstream!
	writeTestFile(t, dir, "hello.txt", "v3\n")
	if err := repo.Stage(ctx, "hello.txt"); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := repo.CommitAndPush(ctx, "second feat push", false); err != nil {
		t.Fatalf("CommitAndPush (existing upstream): %v", err)
	}
	if st3 := repo.Status(ctx); st3.Ahead != 0 {
		t.Fatalf("expected ahead=0 after push, got %d", st3.Ahead)
	}
}

func TestRepoState_Rebase_Merge_CherryPick_AbortAndContinue(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	writeTestFile(t, dir, "app.txt", "base\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "base", false); err != nil {
		t.Fatalf("Commit base: %v", err)
	}

	// Divergent branch "topic"
	if err := repo.CreateBranch(ctx, "topic", "main", true); err != nil {
		t.Fatalf("CreateBranch topic: %v", err)
	}
	writeTestFile(t, dir, "app.txt", "topic change\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "topic commit", false); err != nil {
		t.Fatalf("Commit topic: %v", err)
	}
	topicSHA, err := repo.run(ctx, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse topic: %v", err)
	}
	topicSHA = strings.TrimSpace(topicSHA)

	// Main divergent commit
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main: %v", err)
	}
	writeTestFile(t, dir, "app.txt", "main change\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "main commit", false); err != nil {
		t.Fatalf("Commit main: %v", err)
	}

	// Clean state initially
	if st := repo.RepoState(ctx); st.InProgress() {
		t.Fatalf("expected clean RepoState, got %+v", st)
	}

	// 1. Merge conflict + RepoState + MergeAbort
	if err := repo.Merge(ctx, "topic"); err == nil {
		t.Fatalf("expected merge conflict")
	}
	if st := repo.RepoState(ctx); st.Kind != RepoOpMerge || !st.Merging || !st.InProgress() {
		t.Fatalf("expected RepoOpMerge, got %+v", st)
	}
	if err := repo.MergeAbort(ctx); err != nil {
		t.Fatalf("MergeAbort: %v", err)
	}
	if st := repo.RepoState(ctx); st.InProgress() {
		t.Fatalf("expected clean RepoState after MergeAbort, got %+v", st)
	}

	// 2. Cherry-pick conflict + RepoState + CherryPickAbort
	if err := repo.CherryPick(ctx, topicSHA); err == nil {
		t.Fatalf("expected cherry-pick conflict")
	}
	if st := repo.RepoState(ctx); st.Kind != RepoOpCherryPick || !st.CherryPicking {
		t.Fatalf("expected RepoOpCherryPick, got %+v", st)
	}
	if err := repo.CherryPickAbort(ctx); err != nil {
		t.Fatalf("CherryPickAbort: %v", err)
	}
	if st := repo.RepoState(ctx); st.InProgress() {
		t.Fatalf("expected clean RepoState after CherryPickAbort, got %+v", st)
	}

	// 3. Rebase conflict + RepoState + RebaseAbort + RebaseContinue
	if err := repo.Checkout(ctx, "topic"); err != nil {
		t.Fatalf("Checkout topic: %v", err)
	}
	if err := repo.Rebase(ctx, "main"); err == nil {
		t.Fatalf("expected rebase conflict")
	}
	stRebase := repo.RepoState(ctx)
	if stRebase.Kind != RepoOpRebase || !stRebase.Rebasing || stRebase.CurrentStep < 1 || stRebase.TotalSteps < 1 {
		t.Fatalf("expected active RepoOpRebase with step info, got %+v", stRebase)
	}
	if err := repo.RebaseAbort(ctx); err != nil {
		t.Fatalf("RebaseAbort: %v", err)
	}
	if st := repo.RepoState(ctx); st.InProgress() {
		t.Fatalf("expected clean RepoState after RebaseAbort, got %+v", st)
	}

	// Re-run rebase, resolve conflict, stage, and call non-interactive RebaseContinue!
	if err := repo.Rebase(ctx, "main"); err == nil {
		t.Fatalf("expected rebase conflict")
	}
	writeTestFile(t, dir, "app.txt", "main + topic resolved\n")
	if err := repo.Stage(ctx, "app.txt"); err != nil {
		t.Fatalf("Stage resolved: %v", err)
	}
	if err := repo.RebaseContinue(ctx); err != nil {
		t.Fatalf("RebaseContinue: %v", err)
	}
	if st := repo.RepoState(ctx); st.InProgress() {
		t.Fatalf("expected clean RepoState after RebaseContinue, got %+v", st)
	}
	if got := readTestFile(t, dir, "app.txt"); got != "main + topic resolved\n" {
		t.Fatalf("unexpected content after RebaseContinue: %q", got)
	}
}

func TestReset_RevertCommit_Branch_Tag_Discard(t *testing.T) {
	repo, dir := initTestRepo(t)
	ctx := context.Background()

	writeTestFile(t, dir, "f.txt", "v1\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "c1", false); err != nil {
		t.Fatalf("Commit c1: %v", err)
	}
	c1SHA, _ := repo.run(ctx, "rev-parse", "HEAD")
	c1SHA = strings.TrimSpace(c1SHA)

	writeTestFile(t, dir, "f.txt", "v2\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "c2", false); err != nil {
		t.Fatalf("Commit c2: %v", err)
	}
	c2SHA, _ := repo.run(ctx, "rev-parse", "HEAD")
	c2SHA = strings.TrimSpace(c2SHA)

	// RevertCommit reverses c2 cleanly.
	if err := repo.RevertCommit(ctx, c2SHA); err != nil {
		t.Fatalf("RevertCommit: %v", err)
	}
	if got := readTestFile(t, dir, "f.txt"); got != "v1\n" {
		t.Fatalf("expected v1 after RevertCommit, got %q", got)
	}

	// Reset --soft keeps staged changes, --mixed unstages, --hard restores files.
	if err := repo.Reset(ctx, "HEAD~1", "invalid"); err == nil {
		t.Fatalf("expected error on invalid reset mode")
	}
	if err := repo.Reset(ctx, c1SHA, "soft"); err != nil {
		t.Fatalf("Reset soft: %v", err)
	}
	if err := repo.Reset(ctx, c2SHA, "hard"); err != nil {
		t.Fatalf("Reset hard: %v", err)
	}
	if got := readTestFile(t, dir, "f.txt"); got != "v2\n" {
		t.Fatalf("expected v2 after hard reset to c2, got %q", got)
	}

	// Branch Rename & ForceDelete on unmerged branch.
	if err := repo.CreateBranch(ctx, "temp/unmerged", "main", true); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	writeTestFile(t, dir, "only-on-temp.txt", "unmerged\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "unmerged commit", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if err := repo.RenameBranch(ctx, "temp/unmerged", "temp/renamed"); err != nil {
		t.Fatalf("RenameBranch: %v", err)
	}
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main: %v", err)
	}
	// Normal DeleteBranch (-d) fails on unmerged branch; ForceDeleteBranch (-D) succeeds.
	if err := repo.DeleteBranch(ctx, "temp/renamed"); err == nil {
		t.Fatalf("expected DeleteBranch -d to fail on unmerged branch")
	}
	if err := repo.ForceDeleteBranch(ctx, "temp/renamed"); err != nil {
		t.Fatalf("ForceDeleteBranch: %v", err)
	}

	// CreateTag (lightweight & annotated) and DeleteTag.
	if err := repo.CreateTag(ctx, "v1.0.0", "HEAD", ""); err != nil {
		t.Fatalf("CreateTag lightweight: %v", err)
	}
	if err := repo.CreateTag(ctx, "v1.1.0", "HEAD", "release 1.1"); err != nil {
		t.Fatalf("CreateTag annotated: %v", err)
	}
	_, _, tags, _ := repo.Branches(ctx)
	if len(tags) != 2 {
		t.Fatalf("expected 2 tags, got %v", tags)
	}
	if err := repo.DeleteTag(ctx, "v1.0.0"); err != nil {
		t.Fatalf("DeleteTag: %v", err)
	}
	_, _, tagsAfter, _ := repo.Branches(ctx)
	if len(tagsAfter) != 1 || tagsAfter[0] != "v1.1.0" {
		t.Fatalf("expected only v1.1.0 after DeleteTag, got %v", tagsAfter)
	}

	// DiscardUntracked & DiscardFile (tracked file, untracked file, untracked dir, safety check).
	if err := repo.DiscardUntracked(ctx, "."); err == nil {
		t.Fatalf("expected DiscardUntracked to refuse '.'")
	}
	if err := repo.DiscardUntracked(ctx, "../outside"); err == nil {
		t.Fatalf("expected DiscardUntracked to refuse '../outside'")
	}
	writeTestFile(t, dir, "f.txt", "dirty tracked\n")
	writeTestFile(t, dir, "scratch.tmp", "untracked file\n")
	writeTestFile(t, dir, "untracked_dir/nested.txt", "untracked dir\n")

	if err := repo.DiscardFile(ctx, "f.txt"); err != nil {
		t.Fatalf("DiscardFile tracked: %v", err)
	}
	if got := readTestFile(t, dir, "f.txt"); got != "v2\n" {
		t.Fatalf("expected tracked file restored, got %q", got)
	}
	if err := repo.DiscardFile(ctx, "scratch.tmp"); err != nil {
		t.Fatalf("DiscardFile untracked file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "scratch.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected scratch.tmp deleted")
	}
	if err := repo.DiscardFile(ctx, "untracked_dir"); err != nil {
		t.Fatalf("DiscardFile untracked dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "untracked_dir")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked_dir deleted")
	}
}

func TestWorktrees_Enrichment_RepoState_Remove_Prune(t *testing.T) {
	ctx := context.Background()
	bareDir := t.TempDir()
	bare := NewRepo(bareDir)
	if _, err := bare.run(ctx, "init", "--bare", "-b", "main"); err != nil {
		t.Fatalf("init bare: %v", err)
	}

	repo, dir := initTestRepo(t)
	if _, err := repo.run(ctx, "remote", "add", "origin", bareDir); err != nil {
		t.Fatalf("remote add: %v", err)
	}
	writeTestFile(t, dir, "shared.txt", "base\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.CommitAndPush(ctx, "base", false); err != nil {
		t.Fatalf("CommitAndPush: %v", err)
	}

	// Create a linked worktree on branch wt-branch.
	wtParent := t.TempDir()
	wtPath := filepath.Join(wtParent, "wt-feature")
	if err := repo.CreateWorktree(ctx, wtPath, "wt-branch", "main"); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	wtRepo := NewRepo(wtPath)

	// Push wt-branch so it has an upstream, then add 2 commits ahead and 1 dirty file!
	if _, err := wtRepo.run(ctx, "push", "-u", "origin", "wt-branch"); err != nil {
		t.Fatalf("push wt-branch: %v", err)
	}
	writeTestFile(t, wtPath, "wt.txt", "c1\n")
	if err := wtRepo.StageAll(ctx); err != nil {
		t.Fatalf("wt StageAll: %v", err)
	}
	if err := wtRepo.Commit(ctx, "wt c1", false); err != nil {
		t.Fatalf("wt Commit c1: %v", err)
	}
	writeTestFile(t, wtPath, "wt.txt", "c2\n")
	if err := wtRepo.StageAll(ctx); err != nil {
		t.Fatalf("wt StageAll: %v", err)
	}
	if err := wtRepo.Commit(ctx, "wt c2", false); err != nil {
		t.Fatalf("wt Commit c2: %v", err)
	}
	// Make 1 dirty untracked file in the worktree.
	writeTestFile(t, wtPath, "dirty.tmp", "dirty\n")

	wts := repo.Worktrees(ctx)
	if len(wts) != 2 {
		t.Fatalf("expected 2 worktrees, got %d: %+v", len(wts), wts)
	}
	var linked *WorktreeInfo
	for i := range wts {
		if wts[i].Branch == "wt-branch" {
			linked = &wts[i]
		}
	}
	if linked == nil {
		t.Fatalf("wt-branch worktree not found in %+v", wts)
	}
	if linked.Main {
		t.Fatalf("linked worktree must not have Main=true")
	}
	if linked.DirtyCount != 1 || linked.Ahead != 2 || linked.Behind != 0 {
		t.Fatalf("expected DirtyCount=1 Ahead=2 Behind=0 on linked worktree, got %+v", *linked)
	}

	// Verify RepoState works inside a linked worktree (where .git is a gitdir file, not a directory)!
	writeTestFile(t, dir, "shared.txt", "main edit\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("main StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "main edit", false); err != nil {
		t.Fatalf("main Commit: %v", err)
	}
	writeTestFile(t, wtPath, "shared.txt", "wt edit\n")
	if err := wtRepo.Stage(ctx, "shared.txt"); err != nil {
		t.Fatalf("wt Stage: %v", err)
	}
	if err := wtRepo.Commit(ctx, "wt edit", false); err != nil {
		t.Fatalf("wt Commit: %v", err)
	}
	if err := wtRepo.Merge(ctx, "main"); err == nil {
		t.Fatalf("expected merge conflict inside linked worktree")
	}
	if st := wtRepo.RepoState(ctx); st.Kind != RepoOpMerge || !st.Merging {
		t.Fatalf("expected RepoOpMerge inside linked worktree, got %+v", st)
	}
	if err := wtRepo.MergeAbort(ctx); err != nil {
		t.Fatalf("wt MergeAbort: %v", err)
	}

	// RemoveWorktree with force (since dirty.tmp exists) and PruneWorktrees.
	if err := repo.RemoveWorktree(ctx, wtPath, true); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
	if err := repo.PruneWorktrees(ctx); err != nil {
		t.Fatalf("PruneWorktrees: %v", err)
	}
	wtsAfter := repo.Worktrees(ctx)
	if len(wtsAfter) != 1 {
		t.Fatalf("expected 1 worktree after RemoveWorktree, got %d: %+v", len(wtsAfter), wtsAfter)
	}
}
