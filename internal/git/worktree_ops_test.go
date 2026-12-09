package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanonicalPathAndSamePath(t *testing.T) {
	if got := CanonicalPath(""); got != "" {
		t.Fatalf("CanonicalPath(\"\") = %q, want empty", got)
	}
	if got := CanonicalPath("   "); got != "" {
		t.Fatalf("CanonicalPath(whitespace) = %q, want empty", got)
	}
	if SamePath("", t.TempDir()) || SamePath(t.TempDir(), "") || SamePath("  ", "  ") {
		t.Fatalf("SamePath must return false when either argument is empty")
	}

	base := t.TempDir()
	realDir := filepath.Join(base, "real-target")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir realDir: %v", err)
	}
	linkDir := filepath.Join(base, "link-target")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	cReal := CanonicalPath(realDir)
	cLink := CanonicalPath(linkDir)
	if cReal == "" || cReal != cLink {
		t.Fatalf("expected CanonicalPath(linkDir)=%q to equal CanonicalPath(realDir)=%q", cLink, cReal)
	}
	if !SamePath(linkDir, realDir) {
		t.Fatalf("expected SamePath(%q, %q) == true", linkDir, realDir)
	}
	if !SamePath(linkDir+string(filepath.Separator)+"..", filepath.Dir(realDir)) {
		t.Fatalf("expected SamePath to normalize .. segments")
	}

	// Non-existent nested path beneath a symlinked ancestor must resolve the ancestor symlink and rejoin.
	futureReal := filepath.Join(realDir, "future", "nested", "wt")
	futureLink := filepath.Join(linkDir, "future", "nested", "wt")
	if CanonicalPath(futureReal) != CanonicalPath(futureLink) {
		t.Fatalf("non-existent child canonical mismatch: real=%q link=%q", CanonicalPath(futureReal), CanonicalPath(futureLink))
	}
	if !SamePath(futureReal, futureLink) {
		t.Fatalf("expected SamePath true for non-existent children under symlinked dir")
	}

	otherDir := filepath.Join(base, "other")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatalf("mkdir other: %v", err)
	}
	if SamePath(realDir, otherDir) {
		t.Fatalf("expected SamePath false for distinct directories")
	}
}

