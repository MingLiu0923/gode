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
func (e *Engine) CreateWorkspaceFile(_ context.Context, relPath, content string) (string, error) {
	abs, err := e.CreateFile(relPath)
	if err != nil {
		return "", err
	}
	if content != "" {
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			return "", err
		}
	}
	e.MarkAgentEdited(abs)
	e.notifyChange()
	rel, err := filepath.Rel(e.rootDir, abs)
	if err != nil {
		return abs, nil
	}
	return filepath.ToSlash(rel), nil
}

// RenameWorkspacePath renames a file or directory inside the workspace safely.
func (e *Engine) RenameWorkspacePath(_ context.Context, oldRel, newRel string) (string, error) {
	abs, err := e.RenamePath(oldRel, newRel)
	if err != nil {
		return "", err
	}
	e.notifyChange()
	rel, err := filepath.Rel(e.rootDir, abs)
	if err != nil {
		return abs, nil
	}
	return filepath.ToSlash(rel), nil
}

// DeleteWorkspacePath deletes a file or directory inside the workspace safely.
func (e *Engine) DeleteWorkspacePath(_ context.Context, relPath string) error {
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
			e.MarkAgentEdited(abs)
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

// GitLog returns recent commits from the workspace Git repository.
func (e *Engine) GitLog(ctx context.Context, limit int, query string) ([]git.Commit, error) {
	if limit <= 0 {
		limit = 30
	}
	return git.NewRepo(e.rootDir).Log(ctx, limit, "", query), nil
}

// GitBlame returns line-by-line git blame metadata for relPath.
func (e *Engine) GitBlame(ctx context.Context, relPath string) ([]git.BlameLine, error) {
	return git.NewRepo(e.rootDir).BlameFile(ctx, relPath)
}

// GitStage stages one or more workspace-relative file paths into the Git index.
func (e *Engine) GitStage(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return errors.New("paths must not be empty")
	}
	err := git.NewRepo(e.rootDir).Stage(ctx, paths...)
	if err == nil {
		e.notifyChange()
	}
	return err
}

// GitCommit commits staged changes with the provided commit message.
func (e *Engine) GitCommit(ctx context.Context, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return errors.New("commit message must not be empty")
	}
	err := git.NewRepo(e.rootDir).Commit(ctx, message, false)
	if err == nil {
		e.notifyChange()
	}
	return err
}

// RunGoCheck runs `go build` or `go vet` inside the workspace (automatically applying
// `-mod=readonly` when inconsistent vendor/ was detected).
func (e *Engine) RunGoCheck(ctx context.Context, kind, pkg string) (*GoCheckResult, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "vet" {
		kind = "build"
	}
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		pkg = "./..."
	}
	args := []string{kind}
	if e.usesModReadonly() {
		args = append(args, "-mod=readonly")
	}
	args = append(args, pkg)

	start := time.Now()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = e.rootDir
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return &GoCheckResult{
		Kind:       kind,
		Package:    pkg,
		OK:         err == nil,
		Output:     strings.TrimSpace(string(out)),
		DurationMs: time.Since(start).Milliseconds(),
	}, nil
}
