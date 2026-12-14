package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

func prFetchEnv() []string {
	return []string{
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GCM_INTERACTIVE=never",
	}
}

// FetchPRRefs fetches a pull request's head (and optionally base) into isolated
// internal refs under refs/gode-pr/<remote>/<number>/ without ever modifying
// HEAD, the Git index, or the working tree.
//
// It first fetches +refs/pull/<number>/head:refs/gode-pr/<remote>/<number>/head
// and falls back to +refs/heads/<headBranch> if the PR ref is unavailable on
// the remote and headBranch is non-empty.
//
// If baseBranch is non-empty, it attempts a non-fatal fetch into
// refs/gode-pr/<remote>/<number>/base, falling back to
// refs/remotes/<remote>/<baseBranch> or refs/heads/<baseBranch> when present.
func (r *Repo) FetchPRRefs(ctx context.Context, remote string, number int, baseBranch, headBranch string) (baseRef, headRef string, err error) {
	if number <= 0 {
		return "", "", fmt.Errorf("invalid pull request number %d", number)
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = r.DefaultRemote(ctx)
	}
	if remote == "" {
		remote = "origin"
	}
	remote, err = validateGitArg("remote", remote)
	if err != nil {
		return "", "", err
	}

	headTarget := fmt.Sprintf("refs/gode-pr/%s/%d/head", remote, number)
	baseTarget := fmt.Sprintf("refs/gode-pr/%s/%d/base", remote, number)
	env := prFetchEnv()

	prHeadSpec := fmt.Sprintf("+refs/pull/%d/head:%s", number, headTarget)
	_, fetchErr := r.runWithEnv(ctx, env, "fetch", "--no-tags", "--force", remote, prHeadSpec)
	if fetchErr != nil {
		hb := strings.TrimPrefix(strings.TrimSpace(headBranch), "refs/heads/")
		if hb == "" {
			return "", "", fetchErr
		}
		validHead, vErr := validateGitArg("head branch", hb)
		if vErr != nil {
			return "", "", fetchErr
		}
		branchSpec := fmt.Sprintf("+refs/heads/%s:%s", validHead, headTarget)
		if _, fbErr := r.runWithEnv(ctx, env, "fetch", "--no-tags", "--force", remote, branchSpec); fbErr != nil {
			return "", "", fmt.Errorf("fetch PR #%d head failed (%v); fallback branch %q failed: %w", number, fetchErr, validHead, fbErr)
		}
	}
	headRef = headTarget

	bb := strings.TrimPrefix(strings.TrimSpace(baseBranch), "refs/heads/")
	if bb != "" {
		if validBase, vErr := validateGitArg("base branch", bb); vErr == nil {
			baseSpec := fmt.Sprintf("+refs/heads/%s:%s", validBase, baseTarget)
			if _, bErr := r.runWithEnv(ctx, env, "fetch", "--no-tags", "--force", remote, baseSpec); bErr == nil {
				baseRef = baseTarget
			} else if remRef := "refs/remotes/" + remote + "/" + validBase; r.refExists(ctx, remRef) {
				baseRef = remRef
			} else if localRef := "refs/heads/" + validBase; r.refExists(ctx, localRef) {
				baseRef = localRef
			}
		}
	}

	return baseRef, headRef, nil
}

func (r *Repo) mergeBaseDiffOutput(ctx context.Context, baseRef, headRef string, ignoreWS bool) (string, error) {
	baseRef, err := validateGitArg("base ref", baseRef)
	if err != nil {
		return "", err
	}
	headRef, err = validateGitArg("head ref", headRef)
	if err != nil {
		return "", err
	}
	args := []string{"-c", "core.quotepath=false", "diff", "-U3", "-M", "--no-color"}
	if ignoreWS {
		args = append(args, "-w")
	}
	env := []string{"GIT_OPTIONAL_LOCKS=0"}

	threeDot := append(append([]string(nil), args...), baseRef+"..."+headRef, "--")
	out, err := r.runWithEnv(ctx, env, threeDot...)
	if err != nil {
		// Fall back to 2-dot diff if the refs have unrelated histories (no merge base).
		twoDot := append(append([]string(nil), args...), baseRef+".."+headRef, "--")
		out2, err2 := r.runWithEnv(ctx, env, twoDot...)
		if err2 != nil {
			return "", err
		}
		out = out2
	}
	return out, nil
}

// CompareMergeBaseDiff returns parsed per-file diffs for the merge-base
// comparison `<baseRef>...<headRef>` (falling back to `<baseRef>..<headRef>`
// when histories are unrelated).
func (r *Repo) CompareMergeBaseDiff(ctx context.Context, baseRef, headRef string, ignoreWS bool) ([]FileDiffData, error) {
	out, err := r.mergeBaseDiffOutput(ctx, baseRef, headRef, ignoreWS)
	if err != nil {
		return nil, err
	}
	return parseMultiFileDiff(out, false), nil
}

