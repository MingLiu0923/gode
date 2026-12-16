package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WorkspaceRoot represents one top-level project directory attached to the
// current Engine (roots[0] is the primary root; roots[1..] are additional
// folders attached in multi-root workspace mode).
type WorkspaceRoot struct {
	Name     string      `json:"name"` // Unique display/virtual-path alias (never contains '/')
	Dir      string      `json:"dir"`  // Clean absolute path on disk
	identity os.FileInfo // Directory identity at attach time, before any symlink retargeting.
}

// WorkspaceRoots returns a snapshot copy of all directories attached to this Engine.
func (e *Engine) WorkspaceRoots() []WorkspaceRoot {
	e.rootsMu.RLock()
	out := make([]WorkspaceRoot, len(e.roots))
	copy(out, e.roots)
	e.rootsMu.RUnlock()
	if len(out) == 0 && e.rootDir != "" {
		return []WorkspaceRoot{{Name: workspaceRootBaseName(e.rootDir), Dir: e.rootDir}}
	}
	return out
}

// IsMultiRoot reports whether more than one root folder is attached to the workspace.
func (e *Engine) IsMultiRoot() bool {
	e.rootsMu.RLock()
	n := len(e.roots)
	e.rootsMu.RUnlock()
	return n > 1
}

// ExtraRootDirs returns the clean absolute paths of attached secondary folders (roots[1..]).
func (e *Engine) ExtraRootDirs() []string {
	roots := e.WorkspaceRoots()
	if len(roots) <= 1 {
		return nil
	}
	out := make([]string, 0, len(roots)-1)
	for _, r := range roots[1:] {
		out = append(out, r.Dir)
	}
	return out
}

func workspaceRootBaseName(dir string) string {
	base := strings.TrimSpace(filepath.Base(filepath.Clean(dir)))
	base = strings.ReplaceAll(base, "/", "_")
	base = strings.ReplaceAll(base, "\\", "_")
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "workspace"
	}
	return base
}

func uniqueWorkspaceRootName(dir string, existing []WorkspaceRoot) string {
	taken := make(map[string]bool, len(existing))
	for _, r := range existing {
		taken[strings.ToLower(r.Name)] = true
	}
	base := workspaceRootBaseName(dir)
	if !taken[strings.ToLower(base)] {
		return base
	}
	parent := strings.TrimSpace(filepath.Base(filepath.Dir(filepath.Clean(dir))))
	parent = strings.ReplaceAll(parent, "/", "_")
	parent = strings.ReplaceAll(parent, "\\", "_")
	if parent != "" && parent != "." && parent != string(filepath.Separator) {
		cand := fmt.Sprintf("%s (%s)", base, parent)
		if !taken[strings.ToLower(cand)] {
			return cand
		}
	}
	for i := 2; i <= 999; i++ {
		cand := fmt.Sprintf("%s (%d)", base, i)
		if !taken[strings.ToLower(cand)] {
			return cand
		}
	}
	return base
}

func sameDirPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && filepath.Clean(ra) == filepath.Clean(rb)
}

