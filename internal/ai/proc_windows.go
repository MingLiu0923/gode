//go:build windows

package ai

import "os/exec"

func configureChildProcGroup(_ *exec.Cmd) {}

func killChildProcGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
