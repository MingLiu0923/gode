//go:build !windows

package ai

import (
	"os/exec"
	"syscall"
	"time"
)

func configureChildProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killChildProcGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	go func(p int) {
		time.Sleep(1200 * time.Millisecond)
		_ = syscall.Kill(-p, syscall.SIGKILL)
	}(pid)
}
