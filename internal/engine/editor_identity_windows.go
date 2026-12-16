package engine

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func lockEditorFile(fd *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	// Windows range locks are mandatory. Reserve a byte far past EOF so
	// read-only snapshots and external file changes are still possible.
	err := windows.LockFileEx(windows.Handle(fd.Fd()), flags, 0, 1, 0, &windows.Overlapped{OffsetHigh: 0x7ffffffe})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return ErrEditorFileOwned
	}
	return err
}

func editorFileIdentity(info os.FileInfo) string {
	st := info.Sys().(*syscall.Win32FileAttributeData)
	return fmt.Sprintf("%x", st.CreationTime.Nanoseconds())
}

func sameEditorStamp(a, b os.FileInfo) bool {
	return *a.Sys().(*syscall.Win32FileAttributeData) == *b.Sys().(*syscall.Win32FileAttributeData)
}
