//go:build windows

package buildinfo

import "os/exec"

func detachProcess(*exec.Cmd) {}

func isProcessAlive(int) bool { return false }
