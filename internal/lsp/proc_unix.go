//go:build !windows

package lsp

import (
	"os/exec"
	"syscall"
)

// startInOwnProcessGroup puts the language server (and any child processes it
// spawns, such as `gopls ** telemetry **` or `go list`) in its own process
// group so Close can terminate the entire tree cleanly without leaking fds.
func startInOwnProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup terminates the language server and every child still left
// in its process group.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}
