//go:build windows

// release_windows.go — std-handle redirect to NUL on Windows.
//
// Windows has no dup2/dup3. The OS-level equivalent is SetStdHandle, which
// rewires the process's standard handles. Combined with os.Stdout/Stderr
// reassignment in release.go, this catches both Go-level writes and any
// cgo / WebView2 / Wails native writes that target the standard handles
// directly.
//
// GUI Wails builds typically launch with no console (-H windowsgui), so
// stdout/stderr are usually detached anyway, but SetStdHandle is the
// correct API to ensure third-party code attaching a console (e.g., via
// AttachConsole) cannot accidentally surface diagnostic output.

package backend

import (
	"os"

	"golang.org/x/sys/windows"
)

// nukeStdioFD points the Windows standard handle for fd onto NUL.
// fd=1 → STD_OUTPUT_HANDLE, fd=2 → STD_ERROR_HANDLE. Other fds are no-op
// (we only mute the two that carry textual diagnostics).
func nukeStdioFD(fd uintptr) error {
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	// SetStdHandle takes ownership of the underlying OS handle; we must not
	// close devnull here (closing would invalidate the handle that Windows
	// now uses for the standard stream). Leaking one handle for process
	// lifetime is the documented pattern.
	var stdHandle uint32
	switch fd {
	case 1:
		stdHandle = windows.STD_OUTPUT_HANDLE
	case 2:
		stdHandle = windows.STD_ERROR_HANDLE
	default:
		_ = devnull.Close() // not a standard stream: nothing to redirect
		return nil
	}
	return windows.SetStdHandle(stdHandle, windows.Handle(devnull.Fd()))
}
