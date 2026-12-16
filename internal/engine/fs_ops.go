package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"gode/internal/lsp"
)

// ListWorkspaceDirs returns relative slash-separated paths of directories in the
// workspace across all attached roots (including empty folders and skipped
// top-level folders like .codegraph or node_modules, excluding .git) so the
// explorer shows the exact real folder structure.
func (e *Engine) ListWorkspaceDirs() []string {
	roots := e.WorkspaceRoots()
	multi := len(roots) > 1
	var dirs []string
	for _, r := range roots {
		if multi {
			dirs = append(dirs, r.Name)
		}
		if len(dirs) >= maxWorkspaceWalkEntries {
			break
		}
		_ = filepath.WalkDir(r.Dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() || path == r.Dir {
				return nil
			}
			if len(dirs) >= maxWorkspaceWalkEntries {
				return filepath.SkipAll
			}
			name := d.Name()
			if name == ".git" {
				return filepath.SkipDir
			}
			rel, err := filepath.Rel(r.Dir, path)
			if err != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if multi {
				relSlash = r.Name + "/" + relSlash
			}
			dirs = append(dirs, relSlash)
			if shouldSkipWorkspaceDir(r.Dir, name) {
				return filepath.SkipDir
			}
			return nil
		})
	}
	return dirs
}

func (e *Engine) ensureWithinRoot(relPath string) (string, string, error) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return "", "", errors.New("名称不能为空")
	}
	roots := e.WorkspaceRoots()
	multi := len(roots) > 1

	var targetRoot WorkspaceRoot
	var abs string
	matchedRoot := false

	if filepath.IsAbs(relPath) {
		// Absolute paths are honored as-is (MCP agents often pass them) and must still
		// land inside one of the workspace roots; never re-root them under e.rootDir.
		abs = filepath.Clean(relPath)
		if r, localRel, ok := e.RootForAbsPath(abs); ok {
			if localRel == "" {
				return "", "", errors.New("不能直接操作工作区根目录")
			}
			targetRoot = r
			matchedRoot = true
		}
	} else {
		slash := strings.TrimPrefix(filepath.ToSlash(relPath), "./")
		slash = strings.TrimSuffix(slash, "/")
		if multi {
			head, rest, hasRest := strings.Cut(slash, "/")
			for _, r := range roots {
				if head == r.Name {
					if !hasRest || strings.TrimSpace(rest) == "" {
						return "", "", errors.New("不能直接操作工作区根目录")
					}
					targetRoot = r
					abs = filepath.Clean(filepath.Join(r.Dir, filepath.FromSlash(rest)))
					matchedRoot = true
					break
				}
			}
		}
		if !matchedRoot {
			targetRoot = roots[0]
			abs = filepath.Clean(filepath.Join(targetRoot.Dir, filepath.FromSlash(relPath)))
			matchedRoot = true
		}
	}
	if !matchedRoot {
		return "", "", errors.New("路径超出当前工作区范围")
	}

	rel, err := filepath.Rel(targetRoot.Dir, abs)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", "", errors.New("路径超出当前工作区范围")
	}
	// Rebuild from the root so case-insensitive matches (Windows) keep canonical casing.
	abs = filepath.Join(targetRoot.Dir, rel)
	if err := ensureParentResolvesWithinDir(targetRoot.Dir, abs); err != nil {
		return "", "", err
	}
	virtRel := filepath.ToSlash(rel)
	if multi {
		virtRel = targetRoot.Name + "/" + virtRel
	}
	return abs, virtRel, nil
}

// ensureParentResolvesWithinDir rejects paths whose parent directory chain escapes
// rootDir through a symlink (e.g. `link -> /outside` makes `link/x` lexically
// "inside" but physically outside). Only the parent chain is resolved: the final
// element is left alone so renaming or deleting a symlink entry affects just the link.
// Both sides are resolved so roots behind symlinks (macOS /var -> /private/var) match.
func ensureParentResolvesWithinDir(rootDir, abs string) error {
	realRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return fmt.Errorf("无法解析工作区根目录: %w", err)
	}
	existing := filepath.Dir(abs)
	for {
		if _, statErr := os.Lstat(existing); statErr == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	realParent, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return fmt.Errorf("无法解析路径: %w", err)
	}
	rel, err := filepath.Rel(realRoot, realParent)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errors.New("路径经符号链接指向工作区之外，已拒绝操作")
	}
	return nil
}

