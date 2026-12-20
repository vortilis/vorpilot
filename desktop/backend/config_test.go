// config_test.go - Unit tests for backend/config.go
//
// Tests cover:
// - LoadAppConfigFrom: first run (no file), valid JSON, corrupted JSON, empty path, empty selection,
//   the one file earlier versions saved (kubeconfigPath) read as a selection and never written back
// - ApplyKubeconfig: sets env (one file, a list in order), unsets env
// - SetKubeconfigPaths: validation (not dir, not exist, list separator), save/load roundtrip in order,
//   repeats dropped, reset to default
// - validateKubeconfigFile: valid kubeconfig, invalid YAML, directory, missing file,
//   a name defined twice told without the file's credentials
// - AddCustomKubeconfigPath: valid file, invalid file, duplicate
// - RemoveCustomKubeconfigPath: remove existing, remove a selected one (the others stay selected)
// - SetKubeconfigPaths preserves CustomPaths
// - saveAppConfig replaces the file whole (no temporary left) and readable by
//   its owner only; updateAppConfig writes nothing when its mutate reports no change
// - GetKubeconfigSettings: the selection, a selected file missing from the list stays listed
// - KubeconfigConflicts: names shared by files, in precedence order, unreadable files skipped
// - KubeconfigLoadProblem: the files in use told without secrets, "" when they load
//
// Strategy: Use LoadAppConfigFrom(tempPath) for testability (approved pattern).
// The methods that write the app config (appConfigPath) run under
// isolateAppConfig: never the developer's real Desktop config, which they would
// otherwise read and overwrite.
// BrowseKubeconfigFile requires Wails runtime -- not unit tested here.

package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// isolateAppConfig points os.UserConfigDir and os.UserHomeDir at a temporary
// directory for the test (HOME on macOS and Linux, XDG_CONFIG_HOME first on
// Linux, AppData and USERPROFILE on Windows), so appConfigPath() names a file
// there. It fails the test if the path still points elsewhere: a test that
// writes the app config must never reach the real one. Not for parallel tests
// (t.Setenv).
func isolateAppConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	t.Setenv("AppData", filepath.Join(dir, "AppData", "Roaming"))
	t.Setenv("USERPROFILE", dir)
	path := appConfigPath()
	if path == "" || !strings.HasPrefix(path, dir+string(filepath.Separator)) {
		t.Fatalf("appConfigPath() = %q, want a file under the test's %s", path, dir)
	}
	return path
}

// TestAppConfigPath_FolderName pins the settings folder's name: the Homebrew
// cask's zap list names this folder, so a rename must change both.
func TestAppConfigPath_FolderName(t *testing.T) {
	path := isolateAppConfig(t)
	if got := filepath.Base(filepath.Dir(path)); got != "VorPilot" {
		t.Errorf("settings folder = %q, want VorPilot", got)
	}
	if got := filepath.Base(path); got != "config.json" {
		t.Errorf("settings file = %q, want config.json", got)
	}
}

// === LoadAppConfigFrom tests ===

// TestLoadAppConfigFrom_FirstRun verifies default AppConfig returned when no config file exists.
func TestLoadAppConfigFrom_FirstRun(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "nonexistent", "config.json")

	cfg := LoadAppConfigFrom(configPath)
	if len(cfg.KubeconfigPaths) != 0 {
		t.Errorf("expected no KubeconfigPaths on first run, got %q", cfg.KubeconfigPaths)
	}
}

// TestLoadAppConfigFrom_ValidConfig verifies AppConfig is read correctly from JSON,
// the selection in its order, repeats and empty entries dropped.
func TestLoadAppConfigFrom_ValidConfig(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.json")

	staging := "/Users/test/.kube/staging.yaml"
	prod := "/Users/test/.kube/prod.yaml"
	data, _ := json.Marshal(AppConfig{KubeconfigPaths: []string{staging, "", prod, staging}})
	os.WriteFile(configPath, data, 0644)

	cfg := LoadAppConfigFrom(configPath)
	if !reflect.DeepEqual(cfg.KubeconfigPaths, []string{staging, prod}) {
		t.Errorf("expected [%q %q], got %q", staging, prod, cfg.KubeconfigPaths)
	}
}