// RawMergeBaseDiff returns the raw unified diff text for `<baseRef>...<headRef>`
// (falling back to `<baseRef>..<headRef>` on unrelated histories) with UTF-8 safe
// truncation when maxBytes > 0.
func (r *Repo) RawMergeBaseDiff(ctx context.Context, baseRef, headRef string, maxBytes int) (string, error) {
	out, err := r.mergeBaseDiffOutput(ctx, baseRef, headRef, false)
	if err != nil {
		return "", err
	}
	if maxBytes > 0 {
		out = truncateUTF8(out, maxBytes)
	}
	return out, nil
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// BranchCommitsBetween returns commits reachable from headRef but not baseRef
// (`git log baseRef..headRef`), up to limit (default 100 when limit <= 0).
func (r *Repo) BranchCommitsBetween(ctx context.Context, baseRef, headRef string, limit int) ([]Commit, error) {
	baseRef, err := validateGitArg("base ref", baseRef)
	if err != nil {
		return nil, err
	}
	headRef, err = validateGitArg("head ref", headRef)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	out, err := r.runWithEnv(
		ctx,
		[]string{"GIT_OPTIONAL_LOCKS=0"},
		"-c", "core.quotepath=false",
		"log", "-n", strconv.Itoa(limit), "--decorate=full", gitLogFormat,
		baseRef+".."+headRef,
	)
	if err != nil {
		return nil, err
	}
	commits := parseGitLogRecords(out)
	populateCommitChildren(commits)
	return commits, nil
}

func normalizePRFileStatus(status, relPath, prevPath string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "added", "a":
		return "A"
	case "removed", "deleted", "d":
		return "D"
	case "renamed", "r":
		return "R"
	case "copied", "c":
		return "A"
	case "untracked", "u":
		return "U"
	case "modified", "changed", "m":
		return "M"
	default:
		if prevPath != "" && prevPath != relPath {
			return "R"
		}
		return "M"
	}
}

// ParsePRDiffPatch converts a Git hosting API per-file patch string (typically
// starting directly at `@@ ... @@` without a `diff --git` header) into a full
// FileDiffData by synthesizing the diff header and delegating to parseMultiFileDiff.
func ParsePRDiffPatch(path, previousPath, status, patch string) FileDiffData {
	rel := filepath.ToSlash(strings.TrimSpace(path))
	prev := filepath.ToSlash(strings.TrimSpace(previousPath))
	if rel == "" && prev != "" {
		rel = prev
	}
	normStatus := normalizePRFileStatus(status, rel, prev)
	normPatch := strings.ReplaceAll(patch, "\r\n", "\n")

	if strings.HasPrefix(strings.TrimSpace(normPatch), "diff --git ") {
		if files := parseMultiFileDiff(normPatch, false); len(files) > 0 {
			res := files[0]
			if res.RelPath == "" {
				res.RelPath = rel
			}
			if res.OldPath == "" && prev != "" && prev != rel {
				res.OldPath = prev
			}
			if strings.TrimSpace(status) != "" {
				res.Status = normStatus
			}
			return res
		}
	}

	if rel == "" {
		return FileDiffData{
			OldPath: prev,
			Status:  normStatus,
		}
	}

	oldHeader := rel
	if normStatus == "R" && prev != "" {
		oldHeader = prev
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "diff --git a/%s b/%s\n", oldHeader, rel)
	switch normStatus {
	case "A":
		sb.WriteString("new file mode 100644\n")
		sb.WriteString("--- /dev/null\n")
		fmt.Fprintf(&sb, "+++ b/%s\n", rel)
	case "D":
		sb.WriteString("deleted file mode 100644\n")
		fmt.Fprintf(&sb, "--- a/%s\n", oldHeader)
		sb.WriteString("+++ /dev/null\n")
	case "R":
		if oldHeader != "" {
			fmt.Fprintf(&sb, "rename from %s\n", oldHeader)
		}
		fmt.Fprintf(&sb, "rename to %s\n", rel)
		fmt.Fprintf(&sb, "--- a/%s\n", oldHeader)
		fmt.Fprintf(&sb, "+++ b/%s\n", rel)
	default:
		fmt.Fprintf(&sb, "--- a/%s\n", oldHeader)
		fmt.Fprintf(&sb, "+++ b/%s\n", rel)
	}

	if strings.TrimSpace(normPatch) != "" {
		body := strings.TrimLeft(normPatch, "\n")
		sb.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			sb.WriteByte('\n')
		}
	}

	if files := parseMultiFileDiff(sb.String(), false); len(files) > 0 {
		res := files[0]
		if res.RelPath == "" {
			res.RelPath = rel
		}
		if res.OldPath == "" && prev != "" && prev != rel {
			res.OldPath = prev
		}
		if normStatus != "" {
			res.Status = normStatus
		}
		return res
	}

	return FileDiffData{
		RelPath: rel,
		OldPath: prev,
		Status:  normStatus,
	}
}

