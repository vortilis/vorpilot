//go:build linux

// logging_linux.go - fd 2 redirect on Linux.
//
// Linux Go stdlib no longer exposes Dup2(); the kernel's dup3(2) is the
// preferred syscall. With flags=0, dup3 behaves identically to dup2 —
// the new fd is closed first if already open, then the old fd is
// duplicated onto it. Semantics match what logging_darwin.go gets from
// syscall.Dup2.

package backend

import (
	"os"
	"syscall"
)

// redirectFd2 duplicates the error log file descriptor onto fd 2
// (stderr). After this call, Go runtime panic output — which bypasses
// os.Stderr and writes directly to fd 2 — is captured in the error
// log.
func redirectFd2(errFile *os.File) error {
	return syscall.Dup3(int(errFile.Fd()), 2, 0)
}
