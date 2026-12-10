package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

func TestSplitRemoteBranchAndParseUpstreamTrack(t *testing.T) {
	remote, branch, ok := SplitRemoteBranch("origin/YAAS-6205/employees_expand")
	if !ok || remote != "origin" || branch != "YAAS-6205/employees_expand" {
		t.Fatalf("SplitRemoteBranch got (%q, %q, %v)", remote, branch, ok)
	}
	if _, _, ok := SplitRemoteBranch("main"); ok {
		t.Fatalf("expected plain branch name to fail SplitRemoteBranch")
	}

	ahead, behind, gone := parseUpstreamTrack("ahead 3, behind 2")
	if ahead != 3 || behind != 2 || gone {
		t.Fatalf("parseUpstreamTrack(ahead 3, behind 2) = (%d, %d, %v)", ahead, behind, gone)
	}
	ahead, behind, gone = parseUpstreamTrack("gone")
	if ahead != 0 || behind != 0 || !gone {
		t.Fatalf("parseUpstreamTrack(gone) = (%d, %d, %v)", ahead, behind, gone)
	}
}

func TestRemoteCheckoutUpdatePushDeleteAndCompareRefs(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "origin.git")
	seedDir := filepath.Join(tmp, "seed")
	workDir := filepath.Join(tmp, "work")

	runGitCmd(t, tmp, "init", "--bare", bareDir)
	runGitCmd(t, tmp, "clone", bareDir, seedDir)
	runGitCmd(t, seedDir, "config", "user.name", "Tester")
	runGitCmd(t, seedDir, "config", "user.email", "test@example.com")
	runGitCmd(t, seedDir, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(seedDir, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, seedDir, "add", "app.txt")
	runGitCmd(t, seedDir, "commit", "-m", "initial")
	runGitCmd(t, seedDir, "push", "-u", "origin", "main")

	// Create a remote-only branch with a slash prefix on origin.
	runGitCmd(t, seedDir, "checkout", "-b", "feat/remote-item")
	if err := os.WriteFile(filepath.Join(seedDir, "feature.txt"), []byte("hello remote\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, seedDir, "add", "feature.txt")
	runGitCmd(t, seedDir, "commit", "-m", "add feature")
	runGitCmd(t, seedDir, "push", "-u", "origin", "feat/remote-item")

	// Clone working repo on main.
	runGitCmd(t, tmp, "clone", "-b", "main", bareDir, workDir)
	runGitCmd(t, workDir, "config", "user.name", "Tester")
	runGitCmd(t, workDir, "config", "user.email", "test@example.com")
	repo := NewRepo(workDir)

	// 1. CompareRefsDiff between main and origin/feat/remote-item finds feature.txt.
	diffs, err := repo.CompareRefsDiff(ctx, "main", "origin/feat/remote-item", false)
	if err != nil {
		t.Fatalf("CompareRefsDiff failed: %v", err)
	}
	if len(diffs) != 1 || diffs[0].RelPath != "feature.txt" {
		t.Fatalf("expected 1 diff for feature.txt, got %+v", diffs)
	}

	// 2. CheckoutRemote creates tracking local branch feat/remote-item.
	if err := repo.CheckoutRemote(ctx, "origin/feat/remote-item"); err != nil {
		t.Fatalf("CheckoutRemote failed: %v", err)
	}
	if st := repo.Status(ctx); st.Branch != "feat/remote-item" {
		t.Fatalf("expected branch feat/remote-item, got %q", st.Branch)
	}

	// Switch back to main, then CheckoutRemote again reuses existing local branch cleanly.
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main failed: %v", err)
	}
	if err := repo.CheckoutRemote(ctx, "origin/feat/remote-item"); err != nil {
		t.Fatalf("second CheckoutRemote failed: %v", err)
	}

	// 3. Push a new commit to main from seedDir, then UpdateBranch("main") while sitting on feat/remote-item.
	runGitCmd(t, seedDir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(seedDir, "app.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, seedDir, "add", "app.txt")
	runGitCmd(t, seedDir, "commit", "-m", "v2 on main")
	runGitCmd(t, seedDir, "push", "origin", "main")

	if err := repo.UpdateBranch(ctx, "main"); err != nil {
		t.Fatalf("UpdateBranch(main) while on another branch failed: %v", err)
	}
	// Verify we did NOT switch away from feat/remote-item and main now has v2.
	if st := repo.Status(ctx); st.Branch != "feat/remote-item" {
		t.Fatalf("UpdateBranch switched HEAD unexpectedly to %q", st.Branch)
	}
	if out := runGitCmd(t, workDir, "show", "main:app.txt"); out != "v2\n" {
		t.Fatalf("expected main:app.txt to be v2, got %q", out)
	}

	// 4. CheckoutAndRebaseOnto: switch to main, create local branch, rebase feat/remote-item onto main.
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main failed: %v", err)
	}
	if err := repo.CheckoutAndRebaseOnto(ctx, "feat/remote-item", "main"); err != nil {
		t.Fatalf("CheckoutAndRebaseOnto failed: %v", err)
	}
	if st := repo.Status(ctx); st.Branch != "feat/remote-item" {
		t.Fatalf("expected branch feat/remote-item after CheckoutAndRebaseOnto, got %q", st.Branch)
	}

	// 5. PushBranch & DeleteRemoteBranch on a scratch branch.
	if err := repo.CreateBranch(ctx, "feat/temp-push", "main", false); err != nil {
		t.Fatalf("CreateBranch failed: %v", err)
	}
	if err := repo.PushBranch(ctx, "feat/temp-push"); err != nil {
		t.Fatalf("PushBranch failed: %v", err)
	}
	if err := repo.DeleteRemoteBranch(ctx, "origin/feat/temp-push"); err != nil {
		t.Fatalf("DeleteRemoteBranch failed: %v", err)
	}
	if err := repo.Fetch(ctx); err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	localBranches, _, _, _ := repo.Branches(ctx)
	foundCurrent := false
	for _, b := range localBranches {
		if b.Name == "feat/remote-item" && b.Current && b.Upstream == "origin/feat/remote-item" {
			foundCurrent = true
		}
	}
	if !foundCurrent {
		t.Fatalf("expected current branch feat/remote-item with upstream in Branches(): %+v", localBranches)
	}
}