// CheckWorkspaceFileWrite also checks the final symlink, because writing a file
// follows the link (unlike renaming or deleting the directory entry).
func (e *Engine) CheckWorkspaceFileWrite(path string) error {
	abs, _, err := e.ensureWithinRoot(path)
	if err != nil {
		return err
	}
	if e.EditorFileOwned(abs) {
		return ErrEditorFileOwned
	}
	e.mu.RLock()
	doc := e.docs[abs]
	e.mu.RUnlock()
	if doc != nil && doc.sourceStale.Load() {
		return fmt.Errorf("%w: reopen the file before editing", ErrEditorFileConflict)
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return nil // an unsaved buffer may have no file yet
	}
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return err
	}
	target, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	for _, root := range e.WorkspaceRoots() {
		dir, err := filepath.EvalSymlinks(root.Dir)
		if err == nil {
			if _, ok := pathWithinDir(dir, target); ok {
				return nil
			}
		}
	}
	return fmt.Errorf("file symlink points outside the workspace: %s", path)
}

// CreateFile creates a new empty file (and any missing parent dirs) in the workspace.
func (e *Engine) CreateFile(relPath string) (string, error) {
	abs, _, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Lstat(abs); statErr == nil {
		return "", fmt.Errorf("已存在同名文件或目录: %s", filepath.Base(abs))
	}
	release, err := e.reserveSourceWrite(abs)
	if err != nil {
		return "", err
	}
	defer release()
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
		if _, statErr := os.Lstat(candAbs); os.IsNotExist(statErr) {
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
	if _, statErr := os.Lstat(abs); statErr == nil {
		return "", fmt.Errorf("已存在同名目录或文件: %s", filepath.Base(abs))
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	e.notifyChange()
	return abs, nil
}

// CopyPath copies a file or directory recursively within the workspace, refusing
// to overwrite an existing destination or copy a directory into itself.
func (e *Engine) CopyPath(srcRel, dstRel string) (string, error) {
	srcAbs, _, err := e.ensureWithinRoot(srcRel)
	if err != nil {
		return "", err
	}
	dstAbs, _, err := e.ensureWithinRoot(dstRel)
	if err != nil {
		return "", err
	}
	if srcAbs == dstAbs {
		return "", fmt.Errorf("目标路径与源路径相同: %s", filepath.Base(dstAbs))
	}
	if _, statErr := os.Lstat(dstAbs); statErr == nil {
		return "", fmt.Errorf("目标已存在: %s", filepath.Base(dstAbs))
	}
	info, err := os.Lstat(srcAbs)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		srcPrefix := srcAbs + string(os.PathSeparator)
		if strings.HasPrefix(dstAbs, srcPrefix) {
			return "", errors.New("不能将目录复制到其自身子目录中")
		}
		if err := copyDirRecursive(srcAbs, dstAbs); err != nil {
			_ = os.RemoveAll(dstAbs)
			return "", err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
			return "", err
		}
		if err := copySingleEntry(srcAbs, dstAbs, info); err != nil {
			return "", err
		}
	}
	e.notifyChange()
	return dstAbs, nil
}

func copySingleEntry(srcAbs, dstAbs string, info fs.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(srcAbs)
		if err != nil {
			return err
		}
		return os.Symlink(target, dstAbs)
	}
	data, err := os.ReadFile(srcAbs)
	if err != nil {
		return err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	return os.WriteFile(dstAbs, data, perm)
}

func copyDirRecursive(srcDir, dstDir string) error {
	srcInfo, err := os.Lstat(srcDir)
	if err != nil {
		return err
	}
	perm := srcInfo.Mode().Perm()
	if perm == 0 {
		perm = 0o755
	}
	if err := os.MkdirAll(dstDir, perm); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		name := ent.Name()
		if name == ".git" {
			continue
		}
		sPath := filepath.Join(srcDir, name)
		dPath := filepath.Join(dstDir, name)
		info, err := os.Lstat(sPath)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := copyDirRecursive(sPath, dPath); err != nil {
				return err
			}
		} else {
			if err := copySingleEntry(sPath, dPath, info); err != nil {
				return err
			}
		}
	}
	return nil
}

