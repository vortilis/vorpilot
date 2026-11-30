//go:build windows

// Platform-specific process liveness check for Windows.
// Uses syscall.OpenProcess with PROCESS_QUERY_LIMITED_INFORMATION access right
// to probe process existence without requiring elevated privileges.
//
// Note: syscall package is frozen since Go 1.4, but OpenProcess/CloseHandle
// are stable Windows API present since early Go versions. If Go deprecates
// these in the future, migration to golang.org/x/sys/windows is a trivial
// drop-in replacement.
package operations

import "syscall"

const processQueryLimitedInformation = 0x1000

// isProcessAlive checks if a process with the given PID exists.
// Opens the process with minimal access rights. If OpenProcess fails,
// the process is considered dead (or inaccessible, treated as dead for cleanup safety).
func isProcessAlive(pid int) bool {
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	_ = syscall.CloseHandle(handle)
	return true
}
