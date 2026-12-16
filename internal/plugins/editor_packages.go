package plugins

import (
	"errors"
	"path/filepath"
	"sync"
)

// Windows have separate managers but share one installation directory.
// An upgrade may finish downloading long after the confirmation dialog. A
// file opened in that interval must not lose its process to the installer.
var ErrEditorInUse = errors.New("plugin editor in use, finish editing and close its file tabs first")

var editorPackages = struct {
	sync.Mutex
	uses map[string]int // active editors, or -1 for an exclusive package swap
}{uses: make(map[string]int)}

func reserveEditorPackage(dir, id string, replace bool) (func(), error) {
	if base, err := filepath.EvalSymlinks(dir); err == nil {
		dir = base
	}
	key := filepath.Join(dir, id)
	editorPackages.Lock()
	defer editorPackages.Unlock()
	count := editorPackages.uses[key]
	if count < 0 || replace && count > 0 {
		return nil, ErrEditorInUse
	}
	if replace {
		editorPackages.uses[key] = -1
	} else {
		editorPackages.uses[key] = count + 1
	}
	return sync.OnceFunc(func() {
		editorPackages.Lock()
		defer editorPackages.Unlock()
		if editorPackages.uses[key] <= 1 {
			delete(editorPackages.uses, key)
		} else {
			editorPackages.uses[key]--
		}
	}), nil
}
