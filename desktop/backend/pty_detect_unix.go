// pty_detect_unix.go - non-Windows stub for the registry Git Bash strategy.
// The real implementation lives in pty_detect_windows.go.

//go:build !windows

package backend

// gitBashRegistryRoot is a no-op off Windows (no Windows registry).
func gitBashRegistryRoot() string { return "" }
