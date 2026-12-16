package engine

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Inode locks alone cannot protect recovery after an external atomic rename.
// A writer also holds the canonical name exclusively and its ancestors shared.
// A tree operation only has to probe its own name. Empty lock files remain in
// the private directory so a concurrent opener always sees the same inode.
type editorPathLocks []*os.File

func (locks editorPathLocks) close() {
	for _, fd := range locks {
		fd.Close()
	}
}

func lockEditorPaths(writer bool, paths ...string) (editorPathLocks, error) {
	dir, err := editorPrivateDirectory("editor-locks", writer)
	if err != nil {
		// Ordinary file operations never require a writable home.
		if !writer {
			return nil, nil
		}
		return nil, err
	}
	defer dir.Close()
	names := make(map[string]bool)
	add := func(path string, exclusive bool) {
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			path = strings.ToLower(path)
		}
		names[path] = names[path] || exclusive
		if writer {
			for {
				parent := filepath.Dir(path)
				if parent == path {
					break
				}
				if _, ok := names[parent]; ok {
					break
				}
				names[parent] = false
				path = parent
			}
		}
	}
	for _, path := range paths {
		st, err := os.Stat(path)
		exclusive := writer || (err == nil && st.IsDir())
		add(path, exclusive)
		if real, err := filepath.EvalSymlinks(path); err == nil {
			add(real, exclusive)
		} else if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
			add(filepath.Join(parent, filepath.Base(path)), exclusive)
		}
	}
	var held editorPathLocks
	for path, exclusive := range names {
		name := fmt.Sprintf("%x.lock", sha256.Sum256([]byte(path)))
		flags := os.O_RDONLY
		if writer {
			flags = os.O_CREATE | os.O_RDWR
		}
		fd, err := dir.OpenFile(name, flags, 0600)
		if err == nil {
			if err = lockEditorFile(fd, exclusive); err == nil {
				held = append(held, fd)
				continue
			}
			fd.Close()
		}
		if writer || errors.Is(err, ErrEditorFileOwned) {
			held.close()
			return nil, err
		}
	}
	return held, nil
}
