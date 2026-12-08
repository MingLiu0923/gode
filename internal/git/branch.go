package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BranchInfo describes a local or remote Git branch.
type BranchInfo struct {
	Name         string
	Upstream     string
	TimeAgo      string
	Ahead        int
	Behind       int
	UpstreamGone bool
	Current      bool
	Remote       bool
}

// WorktreeInfo describes one git worktree entry, enriched with dirty & ahead/behind stats.
type WorktreeInfo struct {
	Path       string
	Name       string
	Branch     string
	HeadSHA    string
	Main       bool
	Detached   bool
	Locked     bool
	Prunable   bool
	DirtyCount int
	Ahead      int
	Behind     int
}

// PrefixNode builds Winc's '/' prefix-grouped Branch Tree (view/git/log/branches.rs).
type PrefixNode struct {
	Name     string
	FullPath string
	Dirs     []*PrefixNode
	Leaves   []PrefixLeaf
}

// PrefixLeaf is a concrete branch name at the tip of a prefix group.
type PrefixLeaf struct {
	Leaf string
	Full string
}

// Branches returns local branches, remote branches, tags, and worktrees.
func (r *Repo) Branches(ctx context.Context) (local []BranchInfo, remote []BranchInfo, tags []string, worktrees []WorktreeInfo) {
	if out, err := r.run(ctx, "for-each-ref", "--sort=-committerdate",
		"--format=%(HEAD)\t%(refname:short)\t%(upstream:short)\t%(committerdate:relative)\t%(upstream:track,nobracket)",
		"refs/heads"); err == nil {
		for _, line := range strings.Split(strings.TrimRight(out, "\r\n"), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 5)
			if len(parts) < 4 {
				continue
			}
			var ahead, behind int
			var gone bool
			if len(parts) >= 5 {
				ahead, behind, gone = parseUpstreamTrack(parts[4])
			}
			local = append(local, BranchInfo{
				Current:      strings.TrimSpace(parts[0]) == "*",
				Name:         parts[1],
				Upstream:     parts[2],
				TimeAgo:      shortenRelTime(parts[3]),
				Ahead:        ahead,
				Behind:       behind,
				UpstreamGone: gone,
			})
		}
	}

	if out, err := r.run(ctx, "for-each-ref", "--sort=-committerdate",
		"--format=%(refname:short)\t%(committerdate:relative)",
		"refs/remotes"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) < 2 || strings.HasSuffix(parts[0], "/HEAD") {
				continue
			}
			remote = append(remote, BranchInfo{
				Name:    parts[0],
				TimeAgo: shortenRelTime(parts[1]),
				Remote:  true,
			})
		}
	}

	if out, err := r.run(ctx, "tag", "--sort=-creatordate"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if line != "" {
				tags = append(tags, line)
				if len(tags) >= 30 {
					break
				}
			}
		}
	}

	worktrees = r.Worktrees(ctx)
	return local, remote, tags, worktrees
}

// Worktrees parses `git worktree list --porcelain` and enriches each active worktree
// with DirtyCount, Ahead, and Behind counts.
func (r *Repo) Worktrees(ctx context.Context) []WorktreeInfo {
	out, err := r.run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil
	}
	var list []WorktreeInfo
	var cur *WorktreeInfo
	bare := false
	flush := func() {
		if cur != nil {
			if !bare {
				list = append(list, *cur)
			}
			cur = nil
			bare = false
		}
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			p := strings.TrimPrefix(line, "worktree ")
			cur = &WorktreeInfo{
				Path: p,
				Name: filepath.Base(p),
				Main: len(list) == 0,
			}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			cur.HeadSHA = shortSHA(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			b := strings.TrimPrefix(line, "branch ")
			b = strings.TrimPrefix(b, "refs/heads/")
			cur.Branch = b
		case line == "detached":
			cur.Detached = true
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.Locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		case line == "bare":
			bare = true
		}
	}
	flush()

	if len(list) == 0 {
		return list
	}

	// Enrich each active worktree with DirtyCount / Ahead / Behind concurrently.
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
	}
	var wg sync.WaitGroup
	for i := range list {
		if list[i].Prunable {
			continue
		}
		if info, sErr := os.Stat(list[i].Path); sErr != nil || !info.IsDir() {
			continue
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			dirty, ahead, behind := quickWorktreeStats(ctx, list[idx].Path)
			list[idx].DirtyCount = dirty
			list[idx].Ahead = ahead
			list[idx].Behind = behind
		}(i)
	}
	wg.Wait()
	return list
}

