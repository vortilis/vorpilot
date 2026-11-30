//go:build windows

// env_windows.go is a no-op on Windows.
// Windows GUI apps inherit system-wide environment variables,
// so the PATH issue that affects macOS/Linux doesn't occur.
package main

func init() {
	// No-op: Windows handles PATH correctly for GUI apps
}
