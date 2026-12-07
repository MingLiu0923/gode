package engine

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/lsp"
)

// WorkspaceChange summarizes disk-level workspace changes detected by the FS watcher.
type WorkspaceChange struct {
	TreeChanged   bool
	GitChanged    bool
	ReloadedFiles []string
}

type fileStamp struct {
	modNano int64
	size    int64
	isDir   bool
}

const (
	defaultWatchDebounce = 120 * time.Millisecond
	defaultWatchMaxDelay = 500 * time.Millisecond
	defaultPollInterval  = 1200 * time.Millisecond
)

// SetWorkspaceChangeHook registers a callback invoked whenever external disk changes
// (file create/modify/delete or git HEAD/index updates) are detected.
func (e *Engine) SetWorkspaceChangeHook(fn func(WorkspaceChange)) {
	e.listenersMu.Lock()
	e.onWorkspaceChange = fn
	e.listenersMu.Unlock()
}

func (e *Engine) notifyWorkspaceChange(ch WorkspaceChange) {
	e.listenersMu.RLock()
	fn := e.onWorkspaceChange
	e.listenersMu.RUnlock()
	if fn != nil {
		fn(ch)
	}
}

// StartWatcher launches a native OS background filesystem & Git watcher backed by
// mygo.WatchFiles (with automatic polling fallback if the native backend is
// unavailable or hits watch limits). It hot-reloads unmodified open buffers,
// notifies active LSP servers via workspace/didChangeWatchedFiles, and refreshes
// the GUI tree & Git status (including linked git worktrees).
func (e *Engine) StartWatcher(interval time.Duration) {
	pollInterval := interval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	debounce := defaultWatchDebounce
	if interval > 0 && interval < debounce {
		debounce = interval
	}
	maxDelay := defaultWatchMaxDelay
	if maxDelay < debounce {
		maxDelay = debounce
	}

	e.watchMu.Lock()
	if e.watchStop != nil {
		e.watchMu.Unlock()
		return
	}
	stop := make(chan struct{})
	e.watchStop = stop
	e.watchMu.Unlock()

	go func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()

		if ok := e.runNativeWatcher(ctx, debounce, maxDelay); ok || ctx.Err() != nil {
			return
		}
		// Fallback to lightweight snapshot polling when native watching is
		// unsupported or exceeds OS watch limits.
		e.runPollingWatcher(ctx, pollInterval)
	}()
}

// StopWatcher stops the background filesystem watcher if running.
func (e *Engine) StopWatcher() {
	e.watchMu.Lock()
	stop := e.watchStop
	e.watchStop = nil
	e.watchMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

// runNativeWatcher runs mygo.WatchFiles on the workspace root (plus any linked
// git worktree gitdir/commondir). Returns true if it exited cleanly due to ctx
// cancellation, or false if the caller should fall back to polling.
func (e *Engine) runNativeWatcher(ctx context.Context, debounce, maxDelay time.Duration) bool {
	rootWatcher, err := mygo.WatchFiles(ctx, e.rootDir, mygo.FileWatchOptions{
		Recursive: true,
		Debounce:  debounce,
		MaxDelay:  maxDelay,
		Ignore: func(relPath string, isDir bool) bool {
			return shouldIgnoreWatchedPath(e.rootDir, relPath, isDir)
		},
	})
	if err != nil {
		return false
	}
	defer rootWatcher.Close()

	// For linked git worktrees (.git is a file containing `gitdir: ...`),
	// attach additional narrow watchers to the resolved gitdir (and commondir
	// for shared refs/packed-refs).
	subCtx, subCancel := context.WithCancel(ctx)
	var subWG sync.WaitGroup
	defer func() {
		subCancel()
		subWG.Wait()
	}()

	if gitDir, commonDir, isLinked := resolveGitDirs(e.rootDir); isLinked && gitDir != "" {
		e.startLinkedGitWatcher(subCtx, &subWG, gitDir, debounce, maxDelay, isWatchedGitRelPath)
		if commonDir != "" && filepath.Clean(commonDir) != filepath.Clean(gitDir) {
			e.startLinkedGitWatcher(subCtx, &subWG, commonDir, debounce, maxDelay, isWatchedGitCommonRelPath)
		}
	}

	for {
		batch, err := rootWatcher.Next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return true
			}
			return false
		}
		if len(batch) == 0 {
			continue
		}
		ch, lspEvents := e.processNativeFileEvents(batch)
		if len(lspEvents) > 0 {
			for _, client := range e.allActiveLSPs() {
				_ = client.DidChangeWatchedFiles(lspEvents)
			}
		}
		if ch.TreeChanged || ch.GitChanged || len(ch.ReloadedFiles) > 0 {
			e.notifyWorkspaceChange(ch)
			e.notifyChange()
		}
	}
}

