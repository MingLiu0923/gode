package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gode/internal/git"
	"gode/internal/lsp"
)

// CreateWorkspaceFile creates a new file inside the workspace with optional initial content.
func (e *Engine) CreateWorkspaceFile(ctx context.Context, relPath, content string) (string, error) {
	targetAbs, _, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return "", err
	}
	release, err := e.reserveSourceWrite(targetAbs)
	if err != nil {
		return "", err
	}
	defer release()
	cp, err := e.captureAgentEdits(ctx, targetAbs)
	if err != nil {
		return "", err
	}
	abs, err := e.CreateFile(relPath)
	if err != nil {
		return "", err
	}
	data := []byte(content)
	if len(data) != 0 {
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			return "", err
		}
	}
	e.recordCheckpointSave(cp, abs, data)
	e.markTurnEdit(abs, cp)
	e.notifyChange()
	return e.VirtualRelPath(abs), nil
}

// RenameWorkspacePath renames a file or directory inside the workspace safely.
func (e *Engine) RenameWorkspacePath(ctx context.Context, oldRel, newRel string) (string, error) {
	oldAbs, _, err := e.ensureWithinRoot(oldRel)
	if err != nil {
		return "", err
	}
	newAbs, _, err := e.ensureWithinRoot(newRel)
	if err != nil {
		return "", err
	}
	if e.EditorFileOwned(oldAbs) || e.EditorFileOwned(newAbs) {
		return "", ErrEditorFileOwned
	}
	if _, err := e.captureAgentEdits(ctx, oldAbs, newAbs); err != nil {
		return "", err
	}
	abs, err := e.RenamePath(oldRel, newRel)
	if err != nil {
		return "", err
	}
	e.notifyChange()
	return e.VirtualRelPath(abs), nil
}

// DeleteWorkspacePath deletes a file or directory inside the workspace safely.
func (e *Engine) DeleteWorkspacePath(ctx context.Context, relPath string) error {
	abs, rel, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return err
	}
	// os.RemoveAll succeeds on missing paths; never tell an MCP agent something was
	// deleted when nothing was there.
	if _, err := os.Lstat(abs); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("路径不存在: %s", rel)
		}
		return err
	}
	if e.EditorFileOwned(abs) {
		return ErrEditorFileOwned
	}
	if _, err := e.captureAgentEdits(ctx, abs); err != nil {
		return err
	}
	if err := e.DeletePath(relPath); err != nil {
		return err
	}
	e.notifyChange()
	return nil
}

// RenameSymbol performs compiler-safe cross-file Go symbol rename at 1-based line:col.
func (e *Engine) RenameSymbol(ctx context.Context, path string, line, col int, newName string) ([]string, error) {
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	off := lspPosToOffset(doc.Buffer, lsp.Position{Line: max(0, line-1), Character: max(0, col-1)})
	files, err := e.RenameAtOffset(ctx, doc, off, newName)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if abs, _, rErr := e.ResolvePath(f); rErr == nil {
			e.MarkAgentEditedContext(ctx, abs)
		}
	}
	return files, nil
}

// CodeActions lists LSP Quick Fixes and refactors at 1-based line:col..endLine:endCol.
func (e *Engine) CodeActions(ctx context.Context, path string, line, col, endLine, endCol int) ([]CodeActionInfo, error) {
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	startOff := lspPosToOffset(doc.Buffer, lsp.Position{Line: max(0, line-1), Character: max(0, col-1)})
	endOff := startOff
	if endLine > 0 {
		endOff = lspPosToOffset(doc.Buffer, lsp.Position{Line: max(0, endLine-1), Character: max(0, endCol-1)})
	}
	return e.CodeActionsForRange(ctx, doc, startOff, endOff)
}

// TypeDefinition returns the type definition location(s) of the symbol at 1-based line:col.
func (e *Engine) TypeDefinition(ctx context.Context, path string, line, col int) ([]LocationInfo, error) {
	doc, err := e.GetOrOpenDocument(path)
	if err != nil {
		return nil, err
	}
	off := lspPosToOffset(doc.Buffer, lsp.Position{Line: max(0, line-1), Character: max(0, col-1)})
	return e.TypeDefinitionAtOffset(ctx, doc, off)
}

// GitLog returns recent commits from the selected workspace Git repository.
func (e *Engine) GitLog(ctx context.Context, limit int, query, root string) ([]git.Commit, error) {
	target, err := e.ResolveWorkspaceRoot(root)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 30
	}
	return git.NewRepo(target.Dir).Log(ctx, limit, "", query), nil
}