// ApplySuggestionToFile replaces 1-based inclusive line range [startLine, endLine]
// in relPath with newSnippet. It verifies the path stays within the repository
// root (including after symlink resolution), validates line bounds, preserves
// LF/CRLF line endings and trailing newline presence, and writes atomically.
func (r *Repo) ApplySuggestionToFile(relPath string, startLine, endLine int, newSnippet string) error {
	if startLine < 1 || endLine < startLine {
		return fmt.Errorf("invalid suggestion line range %d..%d", startLine, endLine)
	}
	abs, err := safeRepoFilePath(r.root, relPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("target %q is not a regular file", relPath)
	}

	writePath := abs
	if evalAbs, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		evalRoot := CanonicalPath(r.root)
		if evalRoot != "" {
			relCheck, rErr := filepath.Rel(evalRoot, evalAbs)
			if rErr != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
				return fmt.Errorf("path %q resolves outside repository root", relPath)
			}
		}
		writePath = evalAbs
	}

	data, err := os.ReadFile(writePath)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("suggestion line range %d..%d out of bounds (file is empty)", startLine, endLine)
	}

	lineEnding := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		lineEnding = "\r\n"
	}
	hasTrailingNewline := bytes.HasSuffix(data, []byte("\n"))

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if hasTrailingNewline {
		text = strings.TrimSuffix(text, "\n")
	}
	lines := strings.Split(text, "\n")
	if endLine > len(lines) {
		return fmt.Errorf("suggestion line range %d..%d out of bounds (file has %d lines)", startLine, endLine, len(lines))
	}

	var replacement []string
	if newSnippet != "" {
		norm := strings.ReplaceAll(newSnippet, "\r\n", "\n")
		norm = strings.TrimSuffix(norm, "\n")
		replacement = strings.Split(norm, "\n")
	}

	updated := make([]string, 0, len(lines)-(endLine-startLine+1)+len(replacement))
	updated = append(updated, lines[:startLine-1]...)
	updated = append(updated, replacement...)
	updated = append(updated, lines[endLine:]...)

	var out string
	if len(updated) > 0 {
		out = strings.Join(updated, lineEnding)
		if hasTrailingNewline {
			out += lineEnding
		}
	}

	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	return writeFileAtomicGit(writePath, []byte(out), perm)
}

func writeFileAtomicGit(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".gode-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (r *Repo) revParseCommit(ctx context.Context, ref string) string {
	out, err := r.run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (r *Repo) isBranchCheckedOutInWorktree(ctx context.Context, branch string) bool {
	out, err := r.run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	want := "branch refs/heads/" + branch
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// CreatePRWorktree ensures the pull request head ref is fetched and creates a
// linked worktree at dirPath. For same-repo PRs whose headBranch is not already
// checked out in another worktree, it checks out/tracks headBranch; for fork PRs
// or already-checked-out/divergent local branches, it creates a detached worktree
// at the fetched PR head ref. Returns the canonical path of the created worktree.
func (r *Repo) CreatePRWorktree(ctx context.Context, dirPath, remote string, number int, headBranch string) (string, error) {
	dirPath = strings.TrimSpace(dirPath)
	if dirPath == "" {
		return "", fmt.Errorf("worktree directory path is empty")
	}
	absDir := dirPath
	if !filepath.IsAbs(absDir) {
		absDir = filepath.Join(r.root, absDir)
	}
	absDir = filepath.Clean(absDir)

	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = r.DefaultRemote(ctx)
	}
	if remote == "" {
		remote = "origin"
	}

	_, headRef, err := r.FetchPRRefs(ctx, remote, number, "", headBranch)
	if err != nil {
		return "", err
	}

	prHeadSHA := r.revParseCommit(ctx, headRef)
	hb := strings.TrimPrefix(strings.TrimSpace(headBranch), "refs/heads/")
	if hb != "" {
		if validBranch, vErr := validateGitArg("head branch", hb); vErr == nil {
			remoteTrackingFull := "refs/remotes/" + remote + "/" + validBranch
			_, trackFetchErr := r.runWithEnv(
				ctx,
				prFetchEnv(),
				"fetch", "--no-tags", "--force", remote,
				fmt.Sprintf("+refs/heads/%s:%s", validBranch, remoteTrackingFull),
			)
			sameRepoBranch := trackFetchErr == nil && prHeadSHA != "" && r.revParseCommit(ctx, remoteTrackingFull) == prHeadSHA
			if sameRepoBranch && !r.isBranchCheckedOutInWorktree(ctx, validBranch) {
				localFull := "refs/heads/" + validBranch
				remoteShort := remote + "/" + validBranch
				var addArgs []string
				if !r.refExists(ctx, localFull) {
					addArgs = []string{"worktree", "add", "--track", "-b", validBranch, absDir, remoteShort}
				} else if r.revParseCommit(ctx, localFull) == prHeadSHA {
					addArgs = []string{"worktree", "add", absDir, validBranch}
				}
				if len(addArgs) > 0 {
					if _, addErr := r.run(ctx, addArgs...); addErr == nil {
						return CanonicalPath(absDir), nil
					}
				}
			}
		}
	}

	if _, err := r.run(ctx, "worktree", "add", "--detach", absDir, headRef); err != nil {
		return "", err
	}
	return CanonicalPath(absDir), nil
}