func (e *Engine) startLinkedGitWatcher(
	ctx context.Context,
	wg *sync.WaitGroup,
	dir string,
	debounce, maxDelay time.Duration,
	allowFn func(relPath string, isDir bool) bool,
) {
	w, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
		Recursive: true,
		Debounce:  debounce,
		MaxDelay:  maxDelay,
		Ignore: func(relPath string, isDir bool) bool {
			return !allowFn(relPath, isDir)
		},
	})
	if err != nil {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer w.Close()
		for {
			batch, err := w.Next(ctx)
			if err != nil {
				return
			}
			if len(batch) == 0 {
				continue
			}
			e.notifyWorkspaceChange(WorkspaceChange{GitChanged: true})
			e.notifyChange()
		}
	}()
}

func (e *Engine) processNativeFileEvents(batch []mygo.FileEvent) (WorkspaceChange, []lsp.FileEvent) {
	var ch WorkspaceChange
	var events []lsp.FileEvent
	reloadedSeen := make(map[string]bool)

	for _, ev := range batch {
		rel := strings.TrimPrefix(ev.Path, "./")
		if rel == "" || rel == "." {
			if ev.Op == mygo.FileHint {
				ch.TreeChanged = true
				ch.GitChanged = true
			}
			continue
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git/") {
			ch.GitChanged = true
			continue
		}

		abs := filepath.Clean(filepath.Join(e.rootDir, filepath.FromSlash(rel)))
		switch ev.Op {
		case mygo.FileCreate:
			ch.TreeChanged = true
			ch.GitChanged = true
			if !ev.IsDir {
				events = append(events, lsp.FileEvent{URI: lsp.PathToURI(abs), Type: lsp.FileCreated})
				if reloaded := e.hotReloadCleanBuffer(abs); reloaded != "" && !reloadedSeen[reloaded] {
					reloadedSeen[reloaded] = true
					ch.ReloadedFiles = append(ch.ReloadedFiles, reloaded)
				}
			}
		case mygo.FileWrite:
			ch.GitChanged = true
			if !ev.IsDir {
				events = append(events, lsp.FileEvent{URI: lsp.PathToURI(abs), Type: lsp.FileChanged})
				if reloaded := e.hotReloadCleanBuffer(abs); reloaded != "" && !reloadedSeen[reloaded] {
					reloadedSeen[reloaded] = true
					ch.ReloadedFiles = append(ch.ReloadedFiles, reloaded)
				}
			}
		case mygo.FileRemove:
			ch.TreeChanged = true
			ch.GitChanged = true
			if !ev.IsDir {
				events = append(events, lsp.FileEvent{URI: lsp.PathToURI(abs), Type: lsp.FileDeleted})
			}
		case mygo.FileRename:
			ch.TreeChanged = true
			ch.GitChanged = true
			if !ev.IsDir {
				if ev.OldPath != "" {
					oldAbs := filepath.Clean(filepath.Join(e.rootDir, filepath.FromSlash(ev.OldPath)))
					events = append(events, lsp.FileEvent{URI: lsp.PathToURI(oldAbs), Type: lsp.FileDeleted})
				}
				events = append(events, lsp.FileEvent{URI: lsp.PathToURI(abs), Type: lsp.FileCreated})
				if reloaded := e.hotReloadCleanBuffer(abs); reloaded != "" && !reloadedSeen[reloaded] {
					reloadedSeen[reloaded] = true
					ch.ReloadedFiles = append(ch.ReloadedFiles, reloaded)
				}
			}
		case mygo.FileHint:
			ch.TreeChanged = true
			ch.GitChanged = true
		}
	}
	return ch, events
}

