package git

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Repo wraps Git CLI operations for a workspace directory. All methods are safe
// to call from background goroutines and honor context cancellation.
type Repo struct {
	root string
}

// NewRepo returns a Repo rooted at dir (resolving the git top-level if inside a subdir).
func NewRepo(dir string) *Repo {
	r := &Repo{root: dir}
	if top, err := r.run(context.Background(), "rev-parse", "--show-toplevel"); err == nil {
		top = strings.TrimSpace(top)
		if top != "" {
			r.root = top
		}
	}
	return r
}

// Root returns the repository top-level directory.
func (r *Repo) Root() string { return r.root }

// IsRepo reports whether root is inside a valid Git work tree.
func (r *Repo) IsRepo(ctx context.Context) bool {
	out, err := r.run(ctx, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

// FileStatus represents one file's Git working-tree / index status.
type FileStatus struct {
	RelPath  string
	Code     string // "M", "A", "D", "R", "?", "U"
	Staged   bool
	Unstaged bool
	Conflict bool
}

// StashEntry represents one git stash entry.
type StashEntry struct {
	ID      string
	Index   int
	Message string
	TimeAgo string
}

// StatusSnapshot holds the full sidebar Git state.
type StatusSnapshot struct {
	IsRepo    bool
	Branch    string
	Upstream  string
	Ahead     int
	Behind    int
	Merging   bool
	Conflicts []FileStatus
	Staged    []FileStatus
	Unstaged  []FileStatus
	Stashes   []StashEntry
	Ignored   map[string]bool
}

func (r *Repo) run(ctx context.Context, args ...string) (string, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.root}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

func (r *Repo) runWithStdin(ctx context.Context, stdin string, args ...string) (string, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.root}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

// Status collects branch, ahead/behind, staged, unstaged, conflicts, and stashes.
func (r *Repo) Status(ctx context.Context) StatusSnapshot {
	snap := StatusSnapshot{Ignored: make(map[string]bool)}
	if !r.IsRepo(ctx) {
		return snap
	}
	snap.IsRepo = true

	out, err := r.run(ctx, "status", "--porcelain=v2", "--branch", "--ignored=matching")
	if err != nil {
		return snap
	}

	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			snap.Branch = strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
		case strings.HasPrefix(line, "# branch.upstream "):
			snap.Upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		case strings.HasPrefix(line, "# branch.ab "):
			fields := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			for _, f := range fields {
				if strings.HasPrefix(f, "+") {
					snap.Ahead, _ = strconv.Atoi(strings.TrimPrefix(f, "+"))
				} else if strings.HasPrefix(f, "-") {
					snap.Behind, _ = strconv.Atoi(strings.TrimPrefix(f, "-"))
				}
			}
		case strings.HasPrefix(line, "u "):
			// Unmerged (conflict) entry: u <xy> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
			parts := strings.SplitN(line, " ", 11)
			if len(parts) == 11 {
				snap.Merging = true
				snap.Conflicts = append(snap.Conflicts, FileStatus{
					RelPath:  filepath.ToSlash(parts[10]),
					Code:     "U",
					Conflict: true,
				})
			}
		case strings.HasPrefix(line, "1 "):
			// Ordinary changed entry: 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
			parts := strings.SplitN(line, " ", 9)
			if len(parts) == 9 {
				xy := parts[1]
				p := filepath.ToSlash(parts[8])
				if len(xy) >= 2 {
					if xy[0] != '.' {
						snap.Staged = append(snap.Staged, FileStatus{RelPath: p, Code: string(xy[0]), Staged: true})
					}
					if xy[1] != '.' {
						snap.Unstaged = append(snap.Unstaged, FileStatus{RelPath: p, Code: string(xy[1]), Unstaged: true})
					}
				}
			}
		case strings.HasPrefix(line, "2 "):
			// Renamed/copied entry: 2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path>\t<origPath>
			parts := strings.SplitN(line, " ", 10)
			if len(parts) == 10 {
				xy := parts[1]
				p := parts[9]
				if tab := strings.IndexByte(p, '\t'); tab >= 0 {
					p = p[:tab]
				}
				p = filepath.ToSlash(p)
				if len(xy) >= 2 {
					if xy[0] != '.' {
						snap.Staged = append(snap.Staged, FileStatus{RelPath: p, Code: "R", Staged: true})
					}
					if xy[1] != '.' {
						snap.Unstaged = append(snap.Unstaged, FileStatus{RelPath: p, Code: string(xy[1]), Unstaged: true})
					}
				}
			}
		case strings.HasPrefix(line, "? "):
			p := strings.TrimSuffix(filepath.ToSlash(strings.TrimPrefix(line, "? ")), "/")
			snap.Unstaged = append(snap.Unstaged, FileStatus{RelPath: p, Code: "U", Unstaged: true})
		case strings.HasPrefix(line, "! "):
			p := strings.TrimSuffix(filepath.ToSlash(strings.TrimPrefix(line, "! ")), "/")
			if p != "" {
				snap.Ignored[p] = true
			}
		}
	}

	snap.Stashes = r.StashList(ctx)
	return snap
}

