// installed_windows.go — the app's uninstall entry in the registry, see
// installed.go.

//go:build windows

package updater

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

// readUninstallEntry returns the current user's entry at path; false when there
// is none. A value that is missing reads as "": without its file the entry is not
// taken for ours, without the version it gets one.
func readUninstallEntry(path string) (uninstallEntry, bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return uninstallEntry{}, false, nil
	}
	if err != nil {
		return uninstallEntry{}, false, err
	}
	defer func() { _ = key.Close() }()
	icon, _, _ := key.GetStringValue("DisplayIcon")
	version, _, _ := key.GetStringValue("DisplayVersion")
	return uninstallEntry{icon: icon, version: version}, true, nil
}

func writeUninstallVersion(path, version string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer func() { _ = key.Close() }()
	return key.SetStringValue("DisplayVersion", version)
}
