package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CommandRepository is a read-only snapshot for one permission request.
// The active editor's repository and its cached status are unrelated.
type CommandRepository struct {
	Root, GitDir, Branch string
}

var errCommandScope = errors.New("cannot verify Git command scope")

// InspectCommandRepository resolves the actual worktree (including linked
// worktrees) and refuses ambiguous, detached or in-progress operations.
func InspectCommandRepository(ctx context.Context, dir string) (CommandRepository, error) {
	var s CommandRepository
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_GLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
		if os.Getenv(key) != "" {
			return s, errCommandScope
		}
	}
	r := &Repo{root: dir}
	out, err := r.run(ctx, "rev-parse", "--show-toplevel", "--absolute-git-dir")
	if err != nil {
		return s, err
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(out, "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 2 || !filepath.IsAbs(lines[0]) || !filepath.IsAbs(lines[1]) {
		return s, errCommandScope
	}
	if s.Root, err = filepath.EvalSymlinks(lines[0]); err != nil {
		return s, err
	}
	if s.GitDir, err = filepath.EvalSymlinks(lines[1]); err != nil {
		return s, err
	}
	ref, err := r.run(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
		return s, errCommandScope
	}
	s.Branch = strings.TrimPrefix(strings.TrimSuffix(strings.TrimSuffix(ref, "\n"), "\r"), "refs/heads/")
	if s.Branch == "" || strings.ContainsAny(s.Branch, "\r\n") {
		return s, errCommandScope
	}
	for _, marker := range []string{"index.lock", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_START"} {
		if _, err := os.Lstat(filepath.Join(s.GitDir, marker)); !os.IsNotExist(err) {
			return s, errCommandScope
		}
	}
	return s, nil
}

// CheckStagePaths rejects paths that replace an indexed directory with a
// file (or vice versa), symlinks, submodules and merge conflicts. --killed
// prints bare paths for file/directory collisions, not normal stage records.
func (s CommandRepository) CheckStagePaths(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return errCommandScope
	}
	r := &Repo{root: s.Root}
	args := append([]string{"ls-files", "--stage", "--killed", "-z", "--"}, paths...)
	raw, err := r.run(ctx, args...)
	if err != nil {
		return err
	}
	for raw != "" {
		line, rest, ok := strings.Cut(raw, "\x00")
		if !ok {
			return errCommandScope
		}
		meta, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || fields[2] != "0" || !regularCommandMode(fields[0]) || !slices.Contains(paths, name) {
			return errCommandScope
		}
		raw = rest
	}
	return nil
}

func regularCommandMode(mode string) bool { return mode == "100644" || mode == "100755" }

// StagedCommandPaths reads the complete index delta at approval time. NUL
// delimiters avoid Git quoting ambiguities. A rename exposes its deletion,
// and deletes, conflicts, submodules and symlinks all require manual review.
func (s CommandRepository) StagedCommandPaths(ctx context.Context) ([]string, error) {
	r := &Repo{root: s.Root}
	raw, err := r.run(ctx, "diff", "--cached", "--raw", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--")
	if err != nil {
		return nil, err
	}
	var files []string
	for raw != "" {
		meta, rest, ok := strings.Cut(raw, "\x00")
		if !ok || !strings.HasPrefix(meta, ":") {
			return nil, errCommandScope
		}
		fields := strings.Fields(meta[1:])
		if len(fields) != 5 || !regularCommandMode(fields[1]) || !(fields[4] == "M" && regularCommandMode(fields[0]) || fields[4] == "A" && fields[0] == "000000") {
			return nil, errCommandScope
		}
		name, rest, ok := strings.Cut(rest, "\x00")
		if !ok || name == "" {
			return nil, errCommandScope
		}
		files = append(files, name)
		raw = rest
	}
	return files, nil
}