// TestLoadAppConfigFrom_LegacyPath verifies the one file earlier versions saved
// is read as a selection of that file and is not kept for writing.
func TestLoadAppConfigFrom_LegacyPath(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.json")

	legacy := "/Users/test/.kube/staging.yaml"
	os.WriteFile(configPath, []byte(`{"kubeconfigPath": "`+legacy+`", "customPaths": ["/x/custom.yaml"]}`), 0644)

	cfg := LoadAppConfigFrom(configPath)
	if !reflect.DeepEqual(cfg.KubeconfigPaths, []string{legacy}) {
		t.Errorf("expected [%q], got %q", legacy, cfg.KubeconfigPaths)
	}
	if cfg.LegacyKubeconfigPath != "" {
		t.Errorf("expected the legacy field cleared, got %q", cfg.LegacyKubeconfigPath)
	}
	if !reflect.DeepEqual(cfg.CustomPaths, []string{"/x/custom.yaml"}) {
		t.Errorf("expected CustomPaths kept, got %q", cfg.CustomPaths)
	}
	data, _ := json.Marshal(cfg)
	if strings.Contains(string(data), `"kubeconfigPath"`) {
		t.Errorf("expected no kubeconfigPath written back, got %s", data)
	}
}

// TestLoadAppConfigFrom_LegacyPathIgnoredWithSelection verifies the new field
// wins when both are present.
func TestLoadAppConfigFrom_LegacyPathIgnoredWithSelection(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.json")

	os.WriteFile(configPath, []byte(`{"kubeconfigPath": "/old.yaml", "kubeconfigPaths": ["/a.yaml", "/b.yaml"]}`), 0644)

	cfg := LoadAppConfigFrom(configPath)
	if !reflect.DeepEqual(cfg.KubeconfigPaths, []string{"/a.yaml", "/b.yaml"}) {
		t.Errorf("expected [/a.yaml /b.yaml], got %q", cfg.KubeconfigPaths)
	}
}

// TestLoadAppConfigFrom_CorruptedJSON verifies fallback to defaults on parse error.
func TestLoadAppConfigFrom_CorruptedJSON(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.json")

	os.WriteFile(configPath, []byte("not valid json {{{"), 0644)

	cfg := LoadAppConfigFrom(configPath)
	if len(cfg.KubeconfigPaths) != 0 {
		t.Errorf("expected no KubeconfigPaths on corrupted JSON, got %q", cfg.KubeconfigPaths)
	}
}

// TestLoadAppConfigFrom_EmptyPath verifies default returned on empty path.
func TestLoadAppConfigFrom_EmptyPath(t *testing.T) {
	cfg := LoadAppConfigFrom("")
	if len(cfg.KubeconfigPaths) != 0 {
		t.Errorf("expected no KubeconfigPaths on empty path, got %q", cfg.KubeconfigPaths)
	}
}

// TestLoadAppConfigFrom_EmptySelection verifies an empty selection is read as system default.
func TestLoadAppConfigFrom_EmptySelection(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.json")

	os.WriteFile(configPath, []byte(`{"kubeconfigPaths": [], "kubeconfigPath": ""}`), 0644)

	cfg := LoadAppConfigFrom(configPath)
	if len(cfg.KubeconfigPaths) != 0 {
		t.Errorf("expected no KubeconfigPaths, got %q", cfg.KubeconfigPaths)
	}
}

// === ApplyKubeconfig tests ===

// TestApplyKubeconfig_Override verifies KUBECONFIG env is set to the one file.
func TestApplyKubeconfig_Override(t *testing.T) {
	t.Setenv("KUBECONFIG", "")

	ApplyKubeconfig([]string{"/tmp/test.yaml"})
	got := os.Getenv("KUBECONFIG")
	if got != "/tmp/test.yaml" {
		t.Errorf("expected KUBECONFIG=/tmp/test.yaml, got %q", got)
	}
}

// TestApplyKubeconfig_List verifies several files become one KUBECONFIG list in their order.
func TestApplyKubeconfig_List(t *testing.T) {
	t.Setenv("KUBECONFIG", "")

	ApplyKubeconfig([]string{"/tmp/b.yaml", "/tmp/a.yaml", "/tmp/b.yaml"})
	got := os.Getenv("KUBECONFIG")
	want := "/tmp/b.yaml" + string(filepath.ListSeparator) + "/tmp/a.yaml"
	if got != want {
		t.Errorf("expected KUBECONFIG=%q, got %q", want, got)
	}
}

