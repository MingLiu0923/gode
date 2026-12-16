//go:build !windows

package engine

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func lockEditorFile(fd *os.File, exclusive bool) error {
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	for {
		err := syscall.Flock(int(fd.Fd()), mode|syscall.LOCK_NB)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrEditorFileOwned
		}
		return err
	}
}

func editorFileIdentity(info os.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x-%x", st.Dev, st.Ino)
}

func sameEditorStamp(a, b os.FileInfo) bool {
	// Includes the inode change time even if a writer restored mtime.
	return *a.Sys().(*syscall.Stat_t) == *b.Sys().(*syscall.Stat_t)
}
