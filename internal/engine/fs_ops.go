package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"gode/internal/lsp"
)

// ListWorkspaceDirs returns relative slash-separated paths of directories in the
// workspace (including empty folders and skipped top-level folders like .codegraph
// or node_modules, excluding .git) so the Winc-style explorer shows the exact
// real folder structure.
func (e *Engine) ListWorkspaceDirs() []string {
	var dirs []string
	_ = filepath.WalkDir(e.rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == e.rootDir {
			return nil
		}
		name := d.Name()
		if name == ".git" {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(e.rootDir, path)
		if err != nil {
			return nil
		}
		dirs = append(dirs, filepath.ToSlash(rel))
		if name == "node_modules" || name == ".codegraph" {
			return filepath.SkipDir
		}
		return nil
	})
	return dirs
}

func (e *Engine) ensureWithinRoot(relPath string) (string, string, error) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return "", "", errors.New("名称不能为空")
	}
	abs := filepath.Clean(filepath.Join(e.rootDir, filepath.FromSlash(relPath)))
	rel, err := filepath.Rel(e.rootDir, abs)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", "", errors.New("路径超出当前工作区范围")
	}
	return abs, filepath.ToSlash(rel), nil
}

// CreateFile creates a new empty file (and any missing parent dirs) in the workspace.
func (e *Engine) CreateFile(relPath string) (string, error) {
	abs, _, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(abs); statErr == nil {
		return "", fmt.Errorf("已存在同名文件或目录: %s", filepath.Base(abs))
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(abs, nil, 0o644); err != nil {
		return "", err
	}
	e.notifyChange()
	return abs, nil
}

// DuplicateFile copies an existing file to a sibling copy (e.g. foo.go -> foo_copy.go).
func (e *Engine) DuplicateFile(relPath string) (string, error) {
	srcAbs, srcRel, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(srcAbs)
	if err != nil {
		return "", err
	}
	dir := filepath.ToSlash(filepath.Dir(srcRel))
	if dir == "." {
		dir = ""
	}
	base := filepath.Base(srcRel)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; i <= 99; i++ {
		suffix := "_copy"
		if i > 1 {
			suffix = fmt.Sprintf("_copy%d", i)
		}
		candName := stem + suffix + ext
		candRel := candName
		if dir != "" {
			candRel = dir + "/" + candName
		}
		candAbs, _, cErr := e.ensureWithinRoot(candRel)
		if cErr != nil {
			return "", cErr
		}
		if _, statErr := os.Stat(candAbs); os.IsNotExist(statErr) {
			if err := os.WriteFile(candAbs, data, 0o644); err != nil {
				return "", err
			}
			e.notifyChange()
			return candAbs, nil
		}
	}
	return "", errors.New("无法生成唯一副本文件名")
}

// CreateDir creates a new directory (recursively) in the workspace.
func (e *Engine) CreateDir(relPath string) (string, error) {
	abs, _, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(abs); statErr == nil {
		return "", fmt.Errorf("已存在同名目录或文件: %s", filepath.Base(abs))
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	e.notifyChange()
	return abs, nil
}

// RenamePath renames a file or directory within the workspace and updates any open Document entry.
func (e *Engine) RenamePath(oldRel, newRel string) (string, error) {
	oldAbs, _, err := e.ensureWithinRoot(oldRel)
	if err != nil {
		return "", err
	}
	newAbs, newCleanRel, err := e.ensureWithinRoot(newRel)
	if err != nil {
		return "", err
	}
	if oldAbs == newAbs {
		return newAbs, nil
	}
	if _, statErr := os.Stat(newAbs); statErr == nil {
		return "", fmt.Errorf("目标已存在: %s", filepath.Base(newAbs))
	}
	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(oldAbs, newAbs); err != nil {
		return "", err
	}

	e.mu.Lock()
	if doc, ok := e.docs[oldAbs]; ok {
		delete(e.docs, oldAbs)
		doc.AbsPath = newAbs
		doc.RelPath = newCleanRel
		doc.URI = lsp.PathToURI(newAbs)
		e.docs[newAbs] = doc
	}
	if e.aiEdited[oldAbs] {
		delete(e.aiEdited, oldAbs)
		e.aiEdited[newAbs] = true
	}
	e.mu.Unlock()
	e.notifyChange()
	return newAbs, nil
}

// DeletePath removes a file or directory from the workspace and cleans open document maps.
func (e *Engine) DeletePath(relPath string) error {
	abs, _, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(abs); err != nil {
		return err
	}
	prefix := abs + string(os.PathSeparator)
	e.mu.Lock()
	for k := range e.docs {
		if k == abs || strings.HasPrefix(k, prefix) {
			delete(e.docs, k)
		}
	}
	for k := range e.aiEdited {
		if k == abs || strings.HasPrefix(k, prefix) {
			delete(e.aiEdited, k)
		}
	}
	e.mu.Unlock()
	e.notifyChange()
	return nil
}

// MarkAgentEdited flags absPath as modified by an MCP AI Agent for Passenger's review banner.
func (e *Engine) MarkAgentEdited(absPath string) {
	clean := filepath.Clean(absPath)
	e.mu.Lock()
	if e.aiEdited == nil {
		e.aiEdited = make(map[string]bool)
	}
	e.aiEdited[clean] = true
	e.mu.Unlock()
}

// IsAgentEdited reports whether absPath has an unreviewed MCP AI edit.
func (e *Engine) IsAgentEdited(absPath string) bool {
	clean := filepath.Clean(absPath)
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.aiEdited[clean]
}

// ClearAgentEdited accepts/dismisses the AI edit review banner for absPath.
func (e *Engine) ClearAgentEdited(absPath string) {
	clean := filepath.Clean(absPath)
	e.mu.Lock()
	delete(e.aiEdited, clean)
	e.mu.Unlock()
	e.notifyChange()
}

// RevertAgentEdit restores doc.Buffer back to its baseline Original content and clears the AI badge.
func (e *Engine) RevertAgentEdit(absPath string) error {
	clean := filepath.Clean(absPath)
	e.mu.RLock()
	doc, ok := e.docs[clean]
	e.mu.RUnlock()
	if !ok {
		return errors.New("document not open")
	}
	origText := doc.Original.String()
	doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: origText})
	e.syncDocToLSP(doc)
	e.ClearAgentEdited(clean)
	return nil
}