// TestApplyKubeconfig_Reset verifies KUBECONFIG env is unset.
func TestApplyKubeconfig_Reset(t *testing.T) {
	t.Setenv("KUBECONFIG", "/some/inherited/path")

	ApplyKubeconfig(nil)
	if got, set := os.LookupEnv("KUBECONFIG"); set {
		t.Errorf("expected KUBECONFIG unset, got %q", got)
	}
}

// === SetKubeconfigPaths tests ===
// Note: SetKubeconfigPaths is a method on *ScoutBackend but uses appConfigPath() internally.
// We test validation + file I/O by creating a minimal &ScoutBackend{}; the
// tests that reach the write run under isolateAppConfig.

// makeTestBackend creates a minimal ScoutBackend for testing -- no Wails runtime needed.
// SetKubeconfigPaths does not use wailsCtx, so this is safe.
func makeTestBackend() *ScoutBackend {
	return &ScoutBackend{
		subs: newSubscriptionRegistry(),
	}
}

// writeKubeconfig writes content to dir/name and returns the path.
func writeKubeconfig(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to create test kubeconfig: %v", err)
	}
	return path
}

// TestSetKubeconfigPaths_Validation_NotExist verifies error on missing file.
func TestSetKubeconfigPaths_Validation_NotExist(t *testing.T) {
	configPath := isolateAppConfig(t)
	b := makeTestBackend()
	valid := writeKubeconfig(t, t.TempDir(), "config", validKubeconfigYAML)

	err := b.SetKubeconfigPaths([]string{valid, "/this/path/does/not/exist/config.yaml"})
	if err == nil {
		t.Error("expected error for non-existent file, got nil")
	}
	if _, statErr := os.Stat(configPath); statErr == nil {
		t.Error("expected nothing saved when a file is refused")
	}
}

// TestSetKubeconfigPaths_Validation_Directory verifies error on directory path.
func TestSetKubeconfigPaths_Validation_Directory(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()
	tmpDir := t.TempDir()

	err := b.SetKubeconfigPaths([]string{tmpDir}) // tmpDir is a directory, not a file
	if err == nil {
		t.Error("expected error for directory path, got nil")
	}
}

// TestSetKubeconfigPaths_Validation_ListSeparator verifies a path KUBECONFIG
// would split in two is refused.
func TestSetKubeconfigPaths_Validation_ListSeparator(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()
	path := writeKubeconfig(t, t.TempDir(), "a"+string(filepath.ListSeparator)+"b.yaml", validKubeconfigYAML)

	err := b.SetKubeconfigPaths([]string{path})
	if err == nil || !strings.Contains(err.Error(), "separates the files of KUBECONFIG") {
		t.Errorf("expected the list separator refused, got %v", err)
	}
}

// TestSetKubeconfigPaths_SaveRoundtrip verifies save + LoadAppConfigFrom reads
// back the files in the order given, repeats dropped.
func TestSetKubeconfigPaths_SaveRoundtrip(t *testing.T) {
	configPath := isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	second := writeKubeconfig(t, tmpDir, "z.yaml", "apiVersion: v1\nkind: Config\n")
	first := writeKubeconfig(t, tmpDir, "a.yaml", "apiVersion: v1\nkind: Config\n")

	if err := b.SetKubeconfigPaths([]string{second, first, second, ""}); err != nil {
		t.Fatalf("SetKubeconfigPaths failed: %v", err)
	}

	cfg := LoadAppConfigFrom(configPath)
	if !reflect.DeepEqual(cfg.KubeconfigPaths, []string{second, first}) {
		t.Errorf("expected [%q %q], got %q", second, first, cfg.KubeconfigPaths)
	}
}

