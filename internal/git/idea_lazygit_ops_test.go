package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gode/internal/config"
)

func initTestRepoPair(t *testing.T) (ctx context.Context, bareDir string, repoA, repoB *Repo) {
	t.Helper()
	ctx = context.Background()
	bareDir = t.TempDir()
	dirA := t.TempDir()
	dirB := t.TempDir()

	bare := NewRepo(bareDir)
	if _, err := bare.run(ctx, "init", "--bare", "-b", "main"); err != nil {
		t.Fatalf("init bare: %v", err)
	}

	setup := func(dir, name, email string) *Repo {
		r := NewRepo(dir)
		for _, args := range [][]string{
			{"init", "-b", "main"},
			{"config", "user.name", name},
			{"config", "user.email", email},
			{"remote", "add", "origin", bareDir},
		} {
			if _, err := r.run(ctx, args...); err != nil {
				t.Fatalf("git %v: %v", args, err)
			}
		}
		return r
	}

	repoA = setup(dirA, "Alice", "alice@example.com")
	writeFileInRepo(t, repoA, "README.md", "v1\n")
	mustGit(t, repoA, "add", "README.md")
	mustGit(t, repoA, "commit", "-m", "initial commit")
	mustGit(t, repoA, "push", "-u", "origin", "main")

	// Clone repoB from bare so it gets origin/HEAD and tracking main automatically.
	if _, err := NewRepo(t.TempDir()).run(ctx, "clone", bareDir, dirB); err != nil {
		t.Fatalf("clone repoB: %v", err)
	}
	repoB = NewRepo(dirB)
	mustGit(t, repoB, "config", "user.name", "Bob")
	mustGit(t, repoB, "config", "user.email", "bob@example.com")
	return ctx, bareDir, repoA, repoB
}

func mustGit(t *testing.T, r *Repo, args ...string) string {
	t.Helper()
	out, err := r.run(context.Background(), args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, r.Root(), err)
	}
	return strings.TrimSpace(out)
}