// AgentEditedFiles returns all clean absolute paths currently awaiting AI review.
func (e *Engine) AgentEditedFiles() []string {
	e.mu.RLock()
	out := make([]string, 0, len(e.aiEdited))
	for k, v := range e.aiEdited {
		if v {
			out = append(out, k)
		}
	}
	e.mu.RUnlock()
	sort.Strings(out)
	return out
}

// AcceptAllAgentEdits marks all pending AI-edited files as accepted.
func (e *Engine) AcceptAllAgentEdits() int {
	e.mu.Lock()
	n := len(e.aiEdited)
	e.aiEdited = make(map[string]bool)
	e.mu.Unlock()
	if n > 0 {
		e.notifyChange()
	}
	return n
}

// RevertAllAgentEdits restores every open AI-edited buffer back to its Original baseline.
func (e *Engine) RevertAllAgentEdits() (int, error) {
	files := e.AgentEditedFiles()
	reverted := 0
	var lastErr error
	for _, abs := range files {
		if err := e.RevertAgentEdit(abs); err != nil {
			lastErr = err
			e.ClearAgentEdited(abs)
		} else {
			reverted++
		}
	}
	return reverted, lastErr
}

// AgentEditedLineRanges computes contiguous 0-based line spans in doc.Buffer that
// differ from doc.Original, enabling lavender AI-edit line highlights in the editor.
func (e *Engine) AgentEditedLineRanges(absPath string) [][2]int {
	clean := filepath.Clean(absPath)
	e.mu.RLock()
	if !e.aiEdited[clean] {
		e.mu.RUnlock()
		return nil
	}
	doc, ok := e.docs[clean]
	e.mu.RUnlock()
	if !ok || doc == nil || doc.Original == nil {
		return nil
	}
	oldLines := strings.Split(doc.Original.String(), "\n")
	newLines := strings.Split(doc.Buffer.String(), "\n")
	var spans [][2]int
	inSpan := false
	start := 0
	for i, nl := range newLines {
		changed := i >= len(oldLines) || oldLines[i] != nl
		if changed && !inSpan {
			inSpan = true
			start = i
		} else if !changed && inSpan {
			spans = append(spans, [2]int{start, i - 1})
			inSpan = false
		}
	}
	if inSpan {
		spans = append(spans, [2]int{start, len(newLines) - 1})
	}
	return spans
}
