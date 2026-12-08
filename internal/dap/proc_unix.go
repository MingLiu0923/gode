//go:build !windows

package dap

import (
	"os/exec"
	"syscall"
)

// startInOwnProcessGroup makes dlv lead a new process group, so killProcessGroup also
// reaches the `go build` (and compiler) processes it spawns while building.
func startInOwnProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup kills dlv together with every process still left in its group.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}
