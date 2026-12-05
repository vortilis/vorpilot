//go:build windows

// logging_windows.go - fd 2 redirect stub for Windows.
//
// Windows does not support syscall.Dup2. Panic output will go to the
// terminal only (not captured in vorpilot-error.log). Go-level stderr
// (fmt.Fprintf, log.Print) is still captured via the pipe.

package backend

import "os"

// redirectFd2 is a no-op on Windows (no Dup2 support).
func redirectFd2(_ *os.File) error {
	return nil
}
