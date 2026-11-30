//go:build darwin

// logging_darwin.go - fd 2 redirect on macOS.
//
// macOS (Darwin) exposes dup2(2) via syscall.Dup2. Linux removed Dup2
// from the Go syscall package in favor of Dup3 (which takes a flags
// arg); see logging_linux.go for that path. Split per-platform rather
// than using a build-tagged union file because the two implementations
// pick different symbols; keeping them apart is clearer than a single
// file wired with multiple `//go:build` variants.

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
	return syscall.Dup2(int(errFile.Fd()), 2)
}
