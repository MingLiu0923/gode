package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CanonicalPath normalizes a filesystem path by trimming whitespace, cleaning
// separators, and resolving symlinks (falling back to resolving the nearest
// existing ancestor when the leaf does not yet exist). This avoids mismatches
// such as macOS's /var vs /private/var.
func CanonicalPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	cleaned := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	cur := cleaned
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

// SamePath reports whether a and b refer to the same canonical path. Returns
// false if either path is empty. Comparisons are case-insensitive on Windows
// and exact on Unix.
func SamePath(a, b string) bool {
	ca := CanonicalPath(a)
	cb := CanonicalPath(b)
	if ca == "" || cb == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// CreateWorktreeOptions configures how a linked Git worktree is created.
type CreateWorktreeOptions struct {
	DirPath        string // absolute or relative to repo root
	Branch         string // branch name (new branch name, OR existing local/remote branch when ExistingBranch=true)
	Base           string // base ref when creating a new branch (ignored when ExistingBranch=true)
	ExistingBranch bool   // true = checkout existing local or remote branch instead of -b
	Detach         bool   // true = git worktree add --detach <dirPath> <base-or-HEAD>
}

func (r *Repo) refExists(ctx context.Context, fullRef string) bool {
	_, err := r.run(ctx, "show-ref", "--verify", "--quiet", fullRef)
	return err == nil
}

// CreateWorktreeWithOptions creates a linked worktree in one of three modes:
// detached HEAD, existing local/remote branch checkout, or new branch creation.
// Relative DirPath values are resolved against the repository root. On success,
// returns the canonical path of the created worktree.
func (r *Repo) CreateWorktreeWithOptions(ctx context.Context, opts CreateWorktreeOptions) (string, error) {
	dirPath := strings.TrimSpace(opts.DirPath)
	if dirPath == "" {
		return "", fmt.Errorf("worktree directory path is empty")
	}
	absDir := dirPath
	if !filepath.IsAbs(absDir) {
		absDir = filepath.Join(r.root, absDir)
	}
	absDir = filepath.Clean(absDir)

	branch := strings.TrimSpace(opts.Branch)
	base := strings.TrimSpace(opts.Base)

	var args []string
	switch {
	case opts.Detach:
		args = []string{"worktree", "add", "--detach", absDir}
		if base != "" {
			args = append(args, base)
		}
	case opts.ExistingBranch:
		if branch == "" {
			return "", fmt.Errorf("branch name is empty")
		}
		if r.refExists(ctx, "refs/heads/"+branch) {
			args = []string{"worktree", "add", absDir, branch}
		} else if _, shortName, ok := SplitRemoteBranch(branch); ok && r.refExists(ctx, "refs/remotes/"+branch) {
			if r.refExists(ctx, "refs/heads/"+shortName) {
				args = []string{"worktree", "add", absDir, shortName}
			} else {
				args = []string{"worktree", "add", "--track", "-b", shortName, absDir, branch}
			}
		} else {
			args = []string{"worktree", "add", absDir, branch}
		}
	default:
		if branch == "" {
			return "", fmt.Errorf("branch name is empty")
		}
		if r.refExists(ctx, "refs/heads/"+branch) {
			return "", fmt.Errorf("branch %q already exists (use ExistingBranch mode to check it out in a worktree)", branch)
		}
		args = []string{"worktree", "add", "-b", branch, absDir}
		if base != "" {
			args = append(args, base)
		}
	}

	if _, err := r.run(ctx, args...); err != nil {
		return "", err
	}
	return CanonicalPath(absDir), nil
}

// LockWorktree locks a linked worktree to prevent pruning or accidental removal.
func (r *Repo) LockWorktree(ctx context.Context, path, reason string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return fmt.Errorf("worktree path is empty")
	}
	args := []string{"worktree", "lock"}
	if msg := strings.TrimSpace(reason); msg != "" {
		args = append(args, "--reason", msg)
	}
	args = append(args, p)
	_, err := r.run(ctx, args...)
	return err
}

// UnlockWorktree unlocks a previously locked linked worktree.
func (r *Repo) UnlockWorktree(ctx context.Context, path string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return fmt.Errorf("worktree path is empty")
	}
	_, err := r.run(ctx, "worktree", "unlock", p)
	return err
}