func TestWorktreeCreateWithOptions(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "origin.git")
	seedDir := filepath.Join(tmp, "seed")
	workDir := filepath.Join(tmp, "work")

	runGitCmd(t, tmp, "init", "--bare", "-b", "main", bareDir)
	runGitCmd(t, tmp, "clone", bareDir, seedDir)
	runGitCmd(t, seedDir, "checkout", "-b", "main")
	writeTestFile(t, seedDir, "app.txt", "base\n")
	runGitCmd(t, seedDir, "add", "app.txt")
	runGitCmd(t, seedDir, "commit", "-m", "initial")
	runGitCmd(t, seedDir, "push", "-u", "origin", "main")

	// Remote-only branch 1: origin/feat/remote-wt (no local counterpart yet).
	runGitCmd(t, seedDir, "checkout", "-b", "feat/remote-wt")
	writeTestFile(t, seedDir, "remote_wt.txt", "from remote\n")
	runGitCmd(t, seedDir, "add", "remote_wt.txt")
	runGitCmd(t, seedDir, "commit", "-m", "remote wt commit")
	runGitCmd(t, seedDir, "push", "-u", "origin", "feat/remote-wt")

	// Remote branch 2: origin/feat/already-local (we will also create a local branch for it).
	runGitCmd(t, seedDir, "checkout", "main")
	runGitCmd(t, seedDir, "checkout", "-b", "feat/already-local")
	writeTestFile(t, seedDir, "already.txt", "already local\n")
	runGitCmd(t, seedDir, "add", "already.txt")
	runGitCmd(t, seedDir, "commit", "-m", "already local commit")
	runGitCmd(t, seedDir, "push", "-u", "origin", "feat/already-local")

	runGitCmd(t, tmp, "clone", "-b", "main", bareDir, workDir)
	repo := NewRepo(workDir)
	runGitCmd(t, workDir, "config", "user.name", "tester")
	runGitCmd(t, workDir, "config", "user.email", "tester@example.com")
	if err := repo.CreateBranch(ctx, "existing-local", "main", false); err != nil {
		t.Fatalf("CreateBranch existing-local: %v", err)
	}
	if err := repo.CreateBranch(ctx, "feat/already-local", "origin/feat/already-local", false); err != nil {
		t.Fatalf("CreateBranch feat/already-local: %v", err)
	}

	// Validation: empty DirPath and empty Branch.
	if _, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{Branch: "x"}); err == nil {
		t.Fatalf("expected error on empty DirPath")
	}
	if _, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{DirPath: filepath.Join(tmp, "wt-nob")}); err == nil {
		t.Fatalf("expected error on empty Branch in new-branch mode")
	}

	// 1. New branch mode with relative DirPath.
	newWTPath, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: "../wt-new-rel",
		Branch:  "feat/new-wt",
		Base:    "main",
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions (new branch): %v", err)
	}
	wantNewWT := CanonicalPath(filepath.Join(tmp, "wt-new-rel"))
	if newWTPath != wantNewWT {
		t.Fatalf("new branch worktree path = %q, want %q", newWTPath, wantNewWT)
	}
	if st := NewRepo(newWTPath).Status(ctx); st.Branch != "feat/new-wt" {
		t.Fatalf("expected branch feat/new-wt in new worktree, got %q", st.Branch)
	}

	// 1b. New branch mode with an already-existing branch name returns friendly error.
	if _, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: filepath.Join(tmp, "wt-dup"),
		Branch:  "existing-local",
	}); err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "ExistingBranch") {
		t.Fatalf("expected friendly already-exists error, got: %v", err)
	}

	// 2a. Existing local branch mode.
	existingLocalWT, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath:        filepath.Join(tmp, "wt-existing-local"),
		Branch:         "existing-local",
		ExistingBranch: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions (existing local): %v", err)
	}
	if st := NewRepo(existingLocalWT).Status(ctx); st.Branch != "existing-local" {
		t.Fatalf("expected branch existing-local, got %q", st.Branch)
	}

	// 2b. Existing remote-only branch mode (creates tracking local branch feat/remote-wt).
	remoteWT, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath:        filepath.Join(tmp, "wt-remote-track"),
		Branch:         "origin/feat/remote-wt",
		ExistingBranch: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions (existing remote): %v", err)
	}
	remoteWTStatus := NewRepo(remoteWT).Status(ctx)
	if remoteWTStatus.Branch != "feat/remote-wt" || remoteWTStatus.Upstream != "origin/feat/remote-wt" {
		t.Fatalf("expected tracking branch feat/remote-wt -> origin/feat/remote-wt, got branch=%q upstream=%q",
			remoteWTStatus.Branch, remoteWTStatus.Upstream)
	}
	if got := readTestFile(t, remoteWT, "remote_wt.txt"); got != "from remote\n" {
		t.Fatalf("unexpected remote_wt.txt content: %q", got)
	}

	// 2c. Existing remote branch when local short name already exists.
	alreadyLocalWT, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath:        filepath.Join(tmp, "wt-already-local"),
		Branch:         "origin/feat/already-local",
		ExistingBranch: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions (remote with existing local): %v", err)
	}
	if st := NewRepo(alreadyLocalWT).Status(ctx); st.Branch != "feat/already-local" {
		t.Fatalf("expected branch feat/already-local, got %q", st.Branch)
	}

	// 3. Detached mode (with explicit Base and with default HEAD).
	detachedWT, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: filepath.Join(tmp, "wt-detached"),
		Base:    "main",
		Detach:  true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions (detached): %v", err)
	}
	detachedHeadWT, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: filepath.Join(tmp, "wt-detached-head"),
		Detach:  true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions (detached HEAD default): %v", err)
	}

	wts := repo.Worktrees(ctx)
	foundDetached := 0
	for _, wt := range wts {
		if SamePath(wt.CanonicalPath, detachedWT) || SamePath(wt.CanonicalPath, detachedHeadWT) {
			if !wt.Detached || wt.Branch != "" || wt.HeadSHA == "" {
				t.Fatalf("expected detached worktree with empty Branch and non-empty HeadSHA, got %+v", wt)
			}
			foundDetached++
		}
	}
	if foundDetached != 2 {
		t.Fatalf("expected 2 detached worktrees in Worktrees(), found %d: %+v", foundDetached, wts)
	}
}