func quickWorktreeStats(ctx context.Context, wtPath string) (dirty, ahead, behind int) {
	cmd := exec.CommandContext(ctx, "git", "-C", wtPath, "status", "--porcelain=v2", "--branch")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return 0, 0, 0
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.ab "):
			for _, f := range strings.Fields(strings.TrimPrefix(line, "# branch.ab ")) {
				if strings.HasPrefix(f, "+") {
					ahead, _ = strconv.Atoi(strings.TrimPrefix(f, "+"))
				} else if strings.HasPrefix(f, "-") {
					behind, _ = strconv.Atoi(strings.TrimPrefix(f, "-"))
				}
			}
		case strings.HasPrefix(line, "1 "),
			strings.HasPrefix(line, "2 "),
			strings.HasPrefix(line, "u "),
			strings.HasPrefix(line, "? "):
			dirty++
		}
	}
	return dirty, ahead, behind
}

func (r *Repo) Checkout(ctx context.Context, branch string) error {
	// The trailing "--" forces branch to be a revision: a missing branch must
	// never be reinterpreted as a path whose edits checkout would discard.
	_, err := r.run(ctx, "checkout", branch, "--")
	return err
}

// SplitRemoteBranch splits a remote-tracking ref like "origin/feat/foo" into
// ("origin", "feat/foo", true).
func SplitRemoteBranch(remoteRef string) (remote, branch string, ok bool) {
	remoteRef = strings.TrimSpace(remoteRef)
	idx := strings.IndexByte(remoteRef, '/')
	if idx <= 0 || idx >= len(remoteRef)-1 {
		return "", "", false
	}
	return remoteRef[:idx], remoteRef[idx+1:], true
}

// CheckoutRemote checks out a remote-tracking branch (e.g. "origin/feat/foo")
// as a local tracking branch. If a local branch of the same short name already
// exists it checks that out; otherwise it runs `git checkout -t <remoteRef>`.
func (r *Repo) CheckoutRemote(ctx context.Context, remoteRef string) error {
	_, localName, ok := SplitRemoteBranch(remoteRef)
	if !ok {
		return fmt.Errorf("invalid remote branch %q", remoteRef)
	}
	if _, err := r.run(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+localName); err == nil {
		return r.Checkout(ctx, localName)
	}
	_, err := r.run(ctx, "checkout", "-t", remoteRef)
	return err
}

// CheckoutAndRebaseOnto switches to target and rebases it onto onto (IDEA's
// "Checkout and Rebase onto Current").
func (r *Repo) CheckoutAndRebaseOnto(ctx context.Context, target, onto string) error {
	target = strings.TrimSpace(target)
	onto = strings.TrimSpace(onto)
	if target == "" || onto == "" {
		return fmt.Errorf("branch names must be non-empty")
	}
	if err := r.Checkout(ctx, target); err != nil {
		return err
	}
	return r.Rebase(ctx, onto)
}

// UpdateBranch updates a local branch from its upstream: if it is the active
// branch it runs `git pull`, otherwise it fast-forwards it in place via
// `git fetch <remote> <remoteBranch>:<branch>` without switching HEAD.
func (r *Repo) UpdateBranch(ctx context.Context, branch string) error {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return fmt.Errorf("branch name is empty")
	}
	if cur, err := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil && strings.TrimSpace(cur) == branch {
		return r.Pull(ctx)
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
	if !ok {
		return fmt.Errorf("invalid upstream %q", upstream)
	}
	_, err = r.run(ctx, "fetch", remote, remoteBranch+":"+branch)
	return err
}

// PushBranch pushes a local branch to its configured upstream remote (or
// "origin" if none is configured), setting upstream tracking with -u.
func (r *Repo) PushBranch(ctx context.Context, branch string) error {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return fmt.Errorf("branch name is empty")
	}
	remote := "origin"
	if out, err := r.run(ctx, "config", "--get", "branch."+branch+".remote"); err == nil {
		if v := strings.TrimSpace(out); v != "" {
			remote = v
		}
	}
	_, err := r.run(ctx, "push", "-u", remote, branch)
	return err
}

// DeleteRemoteBranch deletes a remote branch (`git push <remote> --delete <branch>`).
func (r *Repo) DeleteRemoteBranch(ctx context.Context, remoteRef string) error {
	remote, branch, ok := SplitRemoteBranch(remoteRef)
	if !ok {
		return fmt.Errorf("invalid remote branch %q", remoteRef)
	}
	_, err := r.run(ctx, "push", remote, "--delete", branch)
	return err
}

func parseUpstreamTrack(track string) (ahead, behind int, gone bool) {
	for _, part := range strings.Split(track, ",") {
		part = strings.TrimSpace(part)
		switch {
		case part == "gone":
			gone = true
		case strings.HasPrefix(part, "ahead "):
			ahead, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "ahead ")))
		case strings.HasPrefix(part, "behind "):
			behind, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "behind ")))
		}
	}
	return ahead, behind, gone
}

func (r *Repo) CreateBranch(ctx context.Context, name, base string, checkout bool) error {
	if checkout {
		args := []string{"checkout", "-b", name}
		if strings.TrimSpace(base) != "" {
			args = append(args, base)
		}
		_, err := r.run(ctx, args...)
		return err
	}
	args := []string{"branch", name}
	if strings.TrimSpace(base) != "" {
		args = append(args, base)
	}
	_, err := r.run(ctx, args...)
	return err
}