// TestSetKubeconfigPaths_ReplacesLegacyPath verifies a save drops the field
// earlier versions wrote.
func TestSetKubeconfigPaths_ReplacesLegacyPath(t *testing.T) {
	configPath := isolateAppConfig(t)
	b := makeTestBackend()
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`{"kubeconfigPath": "/previous/override.yaml"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	path := writeKubeconfig(t, t.TempDir(), "config", validKubeconfigYAML)

	if err := b.SetKubeconfigPaths([]string{path}); err != nil {
		t.Fatalf("SetKubeconfigPaths failed: %v", err)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"kubeconfigPath"`) {
		t.Errorf("expected no kubeconfigPath in the saved config, got %s", data)
	}
	if cfg := LoadAppConfigFrom(configPath); !reflect.DeepEqual(cfg.KubeconfigPaths, []string{path}) {
		t.Errorf("expected [%q], got %q", path, cfg.KubeconfigPaths)
	}
}

// TestSetKubeconfigPaths_ResetToDefault verifies no path clears the override.
func TestSetKubeconfigPaths_ResetToDefault(t *testing.T) {
	configPath := isolateAppConfig(t)
	b := makeTestBackend()

	// A previous override, so the reset has something to clear.
	data, _ := json.Marshal(AppConfig{KubeconfigPaths: []string{"/previous/override.yaml"}})
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := b.SetKubeconfigPaths(nil); err != nil {
		t.Fatalf("SetKubeconfigPaths(nil) failed: %v", err)
	}

	cfg := LoadAppConfigFrom(configPath)
	if len(cfg.KubeconfigPaths) != 0 {
		t.Errorf("expected no KubeconfigPaths after reset, got %q", cfg.KubeconfigPaths)
	}
}

// === validateKubeconfigFile tests ===

// validKubeconfigYAML is a minimal valid kubeconfig for clientcmd.LoadFromFile.
const validKubeconfigYAML = `apiVersion: v1
kind: Config
clusters: []
contexts: []
users: []
`

// TestValidateKubeconfigFile_Valid verifies acceptance of a valid kubeconfig.
func TestValidateKubeconfigFile_Valid(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "config")
	os.WriteFile(path, []byte(validKubeconfigYAML), 0644)

	err := validateKubeconfigFile(path)
	if err != nil {
		t.Errorf("expected no error for valid kubeconfig, got: %v", err)
	}
}

// TestValidateKubeconfigFile_InvalidYAML verifies rejection of non-kubeconfig file.
func TestValidateKubeconfigFile_InvalidYAML(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "not-kubeconfig.txt")
	os.WriteFile(path, []byte("this is not yaml at all {{{"), 0644)

	err := validateKubeconfigFile(path)
	if err == nil {
		t.Error("expected error for invalid YAML, got nil")
	}
}

// TestValidateKubeconfigFile_DuplicateNameKeepsSecrets: a user listed twice
// fails client-go's conversion with the whole list printed; the error shown
// in Settings and logged names the user, never its token.
func TestValidateKubeconfigFile_DuplicateNameKeepsSecrets(t *testing.T) {
	const token = "validate-secret-token"
	path := writeKubeconfig(t, t.TempDir(), "config", "apiVersion: v1\nkind: Config\nusers:\n"+
		"- name: dev\n  user:\n    token: "+token+"\n- name: dev\n  user:\n    token: "+token+"\n")

	err := validateKubeconfigFile(path)
	if err == nil {
		t.Fatal("expected an error for a user defined twice")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error quotes the token: %v", err)
	}
	if !strings.Contains(err.Error(), `user "dev" is defined more than once`) {
		t.Fatalf("error does not say what is wrong: %v", err)
	}
}

// TestValidateKubeconfigFile_Directory verifies rejection of directory path.
func TestValidateKubeconfigFile_Directory(t *testing.T) {
	err := validateKubeconfigFile(t.TempDir())
	if err == nil {
		t.Error("expected error for directory path, got nil")
	}
}

// TestValidateKubeconfigFile_Missing verifies rejection of non-existent path.
func TestValidateKubeconfigFile_Missing(t *testing.T) {
	err := validateKubeconfigFile("/this/path/does/not/exist")
	if err == nil {
		t.Error("expected error for missing file, got nil")
	}
}

// === AddCustomKubeconfigPath / RemoveCustomKubeconfigPath tests ===

