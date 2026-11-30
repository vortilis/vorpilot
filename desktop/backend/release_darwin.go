//go:build darwin

// release_darwin.go — fd-level /dev/null redirect on macOS.
//
// macOS exposes dup2(2) via syscall.Dup2 (Linux removed it in favor of
// dup3 — see release_linux.go). Same syscall family used by
// logging_darwin.go's redirectFd2.

package backend

import (
	"os"
	"syscall"
)

// nukeStdioFD duplicates /dev/null onto the given fd (1 = stdout, 2 = stderr).
// Catches runtime panic output, cgo writes, and any third-party C-library
// writes that bypass Go's os.Stdout/os.Stderr.
func nukeStdioFD(fd uintptr) error {
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	// The duplicate keeps /dev/null open on fd; this handle is no longer needed.
	defer func() { _ = devnull.Close() }()
	return syscall.Dup2(int(devnull.Fd()), int(fd))
}