// MoveWorktree moves a linked worktree from srcPath to dstPath (resolving
// relative dstPath against the repository root) and returns its canonical path.
func (r *Repo) MoveWorktree(ctx context.Context, srcPath, dstPath string) (string, error) {
	src := strings.TrimSpace(srcPath)
	dst := strings.TrimSpace(dstPath)
	if src == "" || dst == "" {
		return "", fmt.Errorf("source and destination worktree paths must be non-empty")
	}
	absDst := dst
	if !filepath.IsAbs(absDst) {
		absDst = filepath.Join(r.root, absDst)
	}
	absDst = filepath.Clean(absDst)

	movedPath := absDst
	if info, err := os.Stat(absDst); err == nil && info.IsDir() {
		movedPath = filepath.Join(absDst, filepath.Base(filepath.Clean(src)))
	}

	if _, err := r.run(ctx, "worktree", "move", src, absDst); err != nil {
		return "", err
	}
	return CanonicalPath(movedPath), nil
}

// RemoveWorktreeAndBranch removes a linked worktree and optionally deletes its
// associated local branch afterwards.
func (r *Repo) RemoveWorktreeAndBranch(ctx context.Context, wtPath, branch string, forceWT, deleteBranch, forceBranch bool) error {
	if err := r.RemoveWorktree(ctx, wtPath, forceWT); err != nil {
		return err
	}
	if !deleteBranch {
		return nil
	}
	br := strings.TrimSpace(branch)
	if br == "" {
		return nil
	}
	if forceBranch {
		if err := r.ForceDeleteBranch(ctx, br); err != nil {
			return fmt.Errorf("worktree removed, but failed to delete branch %q: %w", br, err)
		}
		return nil
	}
	if err := r.DeleteBranch(ctx, br); err != nil {
		return fmt.Errorf("worktree removed, but failed to delete branch %q: %w", br, err)
	}
	return nil
}

// SetUpstream configures the upstream tracking ref for branch (or the current
// branch when branch is empty).
func (r *Repo) SetUpstream(ctx context.Context, branch, upstream string) error {
	upstream = strings.TrimSpace(upstream)
	if upstream == "" {
		return fmt.Errorf("upstream ref is empty")
	}
	args := []string{"branch", "--set-upstream-to=" + upstream}
	if br := strings.TrimSpace(branch); br != "" {
		args = append(args, br)
	}
	_, err := r.run(ctx, args...)
	return err
}

// UnsetUpstream removes the upstream tracking configuration for branch (or the
// current branch when branch is empty).
func (r *Repo) UnsetUpstream(ctx context.Context, branch string) error {
	args := []string{"branch", "--unset-upstream"}
	if br := strings.TrimSpace(branch); br != "" {
		args = append(args, br)
	}
	_, err := r.run(ctx, args...)
	return err
}

// StashSaveOptions configures `git stash push` flags for StashSaveWithOptions.
type StashSaveOptions struct {
	Message          string
	IncludeUntracked bool
	StagedOnly       bool // git stash push --staged
	KeepIndex        bool // git stash push --keep-index
}

// StashSaveWithOptions creates a stash entry with fine-grained control over
// untracked files, staged-only changes, keeping the index, and stash message.
func (r *Repo) StashSaveWithOptions(ctx context.Context, opts StashSaveOptions) error {
	args := []string{"stash", "push"}
	if opts.StagedOnly {
		args = append(args, "--staged")
	} else {
		if opts.IncludeUntracked {
			args = append(args, "-u")
		}
		if opts.KeepIndex {
			args = append(args, "--keep-index")
		}
	}
	if msg := strings.TrimSpace(opts.Message); msg != "" {
		args = append(args, "-m", msg)
	}
	_, err := r.run(ctx, args...)
	return err
}

// StashCreateBranch creates and checks out a new branch starting from the commit
// where stashID was originally created, applies the stash, and drops it on success.
func (r *Repo) StashCreateBranch(ctx context.Context, branchName, stashID string) error {
	branchName = strings.TrimSpace(branchName)
	if branchName == "" {
		return fmt.Errorf("branch name is empty")
	}
	id := strings.TrimSpace(stashID)
	if id == "" {
		id = "stash@{0}"
	}
	_, err := r.run(ctx, "stash", "branch", branchName, id)
	return err
}
