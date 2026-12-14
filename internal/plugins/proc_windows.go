//go:build windows

package plugins

import "os/exec"

func configureCmdProcGroup(_ *exec.Cmd) {}

func killCmdProcGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