// TestAddCustomKubeconfigPath_Valid verifies adding a valid kubeconfig to CustomPaths.
func TestAddCustomKubeconfigPath_Valid(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "custom.yaml")
	os.WriteFile(path, []byte(validKubeconfigYAML), 0644)

	err := b.AddCustomKubeconfigPath(path)
	if err != nil {
		t.Fatalf("AddCustomKubeconfigPath failed: %v", err)
	}

	cfg := LoadAppConfigFrom(appConfigPath())
	if len(cfg.CustomPaths) != 1 || cfg.CustomPaths[0] != path {
		t.Errorf("expected CustomPaths=[%q], got %v", path, cfg.CustomPaths)
	}
}

// TestAddCustomKubeconfigPath_Invalid verifies rejection of invalid kubeconfig.
func TestAddCustomKubeconfigPath_Invalid(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "bad.txt")
	os.WriteFile(path, []byte("not a kubeconfig"), 0644)

	err := b.AddCustomKubeconfigPath(path)
	if err == nil {
		t.Error("expected error for invalid kubeconfig, got nil")
	}
}

// TestAddCustomKubeconfigPath_Duplicate verifies duplicate paths are silently skipped.
func TestAddCustomKubeconfigPath_Duplicate(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "dup.yaml")
	os.WriteFile(path, []byte(validKubeconfigYAML), 0644)

	b.AddCustomKubeconfigPath(path)
	b.AddCustomKubeconfigPath(path) // duplicate

	cfg := LoadAppConfigFrom(appConfigPath())
	if len(cfg.CustomPaths) != 1 {
		t.Errorf("expected 1 custom path (no duplicates), got %d", len(cfg.CustomPaths))
	}
}

// TestRemoveCustomKubeconfigPath_Existing verifies removing a custom path.
func TestRemoveCustomKubeconfigPath_Existing(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "remove-me.yaml")
	os.WriteFile(path, []byte(validKubeconfigYAML), 0644)

	b.AddCustomKubeconfigPath(path)

	err := b.RemoveCustomKubeconfigPath(path)
	if err != nil {
		t.Fatalf("RemoveCustomKubeconfigPath failed: %v", err)
	}

	cfg := LoadAppConfigFrom(appConfigPath())
	if len(cfg.CustomPaths) != 0 {
		t.Errorf("expected empty CustomPaths after remove, got %v", cfg.CustomPaths)
	}
}

// TestRemoveCustomKubeconfigPath_ResetsActiveKubeconfig verifies that removing
// the only selected kubeconfig path resets the selection to system default.
func TestRemoveCustomKubeconfigPath_ResetsActiveKubeconfig(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "active.yaml")
	os.WriteFile(path, []byte(validKubeconfigYAML), 0644)

	// Add as custom path and select it
	b.AddCustomKubeconfigPath(path)
	b.SetKubeconfigPaths([]string{path})

	// Remove — should also clear the selection
	b.RemoveCustomKubeconfigPath(path)

	cfg := LoadAppConfigFrom(appConfigPath())
	if len(cfg.KubeconfigPaths) != 0 {
		t.Errorf("expected no KubeconfigPaths after removing the selected path, got %q", cfg.KubeconfigPaths)
	}
}

// TestRemoveCustomKubeconfigPath_KeepsOtherSelected verifies that removing one
// selected path leaves the others selected, in their order.
func TestRemoveCustomKubeconfigPath_KeepsOtherSelected(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	first := writeKubeconfig(t, tmpDir, "first.yaml", validKubeconfigYAML)
	removed := writeKubeconfig(t, tmpDir, "removed.yaml", validKubeconfigYAML)
	last := writeKubeconfig(t, tmpDir, "last.yaml", validKubeconfigYAML)
	b.AddCustomKubeconfigPath(removed)
	if err := b.SetKubeconfigPaths([]string{first, removed, last}); err != nil {
		t.Fatal(err)
	}

	if err := b.RemoveCustomKubeconfigPath(removed); err != nil {
		t.Fatal(err)
	}

	cfg := LoadAppConfigFrom(appConfigPath())
	if !reflect.DeepEqual(cfg.KubeconfigPaths, []string{first, last}) {
		t.Errorf("expected [%q %q], got %q", first, last, cfg.KubeconfigPaths)
	}
}