func TestBranchMergedIntoHeadAndWorktreePath(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "origin.git")
	seedDir := filepath.Join(tmp, "seed")
	workDir := filepath.Join(tmp, "work")

	runGitCmd(t, tmp, "init", "--bare", "-b", "main", bareDir)
	runGitCmd(t, tmp, "clone", bareDir, seedDir)
	runGitCmd(t, seedDir, "checkout", "-b", "main")
	writeTestFile(t, seedDir, "base.txt", "v1\n")
	runGitCmd(t, seedDir, "add", "base.txt")
	runGitCmd(t, seedDir, "commit", "-m", "base")
	runGitCmd(t, seedDir, "push", "-u", "origin", "main")

	// Clone working repo so refs/remotes/origin/HEAD exists.
	runGitCmd(t, tmp, "clone", "-b", "main", bareDir, workDir)
	repo := NewRepo(workDir)
	runGitCmd(t, workDir, "config", "user.name", "tester")
	runGitCmd(t, workDir, "config", "user.email", "tester@example.com")

	// Branch 1: merged-feat (branched from main, committed, pushed, then merged back into main).
	if err := repo.CreateBranch(ctx, "feat/merged", "main", true); err != nil {
		t.Fatalf("CreateBranch feat/merged: %v", err)
	}
	writeTestFile(t, workDir, "merged.txt", "merged\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "merged work", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if err := repo.PushBranch(ctx, "feat/merged"); err != nil {
		t.Fatalf("PushBranch feat/merged: %v", err)
	}
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main: %v", err)
	}
	if err := repo.Merge(ctx, "feat/merged"); err != nil {
		t.Fatalf("Merge feat/merged: %v", err)
	}
	if err := repo.Push(ctx); err != nil {
		t.Fatalf("Push main: %v", err)
	}

	// Branch 2: unmerged-feat (created in a linked worktree with an unmerged commit, pushed to origin).
	wtPath, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: filepath.Join(tmp, "wt-unmerged"),
		Branch:  "feat/unmerged",
		Base:    "main",
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions feat/unmerged: %v", err)
	}
	wtRepo := NewRepo(wtPath)
	writeTestFile(t, wtPath, "unmerged.txt", "ahead\n")
	if err := wtRepo.StageAll(ctx); err != nil {
		t.Fatalf("wt StageAll: %v", err)
	}
	if err := wtRepo.Commit(ctx, "unmerged commit", false); err != nil {
		t.Fatalf("wt Commit: %v", err)
	}
	if err := wtRepo.PushBranch(ctx, "feat/unmerged"); err != nil {
		t.Fatalf("wt PushBranch: %v", err)
	}

	// Ensure refs/remotes/origin/HEAD actually exists before verifying it is excluded.
	if !repo.refExists(ctx, "refs/remotes/origin/HEAD") {
		t.Fatalf("expected refs/remotes/origin/HEAD to exist in cloned test repo")
	}

	local, remote, _, worktrees := repo.Branches(ctx)
	localByName := make(map[string]BranchInfo, len(local))
	for _, b := range local {
		localByName[b.Name] = b
	}
	remoteByName := make(map[string]BranchInfo, len(remote))
	for _, b := range remote {
		if b.Name == "origin" || strings.HasSuffix(b.Name, "/HEAD") {
			t.Fatalf("remote HEAD symref leaked into remote branches: %+v", remote)
		}
		remoteByName[b.Name] = b
	}

	mainBr, ok := localByName["main"]
	if !ok || !mainBr.Current || !mainBr.MergedIntoHead {
		t.Fatalf("expected main Current=true MergedIntoHead=true, got %+v", mainBr)
	}
	if !SamePath(mainBr.WorktreePath, workDir) || mainBr.WorktreePath != CanonicalPath(workDir) {
		t.Fatalf("expected main.WorktreePath=%q, got %q", CanonicalPath(workDir), mainBr.WorktreePath)
	}

	mergedBr, ok := localByName["feat/merged"]
	if !ok || mergedBr.Current || !mergedBr.MergedIntoHead || mergedBr.WorktreePath != "" {
		t.Fatalf("expected feat/merged Current=false MergedIntoHead=true WorktreePath=\"\", got %+v", mergedBr)
	}

	unmergedBr, ok := localByName["feat/unmerged"]
	if !ok || unmergedBr.Current || unmergedBr.MergedIntoHead {
		t.Fatalf("expected feat/unmerged Current=false MergedIntoHead=false, got %+v", unmergedBr)
	}
	if !SamePath(unmergedBr.WorktreePath, wtPath) || unmergedBr.WorktreePath != CanonicalPath(wtPath) {
		t.Fatalf("expected feat/unmerged.WorktreePath=%q, got %q", CanonicalPath(wtPath), unmergedBr.WorktreePath)
	}

	if !remoteByName["origin/main"].MergedIntoHead {
		t.Fatalf("expected origin/main MergedIntoHead=true, got %+v", remoteByName["origin/main"])
	}
	if !remoteByName["origin/feat/merged"].MergedIntoHead {
		t.Fatalf("expected origin/feat/merged MergedIntoHead=true, got %+v", remoteByName["origin/feat/merged"])
	}
	if remoteByName["origin/feat/unmerged"].MergedIntoHead {
		t.Fatalf("expected origin/feat/unmerged MergedIntoHead=false, got %+v", remoteByName["origin/feat/unmerged"])
	}

	if len(worktrees) != 2 {
		t.Fatalf("expected 2 worktrees, got %+v", worktrees)
	}
	if !worktrees[0].Main || worktrees[0].CanonicalPath != CanonicalPath(workDir) {
		t.Fatalf("expected first worktree to be Main with canonical path %q, got %+v", CanonicalPath(workDir), worktrees[0])
	}
	if worktrees[1].Main || worktrees[1].CanonicalPath != CanonicalPath(wtPath) {
		t.Fatalf("expected second worktree non-Main with canonical path %q, got %+v", CanonicalPath(wtPath), worktrees[1])
	}
}