func (r *Repo) CreateWorktree(ctx context.Context, dirPath, branch, base string) error {
	args := []string{"worktree", "add", "-b", branch, dirPath}
	if strings.TrimSpace(base) != "" {
		args = append(args, base)
	}
	_, err := r.run(ctx, args...)
	return err
}

// RemoveWorktree removes a linked worktree at path (passing --force when force is true).
func (r *Repo) RemoveWorktree(ctx context.Context, path string, force bool) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return fmt.Errorf("worktree path is empty")
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, p)
	_, err := r.run(ctx, args...)
	return err
}

// PruneWorktrees removes stale administrative files for deleted worktrees.
func (r *Repo) PruneWorktrees(ctx context.Context) error {
	_, err := r.run(ctx, "worktree", "prune")
	return err
}

// Merge attempts to merge branch into HEAD. If conflicts occur, err is non-nil
// and Status() will immediately report Conflicts.
func (r *Repo) Merge(ctx context.Context, branch string) error {
	_, err := r.run(ctx, "merge", branch)
	return err
}

func (r *Repo) DeleteBranch(ctx context.Context, branch string) error {
	_, err := r.run(ctx, "branch", "-d", branch)
	return err
}

// ForceDeleteBranch deletes a local branch even if it has unmerged commits (`git branch -D`).
func (r *Repo) ForceDeleteBranch(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("branch name is empty")
	}
	_, err := r.run(ctx, "branch", "-D", name)
	return err
}

// RenameBranch renames local branch oldName to newName (`git branch -m`).
func (r *Repo) RenameBranch(ctx context.Context, oldName, newName string) error {
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" || newName == "" {
		return fmt.Errorf("branch names must be non-empty")
	}
	_, err := r.run(ctx, "branch", "-m", oldName, newName)
	return err
}

// CreateTag creates a lightweight tag (when message is empty) or annotated tag (when message is non-empty)
// pointing to ref (or HEAD if ref is empty).
func (r *Repo) CreateTag(ctx context.Context, name, ref, message string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("tag name is empty")
	}
	ref = strings.TrimSpace(ref)
	msg := strings.TrimSpace(message)
	var args []string
	if msg != "" {
		args = []string{"tag", "-a", name, "-m", msg}
	} else {
		args = []string{"tag", name}
	}
	if ref != "" {
		args = append(args, ref)
	}
	_, err := r.run(ctx, args...)
	return err
}

// DeleteTag deletes a local tag (`git tag -d`).
func (r *Repo) DeleteTag(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("tag name is empty")
	}
	_, err := r.run(ctx, "tag", "-d", name)
	return err
}

// BuildPrefixTree groups branch names by '/' prefixes into a sorted tree (Winc Branch Tree).
func BuildPrefixTree(names []string) *PrefixNode {
	type tmpNode struct {
		name     string
		fullPath string
		dirs     map[string]*tmpNode
		leaves   []PrefixLeaf
	}
	root := &tmpNode{dirs: map[string]*tmpNode{}}
	for _, full := range names {
		parts := strings.Split(full, "/")
		cur := root
		accum := ""
		for i := 0; i < len(parts)-1; i++ {
			if accum == "" {
				accum = parts[i]
			} else {
				accum += "/" + parts[i]
			}
			next, ok := cur.dirs[parts[i]]
			if !ok {
				next = &tmpNode{name: parts[i], fullPath: accum, dirs: map[string]*tmpNode{}}
				cur.dirs[parts[i]] = next
			}
			cur = next
		}
		cur.leaves = append(cur.leaves, PrefixLeaf{Leaf: parts[len(parts)-1], Full: full})
	}

	var toPublic func(n *tmpNode) *PrefixNode
	toPublic = func(n *tmpNode) *PrefixNode {
		p := &PrefixNode{Name: n.name, FullPath: n.fullPath, Leaves: n.leaves}
		keys := make([]string, 0, len(n.dirs))
		for k := range n.dirs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p.Dirs = append(p.Dirs, toPublic(n.dirs[k]))
		}
		return p
	}
	return toPublic(root)
}

func shortenRelTime(s string) string {
	s = strings.TrimSpace(s)
	repl := []struct{ old, nw string }{
		{" seconds ago", "s"},
		{" second ago", "s"},
		{" minutes ago", "m"},
		{" minute ago", "m"},
		{" hours ago", "h"},
		{" hour ago", "h"},
		{" days ago", "d"},
		{" day ago", "d"},
		{" weeks ago", "w"},
		{" week ago", "w"},
		{" months ago", "mo"},
		{" month ago", "mo"},
		{" years ago", "y"},
		{" year ago", "y"},
	}
	for _, x := range repl {
		if strings.HasSuffix(s, x.old) {
			return strings.TrimSuffix(s, x.old) + x.nw
		}
	}
	return s
}