func pathWithinDir(dir, target string) (string, bool) {
	dir = filepath.Clean(dir)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(dir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return filepath.ToSlash(rel), true
}

// RootForAbsPath returns the owning WorkspaceRoot (longest prefix match) and the
// root-local slash-separated relative path ("" if absPath equals the root itself).
func (e *Engine) RootForAbsPath(absPath string) (WorkspaceRoot, string, bool) {
	clean := filepath.Clean(absPath)
	roots := e.WorkspaceRoots()
	var best WorkspaceRoot
	var bestRel string
	bestLen := -1
	for _, r := range roots {
		if rel, ok := pathWithinDir(r.Dir, clean); ok {
			if len(r.Dir) > bestLen {
				best = r
				bestRel = rel
				bestLen = len(r.Dir)
			}
		}
	}
	if bestLen >= 0 {
		return best, bestRel, true
	}
	return WorkspaceRoot{}, "", false
}

// RootDirForPath returns the owning workspace root directory for absPath,
// falling back to the primary root e.rootDir when absPath is outside all roots.
func (e *Engine) RootDirForPath(absPath string) string {
	if r, _, ok := e.RootForAbsPath(absPath); ok {
		return r.Dir
	}
	return e.rootDir
}

// IsWorkspaceRootRel reports whether a virtual relative path names a top-level
// attached workspace root directory in multi-root mode (e.g. "harbor" or "gode").
func (e *Engine) IsWorkspaceRootRel(rel string) (WorkspaceRoot, bool) {
	roots := e.WorkspaceRoots()
	if len(roots) <= 1 {
		return WorkspaceRoot{}, false
	}
	clean := strings.TrimSuffix(filepath.ToSlash(strings.TrimSpace(rel)), "/")
	if clean == "" || strings.Contains(clean, "/") {
		return WorkspaceRoot{}, false
	}
	for _, r := range roots {
		if r.Name == clean {
			return r, true
		}
	}
	return WorkspaceRoot{}, false
}

// VirtualRelPath formats absPath as a workspace-relative slash path:
//   - Single-root mode: path relative to rootDir (e.g. "cmd/main.go")
//   - Multi-root mode: "<rootAlias>/<localRel>" (e.g. "gode/cmd/main.go") or "<rootAlias>"
//
// Paths outside all attached roots fall back to relative-to-primary-root.
func (e *Engine) VirtualRelPath(absPath string) string {
	clean := filepath.Clean(absPath)
	roots := e.WorkspaceRoots()
	if len(roots) <= 1 {
		rel, err := filepath.Rel(e.rootDir, clean)
		if err != nil {
			return clean
		}
		return filepath.ToSlash(rel)
	}
	if r, localRel, ok := e.RootForAbsPath(clean); ok {
		if localRel == "" {
			return r.Name
		}
		return r.Name + "/" + localRel
	}
	rel, err := filepath.Rel(e.rootDir, clean)
	if err != nil {
		return clean
	}
	return filepath.ToSlash(rel)
}

// AddWorkspaceRoot attaches an additional project directory to the live Engine.
// Returns (root, true, nil) when newly added, or (existing, false, nil) if already present.
func (e *Engine) AddWorkspaceRoot(dir string) (WorkspaceRoot, bool, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return WorkspaceRoot{}, false, errors.New("目录路径不能为空")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return WorkspaceRoot{}, false, fmt.Errorf("resolve workspace root: %w", err)
	}
	absDir = filepath.Clean(absDir)
	info, err := os.Stat(absDir)
	if err != nil {
		return WorkspaceRoot{}, false, fmt.Errorf("无法打开目录: %w", err)
	}
	if !info.IsDir() {
		absDir = filepath.Dir(absDir)
		info, err = os.Stat(absDir)
		if err != nil {
			return WorkspaceRoot{}, false, err
		}
	}

	e.rootsMu.Lock()
	for _, r := range e.roots {
		if sameDirPath(r.Dir, absDir) {
			e.rootsMu.Unlock()
			return r, false, nil
		}
	}
	root := WorkspaceRoot{
		Name:     uniqueWorkspaceRootName(absDir, e.roots),
		Dir:      absDir,
		identity: info,
	}
	e.roots = append(e.roots, root)
	e.rootsMu.Unlock()

	e.refreshOpenDocRelPaths()
	e.invalidateEditorConfigCache()
	e.restartWatcherIfRunning()
	e.notifyChange()
	return root, true, nil
}

// UnsavedFileInDirectory also checks editor buffers opened by diffs and
// agent tools, even when the document has no visible editor tab.
func (e *Engine) UnsavedFileInDirectory(dir string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for path, doc := range e.docs {
		if doc != nil && doc.Buffer != nil && doc.Buffer.Modified() {
			if _, ok := pathWithinDir(dir, path); ok {
				return path
			}
		}
	}
	return ""
}