func TestPrefixNodeRollup(t *testing.T) {
	branches := []BranchInfo{
		{Name: "main", Current: true, Ahead: 1, Behind: 0, MergedIntoHead: true, CommitUnix: 500},
		{Name: "feat/api/auth", Ahead: 2, Behind: 1, MergedIntoHead: false, CommitUnix: 400},
		{Name: "feat/api/docs", Ahead: 3, Behind: 0, MergedIntoHead: true, CommitUnix: 350},
		{Name: "feat/ui/theme", Ahead: 0, Behind: 4, MergedIntoHead: true, CommitUnix: 300},
		{Name: "chore/lint", Ahead: 1, Behind: 2, MergedIntoHead: true, CommitUnix: 200},
		// Current branch should NEVER mark its folder HasUnmerged even if MergedIntoHead were false.
		{Name: "fix/active", Current: true, Ahead: 4, Behind: 1, MergedIntoHead: false, CommitUnix: 600},
	}

	findDir := func(root *PrefixNode, fullPath string) *PrefixNode {
		var walk func(n *PrefixNode) *PrefixNode
		walk = func(n *PrefixNode) *PrefixNode {
			if n.FullPath == fullPath {
				return n
			}
			for _, d := range n.Dirs {
				if found := walk(d); found != nil {
					return found
				}
			}
			return nil
		}
		return walk(root)
	}

	for _, mode := range []BranchSortMode{BranchSortName, BranchSortRecent} {
		tree := BuildSortedPrefixTree(branches, mode)

		if tree.TotalAhead != 11 || tree.TotalBehind != 8 || !tree.HasUnmerged {
			t.Fatalf("mode=%s root rollup got (%d, %d, %v), want (11, 8, true)",
				mode, tree.TotalAhead, tree.TotalBehind, tree.HasUnmerged)
		}

		feat := findDir(tree, "feat")
		if feat == nil || feat.TotalAhead != 5 || feat.TotalBehind != 5 || !feat.HasUnmerged {
			t.Fatalf("mode=%s feat rollup got %+v, want TotalAhead=5 TotalBehind=5 HasUnmerged=true", mode, feat)
		}

		featAPI := findDir(tree, "feat/api")
		if featAPI == nil || featAPI.TotalAhead != 5 || featAPI.TotalBehind != 1 || !featAPI.HasUnmerged {
			t.Fatalf("mode=%s feat/api rollup got %+v, want TotalAhead=5 TotalBehind=1 HasUnmerged=true", mode, featAPI)
		}

		featUI := findDir(tree, "feat/ui")
		if featUI == nil || featUI.TotalAhead != 0 || featUI.TotalBehind != 4 || featUI.HasUnmerged {
			t.Fatalf("mode=%s feat/ui rollup got %+v, want TotalAhead=0 TotalBehind=4 HasUnmerged=false", mode, featUI)
		}

		chore := findDir(tree, "chore")
		if chore == nil || chore.TotalAhead != 1 || chore.TotalBehind != 2 || chore.HasUnmerged {
			t.Fatalf("mode=%s chore rollup got %+v, want TotalAhead=1 TotalBehind=2 HasUnmerged=false", mode, chore)
		}

		fix := findDir(tree, "fix")
		if fix == nil || fix.TotalAhead != 4 || fix.TotalBehind != 1 || fix.HasUnmerged || !fix.HasCurrent {
			t.Fatalf("mode=%s fix rollup got %+v, want TotalAhead=4 TotalBehind=1 HasUnmerged=false HasCurrent=true", mode, fix)
		}
	}
}

