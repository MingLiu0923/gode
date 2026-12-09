package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// PushOptions configures a customized `git push` invocation.
type PushOptions struct {
	Remote         string
	Branch         string // empty = current HEAD branch
	SetUpstream    bool
	ForceWithLease bool
	PushTags       bool
}

// PushPreviewInfo summarizes what a push of Branch would send to Remote.
type PushPreviewInfo struct {
	Branch      string
	Remote      string
	Upstream    string
	HasUpstream bool
	NoRemote    bool
	Detached    bool
	Ahead       int
	Behind      int
	Commits     []Commit // outgoing commits to be pushed (up to 60)
}

// UpdateBranchWithStrategy updates a local branch from its upstream:
// if branch is the active HEAD branch, it calls PullWithStrategy;
// otherwise it updates the branch ref in place via fast-forward `git fetch`.
func (r *Repo) UpdateBranchWithStrategy(ctx context.Context, branch string, strategy PullStrategy) error {
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	if cur, err := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil && strings.TrimSpace(cur) == branch {
		return r.PullWithStrategy(ctx, strategy)
	}
	if _, err := r.run(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return fmt.Errorf("local branch %q not found: %w", branch, err)
	}
	upOut, err := r.run(ctx, "for-each-ref", "--format=%(upstream:short)", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	upstream := strings.TrimSpace(upOut)
	if upstream == "" {
		return fmt.Errorf("branch %q has no upstream configured", branch)
	}
	remote, remoteBranch, ok := SplitRemoteBranch(upstream)
	if !ok || strings.HasPrefix(remote, "-") || strings.HasPrefix(remoteBranch, "-") {
		return fmt.Errorf("invalid upstream %q", upstream)
	}
	_, err = r.run(ctx, "fetch", "--", remote,
		"refs/heads/"+remoteBranch+":refs/heads/"+branch,
		"+refs/heads/"+remoteBranch+":refs/remotes/"+remote+"/"+remoteBranch,
	)
	return err
}

// DefaultRemote returns "origin" if configured, else the first remote, else "origin".
func (r *Repo) DefaultRemote(ctx context.Context) string {
	out, err := r.run(ctx, "remote")
	if err != nil {
		return "origin"
	}
	remotes := strings.Fields(out)
	if len(remotes) == 0 {
		return "origin"
	}
	for _, rem := range remotes {
		if rem == "origin" {
			return "origin"
		}
	}
	return remotes[0]
}

// PushPreview inspects branch (defaulting to current HEAD branch) and returns
// its remote, upstream tracking state, ahead/behind counts, and up to 60 outgoing commits.
func (r *Repo) PushPreview(ctx context.Context, branch string) (PushPreviewInfo, error) {
	var info PushPreviewInfo
	branch = strings.TrimSpace(branch)
	if branch == "" {
		curOut, err := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
		cur := strings.TrimSpace(curOut)
		if err != nil || cur == "" {
			info.Detached = true
			info.Remote = r.DefaultRemote(ctx)
			return info, nil
		}
		branch = cur
	} else {
		if _, err := r.run(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
			return info, fmt.Errorf("local branch %q not found: %w", branch, err)
		}
	}
	info.Branch = branch

	var (
		upOut  string
		upErr  error
		cfgRem string
		cfgErr error
		metaWG sync.WaitGroup
	)
	metaWG.Add(2)
	go func() {
		defer metaWG.Done()
		upOut, upErr = r.run(ctx, "for-each-ref", "--format=%(upstream:short)", "refs/heads/"+branch)
	}()
	go func() {
		defer metaWG.Done()
		cfgRem, cfgErr = r.run(ctx, "config", "--get", "branch."+branch+".remote")
	}()
	metaWG.Wait()

	if upErr == nil {
		if up := strings.TrimSpace(upOut); up != "" {
			info.Upstream = up
			info.HasUpstream = true
		}
	}
	if cfgErr == nil {
		if v := strings.TrimSpace(cfgRem); v != "" {
			info.Remote = v
		}
	}
	if info.Remote == "" && info.HasUpstream {
		if rem, _, ok := SplitRemoteBranch(info.Upstream); ok {
			info.Remote = rem
		}
	}
	if info.Remote == "" {
		if !r.HasRemotes(ctx) {
			info.NoRemote = true
		}
		info.Remote = r.DefaultRemote(ctx)
	}

	loadUnpushedWithoutUpstream := func() {
		var (
			logOut   string
			logErr   error
			cntOut   string
			cntErr   error
			unpushWG sync.WaitGroup
		)
		unpushWG.Add(2)
		go func() {
			defer unpushWG.Done()
			logOut, logErr = r.run(ctx, "-c", "core.quotepath=false", "log", "-n", "60", "--decorate=full", gitLogFormat, branch, "--not", "--remotes")
		}()
		go func() {
			defer unpushWG.Done()
			cntOut, cntErr = r.run(ctx, "rev-list", "--count", branch, "--not", "--remotes")
		}()
		unpushWG.Wait()

		if logErr == nil {
			info.Commits = parseGitLogRecords(logOut)
			populateCommitChildren(info.Commits)
		}
		if cntErr == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(cntOut)); convErr == nil {
				info.Ahead = n
				return
			}
		}
		info.Ahead = len(info.Commits)
	}

	if info.HasUpstream {
		var (
			countOut string
			countErr error
			logOut   string
			logErr   error
			upWG     sync.WaitGroup
		)
		upWG.Add(2)
		go func() {
			defer upWG.Done()
			countOut, countErr = r.run(ctx, "rev-list", "--left-right", "--count", branch+"..."+info.Upstream)
		}()
		go func() {
			defer upWG.Done()
			logOut, logErr = r.run(ctx, "-c", "core.quotepath=false", "log", "-n", "60", "--decorate=full", gitLogFormat, info.Upstream+".."+branch)
		}()
		upWG.Wait()

		if countErr == nil {
			fields := strings.Fields(countOut)
			if len(fields) >= 2 {
				info.Ahead, _ = strconv.Atoi(fields[0])
				info.Behind, _ = strconv.Atoi(fields[1])
			}
			if logErr == nil {
				info.Commits = parseGitLogRecords(logOut)
				populateCommitChildren(info.Commits)
			}
			return info, nil
		}
		// Upstream ref may be pruned/gone; fall back to commits not on any remote.
		loadUnpushedWithoutUpstream()
		return info, nil
	}

	loadUnpushedWithoutUpstream()
	return info, nil
}

