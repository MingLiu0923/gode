package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"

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

// StartWatcher launches a lightweight, cross-platform background filesystem & Git
// watcher that hot-reloads unmodified open buffers, notifies gopls via
// workspace/didChangeWatchedFiles, and refreshes the GUI tree & Git status.
func (e *Engine) StartWatcher(interval time.Duration) {
	if interval <= 0 {
		interval = 1200 * time.Millisecond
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
		prevFiles, prevGit := e.scanWorkspaceSnapshot()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				curFiles, curGit := e.scanWorkspaceSnapshot()
				ch, events := e.diffWorkspaceSnapshots(prevFiles, curFiles, prevGit, curGit)
				prevFiles, prevGit = curFiles, curGit
				if len(events) > 0 {
					if client := e.getLSP(); client != nil {
						_ = client.DidChangeWatchedFiles(events)
					}
				}
				if ch.TreeChanged || ch.GitChanged || len(ch.ReloadedFiles) > 0 {
					e.notifyWorkspaceChange(ch)
					e.notifyChange()
				}
			}
		}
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

func (e *Engine) scanWorkspaceSnapshot() (map[string]fileStamp, [2]fileStamp) {
	snap := make(map[string]fileStamp, 256)
	_ = filepath.WalkDir(e.rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == e.rootDir {
			return nil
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
			if name == "node_modules" || name == ".codegraph" || name == "vendor" {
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

	// Track .git/HEAD and .git/index so external git checkout/commit/add/merge refresh instantly.
	var gitStamps [2]fileStamp
	for idx, rel := range [2]string{".git/HEAD", ".git/index"} {
		if info, err := os.Stat(filepath.Join(e.rootDir, filepath.FromSlash(rel))); err == nil {
			gitStamps[idx] = fileStamp{modNano: info.ModTime().UnixNano(), size: info.Size()}
		}
	}
	return snap, gitStamps
}

func (e *Engine) diffWorkspaceSnapshots(
	prev, cur map[string]fileStamp,
	prevGit, curGit [2]fileStamp,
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
	if !ok || doc.Buffer.Modified() {
		return ""
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return ""
	}
	diskText := string(data)
	if diskText == doc.Buffer.String() {
		return ""
	}
	doc.Buffer.EditRemote(editor.Edit{Start: 0, End: doc.Buffer.Len(), Text: diskText})
	doc.Buffer.MarkSaved()
	doc.Original.Reset(diskText)
	e.syncDocToLSP(doc)
	return doc.RelPath
}
