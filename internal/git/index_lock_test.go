package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestGitCommandClassificationReadOnlyVsIndexWrite(t *testing.T) {
	readOnlyCases := [][]string{
		{"--no-optional-locks", "-c", "core.quotepath=false", "status", "--porcelain=v2", "--branch"},
		{"-c", "core.quotepath=false", "diff", "--numstat", "-z"},
		{"-c", "core.quotepath=false", "diff", "--cached", "-U3"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
		{"log", "-n", "20", "--oneline"},
		{"show", "HEAD:main.go"},
		{"stash", "list"},
		{"stash", "show", "-p", "stash@{0}"},
		{"worktree", "list", "--porcelain"},
		{"for-each-ref", "refs/heads"},
		{"config", "--get", "branch.main.remote"},
	}
	for _, args := range readOnlyCases {
		if !isReadOnlyGitCommand(args) {
			t.Errorf("isReadOnlyGitCommand(%v) = false, want true", args)
		}
		if isIndexWriteCommand(args) {
			t.Errorf("isIndexWriteCommand(%v) = true, want false", args)
		}
	}

	writeCases := [][]string{
		{"checkout", "--", ":(literal)app/dao/base.go"},
		{"add", "--", "a.go"},
		{"reset", "HEAD", "--", "a.go"},
		{"commit", "-m", "msg"},
		{"clean", "-fd", "--", "tmp.txt"},
		{"stash", "push", "-m", "wip"},
		{"stash", "pop", "stash@{0}"},
		{"apply", "--cached"},
		{"update-index", "--add"},
	}
	for _, args := range writeCases {
		if !isIndexWriteCommand(args) {
			t.Errorf("isIndexWriteCommand(%v) = false, want true", args)
		}
		if isReadOnlyGitCommand(args) {
			t.Errorf("isReadOnlyGitCommand(%v) = true, want false", args)
		}
	}

	// Network fetch/push should NOT hold the local index write lock.
	for _, args := range [][]string{{"fetch", "--all", "--prune"}, {"push", "origin", "main"}} {
		if isIndexWriteCommand(args) {
			t.Errorf("network command %v should not acquire local index write lock", args)
		}
	}
}

func initLockTestRepo(t *testing.T) (string, *Repo) {
	t.Helper()
	dir := t.TempDir()
	repo := NewRepo(dir)
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "gode-tester"},
		{"config", "user.email", "tester@gode.dev"},
	} {
		if _, err := repo.run(ctx, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	return dir, repo
}

func TestConcurrentStatusDiffAndDiscardNoIndexLockError(t *testing.T) {
	dir, repo := initLockTestRepo(t)
	ctx := context.Background()

	// Seed multiple tracked files.
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("file_%d.go", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fmt.Sprintf("package p\nvar v%d = 1\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.StageAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "seed files", false); err != nil {
		t.Fatal(err)
	}

	// Dirty all files, then hammer Status + NumStat + FileDiff concurrently with
	// parallel Stage / Discard calls across multiple goroutines.
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("file_%d.go", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fmt.Sprintf("package p\nvar v%d = 2\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 3; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					_ = repo.Status(ctx)
					_, _, _ = repo.NumStat(ctx)
					_, _ = repo.FileDiff(ctx, "file_0.go", false)
				}
			}
		}()
	}

	var writeErrMu sync.Mutex
	var writeErrs []error
	var writerWG sync.WaitGroup
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("file_%d.go", i)
		writerWG.Add(1)
		go func(f string) {
			defer writerWG.Done()
			if err := repo.DiscardFileExact(ctx, f); err != nil {
				writeErrMu.Lock()
				writeErrs = append(writeErrs, err)
				writeErrMu.Unlock()
			}
		}(name)
	}
	writerWG.Wait()
	close(stopReaders)
	readerWG.Wait()

	if len(writeErrs) > 0 {
		t.Fatalf("concurrent readers + discard writers produced errors: %v", writeErrs)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "index.lock")); err == nil {
		t.Fatalf("unexpected leftover .git/index.lock after concurrent operations")
	}
}