func TestWorktreeLockUnlockMovePruneAndRemoveWithBranch(t *testing.T) {
	ctx := context.Background()
	repo, dir := initTestRepo(t)
	writeTestFile(t, dir, "main.txt", "base\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "init", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	parent := t.TempDir()
	wtPath, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: filepath.Join(parent, "wt-ops"),
		Branch:  "feat/wt-ops",
		Base:    "main",
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions: %v", err)
	}

	findWT := func(branch string) *WorktreeInfo {
		for _, wt := range repo.Worktrees(ctx) {
			if wt.Branch == branch {
				cp := wt
				return &cp
			}
		}
		return nil
	}

	// 1. Lock with reason -> verify Locked & LockReason.
	const reason = "pinned for release verification"
	if err := repo.LockWorktree(ctx, wtPath, reason); err != nil {
		t.Fatalf("LockWorktree with reason: %v", err)
	}
	if wt := findWT("feat/wt-ops"); wt == nil || !wt.Locked || wt.LockReason != reason {
		t.Fatalf("expected Locked=true LockReason=%q, got %+v", reason, wt)
	}

	// 2. Unlock -> verify Locked=false & LockReason="".
	if err := repo.UnlockWorktree(ctx, wtPath); err != nil {
		t.Fatalf("UnlockWorktree: %v", err)
	}
	if wt := findWT("feat/wt-ops"); wt == nil || wt.Locked || wt.LockReason != "" {
		t.Fatalf("expected unlocked worktree, got %+v", wt)
	}

	// Lock without reason -> verify Locked=true LockReason="", then unlock.
	if err := repo.LockWorktree(ctx, wtPath, ""); err != nil {
		t.Fatalf("LockWorktree without reason: %v", err)
	}
	if wt := findWT("feat/wt-ops"); wt == nil || !wt.Locked || wt.LockReason != "" {
		t.Fatalf("expected Locked=true LockReason=\"\", got %+v", wt)
	}
	if err := repo.UnlockWorktree(ctx, wtPath); err != nil {
		t.Fatalf("UnlockWorktree: %v", err)
	}

	// 3. MoveWorktree -> verify new canonical path in Worktrees(ctx).
	dstPath := filepath.Join(parent, "wt-ops-moved")
	movedPath, err := repo.MoveWorktree(ctx, wtPath, dstPath)
	if err != nil {
		t.Fatalf("MoveWorktree: %v", err)
	}
	if movedPath != CanonicalPath(dstPath) {
		t.Fatalf("MoveWorktree returned %q, want %q", movedPath, CanonicalPath(dstPath))
	}
	if wt := findWT("feat/wt-ops"); wt == nil || !SamePath(wt.CanonicalPath, movedPath) {
		t.Fatalf("expected moved worktree at %q in Worktrees(), got %+v", movedPath, wt)
	}

	// 4. Prunable detection when linked worktree directory is deleted manually, then PruneWorktrees cleans it up.
	staleWTPath, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: filepath.Join(parent, "wt-stale"),
		Branch:  "feat/wt-stale",
		Base:    "main",
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions stale: %v", err)
	}
	if err := os.RemoveAll(staleWTPath); err != nil {
		t.Fatalf("RemoveAll stale worktree: %v", err)
	}
	staleWT := findWT("feat/wt-stale")
	if staleWT == nil || !staleWT.Prunable || staleWT.PruneReason == "" {
		t.Fatalf("expected Prunable=true with non-empty PruneReason, got %+v", staleWT)
	}
	// Prunable worktree must NOT be attached to local branch's WorktreePath.
	localBeforePrune, _, _, _ := repo.Branches(ctx)
	for _, b := range localBeforePrune {
		if b.Name == "feat/wt-stale" && b.WorktreePath != "" {
			t.Fatalf("prunable worktree must not populate BranchInfo.WorktreePath, got %q", b.WorktreePath)
		}
	}
	if err := repo.PruneWorktrees(ctx); err != nil {
		t.Fatalf("PruneWorktrees: %v", err)
	}
	if wt := findWT("feat/wt-stale"); wt != nil {
		t.Fatalf("expected stale worktree pruned, still found %+v", wt)
	}

	// 5. RemoveWorktreeAndBranch: create an unmerged commit + dirty file in movedPath, then force-remove & force-delete branch.
	movedRepo := NewRepo(movedPath)
	writeTestFile(t, movedPath, "unmerged.txt", "work\n")
	if err := movedRepo.StageAll(ctx); err != nil {
		t.Fatalf("movedRepo StageAll: %v", err)
	}
	if err := movedRepo.Commit(ctx, "unmerged wt commit", false); err != nil {
		t.Fatalf("movedRepo Commit: %v", err)
	}
	writeTestFile(t, movedPath, "dirty.tmp", "dirty\n")

	if err := repo.RemoveWorktreeAndBranch(ctx, movedPath, "feat/wt-ops", true, true, true); err != nil {
		t.Fatalf("RemoveWorktreeAndBranch (force): %v", err)
	}
	if wt := findWT("feat/wt-ops"); wt != nil {
		t.Fatalf("expected feat/wt-ops worktree removed, still got %+v", wt)
	}
	if repo.refExists(ctx, "refs/heads/feat/wt-ops") {
		t.Fatalf("expected branch feat/wt-ops deleted")
	}

	// 5b. RemoveWorktreeAndBranch with deleteBranch=false preserves the branch; with deleteBranch=true & forceBranch=false deletes merged branch.
	keepWT, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath: filepath.Join(parent, "wt-keep"),
		Branch:  "feat/keep-branch",
		Base:    "main",
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions keep: %v", err)
	}
	if err := repo.RemoveWorktreeAndBranch(ctx, keepWT, "feat/keep-branch", false, false, false); err != nil {
		t.Fatalf("RemoveWorktreeAndBranch (keep branch): %v", err)
	}
	if !repo.refExists(ctx, "refs/heads/feat/keep-branch") {
		t.Fatalf("expected feat/keep-branch to be preserved when deleteBranch=false")
	}
	mergedWT, err := repo.CreateWorktreeWithOptions(ctx, CreateWorktreeOptions{
		DirPath:        filepath.Join(parent, "wt-del-merged"),
		Branch:         "feat/keep-branch",
		ExistingBranch: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWithOptions re-checkout: %v", err)
	}
	if err := repo.RemoveWorktreeAndBranch(ctx, mergedWT, "feat/keep-branch", false, true, false); err != nil {
		t.Fatalf("RemoveWorktreeAndBranch (delete merged branch): %v", err)
	}
	if repo.refExists(ctx, "refs/heads/feat/keep-branch") {
		t.Fatalf("expected merged branch feat/keep-branch deleted")
	}
}

