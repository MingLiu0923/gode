//go:build !windows

package ai

import (
	"math"
	"syscall"
)

func schedulePIDAlive(pid int) bool {
	if pid <= 0 || pid > math.MaxInt32 {
		return false
	}
	// EPERM cannot corroborate that the process belongs to this user's CLI.
	return syscall.Kill(pid, 0) == nil
}