func shouldIgnoreWatchedPath(rootDir, relPath string, isDir bool) bool {
	relPath = strings.TrimPrefix(relPath, "./")
	if relPath == "" || relPath == "." {
		return false
	}
	base := path.Base(relPath)
	if base == ".DS_Store" {
		return true
	}
	if relPath == ".git" {
		// Allow entering .git directory (or watching .git worktree pointer file);
		// heavy subdirectories like .git/objects are pruned below.
		return false
	}
	if strings.HasPrefix(relPath, ".git/") {
		sub := strings.TrimPrefix(relPath, ".git/")
		return !isWatchedGitRelPath(sub, isDir)
	}
	if isDir {
		if shouldSkipWorkspaceDir(rootDir, base) {
			return true
		}
		switch base {
		case "vendor", "dist", "build", "target":
			return true
		}
	}
	return false
}

func isWatchedGitRelPath(sub string, isDir bool) bool {
	sub = strings.TrimPrefix(sub, "/")
	if sub == "" || sub == "." {
		return true
	}
	if isDir {
		return sub == "refs" || strings.HasPrefix(sub, "refs/")
	}
	if strings.HasSuffix(sub, ".lock") {
		return false
	}
	if strings.HasPrefix(sub, "refs/") {
		return true
	}
	switch sub {
	case "HEAD", "index", "packed-refs",
		"MERGE_HEAD", "REBASE_HEAD", "CHERRY_PICK_HEAD", "FETCH_HEAD", "ORIG_HEAD":
		return true
	default:
		return false
	}
}

func isWatchedGitCommonRelPath(sub string, isDir bool) bool {
	sub = strings.TrimPrefix(sub, "/")
	if sub == "" || sub == "." {
		return true
	}
	if isDir {
		return sub == "refs" || strings.HasPrefix(sub, "refs/")
	}
	if strings.HasSuffix(sub, ".lock") {
		return false
	}
	return sub == "packed-refs" || strings.HasPrefix(sub, "refs/")
}

// resolveGitDirs inspects <rootDir>/.git. For a standard repo, gitDir and
// commonDir are both <rootDir>/.git with isLinked=false. For a linked worktree
// (where .git is a file containing `gitdir: <path>`), gitDir is the resolved
// worktree git directory, commonDir is the shared repo .git directory (when
// commondir is present), and isLinked=true.
func resolveGitDirs(rootDir string) (gitDir, commonDir string, isLinked bool) {
	dotGit := filepath.Join(rootDir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", "", false
	}
	if info.IsDir() {
		return filepath.Clean(dotGit), filepath.Clean(dotGit), false
	}
	f, err := os.Open(dotGit)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return "", "", false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if len(line) >= 7 && strings.EqualFold(line[:7], "gitdir:") {
			target := strings.TrimSpace(line[7:])
			if target == "" {
				return "", "", false
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(rootDir, filepath.FromSlash(target))
			}
			target = filepath.Clean(target)
			if st, sErr := os.Stat(target); sErr != nil || !st.IsDir() {
				return "", "", false
			}
			common := target
			if cData, cErr := os.ReadFile(filepath.Join(target, "commondir")); cErr == nil {
				cRaw := strings.TrimSpace(string(cData))
				if cRaw != "" {
					if !filepath.IsAbs(cRaw) {
						cRaw = filepath.Join(target, filepath.FromSlash(cRaw))
					}
					cRaw = filepath.Clean(cRaw)
					if st, sErr := os.Stat(cRaw); sErr == nil && st.IsDir() {
						common = cRaw
					}
				}
			}
			return target, common, true
		}
	}
	return "", "", false
}

func (e *Engine) runPollingWatcher(ctx context.Context, interval time.Duration) {
	prevFiles, prevGit := e.scanWorkspaceSnapshot()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			curFiles, curGit := e.scanWorkspaceSnapshot()
			ch, events := e.diffWorkspaceSnapshots(prevFiles, curFiles, prevGit, curGit)
			prevFiles, prevGit = curFiles, curGit
			if len(events) > 0 {
				for _, client := range e.allActiveLSPs() {
					_ = client.DidChangeWatchedFiles(events)
				}
			}
			if ch.TreeChanged || ch.GitChanged || len(ch.ReloadedFiles) > 0 {
				e.notifyWorkspaceChange(ch)
				e.notifyChange()
			}
		}
	}
}

