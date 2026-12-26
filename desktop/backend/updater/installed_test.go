package updater

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestInstalledVersionUpdate(t *testing.T) {
	const exe = `C:\Users\jo\AppData\Local\Programs\Vortilis\VorPilot\VorPilot.exe`
	for _, tc := range []struct {
		name, icon, shown, current, want string
	}{
		{"after an update", exe, "0.19.0", "0.20.0", "0.20.0"},
		{"after going back to an older version", exe, "0.20.0", "0.19.0", "0.19.0"},
		{"already right", exe, "0.20.0", "0.20.0", ""},
		{"a version with v", exe, "0.19.0", "v0.20.0", "0.20.0"},
		{"a test build shows no suffix", exe, "0.19.0", "0.20.0-debug.1", "0.20.0"},
		{"a test build already shown", exe, "0.20.0", "0.20.0-debug.1", ""},
		{"no version in the entry", exe, "", "0.20.0", "0.20.0"},
		{"the path in other letter case", strings.ToLower(exe), "0.19.0", "0.20.0", "0.20.0"},
		{"a copy in another folder", `D:\Tools\VorPilot.exe`, "0.19.0", "0.20.0", ""},
		{"an entry without the app's file", "", "0.19.0", "0.20.0", ""},
		{"a build without a version", exe, "0.19.0", "dev", ""},
		{"a build from a commit", exe, "0.19.0", "ca2d7bc", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := installedVersionUpdate(uninstallEntry{icon: tc.icon, version: tc.shown}, exe, tc.current)
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("got %q, %v; want %q", got, ok, tc.want)
			}
		})
	}
	if _, ok := installedVersionUpdate(uninstallEntry{version: "0.19.0"}, "", "0.20.0"); ok {
		t.Error("an unknown executable matches an entry without a file")
	}
}

// The installer derives the entry's name from wails.json; the app looks for it
// under a constant.
func TestUninstallKeyIsTheInstallers(t *testing.T) {
	raw, err := os.ReadFile("../../wails.json")
	if err != nil {
		t.Fatal(err)
	}
	var project struct {
		Info struct {
			CompanyName string `json:"companyName"`
			ProductName string `json:"productName"`
		} `json:"info"`
	}
	if err := json.Unmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	want := `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + project.Info.CompanyName + project.Info.ProductName
	if uninstallKey != want {
		t.Errorf("uninstallKey is %q, the installer writes %q", uninstallKey, want)
	}
}