func writeFileInRepo(t *testing.T, r *Repo, rel, content string) {
	t.Helper()
	p := filepath.Join(r.Root(), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func readFileInRepo(t *testing.T, r *Repo, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.Root(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func TestSettingsEffectiveGitPullStrategy(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "ask"},
		{"   ", "ask"},
		{"ask", "ask"},
		{"ASK", "ask"},
		{"merge", "merge"},
		{"  MeRgE ", "merge"},
		{"rebase", "rebase"},
		{"REBASE", "rebase"},
		{"ff-only", "ff-only"},
		{" FF-ONLY ", "ff-only"},
		{"unknown-mode", "ask"},
	}
	for _, tc := range cases {
		s := config.Settings{GitPullStrategy: tc.in}
		if got := s.EffectiveGitPullStrategy(); got != tc.want {
			t.Errorf("EffectiveGitPullStrategy(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Verify round-trip Load/Save persistence and normalization.
	path := filepath.Join(t.TempDir(), "settings.json")
	cfg := config.Default()
	cfg.GitPullStrategy = "rebase"
	if err := config.Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded := config.Load(path)
	if loaded.EffectiveGitPullStrategy() != "rebase" || loaded.GitPullStrategy != "rebase" {
		t.Fatalf("expected persisted rebase strategy, got %q", loaded.GitPullStrategy)
	}

	// Verify unknown value in JSON normalizes to "ask".
	if err := os.WriteFile(path, []byte(`{"git_pull_strategy":"FAST"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded2 := config.Load(path)
	if loaded2.EffectiveGitPullStrategy() != "ask" {
		t.Fatalf("expected unknown strategy to normalize to ask, got %q", loaded2.EffectiveGitPullStrategy())
	}
}

func TestPullStrategyAndDivergentDetection(t *testing.T) {
	// Unit test IsDivergentPullError patterns (case-insensitive).
	if IsDivergentPullError(nil) {
		t.Fatalf("nil error should not be divergent")
	}
	for _, msg := range []string{
		"hint: Need to specify how to reconcile divergent branches.",
		"fatal: Diverging branches can't be fast-forwarded",
		"fatal: Not possible to fast-forward, aborting.",
		"fatal: Cannot fast-forward to multiple branches",
		"! [rejected] main -> main (non-fast-forward)",
	} {
		if !IsDivergentPullError(errors.New(msg)) {
			t.Errorf("expected IsDivergentPullError=true for %q", msg)
		}
	}
	if IsDivergentPullError(errors.New("permission denied (publickey)")) {
		t.Errorf("unrelated auth error should not be classified as divergent")
	}

	// 1. FF-Only succeeds on linear history.
	t.Run("ff-only linear succeeds", func(t *testing.T) {
		ctx, _, repoA, repoB := initTestRepoPair(t)
		writeFileInRepo(t, repoA, "linear.txt", "from A\n")
		mustGit(t, repoA, "add", "linear.txt")
		mustGit(t, repoA, "commit", "-m", "A: linear")
		mustGit(t, repoA, "push")

		if err := repoB.PullWithStrategy(ctx, PullStrategyFFOnly); err != nil {
			t.Fatalf("PullWithStrategy(ff-only) on linear failed: %v", err)
		}
		if got := readFileInRepo(t, repoB, "linear.txt"); got != "from A\n" {
			t.Fatalf("unexpected linear.txt: %q", got)
		}
	})

	// 2. Diverged: FF-Only fails with IsDivergentPullError; Merge creates 2-parent merge commit.
	t.Run("diverged ff-only fails then merge succeeds", func(t *testing.T) {
		ctx, _, repoA, repoB := initTestRepoPair(t)
		writeFileInRepo(t, repoA, "a.txt", "A change\n")
		mustGit(t, repoA, "add", "a.txt")
		mustGit(t, repoA, "commit", "-m", "A commit")
		mustGit(t, repoA, "push")

		writeFileInRepo(t, repoB, "b.txt", "B change\n")
		mustGit(t, repoB, "add", "b.txt")
		mustGit(t, repoB, "commit", "-m", "B commit")

		err := repoB.PullWithStrategy(ctx, PullStrategyFFOnly)
		if err == nil {
			t.Fatalf("expected PullWithStrategy(ff-only) to fail on diverged history")
		}
		if !IsDivergentPullError(err) {
			t.Fatalf("expected IsDivergentPullError(err)=true, got err=%v", err)
		}

		if err := repoB.PullWithStrategy(ctx, PullStrategyMerge); err != nil {
			t.Fatalf("PullWithStrategy(merge) failed: %v", err)
		}
		parents := strings.Fields(mustGit(t, repoB, "rev-list", "--parents", "-n", "1", "HEAD"))
		// rev-list --parents prints: <commit> <parent1> <parent2>
		if len(parents) != 3 {
			t.Fatalf("expected 2-parent merge commit, got %v", parents)
		}
	})

	// 3. Diverged: Rebase with autostash replays cleanly even with dirty unstaged edits.
	t.Run("diverged rebase with autostash succeeds", func(t *testing.T) {
		ctx, _, repoA, repoB := initTestRepoPair(t)
		writeFileInRepo(t, repoA, "a.txt", "A change\n")
		mustGit(t, repoA, "add", "a.txt")
		mustGit(t, repoA, "commit", "-m", "A commit")
		mustGit(t, repoA, "push")

		writeFileInRepo(t, repoB, "b.txt", "B change\n")
		mustGit(t, repoB, "add", "b.txt")
		mustGit(t, repoB, "commit", "-m", "B commit")

		// Dirty unstaged edit on tracked README.md to verify --autostash works.
		writeFileInRepo(t, repoB, "README.md", "v1\ndirty wip\n")

		if err := repoB.PullWithStrategy(ctx, PullStrategyRebase); err != nil {
			t.Fatalf("PullWithStrategy(rebase) failed: %v", err)
		}
		parents := strings.Fields(mustGit(t, repoB, "rev-list", "--parents", "-n", "1", "HEAD"))
		if len(parents) != 2 {
			t.Fatalf("expected linear single-parent rebased HEAD, got %v", parents)
		}
		if got := readFileInRepo(t, repoB, "README.md"); got != "v1\ndirty wip\n" {
			t.Fatalf("expected autostash to restore dirty README.md, got %q", got)
		}
	})

	// 4. UpdateBranchWithStrategy updates non-current branch in place and active branch via strategy.
	t.Run("UpdateBranchWithStrategy active and non-active", func(t *testing.T) {
		ctx, _, repoA, repoB := initTestRepoPair(t)
		mustGit(t, repoB, "checkout", "-b", "side")

		writeFileInRepo(t, repoA, "upstream.txt", "new\n")
		mustGit(t, repoA, "add", "upstream.txt")
		mustGit(t, repoA, "commit", "-m", "A upstream update")
		mustGit(t, repoA, "push")
		aHead := mustGit(t, repoA, "rev-parse", "HEAD")

		// Update non-active branch 'main' while HEAD is on 'side'.
		if err := repoB.UpdateBranchWithStrategy(ctx, "main", PullStrategyFFOnly); err != nil {
			t.Fatalf("UpdateBranchWithStrategy(main) failed: %v", err)
		}
		if got := mustGit(t, repoB, "rev-parse", "main"); got != aHead {
			t.Fatalf("expected main=%s, got %s", aHead, got)
		}

		// Switch back to main, create another commit on A, update active branch with rebase strategy.
		mustGit(t, repoB, "checkout", "main")
		writeFileInRepo(t, repoA, "upstream2.txt", "new2\n")
		mustGit(t, repoA, "add", "upstream2.txt")
		mustGit(t, repoA, "commit", "-m", "A upstream update 2")
		mustGit(t, repoA, "push")

		if err := repoB.UpdateBranchWithStrategy(ctx, "main", PullStrategyRebase); err != nil {
			t.Fatalf("UpdateBranchWithStrategy active failed: %v", err)
		}
		if got := readFileInRepo(t, repoB, "upstream2.txt"); got != "new2\n" {
			t.Fatalf("expected upstream2.txt after active update, got %q", got)
		}
	})
}

func TestNonInteractiveContinueSkipAbortHelpers(t *testing.T) {
	ctx := context.Background()

	// MergeContinue
	t.Run("MergeContinue", func(t *testing.T) {
		r := NewRepo(t.TempDir())
		mustGit(t, r, "init", "-b", "main")
		mustGit(t, r, "config", "user.name", "Test")
		mustGit(t, r, "config", "user.email", "test@example.com")
		writeFileInRepo(t, r, "f.txt", "base\n")
		mustGit(t, r, "add", "f.txt")
		mustGit(t, r, "commit", "-m", "base")
		mustGit(t, r, "checkout", "-b", "feat")
		writeFileInRepo(t, r, "f.txt", "feat\n")
		mustGit(t, r, "commit", "-am", "feat edit")
		mustGit(t, r, "checkout", "main")
		writeFileInRepo(t, r, "f.txt", "main\n")
		mustGit(t, r, "commit", "-am", "main edit")

		if err := r.Merge(ctx, "feat"); err == nil {
			t.Fatalf("expected merge conflict")
		}
		if !r.RepoState(ctx).Merging {
			t.Fatalf("expected RepoState.Merging=true")
		}
		writeFileInRepo(t, r, "f.txt", "resolved\n")
		mustGit(t, r, "add", "f.txt")
		if err := r.MergeContinue(ctx); err != nil {
			t.Fatalf("MergeContinue: %v", err)
		}
		if r.RepoState(ctx).InProgress() {
			t.Fatalf("expected no op in progress after MergeContinue")
		}
	})

	// RebaseSkip
	t.Run("RebaseSkip", func(t *testing.T) {
		r := NewRepo(t.TempDir())
		mustGit(t, r, "init", "-b", "main")
		mustGit(t, r, "config", "user.name", "Test")
		mustGit(t, r, "config", "user.email", "test@example.com")
		writeFileInRepo(t, r, "f.txt", "base\n")
		mustGit(t, r, "add", "f.txt")
		mustGit(t, r, "commit", "-m", "base")
		mustGit(t, r, "checkout", "-b", "feat")
		writeFileInRepo(t, r, "f.txt", "feat conflict\n")
		mustGit(t, r, "commit", "-am", "feat conflict commit")
		mustGit(t, r, "checkout", "main")
		writeFileInRepo(t, r, "f.txt", "main conflict\n")
		mustGit(t, r, "commit", "-am", "main conflict commit")
		mustGit(t, r, "checkout", "feat")

		if err := r.Rebase(ctx, "main"); err == nil {
			t.Fatalf("expected rebase conflict")
		}
		if !r.RepoState(ctx).Rebasing {
			t.Fatalf("expected RepoState.Rebasing=true")
		}
		if err := r.RebaseSkip(ctx); err != nil {
			t.Fatalf("RebaseSkip: %v", err)
		}
		if r.RepoState(ctx).InProgress() {
			t.Fatalf("expected rebase finished after RebaseSkip")
		}
	})

	// CherryPickContinue
	t.Run("CherryPickContinue", func(t *testing.T) {
		r := NewRepo(t.TempDir())
		mustGit(t, r, "init", "-b", "main")
		mustGit(t, r, "config", "user.name", "Test")
		mustGit(t, r, "config", "user.email", "test@example.com")
		writeFileInRepo(t, r, "f.txt", "base\n")
		mustGit(t, r, "add", "f.txt")
		mustGit(t, r, "commit", "-m", "base")
		mustGit(t, r, "checkout", "-b", "feat")
		writeFileInRepo(t, r, "f.txt", "feat\n")
		mustGit(t, r, "commit", "-am", "feat change")
		featSHA := mustGit(t, r, "rev-parse", "HEAD")
		mustGit(t, r, "checkout", "main")
		writeFileInRepo(t, r, "f.txt", "main\n")
		mustGit(t, r, "commit", "-am", "main change")

		if err := r.CherryPick(ctx, featSHA); err == nil {
			t.Fatalf("expected cherry-pick conflict")
		}
		if !r.RepoState(ctx).CherryPicking {
			t.Fatalf("expected CherryPicking=true")
		}
		writeFileInRepo(t, r, "f.txt", "merged\n")
		mustGit(t, r, "add", "f.txt")
		if err := r.CherryPickContinue(ctx); err != nil {
			t.Fatalf("CherryPickContinue: %v", err)
		}
		if r.RepoState(ctx).InProgress() {
			t.Fatalf("expected cherry-pick finished")
		}
	})

	// RevertAbort and RevertContinue
	t.Run("RevertAbort and RevertContinue", func(t *testing.T) {
		r := NewRepo(t.TempDir())
		mustGit(t, r, "init", "-b", "main")
		mustGit(t, r, "config", "user.name", "Test")
		mustGit(t, r, "config", "user.email", "test@example.com")
		writeFileInRepo(t, r, "f.txt", "line1\n")
		mustGit(t, r, "add", "f.txt")
		mustGit(t, r, "commit", "-m", "c1")
		writeFileInRepo(t, r, "f.txt", "line2\n")
		mustGit(t, r, "commit", "-am", "c2")
		c2 := mustGit(t, r, "rev-parse", "HEAD")
		writeFileInRepo(t, r, "f.txt", "line3\n")
		mustGit(t, r, "commit", "-am", "c3")

		if err := r.RevertCommit(ctx, c2); err == nil {
			t.Fatalf("expected revert conflict")
		}
		if !r.RepoState(ctx).Reverting {
			t.Fatalf("expected Reverting=true")
		}
		if err := r.RevertAbort(ctx); err != nil {
			t.Fatalf("RevertAbort: %v", err)
		}
		if r.RepoState(ctx).InProgress() {
			t.Fatalf("expected no op after RevertAbort")
		}

		// Trigger conflict again and resolve with RevertContinue.
		if err := r.RevertCommit(ctx, c2); err == nil {
			t.Fatalf("expected revert conflict on retry")
		}
		writeFileInRepo(t, r, "f.txt", "line1+line3\n")
		mustGit(t, r, "add", "f.txt")
		if err := r.RevertContinue(ctx); err != nil {
			t.Fatalf("RevertContinue: %v", err)
		}
		if r.RepoState(ctx).InProgress() {
			t.Fatalf("expected revert finished after RevertContinue")
		}
	})
}

func TestPushPreviewPushSmartPushOptionsAndTags(t *testing.T) {
	ctx, bareDir, repoA, repoB := initTestRepoPair(t)

	if rem := repoA.DefaultRemote(ctx); rem != "origin" {
		t.Fatalf("DefaultRemote = %q, want origin", rem)
	}

	// 1. PushPreview with upstream (1 ahead, 1 behind).
	writeFileInRepo(t, repoB, "remote-only.txt", "from B\n")
	mustGit(t, repoB, "add", "remote-only.txt")
	mustGit(t, repoB, "commit", "-m", "B remote commit")
	mustGit(t, repoB, "push")

	mustGit(t, repoA, "fetch", "origin")
	writeFileInRepo(t, repoA, "local1.txt", "L1\n")
	mustGit(t, repoA, "add", "local1.txt")
	mustGit(t, repoA, "commit", "-m", "A local 1")
	writeFileInRepo(t, repoA, "local2.txt", "L2\n")
	mustGit(t, repoA, "add", "local2.txt")
	mustGit(t, repoA, "commit", "-m", "A local 2")

	preview, err := repoA.PushPreview(ctx, "")
	if err != nil {
		t.Fatalf("PushPreview(main): %v", err)
	}
	if preview.Branch != "main" || preview.Remote != "origin" || !preview.HasUpstream || preview.Upstream != "origin/main" || preview.Detached {
		t.Fatalf("unexpected preview header: %+v", preview)
	}
	if preview.Ahead != 2 || preview.Behind != 1 || len(preview.Commits) != 2 {
		t.Fatalf("expected Ahead=2 Behind=1 Commits=2, got Ahead=%d Behind=%d Commits=%d",
			preview.Ahead, preview.Behind, len(preview.Commits))
	}

	// 2. PushPreview without upstream on a new local branch + PushSmart auto -u.
	mustGit(t, repoA, "checkout", "-b", "feat/new-branch")
	writeFileInRepo(t, repoA, "feat.txt", "hello\n")
	mustGit(t, repoA, "add", "feat.txt")
	mustGit(t, repoA, "commit", "-m", "feat: initial")

	featPreview, err := repoA.PushPreview(ctx, "")
	if err != nil {
		t.Fatalf("PushPreview(feat): %v", err)
	}
	if featPreview.HasUpstream || featPreview.Branch != "feat/new-branch" || featPreview.Remote != "origin" {
		t.Fatalf("unexpected new-branch preview: %+v", featPreview)
	}
	if featPreview.Ahead != 3 || len(featPreview.Commits) != 3 {
		// 2 commits from local main + 1 commit on feat/new-branch are not on any remote yet!
		t.Fatalf("expected 3 unpushed commits on feat/new-branch, got Ahead=%d len=%d", featPreview.Ahead, len(featPreview.Commits))
	}

	if err := repoA.PushSmart(ctx); err != nil {
		t.Fatalf("PushSmart on new branch: %v", err)
	}
	// Upstream should now be configured and Ahead should be 0.
	afterSmart, err := repoA.PushPreview(ctx, "")
	if err != nil {
		t.Fatalf("PushPreview after PushSmart: %v", err)
	}
	if !afterSmart.HasUpstream || afterSmart.Upstream != "origin/feat/new-branch" || afterSmart.Ahead != 0 {
		t.Fatalf("expected upstream origin/feat/new-branch with Ahead=0, got %+v", afterSmart)
	}

	// 3. PushWithOptions with --force-with-lease + --tags.
	mustGit(t, repoA, "commit", "--amend", "-m", "feat: amended")
	mustGit(t, repoA, "tag", "v1.0.0")
	if err := repoA.PushWithOptions(ctx, PushOptions{
		Remote:         "origin",
		Branch:         "feat/new-branch",
		ForceWithLease: true,
		PushTags:       true,
	}); err != nil {
		t.Fatalf("PushWithOptions(--force-with-lease --tags): %v", err)
	}
	bare := NewRepo(bareDir)
	if tagsOut := mustGit(t, bare, "tag", "-l"); !strings.Contains(tagsOut, "v1.0.0") {
		t.Fatalf("expected tag v1.0.0 pushed to bare, got %q", tagsOut)
	}

	// 4. PushTag & DeleteRemoteTag.
	mustGit(t, repoA, "tag", "v2.0.0")
	if err := repoA.PushTag(ctx, "", "v2.0.0"); err != nil {
		t.Fatalf("PushTag: %v", err)
	}
	if tagsOut := mustGit(t, bare, "tag", "-l"); !strings.Contains(tagsOut, "v2.0.0") {
		t.Fatalf("expected v2.0.0 on remote, got %q", tagsOut)
	}
	if err := repoA.DeleteRemoteTag(ctx, "", "v2.0.0"); err != nil {
		t.Fatalf("DeleteRemoteTag: %v", err)
	}
	if tagsOut := mustGit(t, bare, "tag", "-l"); strings.Contains(tagsOut, "v2.0.0") {
		t.Fatalf("expected v2.0.0 deleted from remote, got %q", tagsOut)
	}

	// 5. Detached HEAD PushPreview & PushSmart.
	headSHA := mustGit(t, repoA, "rev-parse", "HEAD")
	mustGit(t, repoA, "checkout", "--detach", headSHA)
	detPreview, err := repoA.PushPreview(ctx, "")
	if err != nil {
		t.Fatalf("PushPreview detached: %v", err)
	}
	if !detPreview.Detached {
		t.Fatalf("expected Detached=true, got %+v", detPreview)
	}
	if err := repoA.PushSmart(ctx); err == nil {
		t.Fatalf("expected PushSmart on detached HEAD to fail cleanly")
	}
}

func TestAnnotateCommitsAndExtraRefs(t *testing.T) {
	ctx, _, repoA, repoB := initTestRepoPair(t)

	// repoB pushes an incoming commit to origin/main.
	writeFileInRepo(t, repoB, "inc.txt", "incoming\n")
	mustGit(t, repoB, "add", "inc.txt")
	mustGit(t, repoB, "commit", "-m", "incoming remote commit")
	mustGit(t, repoB, "push")
	incomingSHA := mustGit(t, repoB, "rev-parse", "HEAD")

	// repoA fetches so origin/main has incomingSHA, and creates an outgoing local commit on main.
	mustGit(t, repoA, "fetch", "origin")
	writeFileInRepo(t, repoA, "out.txt", "outgoing\n")
	mustGit(t, repoA, "add", "out.txt")
	mustGit(t, repoA, "commit", "-m", "outgoing local commit")
	outgoingSHA := mustGit(t, repoA, "rev-parse", "HEAD")

	// Create a separate local branch 'side' off initial commit (neither in HEAD nor upstream).
	initSHA := mustGit(t, repoA, "rev-parse", "HEAD~1")
	mustGit(t, repoA, "branch", "side", initSHA)
	mustGit(t, repoA, "checkout", "side")
	writeFileInRepo(t, repoA, "side.txt", "side\n")
	mustGit(t, repoA, "add", "side.txt")
	mustGit(t, repoA, "commit", "-m", "side branch commit")
	sideSHA := mustGit(t, repoA, "rev-parse", "HEAD")
	mustGit(t, repoA, "checkout", "main")

	// Query ALL refs and check InHead, Incoming, Outgoing annotations.
	all := repoA.LogFiltered(ctx, LogFilter{Limit: 20})
	bySHA := make(map[string]Commit, len(all))
	for _, c := range all {
		bySHA[c.FullSHA] = c
	}

	if c := bySHA[initSHA]; !c.InHead || c.Incoming || c.Outgoing {
		t.Errorf("init commit annotation mismatch: %+v", c)
	}
	if c := bySHA[outgoingSHA]; !c.InHead || c.Incoming || !c.Outgoing {
		t.Errorf("outgoing commit annotation mismatch: %+v", c)
	}
	if c := bySHA[incomingSHA]; c.InHead || !c.Incoming || c.Outgoing {
		t.Errorf("incoming commit annotation mismatch: %+v", c)
	}
	if c := bySHA[sideSHA]; c.InHead || c.Incoming || c.Outgoing {
		t.Errorf("side commit annotation mismatch: %+v", c)
	}

	// Fast path: Branch="main" without ExtraRefs -> only main's commits, all InHead=true.
	mainOnly := repoA.LogFiltered(ctx, LogFilter{Branch: "main", Limit: 20})
	if len(mainOnly) != 2 {
		t.Fatalf("expected 2 commits on main, got %d", len(mainOnly))
	}
	for _, c := range mainOnly {
		if !c.InHead {
			t.Errorf("expected InHead=true on main-only log for %s", c.Subject)
		}
		if c.FullSHA == outgoingSHA && !c.Outgoing {
			t.Errorf("expected Outgoing=true on main-only log for outgoing commit")
		}
	}

	// ExtraRefs: Branch="main" + ExtraRefs=["side"] -> includes sideSHA (InHead=false) and excludes incomingSHA!
	withExtra := repoA.LogFiltered(ctx, LogFilter{
		Branch:    "main",
		ExtraRefs: []string{"side"},
		Limit:     20,
	})
	extraMap := make(map[string]Commit, len(withExtra))
	for _, c := range withExtra {
		extraMap[c.FullSHA] = c
	}
	if _, ok := extraMap[incomingSHA]; ok {
		t.Errorf("did not expect incomingSHA in main+side filtered log")
	}
	sideC, ok := extraMap[sideSHA]
	if !ok {
		t.Fatalf("expected sideSHA in main+side filtered log")
	}
	if sideC.InHead {
		t.Errorf("expected sideSHA.InHead=false when combined via ExtraRefs")
	}
	if !extraMap[outgoingSHA].InHead || !extraMap[outgoingSHA].Outgoing {
		t.Errorf("expected outgoingSHA InHead=true Outgoing=true, got %+v", extraMap[outgoingSHA])
	}
}

func TestCompareBranchCommitsWithCherryPickEquivalence(t *testing.T) {
	ctx := context.Background()
	r := NewRepo(t.TempDir())
	mustGit(t, r, "init", "-b", "main")
	mustGit(t, r, "config", "user.name", "Dev")
	mustGit(t, r, "config", "user.email", "dev@example.com")

	writeFileInRepo(t, r, "base.txt", "base\n")
	mustGit(t, r, "add", "base.txt")
	mustGit(t, r, "commit", "-m", "base")

	// Feature branch with 2 commits: one unique, one that we'll cherry-pick into main.
	mustGit(t, r, "checkout", "-b", "feature")
	writeFileInRepo(t, r, "shared.txt", "cherry patch\n")
	mustGit(t, r, "add", "shared.txt")
	mustGit(t, r, "commit", "-m", "feat: shared patch")
	cherrySrcSHA := mustGit(t, r, "rev-parse", "HEAD")

	writeFileInRepo(t, r, "feat-only.txt", "only on feature\n")
	mustGit(t, r, "add", "feat-only.txt")
	mustGit(t, r, "commit", "-m", "feat: unique feature work")
	featUniqueSHA := mustGit(t, r, "rev-parse", "HEAD")

	// Main branch: 1 unique main commit first, then cherry-pick shared patch (so its parent
	// differs from cherrySrcSHA and Git assigns a distinct SHA with an identical patch-id).
	mustGit(t, r, "checkout", "main")
	writeFileInRepo(t, r, "main-only.txt", "only on main\n")
	mustGit(t, r, "add", "main-only.txt")
	mustGit(t, r, "commit", "-m", "main: unique main work")
	mainUniqueSHA := mustGit(t, r, "rev-parse", "HEAD")

	mustGit(t, r, "cherry-pick", cherrySrcSHA)
	cherryDstSHA := mustGit(t, r, "rev-parse", "HEAD")

	// 1. Compare "both" (baseRef="" defaults to HEAD = main, targetRef = feature).
	both, err := r.CompareBranchCommits(ctx, "", "feature", "both", 50)
	if err != nil {
		t.Fatalf("CompareBranchCommits(both): %v", err)
	}
	if both.BaseRef != "HEAD" || both.TargetRef != "feature" {
		t.Fatalf("unexpected refs: %+v", both)
	}
	if both.OutgoingCount != 2 || both.IncomingCount != 2 {
		t.Fatalf("expected OutgoingCount=2 IncomingCount=2, got %d / %d", both.OutgoingCount, both.IncomingCount)
	}
	if both.CherryPickedCount != 2 {
		t.Fatalf("expected CherryPickedCount=2 (both sides of cherry-pick marked '='), got %d", both.CherryPickedCount)
	}
	if len(both.Commits) != 4 {
		t.Fatalf("expected 4 commits in both compare, got %d", len(both.Commits))
	}

	bySHA := make(map[string]Commit, len(both.Commits))
	for _, c := range both.Commits {
		bySHA[c.FullSHA] = c
	}
	if c := bySHA[mainUniqueSHA]; c.CherryState != "<" || !c.InHead {
		t.Errorf("mainUnique expected '<' & InHead=true, got state=%q inHead=%v", c.CherryState, c.InHead)
	}
	if c := bySHA[featUniqueSHA]; c.CherryState != ">" || c.InHead {
		t.Errorf("featUnique expected '>' & InHead=false, got state=%q inHead=%v", c.CherryState, c.InHead)
	}
	if c := bySHA[cherrySrcSHA]; c.CherryState != "=" {
		t.Errorf("cherrySrc expected '=', got %q", c.CherryState)
	}
	if c := bySHA[cherryDstSHA]; c.CherryState != "=" {
		t.Errorf("cherryDst expected '=', got %q", c.CherryState)
	}

	// Verify graph invariants on compare result.
	rows := make([]GraphRow, len(both.Commits))
	for i, c := range both.Commits {
		rows[i] = c.Graph
	}
	assertGraphInvariants(t, both.Commits, rows)

	// 2. Compare "incoming" only.
	inc, err := r.CompareBranchCommits(ctx, "main", "feature", "incoming", 50)
	if err != nil {
		t.Fatalf("CompareBranchCommits(incoming): %v", err)
	}
	if inc.IncomingCount != 2 || inc.OutgoingCount != 2 {
		t.Fatalf("expected exact counts 2/2, got %d/%d", inc.IncomingCount, inc.OutgoingCount)
	}
	if len(inc.Commits) != 2 || inc.CherryPickedCount != 1 {
		t.Fatalf("expected 2 incoming commits (1 cherry-picked), got len=%d cherry=%d", len(inc.Commits), inc.CherryPickedCount)
	}

	// 3. Compare "outgoing" only.
	out, err := r.CompareBranchCommits(ctx, "main", "feature", "outgoing", 50)
	if err != nil {
		t.Fatalf("CompareBranchCommits(outgoing): %v", err)
	}
	if len(out.Commits) != 2 || out.CherryPickedCount != 1 {
		t.Fatalf("expected 2 outgoing commits (1 cherry-picked), got len=%d cherry=%d", len(out.Commits), out.CherryPickedCount)
	}
}

func TestCommitContainingBranches(t *testing.T) {
	ctx, _, _, repoB := initTestRepoPair(t)
	// Ensure refs/remotes/origin/HEAD exists in repoB (from clone) so we prove it's excluded.
	mustGit(t, repoB, "remote", "set-head", "origin", "main")
	if _, err := repoB.run(ctx, "show-ref", "--verify", "--quiet", "refs/remotes/origin/HEAD"); err != nil {
		t.Fatalf("expected refs/remotes/origin/HEAD to exist in test setup: %v", err)
	}

	initSHA := mustGit(t, repoB, "rev-parse", "HEAD")
	mustGit(t, repoB, "checkout", "-b", "z-current")
	mustGit(t, repoB, "branch", "a-local", initSHA)

	branches, err := repoB.CommitContainingBranches(ctx, initSHA)
	if err != nil {
		t.Fatalf("CommitContainingBranches: %v", err)
	}
	if len(branches) == 0 {
		t.Fatalf("expected containing branches, got empty")
	}
	// Current branch must be first.
	if branches[0] != "z-current" {
		t.Fatalf("expected current branch 'z-current' first, got %v", branches)
	}
	// Bare "origin" (from refs/remotes/origin/HEAD) must NOT be leaked!
	if slices.Contains(branches, "origin") || slices.Contains(branches, "origin/HEAD") {
		t.Fatalf("refs/remotes/origin/HEAD leaked into containing branches: %v", branches)
	}
	// Local branches before remote branches.
	idxMain := slices.Index(branches, "main")
	idxALocal := slices.Index(branches, "a-local")
	idxOriginMain := slices.Index(branches, "origin/main")
	if idxMain < 0 || idxALocal < 0 || idxOriginMain < 0 {
		t.Fatalf("missing expected branches in %v", branches)
	}
	if idxOriginMain < idxMain || idxOriginMain < idxALocal {
		t.Fatalf("expected local branches before remote branches, got %v", branches)
	}
}

func TestCommitHistoryRewritesAndRestoreAndReflog(t *testing.T) {
	ctx := context.Background()
	r := NewRepo(t.TempDir())
	mustGit(t, r, "init", "-b", "main")
	mustGit(t, r, "config", "user.name", "Editor")
	mustGit(t, r, "config", "user.email", "editor@example.com")

	// Commit 1 (root)
	writeFileInRepo(t, r, "a.txt", "a-v1\n")
	mustGit(t, r, "add", "a.txt")
	mustGit(t, r, "commit", "-m", "c1: initial")
	c1 := mustGit(t, r, "rev-parse", "HEAD")

	// UndoLastCommit on sole root commit must fail cleanly without destroying HEAD.
	if _, err := r.UndoLastCommit(ctx); err == nil {
		t.Fatalf("expected UndoLastCommit to refuse sole root commit")
	}
	// DropCommit on sole root commit must fail cleanly.
	if err := r.DropCommit(ctx, c1); err == nil {
		t.Fatalf("expected DropCommit to refuse sole root commit")
	}

	// Commit 2
	writeFileInRepo(t, r, "a.txt", "a-v2\n")
	writeFileInRepo(t, r, "b.txt", "b-v1\n")
	mustGit(t, r, "add", "-A")
	mustGit(t, r, "commit", "-m", "c2: update a and add b")

	// Commit 3
	writeFileInRepo(t, r, "c.txt", "c-v1\n")
	mustGit(t, r, "add", "c.txt")
	mustGit(t, r, "commit", "-m", "c3: add c\n\nDetailed body")

	// HeadCommitMessage + UndoLastCommit
	headMsg, err := r.HeadCommitMessage(ctx)
	if err != nil {
		t.Fatalf("HeadCommitMessage: %v", err)
	}
	if headMsg != "c3: add c\n\nDetailed body" {
		t.Fatalf("HeadCommitMessage = %q", headMsg)
	}
	undoneMsg, err := r.UndoLastCommit(ctx)
	if err != nil {
		t.Fatalf("UndoLastCommit: %v", err)
	}
	if undoneMsg != headMsg {
		t.Fatalf("UndoLastCommit returned %q, want %q", undoneMsg, headMsg)
	}
	// Changes from c3 must remain staged after soft reset.
	snap := r.Status(ctx)
	if len(snap.Staged) != 1 || snap.Staged[0].RelPath != "c.txt" {
		t.Fatalf("expected c.txt staged after UndoLastCommit, got %+v", snap.Staged)
	}
	// Re-commit c3 so we have 3 commits again.
	mustGit(t, r, "commit", "-m", "c3: re-added")
	c1 = mustGit(t, r, "rev-parse", "HEAD~2")
	c2 := mustGit(t, r, "rev-parse", "HEAD~1")
	c3 := mustGit(t, r, "rev-parse", "HEAD")

	// RestoreFileFromCommit: restore a.txt from c1 while on c3.
	if err := r.RestoreFileFromCommit(ctx, c1, "a.txt"); err != nil {
		t.Fatalf("RestoreFileFromCommit: %v", err)
	}
	if got := readFileInRepo(t, r, "a.txt"); got != "a-v1\n" {
		t.Fatalf("expected restored a.txt='a-v1\\n', got %q", got)
	}
	// Restore working tree back to HEAD before rewrite tests.
	mustGit(t, r, "reset", "--hard", "HEAD")

	// RewordCommit on HEAD (ensure staged file is NOT accidentally swallowed!).
	writeFileInRepo(t, r, "staged-wip.txt", "wip\n")
	mustGit(t, r, "add", "staged-wip.txt")
	if err := r.RewordCommit(ctx, c3, "c3: reworded head"); err != nil {
		t.Fatalf("RewordCommit(HEAD): %v", err)
	}
	if got, _ := r.HeadCommitMessage(ctx); got != "c3: reworded head" {
		t.Fatalf("HEAD message after reword = %q", got)
	}
	if snap := r.Status(ctx); len(snap.Staged) != 1 || snap.Staged[0].RelPath != "staged-wip.txt" {
		t.Fatalf("expected staged-wip.txt to stay staged after HEAD reword, got %+v", snap.Staged)
	}
	mustGit(t, r, "reset", "HEAD", "--", "staged-wip.txt")
	_ = os.Remove(filepath.Join(r.Root(), "staged-wip.txt"))

	// RewordCommit on non-HEAD ancestor (c2).
	if err := r.RewordCommit(ctx, c2, "c2: reworded ancestor\n\nwith body"); err != nil {
		t.Fatalf("RewordCommit(non-HEAD): %v", err)
	}
	if got := mustGit(t, r, "log", "-1", "--format=%B", "HEAD~1"); got != "c2: reworded ancestor\n\nwith body" {
		t.Fatalf("ancestor message after reword = %q", got)
	}

	// RewordCommit on root commit (c1).
	c1Now := mustGit(t, r, "rev-parse", "HEAD~2")
	if err := r.RewordCommit(ctx, c1Now, "c1: reworded root"); err != nil {
		t.Fatalf("RewordCommit(root): %v", err)
	}
	if got := mustGit(t, r, "log", "-1", "--format=%s", "HEAD~2"); got != "c1: reworded root" {
		t.Fatalf("root message after reword = %q", got)
	}

	// FixupCommit + AutosquashRebase.
	targetC2 := mustGit(t, r, "rev-parse", "HEAD~1")
	writeFileInRepo(t, r, "b.txt", "b-v2-fixed\n")
	mustGit(t, r, "add", "b.txt")
	if err := r.FixupCommit(ctx, targetC2); err != nil {
		t.Fatalf("FixupCommit: %v", err)
	}
	if subj := mustGit(t, r, "log", "-1", "--format=%s", "HEAD"); !strings.HasPrefix(subj, "fixup! c2: reworded ancestor") {
		t.Fatalf("unexpected fixup subject: %q", subj)
	}
	rootSHA := mustGit(t, r, "rev-parse", "HEAD~3")
	if err := r.AutosquashRebase(ctx, rootSHA); err != nil {
		t.Fatalf("AutosquashRebase: %v", err)
	}
	// After autosquash, 4 commits collapse back to 3 and b.txt has b-v2-fixed!
	count := mustGit(t, r, "rev-list", "--count", "HEAD")
	if count != "3" {
		t.Fatalf("expected 3 commits after autosquash, got %s", count)
	}
	if got := readFileInRepo(t, r, "b.txt"); got != "b-v2-fixed\n" {
		t.Fatalf("expected b.txt='b-v2-fixed\\n', got %q", got)
	}

	// DropCommit on middle commit (HEAD~1, which added b.txt; c3 only touches c.txt so clean drop).
	midSHA := mustGit(t, r, "rev-parse", "HEAD~1")
	if err := r.DropCommit(ctx, midSHA); err != nil {
		t.Fatalf("DropCommit(middle): %v", err)
	}
	if count := mustGit(t, r, "rev-list", "--count", "HEAD"); count != "2" {
		t.Fatalf("expected 2 commits after dropping middle, got %s", count)
	}
	if _, err := os.Stat(filepath.Join(r.Root(), "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected b.txt to be gone after dropping middle commit")
	}

	// DropCommit on HEAD (leaving only the root commit).
	headToDrop := mustGit(t, r, "rev-parse", "HEAD")
	if err := r.DropCommit(ctx, headToDrop); err != nil {
		t.Fatalf("DropCommit(HEAD): %v", err)
	}
	if count := mustGit(t, r, "rev-list", "--count", "HEAD"); count != "1" {
		t.Fatalf("expected 1 commit after dropping HEAD, got %s", count)
	}

	// Reflog should capture our operations with structured Action + Selector.
	entries, err := r.Reflog(ctx, 0)
	if err != nil {
		t.Fatalf("Reflog: %v", err)
	}
	if len(entries) < 4 {
		t.Fatalf("expected >=4 reflog entries, got %d", len(entries))
	}
	if entries[0].Selector != "HEAD@{0}" || entries[0].FullSHA == "" || entries[0].SHA == "" {
		t.Fatalf("unexpected top reflog entry: %+v", entries[0])
	}
	seenActions := map[string]bool{}
	for _, e := range entries {
		seenActions[e.Action] = true
	}
	if !seenActions["commit"] || !seenActions["reset"] || !seenActions["rebase"] {
		t.Fatalf("expected commit, reset, and rebase actions in reflog, got %v", seenActions)
	}

	// Verify AutosquashRebase with empty baseRef falls back to merge-base with @{u}.
	t.Run("AutosquashRebase default upstream base", func(t *testing.T) {
		ctx2, _, repoA, _ := initTestRepoPair(t)
		writeFileInRepo(t, repoA, "f.txt", "v1\n")
		mustGit(t, repoA, "add", "f.txt")
		mustGit(t, repoA, "commit", "-m", "feat: add f")
		target := mustGit(t, repoA, "rev-parse", "HEAD")

		writeFileInRepo(t, repoA, "f.txt", "v2\n")
		mustGit(t, repoA, "add", "f.txt")
		if err := repoA.FixupCommit(ctx2, target); err != nil {
			t.Fatalf("FixupCommit: %v", err)
		}
		if err := repoA.AutosquashRebase(ctx2, ""); err != nil {
			t.Fatalf("AutosquashRebase(empty): %v", err)
		}
		if cnt := mustGit(t, repoA, "rev-list", "--count", "@{u}..HEAD"); cnt != "1" {
			t.Fatalf("expected 1 commit ahead of upstream after autosquash, got %s", cnt)
		}
		if got := readFileInRepo(t, repoA, "f.txt"); got != "v2\n" {
			t.Fatalf("expected f.txt='v2\\n', got %q", got)
		}
	})
}

func TestWorkingTreeHelpersAndMergeWithOptions(t *testing.T) {
	ctx := context.Background()
	r := NewRepo(t.TempDir())
	mustGit(t, r, "init", "-b", "main")
	mustGit(t, r, "config", "user.name", "Dev")
	mustGit(t, r, "config", "user.email", "dev@example.com")

	writeFileInRepo(t, r, "tracked.txt", "clean\n")
	mustGit(t, r, "add", "tracked.txt")
	mustGit(t, r, "commit", "-m", "init")

	// DiscardAllUnstaged + CleanUntracked
	writeFileInRepo(t, r, "tracked.txt", "dirty\n")
	writeFileInRepo(t, r, "untracked.tmp", "junk\n")
	writeFileInRepo(t, r, "untracked-dir/file.txt", "junk\n")

	if err := r.DiscardAllUnstaged(ctx); err != nil {
		t.Fatalf("DiscardAllUnstaged: %v", err)
	}
	if got := readFileInRepo(t, r, "tracked.txt"); got != "clean\n" {
		t.Fatalf("tracked.txt not restored: %q", got)
	}
	// Untracked files still exist before CleanUntracked.
	if _, err := os.Stat(filepath.Join(r.Root(), "untracked.tmp")); err != nil {
		t.Fatalf("expected untracked.tmp before CleanUntracked")
	}
	if err := r.CleanUntracked(ctx); err != nil {
		t.Fatalf("CleanUntracked: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.Root(), "untracked.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked.tmp deleted after CleanUntracked")
	}
	if _, err := os.Stat(filepath.Join(r.Root(), "untracked-dir")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked-dir deleted after CleanUntracked")
	}

	// AddToGitIgnore: creates, normalizes, deduplicates, handles missing trailing newline, rejects unsafe paths.
	if err := r.AddToGitIgnore(""); err == nil {
		t.Errorf("expected error for empty path")
	}
	if err := r.AddToGitIgnore("../escape.txt"); err == nil {
		t.Errorf("expected error for escaping path")
	}
	if err := r.AddToGitIgnore("a/../b"); err == nil {
		t.Errorf("expected error for traversal path")
	}
	// Pre-populate without trailing newline.
	writeFileInRepo(t, r, ".gitignore", "*.log")
	if err := r.AddToGitIgnore("./build/out.bin"); err != nil {
		t.Fatalf("AddToGitIgnore: %v", err)
	}
	if err := r.AddToGitIgnore("/build/out.bin"); err != nil {
		t.Fatalf("AddToGitIgnore duplicate: %v", err)
	}
	if err := r.AddToGitIgnore("*.log"); err != nil {
		t.Fatalf("AddToGitIgnore existing duplicate: %v", err)
	}
	gotGI := readFileInRepo(t, r, ".gitignore")
	if gotGI != "*.log\nbuild/out.bin\n" {
		t.Fatalf("unexpected .gitignore content: %q", gotGI)
	}
	mustGit(t, r, "add", ".gitignore")
	mustGit(t, r, "commit", "-m", "add gitignore")

	// MergeWithOptions: --no-ff forces a 2-parent merge commit even when fast-forward is possible.
	mustGit(t, r, "checkout", "-b", "feat-noff")
	writeFileInRepo(t, r, "noff.txt", "noff\n")
	mustGit(t, r, "add", "noff.txt")
	mustGit(t, r, "commit", "-m", "feat noff")
	mustGit(t, r, "checkout", "main")

	if err := r.MergeWithOptions(ctx, "feat-noff", true, false); err != nil {
		t.Fatalf("MergeWithOptions(--no-ff): %v", err)
	}
	parents := strings.Fields(mustGit(t, r, "rev-list", "--parents", "-n", "1", "HEAD"))
	if len(parents) != 3 {
		t.Fatalf("expected 2-parent merge commit from --no-ff, got %v", parents)
	}

	// MergeWithOptions: --squash stages changes without creating a commit.
	mustGit(t, r, "checkout", "-b", "feat-squash")
	writeFileInRepo(t, r, "sq1.txt", "1\n")
	mustGit(t, r, "add", "sq1.txt")
	mustGit(t, r, "commit", "-m", "sq 1")
	writeFileInRepo(t, r, "sq2.txt", "2\n")
	mustGit(t, r, "add", "sq2.txt")
	mustGit(t, r, "commit", "-m", "sq 2")
	mustGit(t, r, "checkout", "main")

	headBefore := mustGit(t, r, "rev-parse", "HEAD")
	if err := r.MergeWithOptions(ctx, "feat-squash", false, true); err != nil {
		t.Fatalf("MergeWithOptions(--squash): %v", err)
	}
	if headAfter := mustGit(t, r, "rev-parse", "HEAD"); headAfter != headBefore {
		t.Fatalf("expected HEAD unchanged after --squash merge")
	}
	st := r.Status(ctx)
	if len(st.Staged) != 2 {
		t.Fatalf("expected 2 staged files from --squash merge, got %+v", st.Staged)
	}
}

func TestReviewBatch1Regressions(t *testing.T) {
	ctx := context.Background()

	// 1. parseHunkHeader must ignore '-' and '+' tokens inside trailing function context.
	oldS, newS := parseHunkHeader("@@ -138,4 +142,6 @@ func f() { return x - 1 + 2 }")
	if oldS != 138 || newS != 142 {
		t.Fatalf("parseHunkHeader corrupted by function context: got (%d,%d), want (138,142)", oldS, newS)
	}

	// 2. RewordCommit and DropCommit must reject non-HEAD merge commits without flattening topology.
	r := NewRepo(t.TempDir())
	mustGit(t, r, "init", "-b", "main")
	mustGit(t, r, "config", "user.name", "Test")
	mustGit(t, r, "config", "user.email", "test@example.com")
	writeFileInRepo(t, r, "a.txt", "1\n")
	mustGit(t, r, "add", "a.txt")
	mustGit(t, r, "commit", "-m", "base")

	mustGit(t, r, "checkout", "-b", "feat")
	writeFileInRepo(t, r, "b.txt", "feat\n")
	mustGit(t, r, "add", "b.txt")
	mustGit(t, r, "commit", "-m", "feat work")

	mustGit(t, r, "checkout", "main")
	writeFileInRepo(t, r, "c.txt", "main\n")
	mustGit(t, r, "add", "c.txt")
	mustGit(t, r, "commit", "-m", "main work")
	mustGit(t, r, "merge", "--no-ff", "feat", "-m", "merge feat")
	mergeSHA := mustGit(t, r, "rev-parse", "HEAD")

	writeFileInRepo(t, r, "d.txt", "after\n")
	mustGit(t, r, "add", "d.txt")
	mustGit(t, r, "commit", "-m", "after merge")

	if err := r.RewordCommit(ctx, mergeSHA, "rewritten merge"); err == nil {
		t.Fatalf("expected RewordCommit to reject non-HEAD merge commit")
	}
	if err := r.DropCommit(ctx, mergeSHA); err == nil {
		t.Fatalf("expected DropCommit to reject merge commit")
	}
	// Verify merge topology was NOT flattened.
	parents := strings.Fields(mustGit(t, r, "rev-list", "--parents", "-n", "1", mergeSHA))
	if len(parents) != 3 {
		t.Fatalf("merge commit parents altered: %v", parents)
	}

	// 3. AutosquashRebase must reject flag injection.
	if err := r.AutosquashRebase(ctx, "--exec=touch /tmp/should-not-run"); err == nil {
		t.Fatalf("expected AutosquashRebase to reject leading '-' flag injection")
	}

	// 4. PushPreview on a repo with zero remotes must report NoRemote=true.
	prev, err := r.PushPreview(ctx, "")
	if err != nil {
		t.Fatalf("PushPreview: %v", err)
	}
	if !prev.NoRemote {
		t.Fatalf("expected PushPreview.NoRemote=true when no remote is configured")
	}

	// 5. Git flag injection & path traversal guards.
	if err := r.CreateBranch(ctx, "-D", "main", false); err == nil {
		t.Fatalf("expected CreateBranch to reject leading '-' flag injection")
	}
	if err := r.SaveResolved(ctx, "../escape.txt", "pwned"); err == nil {
		t.Fatalf("expected SaveResolved to reject path traversal")
	}
	if err := r.AddToGitIgnore("foo\n!secret.env"); err == nil {
		t.Fatalf("expected AddToGitIgnore to reject embedded newline injection")
	}
}

func TestLogFilteredExcludesInternalRefsAndStatusPopulatesHeadSHA(t *testing.T) {
	ctx, _, r, _ := initTestRepoPair(t)

	headShort := strings.TrimSpace(mustGit(t, r, "rev-parse", "--short=7", "HEAD"))
	st := r.Status(ctx)
	if !st.IsRepo || st.HeadSHA != headShort {
		t.Fatalf("expected Status.HeadSHA=%q, got %q (IsRepo=%v)", headShort, st.HeadSHA, st.IsRepo)
	}

	// Create a detached checkpoint commit under a custom internal ref namespace
	// (like refs/agent-desk/checkpoints/*) that is NOT on any branch or tag.
	mustGit(t, r, "checkout", "--orphan", "tmp-checkpoint")
	writeFileInRepo(t, r, "cp.txt", "checkpoint\n")
	mustGit(t, r, "add", "cp.txt")
	mustGit(t, r, "-c", "user.name=agent-desk", "-c", "user.email=agent-desk@local", "commit", "-m", "agent-desk checkpoint hidden")
	cpSHA := strings.TrimSpace(mustGit(t, r, "rev-parse", "HEAD"))
	mustGit(t, r, "update-ref", "refs/agent-desk/checkpoints/test/c1", cpSHA)
	mustGit(t, r, "checkout", "main")
	mustGit(t, r, "branch", "-D", "tmp-checkpoint")

	// LogFiltered("ALL") and DistinctAuthors MUST NOT include refs/agent-desk/* commits.
	commits := r.LogFiltered(ctx, LogFilter{Branch: "ALL", Limit: 50})
	for _, cm := range commits {
		if cm.FullSHA == cpSHA || strings.Contains(cm.Subject, "agent-desk checkpoint hidden") {
			t.Fatalf("internal ref commit leaked into LogFiltered(ALL): %+v", cm)
		}
	}
	authors, err := r.DistinctAuthors(ctx, 50)
	if err != nil {
		t.Fatalf("DistinctAuthors: %v", err)
	}
	for _, au := range authors {
		if au == "agent-desk" {
			t.Fatalf("internal ref author leaked into DistinctAuthors: %v", authors)
		}
	}
}

func TestResolveTruncatedAncestryDAGPropagationAndBranchUpstream(t *testing.T) {
	ctx, _, r, _ := initTestRepoPair(t)

	if up := r.BranchUpstream(ctx, "main"); up != "origin/main" {
		t.Fatalf("BranchUpstream(main) = %q, want origin/main", up)
	}

	// Build a multi-commit main branch and a diverged unmerged feature branch.
	writeFileInRepo(t, r, "m1.txt", "m1\n")
	mustGit(t, r, "add", "m1.txt")
	mustGit(t, r, "commit", "-m", "main c1")
	m1 := strings.TrimSpace(mustGit(t, r, "rev-parse", "HEAD"))

	mustGit(t, r, "checkout", "-b", "feat/unmerged")
	if up := r.BranchUpstream(ctx, "feat/unmerged"); up != "" {
		t.Fatalf("BranchUpstream(feat/unmerged) = %q, want empty", up)
	}
	writeFileInRepo(t, r, "f1.txt", "f1\n")
	mustGit(t, r, "add", "f1.txt")
	mustGit(t, r, "commit", "-m", "feat c1")
	f1 := strings.TrimSpace(mustGit(t, r, "rev-parse", "HEAD"))
	writeFileInRepo(t, r, "f2.txt", "f2\n")
	mustGit(t, r, "add", "f2.txt")
	mustGit(t, r, "commit", "-m", "feat c2")
	f2 := strings.TrimSpace(mustGit(t, r, "rev-parse", "HEAD"))

	mustGit(t, r, "checkout", "main")
	writeFileInRepo(t, r, "m2.txt", "m2\n")
	mustGit(t, r, "add", "m2.txt")
	mustGit(t, r, "commit", "-m", "main c2")
	headSHA := strings.TrimSpace(mustGit(t, r, "rev-parse", "HEAD"))

	commits := r.LogFiltered(ctx, LogFilter{Branch: "ALL", Limit: 20})
	// Simulate rev-list truncation where notInHeadSet is incomplete (only knows f1, not f2).
	state := r.resolveTruncatedAncestry(ctx, commits, headSHA, map[string]bool{f1: true}, map[string]bool{})
	got := make(map[string]int8, len(commits))
	for i, c := range commits {
		got[c.FullSHA] = state[i]
	}
	if got[headSHA] != 1 || got[m1] != 1 {
		t.Fatalf("expected HEAD (%s) and ancestor m1 (%s) InHead=+1, got head=%d m1=%d", headSHA, m1, got[headSHA], got[m1])
	}
	if got[f1] != -1 || got[f2] != -1 {
		t.Fatalf("expected unmerged f1 (%s) and child f2 (%s) !InHead=-1, got f1=%d f2=%d", f1, f2, got[f1], got[f2])
	}

	// Verify concurrent Branches() populates Current, MergedIntoHead, and CheckoutOrder accurately.
	local, _, _, _ := r.Branches(ctx)
	var sawMain, sawFeat bool
	for _, b := range local {
		switch b.Name {
		case "main":
			sawMain = true
			if !b.Current || !b.MergedIntoHead || b.CheckoutOrder != 1 {
				t.Fatalf("unexpected main BranchInfo: %+v", b)
			}
		case "feat/unmerged":
			sawFeat = true
			if b.Current || b.MergedIntoHead {
				t.Fatalf("unexpected feat/unmerged BranchInfo: %+v", b)
			}
		}
	}
	if !sawMain || !sawFeat {
		t.Fatalf("expected both main and feat/unmerged in Branches(), got %+v", local)
	}
}
