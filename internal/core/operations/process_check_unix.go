//go:build !windows

// Platform-specific process liveness check for Unix systems.
// Uses syscall.Kill with signal 0 (no-op) to probe process existence.
package operations

import "syscall"

// isProcessAlive checks if a process with the given PID exists.
// Returns true if the process is alive or exists but belongs to another user (EPERM).
// Returns false only if the process does not exist (ESRCH).
func isProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err != syscall.ESRCH
}