// PushWithOptions runs `git push` with the specified flags, remote, and branch.
func (r *Repo) PushWithOptions(ctx context.Context, opts PushOptions) error {
	args := []string{"push"}
	if opts.ForceWithLease {
		args = append(args, "--force-with-lease")
	}
	if opts.PushTags {
		args = append(args, "--tags")
	}
	if opts.SetUpstream {
		args = append(args, "-u")
	}

	remote := strings.TrimSpace(opts.Remote)
	branch := strings.TrimSpace(opts.Branch)
	if strings.HasPrefix(remote, "-") {
		return fmt.Errorf("invalid remote %q", remote)
	}
	if strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid branch %q", branch)
	}
	if remote != "" || branch != "" || opts.SetUpstream {
		if branch == "" && opts.SetUpstream {
			curOut, err := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
			cur := strings.TrimSpace(curOut)
			if err != nil || cur == "" {
				return fmt.Errorf("cannot push detached HEAD with upstream tracking")
			}
			branch = cur
		}
		if remote == "" {
			if branch != "" {
				if out, err := r.run(ctx, "config", "--get", "branch."+branch+".remote"); err == nil {
					if v := strings.TrimSpace(out); v != "" {
						remote = v
					}
				}
			}
			if remote == "" {
				remote = r.DefaultRemote(ctx)
			}
		}
		args = append(args, remote)
		if branch != "" {
			args = append(args, branch)
		}
	}

	_, err := r.run(ctx, args...)
	return err
}

// PushSmart pushes the current branch to its upstream if configured, or pushes
// with `-u <DefaultRemote> <branch>` for newly created local branches.
func (r *Repo) PushSmart(ctx context.Context) error {
	if _, err := r.run(ctx, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		return r.Push(ctx)
	}
	brOut, err := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch := strings.TrimSpace(brOut)
	if err != nil || branch == "" {
		return fmt.Errorf("cannot push detached HEAD without upstream")
	}
	remote := r.DefaultRemote(ctx)
	_, err = r.run(ctx, "push", "-u", remote, branch)
	return err
}

