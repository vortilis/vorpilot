//go:build !windows

package updater

// Only Windows keeps a list of installed apps with their versions apart from the
// apps (installed_windows.go).
func readUninstallEntry(string) (uninstallEntry, bool, error) { return uninstallEntry{}, false, nil }

func writeUninstallVersion(string, string) error { return nil }