// RenamePath renames a file or directory within the workspace, closes old LSP
// document URIs via CloseDocument, and updates open Document entries (including
// files nested inside a renamed directory).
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
	release, err := e.reserveSourceWrite(oldAbs, newAbs)
	if err != nil {
		return "", err
	}
	defer release()
	if _, statErr := os.Lstat(newAbs); statErr == nil {
		return "", fmt.Errorf("目标已存在: %s", filepath.Base(newAbs))
	}
	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(oldAbs, newAbs); err != nil {
		return "", err
	}

	oldPrefix := oldAbs + string(os.PathSeparator)
	type movedDoc struct {
		oldAbs    string
		newAbs    string
		newRel    string
		doc       *Document
		wasActive bool
		line, col int
	}

	e.mu.Lock()
	var toMove []movedDoc
	for k, doc := range e.docs {
		if k != oldAbs && !strings.HasPrefix(k, oldPrefix) {
			continue
		}
		targetAbs := newAbs
		targetRel := newCleanRel
		if k != oldAbs {
			suffix := strings.TrimPrefix(k, oldPrefix)
			targetAbs = filepath.Clean(filepath.Join(newAbs, suffix))
			targetRel = e.VirtualRelPath(targetAbs)
		}
		wasActive := e.activeFile == k
		toMove = append(toMove, movedDoc{
			oldAbs:    k,
			newAbs:    targetAbs,
			newRel:    targetRel,
			doc:       doc,
			wasActive: wasActive,
			line:      e.cursorLine,
			col:       e.cursorCol,
		})
	}
	// Remap aiEdited & drop stale diagnostics for old paths.
	var aiRemap [][2]string
	for k := range e.aiEdited {
		if k == oldAbs {
			aiRemap = append(aiRemap, [2]string{k, newAbs})
		} else if strings.HasPrefix(k, oldPrefix) {
			aiRemap = append(aiRemap, [2]string{k, filepath.Clean(filepath.Join(newAbs, strings.TrimPrefix(k, oldPrefix)))})
		}
	}
	for _, pair := range aiRemap {
		e.aiEdited[pair[1]] = e.aiEdited[pair[0]]
		delete(e.aiEdited, pair[0])
		if snap := e.aiBaselines[pair[0]]; snap != nil {
			delete(e.aiBaselines, pair[0])
			updated := *snap
			updated.AbsPath = pair[1]
			updated.RelPath = e.VirtualRelPath(pair[1])
			updated.claimPath = checkpointPath(pair[1])
			e.aiBaselines[pair[1]] = &updated
		}
	}
	for k := range e.diags {
		if k == oldAbs || strings.HasPrefix(k, oldPrefix) {
			delete(e.diags, k)
		}
	}
	e.mu.Unlock()
	if len(aiRemap) > 0 {
		e.scheduleCheckpointSave()
	}

	for _, m := range toMove {
		e.CloseDocument(m.oldAbs)
		m.doc.mu.Lock()
		m.doc.AbsPath = m.newAbs
		m.doc.RelPath = m.newRel
		m.doc.URI = lsp.PathToURI(m.newAbs)
		m.doc.LanguageID = e.detectLanguageIDForPath(m.newAbs)
		m.doc.mu.Unlock()

		e.mu.Lock()
		e.docs[m.newAbs] = m.doc
		if m.wasActive {
			e.activeFile = m.newAbs
			e.cursorLine = m.line
			e.cursorCol = m.col
		}
		e.mu.Unlock()

		e.syncDocToLSP(m.doc)
	}

	if strings.EqualFold(filepath.Base(oldAbs), ".editorconfig") || strings.EqualFold(filepath.Base(newAbs), ".editorconfig") {
		e.invalidateEditorConfigCache()
	}
	e.notifyChange()
	return newAbs, nil
}

// DeletePath removes a file or directory from the workspace and closes any open
// documents (including matching children for deleted directories) via CloseDocument.
func (e *Engine) DeletePath(relPath string) error {
	abs, _, err := e.ensureWithinRoot(relPath)
	if err != nil {
		return err
	}
	release, err := e.reserveSourceWrite(abs)
	if err != nil {
		return err
	}
	defer release()
	// Missing paths are fine here: the GUI still needs to close stale tabs and refresh
	// the tree when a file was removed outside Gode.
	if err := os.RemoveAll(abs); err != nil {
		return err
	}
	prefix := abs + string(os.PathSeparator)

	e.mu.RLock()
	var toClose []string
	for k := range e.docs {
		if k == abs || strings.HasPrefix(k, prefix) {
			toClose = append(toClose, k)
		}
	}
	e.mu.RUnlock()

	for _, k := range toClose {
		e.CloseDocument(k)
	}

	e.mu.Lock()
	aiRemoved := false
	for k := range e.aiEdited {
		if k == abs || strings.HasPrefix(k, prefix) {
			delete(e.aiEdited, k)
			aiRemoved = true
		}
	}
	for k := range e.aiBaselines {
		if k == abs || strings.HasPrefix(k, prefix) {
			delete(e.aiBaselines, k)
			aiRemoved = true
		}
	}
	for k := range e.diags {
		if k == abs || strings.HasPrefix(k, prefix) {
			delete(e.diags, k)
		}
	}
	e.mu.Unlock()
	if aiRemoved {
		e.scheduleCheckpointSave()
	}
	if strings.EqualFold(filepath.Base(abs), ".editorconfig") {
		e.invalidateEditorConfigCache()
	}
	e.notifyChange()
	return nil
}