// GitBlame returns line-by-line git blame metadata for relPath.
func (e *Engine) GitBlame(ctx context.Context, relPath, root string) ([]git.BlameLine, error) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return nil, errors.New("path is required for git_blame")
	}
	target, localRel, err := e.ResolveGitTarget(root, relPath)
	if err != nil {
		return nil, err
	}
	return git.NewRepo(target.Dir).BlameFile(ctx, localRel)
}

// GitStage stages one or more workspace file paths into their owning Git index
// (automatically grouping across attached repositories when root is omitted).
func (e *Engine) GitStage(ctx context.Context, paths []string, root string) error {
	if len(paths) == 0 {
		return errors.New("paths must not be empty")
	}
	type batch struct {
		dir   string
		files []string
	}
	var order []string
	byDir := make(map[string]*batch)
	for _, p := range paths {
		target, localRel, err := e.ResolveGitTarget(root, p)
		if err != nil {
			return err
		}
		if localRel == "" {
			localRel = "."
		}
		key := filepath.Clean(target.Dir)
		b, ok := byDir[key]
		if !ok {
			b = &batch{dir: key}
			byDir[key] = b
			order = append(order, key)
		}
		b.files = append(b.files, localRel)
	}
	for _, dir := range order {
		if err := git.NewRepo(dir).Stage(ctx, byDir[dir].files...); err != nil {
			return err
		}
	}
	e.notifyChange()
	return nil
}

// GitCommit commits staged changes in the selected workspace repository.
func (e *Engine) GitCommit(ctx context.Context, message, root string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return errors.New("commit message must not be empty")
	}
	target, err := e.ResolveWorkspaceRoot(root)
	if err != nil {
		return err
	}
	err = git.NewRepo(target.Dir).Commit(ctx, message, false)
	if err == nil {
		e.notifyChange()
	}
	return err
}

// GitCreateBranch creates (and optionally checks out) a new Git branch in root.
func (e *Engine) GitCreateBranch(ctx context.Context, name, base string, checkout bool, root string) error {
	target, err := e.ResolveWorkspaceRoot(root)
	if err != nil {
		return err
	}
	err = git.NewRepo(target.Dir).CreateBranch(ctx, name, base, checkout)
	if err == nil {
		e.notifyChange()
	}
	return err
}

// GitCreateWorktree creates a linked Git worktree for isolated task execution.
func (e *Engine) GitCreateWorktree(ctx context.Context, opts git.CreateWorktreeOptions, root string) (string, error) {
	target, err := e.ResolveWorkspaceRoot(root)
	if err != nil {
		return "", err
	}
	p, err := git.NewRepo(target.Dir).CreateWorktreeWithOptions(ctx, opts)
	if err == nil {
		e.notifyChange()
	}
	return p, err
}

// GitPushBranch pushes a local branch to its remote tracking branch.
func (e *Engine) GitPushBranch(ctx context.Context, branch, root string) error {
	target, err := e.ResolveWorkspaceRoot(root)
	if err != nil {
		return err
	}
	err = git.NewRepo(target.Dir).PushBranch(ctx, branch)
	if err == nil {
		e.notifyChange()
	}
	return err
}

// GitStashSave stashes uncommitted working tree changes before switching branches.
func (e *Engine) GitStashSave(ctx context.Context, message string, includeUntracked bool, root string) error {
	target, err := e.ResolveWorkspaceRoot(root)
	if err != nil {
		return err
	}
	err = git.NewRepo(target.Dir).StashSaveWithOptions(ctx, git.StashSaveOptions{
		Message:          message,
		IncludeUntracked: includeUntracked,
	})
	if err == nil {
		e.notifyChange()
	}
	return err
}

// RunGoCheck runs `go build` or `go vet` inside the selected workspace root
// (automatically applying `-mod=readonly` when inconsistent vendor/ was detected).
func (e *Engine) RunGoCheck(ctx context.Context, kind, pkg, root string) (*GoCheckResult, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "vet" {
		kind = "build"
	}
	target, localPkg, err := e.ResolveRootAndPackage(root, pkg)
	if err != nil {
		return nil, err
	}
	if localPkg == "" {
		localPkg = "./..."
	}
	if strings.HasPrefix(localPkg, "-") {
		return nil, fmt.Errorf("invalid go package pattern %q", localPkg)
	}
	args := []string{kind}
	if e.usesModReadonlyInDir(target.Dir) {
		args = append(args, "-mod=readonly")
	}
	args = append(args, localPkg)

	start := time.Now()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = target.Dir
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	resRoot := ""
	if e.IsMultiRoot() || strings.TrimSpace(root) != "" {
		resRoot = target.Name
	}
	return &GoCheckResult{
		Root:       resRoot,
		Kind:       kind,
		Package:    localPkg,
		OK:         err == nil,
		Output:     strings.TrimSpace(string(out)),
		DurationMs: time.Since(start).Milliseconds(),
	}, nil
}
