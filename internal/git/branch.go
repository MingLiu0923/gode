package git

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
)

// BranchInfo describes a local or remote Git branch.
type BranchInfo struct {
	Name     string
	Upstream string
	TimeAgo  string
	Current  bool
	Remote   bool
}

// WorktreeInfo describes one git worktree entry.
type WorktreeInfo struct {
	Path   string
	Name   string
	Branch string
	Main   bool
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
		"--format=%(HEAD)\t%(refname:short)\t%(upstream:short)\t%(committerdate:relative)",
		"refs/heads"); err == nil {
		for _, line := range strings.Split(strings.TrimRight(out, "\r\n"), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 4)
			if len(parts) < 4 {
				continue
			}
			local = append(local, BranchInfo{
				Current:  strings.TrimSpace(parts[0]) == "*",
				Name:     parts[1],
				Upstream: parts[2],
				TimeAgo:  shortenRelTime(parts[3]),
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

// Worktrees parses `git worktree list --porcelain`.
func (r *Repo) Worktrees(ctx context.Context) []WorktreeInfo {
	out, err := r.run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil
	}
	var list []WorktreeInfo
	var cur *WorktreeInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if cur != nil {
				list = append(list, *cur)
				cur = nil
			}
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			p := strings.TrimPrefix(line, "worktree ")
			cur = &WorktreeInfo{
				Path: p,
				Name: filepath.Base(p),
				Main: len(list) == 0,
			}
		} else if cur != nil && strings.HasPrefix(line, "branch ") {
			b := strings.TrimPrefix(line, "branch ")
			b = strings.TrimPrefix(b, "refs/heads/")
			cur.Branch = b
		}
	}
	if cur != nil {
		list = append(list, *cur)
	}
	return list
}

func (r *Repo) Checkout(ctx context.Context, branch string) error {
	_, err := r.run(ctx, "checkout", branch)
	return err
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