// RemoveWorkspaceRoot detaches a previously added secondary project folder from
// the workspace (closing open docs and per-root LSP clients belonging to it).
// The primary root (roots[0]) cannot be detached; switch workspace instead.
func (e *Engine) RemoveWorkspaceRoot(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return errors.New("目录路径不能为空")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = filepath.Clean(dir)
	}
	absDir = filepath.Clean(absDir)

	var removed WorkspaceRoot
	e.rootsMu.Lock()
	idx := -1
	for i, r := range e.roots {
		if sameDirPath(r.Dir, absDir) {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.rootsMu.Unlock()
		return errors.New("该目录不在当前工作区中")
	}
	if idx == 0 {
		e.rootsMu.Unlock()
		return errors.New("无法移除主项目根目录")
	}
	removed = e.roots[idx]
	e.roots = append(e.roots[:idx], e.roots[idx+1:]...)
	e.rootsMu.Unlock()

	// A symlink in a retained root may have referred to this mount.
	e.releaseEditorFiles(nil, removed.Dir)

	// Close open documents & clear diagnostics inside the removed root.
	prefix := removed.Dir + string(os.PathSeparator)
	e.mu.RLock()
	var toClose []string
	for k := range e.docs {
		if k == removed.Dir || strings.HasPrefix(k, prefix) {
			toClose = append(toClose, k)
		}
	}
	e.mu.RUnlock()
	for _, k := range toClose {
		e.CloseDocument(k)
	}
	e.mu.Lock()
	for k := range e.diags {
		if k == removed.Dir || strings.HasPrefix(k, prefix) {
			delete(e.diags, k)
		}
	}
	aiRemoved := false
	for k := range e.aiEdited {
		if k == removed.Dir || strings.HasPrefix(k, prefix) {
			delete(e.aiEdited, k)
			aiRemoved = true
		}
	}
	for k := range e.aiBaselines {
		if k == removed.Dir || strings.HasPrefix(k, prefix) {
			delete(e.aiBaselines, k)
			aiRemoved = true
		}
	}
	e.mu.Unlock()
	if aiRemoved {
		e.scheduleCheckpointSave()
	}

	e.closeLSPsForRoot(removed.Dir)
	e.refreshOpenDocRelPaths()
	e.invalidateEditorConfigCache()
	e.restartWatcherIfRunning()
	e.notifyChange()
	return nil
}

// ListWorkspaceRoots implements engine.Service, returning all directories attached to this workspace.
func (e *Engine) ListWorkspaceRoots(_ context.Context) ([]WorkspaceRoot, error) {
	return e.WorkspaceRoots(), nil
}

// ResolveWorkspaceRoot resolves an optional root selector (empty for primary root,
// root alias such as "beta", clean/symlink root directory, any absolute path inside
// a root, or a virtual relative path prefixed with "<rootName>/") into a WorkspaceRoot.
func (e *Engine) ResolveWorkspaceRoot(selector string) (WorkspaceRoot, error) {
	roots := e.WorkspaceRoots()
	if len(roots) == 0 {
		return WorkspaceRoot{}, errors.New("workspace has no root directory")
	}
	sel := strings.TrimSpace(selector)
	if sel == "" || sel == "." {
		return roots[0], nil
	}
	cleanSlash := strings.TrimSuffix(filepath.ToSlash(sel), "/")
	// 1. Exact alias match.
	for _, r := range roots {
		if r.Name == cleanSlash {
			return r, nil
		}
	}
	// 2. Case-insensitive alias match.
	for _, r := range roots {
		if strings.EqualFold(r.Name, cleanSlash) {
			return r, nil
		}
	}
	// 3. Absolute directory or file path inside one of the roots.
	if filepath.IsAbs(sel) {
		cleanAbs := filepath.Clean(sel)
		for _, r := range roots {
			if sameDirPath(r.Dir, cleanAbs) {
				return r, nil
			}
		}
		if r, _, ok := e.RootForAbsPath(cleanAbs); ok {
			return r, nil
		}
		if evalAbs, err := filepath.EvalSymlinks(cleanAbs); err == nil {
			if r, _, ok := e.RootForAbsPath(filepath.Clean(evalAbs)); ok {
				return r, nil
			}
		}
	}
	// 4. Virtual relative path prefixed with "<rootName>/..." (or "./<rootName>/...").
	trimmed := strings.TrimPrefix(cleanSlash, "./")
	if idx := strings.IndexByte(trimmed, '/'); idx > 0 {
		prefix := trimmed[:idx]
		for _, r := range roots {
			if r.Name == prefix || strings.EqualFold(r.Name, prefix) {
				return r, nil
			}
		}
	}
	names := make([]string, 0, len(roots))
	for _, r := range roots {
		names = append(names, r.Name)
	}
	return WorkspaceRoot{}, fmt.Errorf("unknown workspace root %q (available: %s)", selector, strings.Join(names, ", "))
}

