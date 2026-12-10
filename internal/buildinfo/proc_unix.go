//go:build !windows

package buildinfo

import (
	"os/exec"
	"syscall"
)

// detachProcess puts the helper in its own session so it survives parent exit
// without receiving SIGHUP from the exiting app's process group.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// isProcessAlive reports whether pid still exists on Unix.
func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