// MarkAgentEdited flags absPath as modified by an MCP AI Agent for Passenger's review banner.
func (e *Engine) MarkAgentEdited(absPath string) {
	e.MarkAgentEditedContext(context.Background(), absPath)
}

// MarkAgentEditedContext tracks LSP edits that pass through the tool service.
func (e *Engine) MarkAgentEditedContext(ctx context.Context, absPath string) {
	e.mu.RLock()
	id := e.reviewTurnIDLocked(ctx)
	var owner string
	for _, cp := range e.checkpoints {
		if cp.ID == id && cp.running {
			owner = cp.SessionID
			break
		}
	}
	e.mu.RUnlock()
	e.MarkAgentEditedForSession(absPath, owner)
}

// IsAgentEdited reports whether absPath has an unreviewed MCP AI edit.
func (e *Engine) IsAgentEdited(absPath string) bool {
	clean := filepath.Clean(absPath)
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.aiEdited[clean] != nil
}

// ClearAgentEdited accepts/dismisses the AI edit review banner for absPath.
func (e *Engine) ClearAgentEdited(absPath string) {
	e.clearAgentFileState(filepath.Clean(absPath))
	e.notifyChange()
}

// RevertAgentEdit restores absPath back to its pre-AI snapshot (preserving any
// unsaved user edits that existed before AI ran, or removing files created by AI)
// and clears the AI badge. Falls back to doc.Original if no snapshot was captured.
func (e *Engine) RevertAgentEdit(absPath string) error {
	clean := filepath.Clean(absPath)
	release, err := e.reserveSourceWrite(clean)
	if err != nil {
		return err
	}
	defer release()
	e.mu.RLock()
	snap := e.aiBaselines[clean]
	doc, ok := e.docs[clean]
	e.mu.RUnlock()
	if snap != nil {
		sc := *snap
		if err := e.restoreFileSnapshot(&sc); err != nil {
			return err
		}
		e.notifyChange()
		return nil
	}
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
	return e.agentEditedFiles("")
}

// AgentReviewNavigation limits Next File to independently actionable edits
// while a conversation is open. Shared files are reviewed from the workspace.
func (e *Engine) AgentReviewNavigation(sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	return e.agentEditedFiles(sessionID)
}

func (e *Engine) agentEditedFiles(sessionID string) []string {
	e.mu.RLock()
	out := make([]string, 0, len(e.aiEdited))
	for k, v := range e.aiEdited {
		if v != nil && (sessionID == "" || len(v.sessions) == 1 && v.sessions[0] == sessionID) {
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
	for path := range e.aiEdited {
		if doc := e.docs[path]; doc != nil {
			doc.agentDiff = nil
		}
	}
	e.aiEdited = make(map[string]*agentReview)
	e.aiBaselines = make(map[string]*FileSnapshot)
	e.mu.Unlock()
	if n > 0 {
		e.scheduleCheckpointSave()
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
			if !errors.Is(err, ErrEditorFileOwned) {
				e.ClearAgentEdited(abs)
			}
		} else {
			reverted++
		}
	}
	return reverted, lastErr
}

// AgentEditedLineRanges computes exact contiguous 0-based line spans in doc.Buffer
// that were inserted or modified relative to the pre-AI snapshot baseline (falling
// back to doc.Original when no snapshot exists), so user's own unsaved edits are
// never confused with AI changes.
func (e *Engine) AgentEditedLineRanges(absPath string) [][2]int {
	d := e.agentFileDiff(absPath, false)
	if d == nil {
		return nil
	}
	return slices.Clone(d.ranges)
}

func diffChangedNewLineSpans(oldLines, newLines []string) [][2]int {
	return agentHunkRanges(computeAgentLineHunks(oldLines, newLines))
}

func agentHunkRanges(hunks []AgentHunk) [][2]int {
	var spans [][2]int
	for _, h := range hunks {
		if h.NewCount > 0 {
			spans = append(spans, [2]int{h.NewStart, h.NewStart + h.NewCount - 1})
		}
	}
	return spans
}