func (r *Repo) Stage(ctx context.Context, relPaths ...string) error {
	args := append([]string{"add", "--"}, relPaths...)
	_, err := r.run(ctx, args...)
	return err
}

func (r *Repo) StageAll(ctx context.Context) error {
	_, err := r.run(ctx, "add", "-A")
	return err
}

func (r *Repo) Unstage(ctx context.Context, relPaths ...string) error {
	args := append([]string{"reset", "HEAD", "--"}, relPaths...)
	_, err := r.run(ctx, args...)
	return err
}

func (r *Repo) UnstageAll(ctx context.Context) error {
	_, err := r.run(ctx, "reset", "HEAD")
	return err
}

func (r *Repo) Discard(ctx context.Context, relPath string) error {
	// For tracked files restore from index; for untracked files clean -f.
	if _, err := r.run(ctx, "checkout", "--", relPath); err != nil {
		_, err2 := r.run(ctx, "clean", "-f", "--", relPath)
		return err2
	}
	return nil
}

func (r *Repo) Commit(ctx context.Context, msg string, amend bool) error {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return fmt.Errorf("commit message is empty")
	}
	args := []string{"commit", "-m", msg}
	if amend {
		args = append(args, "--amend")
	}
	_, err := r.run(ctx, args...)
	return err
}

func (r *Repo) StashList(ctx context.Context) []StashEntry {
	out, err := r.run(ctx, "stash", "list", "--format=%gd\t%cr\t%s")
	if err != nil {
		return nil
	}
	var list []StashEntry
	for idx, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		list = append(list, StashEntry{
			ID:      parts[0],
			Index:   idx,
			TimeAgo: parts[1],
			Message: parts[2],
		})
	}
	return list
}

func (r *Repo) StashSave(ctx context.Context, msg string) error {
	args := []string{"stash", "push", "-u"}
	if strings.TrimSpace(msg) != "" {
		args = append(args, "-m", strings.TrimSpace(msg))
	}
	_, err := r.run(ctx, args...)
	return err
}

func (r *Repo) StashPop(ctx context.Context, id string) error {
	if id == "" {
		id = "stash@{0}"
	}
	_, err := r.run(ctx, "stash", "pop", id)
	return err
}

func (r *Repo) StashApply(ctx context.Context, id string) error {
	if id == "" {
		id = "stash@{0}"
	}
	_, err := r.run(ctx, "stash", "apply", id)
	return err
}

func (r *Repo) StashDrop(ctx context.Context, id string) error {
	if id == "" {
		id = "stash@{0}"
	}
	_, err := r.run(ctx, "stash", "drop", id)
	return err
}

func (r *Repo) Fetch(ctx context.Context) error {
	_, err := r.run(ctx, "fetch", "--all", "--prune")
	return err
}

func (r *Repo) Pull(ctx context.Context) error {
	_, err := r.run(ctx, "pull")
	return err
}

func (r *Repo) Push(ctx context.Context) error {
	_, err := r.run(ctx, "push")
	return err
}

func (r *Repo) CherryPick(ctx context.Context, sha string) error {
	_, err := r.run(ctx, "cherry-pick", sha)
	return err
}