func TestIndexWriteRetriesTransientIndexLock(t *testing.T) {
	dir, repo := initLockTestRepo(t)
	ctx := context.Background()

	f := filepath.Join(dir, "base.go")
	if err := os.WriteFile(f, []byte("package dao\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repo.Stage(ctx, "base.go"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "init base", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("package dao\nvar x = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	lockPath := filepath.Join(dir, ".git", "index.lock")
	if err := os.WriteFile(lockPath, []byte("transient"), 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = os.Remove(lockPath)
	}()

	if err := repo.DiscardFileExact(ctx, "base.go"); err != nil {
		t.Fatalf("expected DiscardFileExact to succeed after transient index.lock clears, got: %v", err)
	}
	data, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "package dao\nvar x = 1\n" {
		t.Fatalf("unexpected file content after discard: %q", string(data))
	}
}

func TestQuickWorktreeStatsLeavesNoIndexLock(t *testing.T) {
	dir, repo := initLockTestRepo(t)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repo.StageAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "initial", false); err != nil {
		t.Fatal(err)
	}

	wtPath := filepath.Join(t.TempDir(), "wt-dev")
	if err := repo.CreateWorktree(ctx, wtPath, "wt-dev", ""); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	// Modify file mtimes so git status would normally try to refresh index stat cache
	// unless --no-optional-locks / GIT_OPTIONAL_LOCKS=0 is passed.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(dir, "a.txt"), future, future)
	_ = os.Chtimes(filepath.Join(wtPath, "a.txt"), future, future)

	wts := repo.Worktrees(ctx)
	if len(wts) != 2 {
		t.Fatalf("expected 2 worktrees, got %d", len(wts))
	}

	mainLock, err := repo.IndexLockPath(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mainLock); !os.IsNotExist(err) {
		t.Fatalf("unexpected main index.lock left after Worktrees(): %v", err)
	}
	wtRepo := NewRepo(wtPath)
	wtLock, err := wtRepo.IndexLockPath(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtLock); !os.IsNotExist(err) {
		t.Fatalf("unexpected worktree index.lock left after Worktrees(): %v", err)
	}

	if err := os.WriteFile(filepath.Join(wtPath, "a.txt"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, _, _ := quickWorktreeStats(ctx, wtPath)
	if dirty != 1 {
		t.Fatalf("quickWorktreeStats dirty = %d, want 1", dirty)
	}
}

func TestRepoStateDetectsAndRemovesIndexLockInMainAndWorktree(t *testing.T) {
	dir, repo := initLockTestRepo(t)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repo.StageAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "initial", false); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.run(ctx, "branch", "develop"); err != nil {
		t.Fatal(err)
	}

	wtPath := filepath.Join(t.TempDir(), "wt-linked")
	if err := repo.CreateWorktree(ctx, wtPath, "wt-linked", ""); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	checkRepo := func(name string, r *Repo, checkoutTarget string) {
		t.Helper()
		lockPath, err := r.IndexLockPath(ctx)
		if err != nil {
			t.Fatalf("%s IndexLockPath: %v", name, err)
		}
		if st := r.RepoState(ctx); st.IndexLocked {
			t.Fatalf("%s expected clean IndexLocked=false initially", name)
		}

		// Simulate a 0-byte orphaned index.lock file.
		if err := os.WriteFile(lockPath, nil, 0o644); err != nil {
			t.Fatalf("%s write stale lock: %v", name, err)
		}

		st := r.RepoState(ctx)
		if !st.IndexLocked || st.IndexLockPath != lockPath || st.IndexLockModTime.IsZero() {
			t.Fatalf("%s RepoState did not report stale lock: %+v (want path %s)", name, st, lockPath)
		}
		if st.InProgress() {
			t.Fatalf("%s stale index.lock should not set InProgress()=true", name)
		}

		if checkoutTarget != "" {
			shortCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			err := r.Checkout(shortCtx, checkoutTarget)
			if err == nil {
				t.Fatalf("%s expected checkout to fail while index.lock exists", name)
			}
			if !IsIndexLockError(err) {
				t.Fatalf("%s expected IsIndexLockError(err)=true, got: %v", name, err)
			}
		}

		if err := r.RemoveIndexLock(ctx); err != nil {
			t.Fatalf("%s RemoveIndexLock: %v", name, err)
		}
		// Idempotent when already removed.
		if err := r.RemoveIndexLock(ctx); err != nil {
			t.Fatalf("%s second RemoveIndexLock: %v", name, err)
		}
		if st := r.RepoState(ctx); st.IndexLocked {
			t.Fatalf("%s expected IndexLocked=false after removal", name)
		}

		if checkoutTarget != "" {
			if err := r.Checkout(ctx, checkoutTarget); err != nil {
				t.Fatalf("%s checkout after RemoveIndexLock failed: %v", name, err)
			}
		}
	}

	checkRepo("linked-worktree", NewRepo(wtPath), "")
	if err := repo.RemoveWorktree(ctx, wtPath, true); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
	checkRepo("main-repo", repo, "develop")
}
