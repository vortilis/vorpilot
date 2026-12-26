// installed.go — the version Windows shows for the app in its list of installed
// apps.
//
// The installer writes the app's uninstall entry, but the updater replaces only
// the .exe, so the entry would keep the version of the first install for good.
// The app corrects it when it starts. Reading and writing the registry is in
// installed_windows.go; other systems keep no such list.

package updater

import (
	"log"
	"os"
	"regexp"
	"strings"
)

// uninstallKey is the entry the installer writes under HKEY_CURRENT_USER: the
// company's and the product's name of desktop/wails.json, joined (UNINST_KEY in
// build/windows/installer/wails_tools.nsh).
const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\VortilisVorPilot`

// shownVersion matches the X.Y.Z of a version. The installer writes no suffix
// (build/desktop/windows/build.sh), so neither does the app.
var shownVersion = regexp.MustCompile(`^v?([0-9]+\.[0-9]+\.[0-9]+)(-.*)?$`)

// uninstallEntry is what the app reads of its uninstall entry.
type uninstallEntry struct {
	icon    string // DisplayIcon: the installed app's file
	version string // DisplayVersion
}

// RefreshInstalledVersion makes the app's uninstall entry show version, the one
// now running. It never creates an entry: without one the app was not installed
// by an installer that writes it, and an older uninstall.exe would not remove
// it. An error is logged and changes nothing for the user.
func RefreshInstalledVersion(version string) {
	entry, found, err := readUninstallEntry(uninstallKey)
	if err != nil {
		log.Printf("updater: read the uninstall entry: %v", err)
		return
	}
	if !found {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("updater: uninstall entry: %v", err)
		return
	}
	update, ok := installedVersionUpdate(entry, exe, version)
	if !ok {
		return
	}
	if err := writeUninstallVersion(uninstallKey, update); err != nil {
		log.Printf("updater: write the uninstall entry's version: %v", err)
	}
}

// installedVersionUpdate returns the version to write into entry when the app
// running from exe has the version current. False means: leave the entry alone.
// It already shows that version, it belongs to a copy in another folder, or this
// build carries no version.
func installedVersionUpdate(entry uninstallEntry, exe, current string) (string, bool) {
	m := shownVersion.FindStringSubmatch(current)
	if m == nil || exe == "" || !strings.EqualFold(entry.icon, exe) || entry.version == m[1] {
		return "", false
	}
	return m[1], true
}