func (e *Engine) scanWorkspaceSnapshot() (map[string]fileStamp, [3]fileStamp) {
	snap := make(map[string]fileStamp, 256)
	_ = filepath.WalkDir(e.rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == e.rootDir {
			return nil
		}
		if len(snap) >= maxWorkspaceWalkEntries {
			return filepath.SkipAll
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" {
				return filepath.SkipDir
			}
			info, iErr := d.Info()
			if iErr == nil {
				snap[filepath.Clean(path)] = fileStamp{
					modNano: info.ModTime().UnixNano(),
					isDir:   true,
				}
			}
			if shouldSkipWorkspaceDir(e.rootDir, name) || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".DS_Store" {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil {
			return nil
		}
		snap[filepath.Clean(path)] = fileStamp{
			modNano: info.ModTime().UnixNano(),
			size:    info.Size(),
		}
		return nil
	})

	// Track HEAD, index, and packed-refs (resolving linked git worktrees too).
	var gitStamps [3]fileStamp
	gitDir, commonDir, _ := resolveGitDirs(e.rootDir)
	if gitDir != "" {
		targets := [3]string{
			filepath.Join(gitDir, "HEAD"),
			filepath.Join(gitDir, "index"),
			filepath.Join(commonDir, "packed-refs"),
		}
		for idx, p := range targets {
			if info, err := os.Stat(p); err == nil {
				gitStamps[idx] = fileStamp{modNano: info.ModTime().UnixNano(), size: info.Size()}
			}
		}
	}
	return snap, gitStamps
}

func (e *Engine) diffWorkspaceSnapshots(
	prev, cur map[string]fileStamp,
	prevGit, curGit [3]fileStamp,
) (WorkspaceChange, []lsp.FileEvent) {
	var ch WorkspaceChange
	var events []lsp.FileEvent

	if prevGit != curGit {
		ch.GitChanged = true
	}

	// Detect created & modified entries.
	for abs, st := range cur {
		old, existed := prev[abs]
		if !existed {
			ch.TreeChanged = true
			ch.GitChanged = true
			if !st.isDir {
				events = append(events, lsp.FileEvent{URI: lsp.PathToURI(abs), Type: lsp.FileCreated})
			}
			continue
		}
		if !st.isDir && (st.modNano != old.modNano || st.size != old.size) {
			ch.GitChanged = true
			events = append(events, lsp.FileEvent{URI: lsp.PathToURI(abs), Type: lsp.FileChanged})
			if reloaded := e.hotReloadCleanBuffer(abs); reloaded != "" {
				ch.ReloadedFiles = append(ch.ReloadedFiles, reloaded)
			}
		}
	}

	// Detect deleted entries.
	for abs, old := range prev {
		if _, ok := cur[abs]; !ok {
			ch.TreeChanged = true
			ch.GitChanged = true
			if !old.isDir {
				events = append(events, lsp.FileEvent{URI: lsp.PathToURI(abs), Type: lsp.FileDeleted})
			}
		}
	}

	return ch, events
}

// hotReloadCleanBuffer reloads an open Document from disk ONLY when the user has no
// unsaved in-memory edits (never clobbering dirty user buffers!).
func (e *Engine) hotReloadCleanBuffer(absPath string) string {
	e.mu.RLock()
	doc, ok := e.docs[absPath]
	e.mu.RUnlock()
	if !ok || doc == nil || doc.BinaryFile || doc.Buffer.Modified() {
		return ""
	}
	data, err := os.ReadFile(absPath)
	if err != nil || IsBinaryBytes(data) {
		return ""
	}
	diskText := string(data)
	if diskText == doc.Buffer.String() {
		return ""
	}
	doc.SizeBytes = int64(len(data))
	doc.LargeFile = IsLargeFile(doc.SizeBytes)
	doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: diskText})
	doc.Buffer.MarkSaved()
	doc.Original.Reset(diskText)
	e.syncDocToLSP(doc)
	return doc.RelPath
}