// ResolveRootAndPackage resolves an optional root selector and Go package pattern
// (such as "./...", "./sub", "beta/...", "./beta/sub", or an absolute path inside a root)
// into the owning WorkspaceRoot and root-local package pattern.
func (e *Engine) ResolveRootAndPackage(rootSelector, pkg string) (WorkspaceRoot, string, error) {
	pkgTrim := strings.TrimSpace(pkg)
	if strings.TrimSpace(rootSelector) != "" {
		target, err := e.ResolveWorkspaceRoot(rootSelector)
		if err != nil {
			return WorkspaceRoot{}, "", err
		}
		return target, stripRootPrefixFromPkg(target, pkgTrim), nil
	}

	roots := e.WorkspaceRoots()
	if len(roots) == 0 {
		return WorkspaceRoot{}, pkgTrim, errors.New("workspace has no root directory")
	}
	if pkgTrim == "" {
		return roots[0], "", nil
	}

	// Absolute path inside one of the roots.
	if filepath.IsAbs(pkgTrim) {
		cleanAbs := filepath.Clean(pkgTrim)
		if r, localRel, ok := e.RootForAbsPath(cleanAbs); ok {
			if localRel == "" {
				return r, ".", nil
			}
			return r, "./" + localRel, nil
		}
	}

	// In multi-root mode, allow agents to pass "<rootName>", "./<rootName>",
	// "<rootName>/...", "./<rootName>/...", or "<rootName>/pkg/sub" directly in pkg.
	if len(roots) > 1 {
		slash := filepath.ToSlash(pkgTrim)
		trimmed := strings.TrimPrefix(slash, "./")
		for _, r := range roots {
			if trimmed == r.Name {
				return r, ".", nil
			}
			if strings.HasPrefix(trimmed, r.Name+"/") {
				rest := strings.TrimPrefix(trimmed, r.Name+"/")
				if rest == "" || rest == "." {
					return r, ".", nil
				}
				return r, "./" + rest, nil
			}
		}
	}
	return roots[0], pkgTrim, nil
}

func stripRootPrefixFromPkg(target WorkspaceRoot, pkg string) string {
	if pkg == "" {
		return ""
	}
	if filepath.IsAbs(pkg) {
		if localRel, ok := pathWithinDir(target.Dir, pkg); ok {
			if localRel == "" {
				return "."
			}
			return "./" + localRel
		}
		return pkg
	}
	slash := filepath.ToSlash(pkg)
	trimmed := strings.TrimPrefix(slash, "./")
	if trimmed == target.Name {
		return "."
	}
	if strings.HasPrefix(trimmed, target.Name+"/") {
		rest := strings.TrimPrefix(trimmed, target.Name+"/")
		if rest == "" || rest == "." {
			return "."
		}
		return "./" + rest
	}
	return pkg
}

// ResolveGitTarget resolves an optional root selector and file path (virtual relative,
// root-local relative, or absolute) into the target WorkspaceRoot and clean repo-local
// slash relative path for Git operations.
func (e *Engine) ResolveGitTarget(rootSelector, pathOrRel string) (WorkspaceRoot, string, error) {
	p := strings.TrimSpace(pathOrRel)
	if strings.TrimSpace(rootSelector) != "" {
		target, err := e.ResolveWorkspaceRoot(rootSelector)
		if err != nil {
			return WorkspaceRoot{}, "", err
		}
		if p == "" {
			return target, "", nil
		}
		if filepath.IsAbs(p) {
			if localRel, ok := pathWithinDir(target.Dir, p); ok {
				return target, localRel, nil
			}
			return WorkspaceRoot{}, "", fmt.Errorf("path %q is outside workspace root %q", pathOrRel, target.Name)
		}
		slash := strings.TrimPrefix(filepath.ToSlash(p), "./")
		if strings.HasPrefix(slash, target.Name+"/") {
			slash = strings.TrimPrefix(slash, target.Name+"/")
		}
		return target, slash, nil
	}

	roots := e.WorkspaceRoots()
	if len(roots) == 0 {
		return WorkspaceRoot{}, "", errors.New("workspace has no root directory")
	}
	if p == "" {
		return roots[0], "", nil
	}
	if filepath.IsAbs(p) {
		if r, localRel, ok := e.RootForAbsPath(p); ok {
			return r, localRel, nil
		}
		if evalAbs, err := filepath.EvalSymlinks(p); err == nil {
			if r, localRel, ok := e.RootForAbsPath(filepath.Clean(evalAbs)); ok {
				return r, localRel, nil
			}
		}
	}
	if abs, _, err := e.ResolvePath(p); err == nil {
		if r, localRel, ok := e.RootForAbsPath(abs); ok {
			return r, localRel, nil
		}
	}
	return roots[0], strings.TrimPrefix(filepath.ToSlash(p), "./"), nil
}

// refreshOpenDocRelPaths updates cached doc.RelPath on all open Documents when
// transitioning between single-root and multi-root modes.
func (e *Engine) refreshOpenDocRelPaths() {
	e.mu.RLock()
	docs := make([]*Document, 0, len(e.docs))
	for _, d := range e.docs {
		docs = append(docs, d)
	}
	e.mu.RUnlock()
	for _, d := range docs {
		newRel := e.VirtualRelPath(d.AbsPath)
		d.SetRelPath(newRel)
	}
}