func TestUpstreamSetAndUnset(t *testing.T) {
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
	writeTestFile(t, dir, "a.txt", "v1\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.CommitAndPush(ctx, "init", false); err != nil {
		t.Fatalf("CommitAndPush: %v", err)
	}

	// Create branch feat/up and push without -u so it has a remote ref but no upstream configured.
	if err := repo.CreateBranch(ctx, "feat/up", "main", false); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if _, err := repo.run(ctx, "push", "origin", "feat/up"); err != nil {
		t.Fatalf("push feat/up: %v", err)
	}

	if err := repo.SetUpstream(ctx, "feat/up", ""); err == nil {
		t.Fatalf("expected error on empty upstream")
	}

	// SetUpstream on non-current branch.
	if err := repo.SetUpstream(ctx, "feat/up", "origin/feat/up"); err != nil {
		t.Fatalf("SetUpstream feat/up: %v", err)
	}
	findUpstream := func(name string) string {
		local, _, _, _ := repo.Branches(ctx)
		for _, b := range local {
			if b.Name == name {
				return b.Upstream
			}
		}
		return ""
	}
	if got := findUpstream("feat/up"); got != "origin/feat/up" {
		t.Fatalf("expected feat/up upstream origin/feat/up, got %q", got)
	}

	// UnsetUpstream on non-current branch.
	if err := repo.UnsetUpstream(ctx, "feat/up"); err != nil {
		t.Fatalf("UnsetUpstream feat/up: %v", err)
	}
	if got := findUpstream("feat/up"); got != "" {
		t.Fatalf("expected feat/up upstream empty after unset, got %q", got)
	}

	// UnsetUpstream & SetUpstream on current branch (empty branch arg).
	if err := repo.UnsetUpstream(ctx, ""); err != nil {
		t.Fatalf("UnsetUpstream current: %v", err)
	}
	if st := repo.Status(ctx); st.Upstream != "" {
		t.Fatalf("expected current upstream empty after unset, got %q", st.Upstream)
	}
	if err := repo.SetUpstream(ctx, "", "origin/main"); err != nil {
		t.Fatalf("SetUpstream current: %v", err)
	}
	if st := repo.Status(ctx); st.Upstream != "origin/main" {
		t.Fatalf("expected current upstream origin/main after set, got %q", st.Upstream)
	}
}

