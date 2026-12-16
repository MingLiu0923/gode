package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"weak"
)

// Different windows may have overlapping roots or reach the same file via
// aliases. Register both persistent plugin writers and in-flight source edits.
// Never hold this lock across an editor, LSP or application callback.
var editorOwners = struct {
	sync.Mutex
	files   map[*EditorFile]struct{}
	writes  map[string]int
	engines map[weak.Pointer[Engine]]struct{}
}{
	files:   make(map[*EditorFile]struct{}),
	writes:  make(map[string]int),
	engines: make(map[weak.Pointer[Engine]]struct{}),
}

func trackEditorEngine(e *Engine) {
	editorOwners.Lock()
	editorOwners.engines[weak.Make(e)] = struct{}{}
	editorOwners.Unlock()
}

func (e *Engine) releaseEditorFiles(doc *Document, mount string) {
	editorOwners.Lock()
	if doc == nil && mount == "" {
		delete(editorOwners.engines, weak.Make(e))
	}
	var leases []*EditorFile
	for f := range editorOwners.files {
		if f.engine == e && (doc == nil || f.doc == doc) && (mount == "" || f.mount == mount) {
			leases = append(leases, f)
		}
	}
	editorOwners.Unlock()
	for _, f := range leases {
		f.Close()
	}
}

func (f *EditorFile) overlaps(path string) bool {
	if _, ok := pathWithinDir(path, f.path); ok {
		return true
	}
	if _, ok := pathWithinDir(path, f.target); ok {
		return true
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		target, err := os.Stat(f.target)
		return err == nil && os.SameFile(info, target)
	}
	// Also protect ancestor directory mutations through a symlinked root.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		_, ok := pathWithinDir(real, f.target)
		return ok
	}
	return false
}

func editorOwnedLocked(path string) bool {
	for f := range editorOwners.files {
		if !f.readOnly && f.overlaps(path) {
			return true
		}
	}
	return false
}

// A bytes provider may handle an opaque format whose header happens to be
// valid text. File sniffing alone is insufficient for deciding LSP eligibility.
func editorOwnsBytes(doc *Document) bool {
	editorOwners.Lock()
	defer editorOwners.Unlock()
	for f := range editorOwners.files {
		if f.kind == "bytes" && (f.doc == doc || !f.readOnly && f.overlaps(doc.AbsPath)) {
			return true
		}
	}
	return false
}

// EditorFileOwned is an advisory UI check for direct source-buffer edits.
// Engine mutations also reserve the file across the entire operation.
func (e *Engine) EditorFileOwned(absPath string) bool {
	editorOwners.Lock()
	defer editorOwners.Unlock()
	return editorOwnedLocked(absPath)
}

func (f *EditorFile) register() error {
	editorOwners.Lock()
	defer editorOwners.Unlock()
	if !f.readOnly {
		if editorOwnedLocked(f.path) || editorOwnedLocked(f.target) {
			return ErrEditorFileOwned
		}
		for path := range editorOwners.writes {
			if f.overlaps(path) {
				return ErrEditorFileOwned
			}
		}
	}
	editorOwners.files[f] = struct{}{}
	return nil
}

func (f *EditorFile) unregister() {
	editorOwners.Lock()
	delete(editorOwners.files, f)
	editorOwners.Unlock()
}

// Source edits can nest (e.g. formatting applies a workspace edit), so track
// counts rather than keeping a mutex held while waiting on tools.
func (e *Engine) reserveSourceWrite(paths ...string) (func(), error) {
	// A separate instance can own the file too. Use shared locks here so
	// nested source edits still work. No filesystem work under the registry
	// mutex except when checking for aliases of an active plugin writer.
	locks, err := lockEditorPaths(false, paths...)
	if err != nil {
		return nil, err
	}
	releaseLocks := func() { locks.close() }
	for _, p := range paths {
		st, err := os.Lstat(p)
		if err == nil && st.Mode()&os.ModeSymlink != 0 {
			// An alias must coordinate with the physical file in another
			// process. Never follow a link outside a mounted project.
			p, err = filepath.EvalSymlinks(p)
			if err != nil || e.IsExternalPath(p) {
				continue
			}
			st, err = os.Lstat(p)
		}
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		dir, err := os.OpenRoot(filepath.Dir(p))
		if err != nil {
			continue
		}
		fd, err := dir.Open(filepath.Base(p))
		dir.Close()
		if err != nil {
			continue
		}
		if err = lockEditorFile(fd, false); err != nil {
			fd.Close()
			if errors.Is(err, ErrEditorFileOwned) {
				releaseLocks()
				return nil, err
			}
			// No plugin writer can acquire a lock on a filesystem that
			// lacks advisory locking. Preserve existing source workflows.
			continue
		}
		locks = append(locks, fd)
	}
	editorOwners.Lock()
	defer editorOwners.Unlock()
	for _, p := range paths {
		if editorOwnedLocked(p) {
			releaseLocks()
			return nil, ErrEditorFileOwned
		}
	}
	for _, p := range paths {
		editorOwners.writes[p]++
	}
	return func() {
		releaseLocks()
		editorOwners.Lock()
		defer editorOwners.Unlock()
		for _, p := range paths {
			editorOwners.writes[p]--
			if editorOwners.writes[p] == 0 {
				delete(editorOwners.writes, p)
			}
		}
	}, nil
}

// Include clean aliases so the next ordinary save in another window cannot
// restore pre-plugin bytes. Never reset a modified source buffer.
func (f *EditorFile) documents() []*Document {
	editorOwners.Lock()
	var engines []*Engine
	for ref := range editorOwners.engines {
		if e := ref.Value(); e != nil {
			engines = append(engines, e)
		} else {
			delete(editorOwners.engines, ref)
		}
	}
	editorOwners.Unlock()
	docs := []*Document{f.doc}
	for _, e := range engines {
		e.mu.RLock()
		for path, d := range e.docs {
			if d == f.doc || d.VirtualURI != "" {
				continue
			}
			if path == f.path || path == f.target {
				docs = append(docs, d)
				continue
			}
			if info, err := os.Stat(path); err == nil && os.SameFile(info, f.info) {
				docs = append(docs, d)
			}
		}
		e.mu.RUnlock()
	}
	return docs
}

func (f *EditorFile) checkDocuments() error {
	for _, doc := range f.documents() {
		if doc.Buffer.Modified() {
			return ErrEditorFileConflict
		}
	}
	return nil
}

func (f *EditorFile) refreshDocuments(saved bool) error {
	docs := f.documents()
	for _, d := range docs {
		if d.Buffer.Modified() {
			return ErrEditorFileConflict
		}
	}
	binary := IsBinaryBytes(f.data)
	text := ""
	for _, d := range docs {
		if !saved && !d.sourceStale.Load() {
			var raw bytes.Buffer
			_, _ = d.Buffer.WriteTo(&raw)
			if bytes.Equal(raw.Bytes(), f.data) {
				continue
			}
		}
		if d.Buffer.Modified() {
			return ErrEditorFileConflict
		}
		if !binary && text == "" {
			text = string(f.data)
		}
		d.mu.Lock()
		d.Buffer.Reset(text)
		d.Original.Reset(text)
		d.setFileMeta(int64(len(f.data)), binary)
		d.sourceStale.Store(false)
		d.mu.Unlock()
	}
	return nil
}
