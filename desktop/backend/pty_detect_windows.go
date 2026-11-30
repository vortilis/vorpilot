// pty_detect_windows.go - Windows registry strategy for Git Bash detection
//
// Reads HKLM\SOFTWARE\GitForWindows\InstallPath (the 4th Git Bash strategy).
// Isolated here because golang.org/x/sys/windows/registry is a
// windows-only import; the !windows counterpart is a stub in pty_detect_unix.go.

//go:build windows

package backend

import "golang.org/x/sys/windows/registry"

// gitBashRegistryRoot returns the Git-for-Windows install root from the registry,
// or "" if the key/value is absent. Real-Windows only.
func gitBashRegistryRoot() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, gitBashRegistryKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer func() { _ = k.Close() }()
	v, _, err := k.GetStringValue(gitBashRegistryValue)
	if err != nil {
		return ""
	}
	return v
}