// TestSaveAppConfig_AtomicReplace: the save replaces config.json whole and
// leaves no temporary file next to it.
func TestSaveAppConfig_AtomicReplace(t *testing.T) {
	path := isolateAppConfig(t)
	if err := saveAppConfig(AppConfig{KubeconfigPaths: []string{"/a"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveAppConfig(AppConfig{KubeconfigPaths: []string{"/b"}}); err != nil {
		t.Fatal(err)
	}
	if got := LoadAppConfigFrom(path).KubeconfigPaths; !reflect.DeepEqual(got, []string{"/b"}) {
		t.Fatalf("paths = %q, want [/b]", got)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("config dir holds %d entries, want only config.json", len(entries))
	}
}

// TestSaveAppConfig_OwnerOnly: the saved file is readable by its owner only,
// an older one readable by others too included.
func TestSaveAppConfig_OwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps no Unix mode bits")
	}
	path := isolateAppConfig(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"customPaths":["/a"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := updateAppConfig(func(cfg *AppConfig) bool {
		cfg.KubeconfigPaths = []string{"/a"}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("config.json mode = %o, want 600", mode)
	}
}

// TestUpdateAppConfig_NoChangeNoWrite: a mutate that reports no change writes nothing.
func TestUpdateAppConfig_NoChangeNoWrite(t *testing.T) {
	path := isolateAppConfig(t)
	if err := updateAppConfig(func(*AppConfig) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("config.json written without a change: %v", err)
	}
}

// TestSetKubeconfigPaths_PreservesCustomPaths verifies that SetKubeconfigPaths
// does not wipe CustomPaths when changing the selection.
func TestSetKubeconfigPaths_PreservesCustomPaths(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	tmpDir := t.TempDir()
	customPath := filepath.Join(tmpDir, "custom.yaml")
	activePath := filepath.Join(tmpDir, "active.yaml")
	os.WriteFile(customPath, []byte(validKubeconfigYAML), 0644)
	os.WriteFile(activePath, []byte(validKubeconfigYAML), 0644)

	// Add custom path first
	b.AddCustomKubeconfigPath(customPath)

	// Select a path — must NOT wipe CustomPaths
	b.SetKubeconfigPaths([]string{activePath})

	cfg := LoadAppConfigFrom(appConfigPath())
	if len(cfg.CustomPaths) != 1 || cfg.CustomPaths[0] != customPath {
		t.Errorf("expected CustomPaths=[%q] preserved after SetKubeconfigPaths, got %v", customPath, cfg.CustomPaths)
	}
	if !reflect.DeepEqual(cfg.KubeconfigPaths, []string{activePath}) {
		t.Errorf("expected KubeconfigPaths=[%q], got %q", activePath, cfg.KubeconfigPaths)
	}
}

// === GetKubeconfigSettings tests ===

// TestGetKubeconfigSettings_Selection verifies the selection comes back in its
// order, the system default is ~/.kube/config, and a selected file missing
// from the list (deleted from ~/.kube/) stays listed as missing.
func TestGetKubeconfigSettings_Selection(t *testing.T) {
	isolateAppConfig(t)
	t.Setenv("KUBECONFIG", "")
	b := makeTestBackend()

	home, _ := os.UserHomeDir()
	kubeDir := filepath.Join(home, ".kube")
	if err := os.MkdirAll(kubeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scanned := writeKubeconfig(t, kubeDir, "config", validKubeconfigYAML)
	gone := writeKubeconfig(t, kubeDir, "gone.yaml", validKubeconfigYAML)
	if err := b.SetKubeconfigPaths([]string{gone, scanned}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	s := b.GetKubeconfigSettings()
	if !reflect.DeepEqual(s.CurrentPaths, []string{gone, scanned}) {
		t.Errorf("expected CurrentPaths [%q %q], got %q", gone, scanned, s.CurrentPaths)
	}
	if s.DefaultPath != filepath.Join(kubeDir, "config") {
		t.Errorf("expected DefaultPath ~/.kube/config, got %q", s.DefaultPath)
	}
	var goneEntry *KubeconfigFile
	for i := range s.Files {
		if s.Files[i].Path == gone {
			goneEntry = &s.Files[i]
		}
	}
	if goneEntry == nil || goneEntry.Exists || goneEntry.Custom {
		t.Errorf("expected the deleted selected file listed as missing, not custom; got %+v in %+v", goneEntry, s.Files)
	}
}

// TestGetKubeconfigSettings_NoSelection verifies CurrentPaths is an empty
// list, never nil (the frontend reads it as an array).
func TestGetKubeconfigSettings_NoSelection(t *testing.T) {
	isolateAppConfig(t)
	b := makeTestBackend()

	s := b.GetKubeconfigSettings()
	if s.CurrentPaths == nil || len(s.CurrentPaths) != 0 {
		t.Errorf("expected an empty CurrentPaths, got %#v", s.CurrentPaths)
	}
}

// === KubeconfigConflicts tests ===

const conflictFirstYAML = `apiVersion: v1
kind: Config
clusters:
- name: default
  cluster: {server: "https://first.example:6443"}
- name: only-first
  cluster: {server: "https://only-first.example:6443"}
users:
- name: default
  user: {token: first}
contexts:
- name: default
  context: {cluster: default, user: default}
- name: first
  context: {cluster: only-first, user: default}
`

const conflictSecondYAML = `apiVersion: v1
kind: Config
clusters:
- name: default
  cluster: {server: "https://second.example:6443"}
users:
- name: default
  user: {token: second}
- name: admin
  user: {token: second-admin}
contexts:
- name: default
  context: {cluster: default, user: default}
- name: second
  context: {cluster: default, user: admin}
`

// TestKubeconfigConflicts_SharedNames verifies every kind of shared name is
// reported, sorted by kind, with the files in the given (precedence) order.
func TestKubeconfigConflicts_SharedNames(t *testing.T) {
	b := makeTestBackend()
	tmpDir := t.TempDir()
	first := writeKubeconfig(t, tmpDir, "first.yaml", conflictFirstYAML)
	second := writeKubeconfig(t, tmpDir, "second.yaml", conflictSecondYAML)

	got := b.KubeconfigConflicts([]string{second, first})
	want := []KubeconfigConflict{
		{Kind: "context", Name: "default", Files: []string{second, first}},
		{Kind: "cluster", Name: "default", Files: []string{second, first}},
		{Kind: "user", Name: "default", Files: []string{second, first}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %+v, got %+v", want, got)
	}
}

// TestKubeconfigLoadProblem: the files in use (KUBECONFIG) are told as the
// page with no cluster shows them — the file and what is wrong, no secret —
// and nothing when they load.
func TestKubeconfigLoadProblem(t *testing.T) {
	const token = "load-problem-secret-token"
	b := makeTestBackend()
	dir := t.TempDir()
	good := writeKubeconfig(t, dir, "good.yaml", validKubeconfigYAML)
	broken := writeKubeconfig(t, dir, "broken.yaml", "apiVersion: v1\nkind: Config\nusers:\n"+
		"- name: dev\n  user:\n    token: "+token+"\n- name: dev\n  user:\n    token: "+token+"\n")

	t.Setenv("KUBECONFIG", good)
	if got := b.KubeconfigLoadProblem(); got != "" {
		t.Errorf("a file that loads: %q", got)
	}
	t.Setenv("KUBECONFIG", good+string(os.PathListSeparator)+broken)
	got := b.KubeconfigLoadProblem()
	if got != broken+`: user "dev" is defined more than once in this file` {
		t.Errorf("a file that does not load: %q", got)
	}
	if strings.Contains(got, token) {
		t.Fatalf("the problem quotes the token: %s", got)
	}
}

// TestKubeconfigConflicts_None verifies one file, distinct files, a repeated
// file and an unreadable one report nothing (an empty list, never nil).
func TestKubeconfigConflicts_None(t *testing.T) {
	b := makeTestBackend()
	tmpDir := t.TempDir()
	first := writeKubeconfig(t, tmpDir, "first.yaml", conflictFirstYAML)
	empty := writeKubeconfig(t, tmpDir, "empty.yaml", validKubeconfigYAML)
	broken := writeKubeconfig(t, tmpDir, "broken.yaml", "not a kubeconfig {{{")

	for name, paths := range map[string][]string{
		"one file":    {first},
		"distinct":    {first, empty},
		"repeated":    {first, first},
		"unreadable":  {first, broken, filepath.Join(tmpDir, "missing.yaml")},
		"no file":     nil,
		"empty entry": {"", first},
	} {
		got := b.KubeconfigConflicts(paths)
		if got == nil || len(got) != 0 {
			t.Errorf("%s: expected no conflicts, got %#v", name, got)
		}
	}
}
