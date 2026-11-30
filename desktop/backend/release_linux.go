//go:build linux

// release_linux.go — fd-level /dev/null redirect on Linux.
//
// Linux Go stdlib no longer exposes Dup2; dup3(2) with flags=0 is the
// equivalent (closes target fd if open, then duplicates). Same approach as
// logging_linux.go's redirectFd2.

package backend

import (
	"os"
	"syscall"
)

// nukeStdioFD duplicates /dev/null onto the given fd (1 = stdout, 2 = stderr).
// Catches runtime panic output, cgo writes (e.g., webkit2gtk warnings), and
// any third-party C-library writes that bypass Go's os.Stdout/os.Stderr.
func nukeStdioFD(fd uintptr) error {
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	// The duplicate keeps /dev/null open on fd; this handle is no longer needed.
	defer func() { _ = devnull.Close() }()
	return syscall.Dup3(int(devnull.Fd()), int(fd), 0)
}