// MergeWithOptions merges branch into HEAD, optionally passing `--no-ff` or `--squash`.
func (r *Repo) MergeWithOptions(ctx context.Context, branch string, noFF, squash bool) error {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return fmt.Errorf("branch name is empty")
	}
	args := []string{"merge"}
	if squash {
		args = append(args, "--squash")
	} else if noFF {
		args = append(args, "--no-ff")
	}
	args = append(args, branch)
	_, err := r.runWithEnv(ctx, []string{"GIT_EDITOR=true"}, args...)
	return err
}

// HeadCommitMessage returns the full commit message (%B) of HEAD.
func (r *Repo) HeadCommitMessage(ctx context.Context) (string, error) {
	out, err := r.run(ctx, "log", "-1", "--format=%B", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// UndoLastCommit performs `git reset --soft HEAD~1`, keeping all changes staged,
// and returns the undone commit's original message so callers can prefill the commit box.
func (r *Repo) UndoLastCommit(ctx context.Context) (string, error) {
	msg, err := r.HeadCommitMessage(ctx)
	if err != nil {
		return "", err
	}
	if _, err := r.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD~1"); err != nil {
		return "", fmt.Errorf("cannot undo initial root commit")
	}
	if _, err := r.run(ctx, "reset", "--soft", "HEAD~1"); err != nil {
		return "", err
	}
	return msg, nil
}

// DiscardAllUnstaged discards all unstaged working-tree edits to tracked files (`git checkout -- .`).
func (r *Repo) DiscardAllUnstaged(ctx context.Context) error {
	_, err := r.run(ctx, "checkout", "--", ".")
	return err
}

// CleanUntracked removes all untracked files and directories (`git clean -fd`).
func (r *Repo) CleanUntracked(ctx context.Context) error {
	_, err := r.run(ctx, "clean", "-fd")
	return err
}

// AddToGitIgnore appends relPath to <repo>/.gitignore if an identical entry is not already present.
func (r *Repo) AddToGitIgnore(relPath string) error {
	raw := strings.TrimSpace(relPath)
	if raw == "" || strings.ContainsAny(raw, "\x00\n\r") {
		return fmt.Errorf("invalid gitignore path %q", relPath)
	}
	p := filepath.ToSlash(raw)
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimLeft(p, "/")
	if p == "" || p == "." {
		return fmt.Errorf("gitignore path is empty")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("refusing to add escaping path %q to .gitignore", relPath)
		}
	}

	giPath := filepath.Join(r.root, ".gitignore")
	var existing string
	data, err := os.ReadFile(giPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		existing = string(data)
		for _, line := range strings.Split(existing, "\n") {
			if strings.TrimSpace(line) == p {
				return nil
			}
		}
	}

	var next string
	switch {
	case existing == "":
		next = p + "\n"
	case strings.HasSuffix(existing, "\n"):
		next = existing + p + "\n"
	default:
		next = existing + "\n" + p + "\n"
	}
	return os.WriteFile(giPath, []byte(next), 0o644)
}

// PushTag pushes a single local tag to remote (defaulting to DefaultRemote).
func (r *Repo) PushTag(ctx context.Context, remote, tag string) error {
	tag, err := validateGitArg("tag name", tag)
	if err != nil {
		return err
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = r.DefaultRemote(ctx)
	}
	if _, err := validateGitArg("remote", remote); err != nil {
		return err
	}
	_, err = r.run(ctx, "push", "--", remote, "refs/tags/"+tag)
	return err
}

// DeleteRemoteTag deletes a tag on remote (defaulting to DefaultRemote).
func (r *Repo) DeleteRemoteTag(ctx context.Context, remote, tag string) error {
	tag, err := validateGitArg("tag name", tag)
	if err != nil {
		return err
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = r.DefaultRemote(ctx)
	}
	if _, err := validateGitArg("remote", remote); err != nil {
		return err
	}
	_, err = r.run(ctx, "push", "--delete", "--", remote, "refs/tags/"+tag)
	return err
}