func TestStashOptionsAndCreateBranch(t *testing.T) {
	ctx := context.Background()
	repo, dir := initTestRepo(t)

	writeTestFile(t, dir, "tracked.txt", "base\n")
	if err := repo.StageAll(ctx); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := repo.Commit(ctx, "base commit", false); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// 1. Named stash with IncludeUntracked (-u).
	writeTestFile(t, dir, "tracked.txt", "mod1\n")
	writeTestFile(t, dir, "untracked.txt", "brand new\n")
	if err := repo.StashSaveWithOptions(ctx, StashSaveOptions{
		Message:          "wip-untracked",
		IncludeUntracked: true,
	}); err != nil {
		t.Fatalf("StashSaveWithOptions (-u): %v", err)
	}
	if got := readTestFile(t, dir, "tracked.txt"); got != "base\n" {
		t.Fatalf("expected tracked.txt restored after stash, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "untracked.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked.txt stashed away")
	}
	stashes := repo.StashList(ctx)
	if len(stashes) != 1 || !strings.Contains(stashes[0].Message, "wip-untracked") {
		t.Fatalf("expected stash message containing wip-untracked, got %+v", stashes)
	}
	if err := repo.StashDrop(ctx, "stash@{0}"); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}

	// 2. KeepIndex (--keep-index): staged file remains staged, unstaged edit is stashed.
	writeTestFile(t, dir, "staged.txt", "staged content\n")
	if err := repo.Stage(ctx, "staged.txt"); err != nil {
		t.Fatalf("Stage staged.txt: %v", err)
	}
	writeTestFile(t, dir, "tracked.txt", "unstaged edit\n")
	if err := repo.StashSaveWithOptions(ctx, StashSaveOptions{
		Message:   "wip-keep-index",
		KeepIndex: true,
	}); err != nil {
		t.Fatalf("StashSaveWithOptions (--keep-index): %v", err)
	}
	st := repo.Status(ctx)
	if len(st.Staged) != 1 || st.Staged[0].RelPath != "staged.txt" {
		t.Fatalf("expected staged.txt kept in index, got Staged=%+v", st.Staged)
	}
	if got := readTestFile(t, dir, "tracked.txt"); got != "base\n" {
		t.Fatalf("expected unstaged tracked.txt edit stashed, got %q", got)
	}
	// Reset working tree/index & drop keep-index stash cleanly.
	if err := repo.Reset(ctx, "HEAD", "hard"); err != nil {
		t.Fatalf("Reset hard: %v", err)
	}
	if err := repo.StashDrop(ctx, "stash@{0}"); err != nil {
		t.Fatalf("StashDrop keep-index: %v", err)
	}

	// 3. StagedOnly (--staged): only staged changes are stashed; unstaged working-tree edits remain intact.
	writeTestFile(t, dir, "staged_only.txt", "only staged\n")
	if err := repo.Stage(ctx, "staged_only.txt"); err != nil {
		t.Fatalf("Stage staged_only.txt: %v", err)
	}
	writeTestFile(t, dir, "tracked.txt", "keep unstaged\n")
	if err := repo.StashSaveWithOptions(ctx, StashSaveOptions{
		Message:          "wip-staged-only",
		StagedOnly:       true,
		IncludeUntracked: true, // ignored when StagedOnly is true
		KeepIndex:        true, // ignored when StagedOnly is true
	}); err != nil {
		t.Fatalf("StashSaveWithOptions (--staged): %v", err)
	}
	stAfterStaged := repo.Status(ctx)
	if len(stAfterStaged.Staged) != 0 {
		t.Fatalf("expected index clean after --staged stash, got Staged=%+v", stAfterStaged.Staged)
	}
	if got := readTestFile(t, dir, "tracked.txt"); got != "keep unstaged\n" {
		t.Fatalf("expected unstaged edit preserved after --staged stash, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "staged_only.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected staged_only.txt stashed away")
	}
	stashes = repo.StashList(ctx)
	if len(stashes) != 1 || !strings.Contains(stashes[0].Message, "wip-staged-only") {
		t.Fatalf("expected wip-staged-only in StashList, got %+v", stashes)
	}

	// 4. StashCreateBranch: empty name fails; valid name creates branch, applies stash, drops stash.
	if err := repo.StashCreateBranch(ctx, "  ", ""); err == nil {
		t.Fatalf("expected error on empty branchName")
	}
	if err := repo.Discard(ctx, "tracked.txt"); err != nil {
		t.Fatalf("Discard tracked.txt: %v", err)
	}
	if err := repo.StashCreateBranch(ctx, "feat/from-stash", ""); err != nil {
		t.Fatalf("StashCreateBranch: %v", err)
	}
	if stBranch := repo.Status(ctx); stBranch.Branch != "feat/from-stash" {
		t.Fatalf("expected active branch feat/from-stash, got %q", stBranch.Branch)
	}
	if got := readTestFile(t, dir, "staged_only.txt"); got != "only staged\n" {
		t.Fatalf("expected staged_only.txt restored on new stash branch, got %q", got)
	}
	if len(repo.StashList(ctx)) != 0 {
		t.Fatalf("expected stash dropped after StashCreateBranch, got %+v", repo.StashList(ctx))
	}
}
