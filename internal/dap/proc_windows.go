//go:build windows

package dap

import "os/exec"

// startInOwnProcessGroup is a no-op on Windows, which has no POSIX process groups.
func startInOwnProcessGroup(*exec.Cmd) {}

// killProcessGroup kills the dlv process.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
