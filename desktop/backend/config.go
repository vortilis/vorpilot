// config.go - Application configuration management for the Desktop app
//
// Manages persistent app settings stored in os.UserConfigDir()/VorPilot/config.json.
// Provides kubeconfig selection for desktop mode (Wails only, not web).
//
// Config path (the same folder name as the log folder; versions before the
// rename used "vorp", which is no longer read — an older install starts once
// with default settings):
//   macOS:   ~/Library/Application Support/VorPilot/config.json
//   Linux:   ~/.config/VorPilot/config.json
//   Windows: %APPDATA%\VorPilot\config.json
//
// Usage flow:
//   1. main.go: LoadAppConfig() -> ApplyKubeconfig(paths) -> NewScoutBackend()
//   2. SettingsPage: GetKubeconfigSettings() -> KubeconfigConflicts() -> SetKubeconfigPaths() -> reloadApp()
//   3. Browse: BrowseKubeconfigFile() -> AddCustomKubeconfigPath() -> persist in CustomPaths
//   4. Remove: RemoveCustomKubeconfigPath() -> remove from CustomPaths and from the selection
//   5. No cluster: KubeconfigLoadProblem() -> why the files in use do not load
//
// Several files are selected as one KUBECONFIG list: client-go merges them the
// way kubectl does, the first file to define a context, cluster or user name
// wins, and current-context comes from the first file that sets it. The
// selection keeps the order the files were picked in, so the winner of a name
// does not change on its own.

package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// === Config types ===

// AppConfig is the persistent application configuration stored in config.json.
type AppConfig struct {
	// KubeconfigPaths are the selected kubeconfig files in precedence order
	// (empty = system default, ~/.kube/config).
	KubeconfigPaths []string `json:"kubeconfigPaths,omitempty"`
	CustomPaths     []string `json:"customPaths,omitempty"` // Persistent custom file paths added via Browse
	// LegacyKubeconfigPath is the one file earlier versions saved. LoadAppConfigFrom
	// reads it as a selection of that file and clears it, so it is never written back.
	LegacyKubeconfigPath string `json:"kubeconfigPath,omitempty"`
	// Cloud is what the add-from-cloud wizard keeps between runs
	// (cloud_settings.go); nil until it keeps something. A version of the app
	// without the field drops it when it saves the file.
	Cloud *CloudSettings `json:"cloud,omitempty"`
}

// KubeconfigFile represents a single kubeconfig file found on disk.
type KubeconfigFile struct {
	Path   string `json:"path"`   // Absolute path to the file
	Name   string `json:"name"`   // Display name (filepath.Base)
	Exists bool   `json:"exists"` // File exists on disk (false if deleted after config was saved)
	Custom bool   `json:"custom"` // true = added via Browse (removable), false = scanned from ~/.kube/
}

// KubeconfigSettings is the complete data needed to render the Settings UI.
type KubeconfigSettings struct {
	CurrentPaths []string         `json:"currentPaths"` // From config.json, in precedence order (empty = system default active)
	DefaultPath  string           `json:"defaultPath"`  // The system default: ~/.kube/config
	EnvValue     string           `json:"envValue"`     // Raw $KUBECONFIG env value for informational display
	Files        []KubeconfigFile `json:"files"`        // Scanned files from ~/.kube/
}

// KubeconfigConflict is a name that more than one selected file defines.
type KubeconfigConflict struct {
	Kind  string   `json:"kind"`  // "context", "cluster" or "user"
	Name  string   `json:"name"`  // The name the files share
	Files []string `json:"files"` // The files defining it, in precedence order: the first one wins
}

// === Scan limits ===

const (
	// kubeconfigScanMax is the maximum number of files returned from ~/.kube/ scan.
	kubeconfigScanMax = 50
	// configDirName is the subdirectory under os.UserConfigDir().
	configDirName = "VorPilot"
	// configFileName is the name of the config file.
	configFileName = "config.json"
)

// === Config path helpers ===

// appConfigPath returns the path to config.json.
// Falls back to ~/.VorPilot/config.json if os.UserConfigDir() fails.
func appConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		// Fallback: use home directory
		home, err2 := os.UserHomeDir()
		if err2 != nil {
			return ""
		}
		return filepath.Join(home, "."+configDirName, configFileName)
	}
	return filepath.Join(dir, configDirName, configFileName)
}

// === LoadAppConfig ===

// LoadAppConfigFrom reads config.json from the given path and returns AppConfig.
// Returns zero-value AppConfig (empty KubeconfigPath) on first run or parse error.
// This is the testable internal function; tests call it with a temp dir path.
func LoadAppConfigFrom(configPath string) AppConfig {
	if configPath == "" {
		fmt.Printf("[Config] Warning: empty config path, using defaults\n")
		return AppConfig{}
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Printf("[Config] No config file found, using defaults\n")
		} else {
			fmt.Printf("[Config] Warning: failed to read config: %v (using defaults)\n", err)
		}
		return AppConfig{}
	}

	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		fmt.Printf("[Config] Warning: config parse error: %v (using defaults)\n", err)
		return AppConfig{}
	}
	if len(cfg.KubeconfigPaths) == 0 && cfg.LegacyKubeconfigPath != "" {
		cfg.KubeconfigPaths = []string{cfg.LegacyKubeconfigPath}
	}
	cfg.LegacyKubeconfigPath = ""
	cfg.KubeconfigPaths = normalizeKubeconfigPaths(cfg.KubeconfigPaths)

	fmt.Printf("[Config] Loaded from %s\n", configPath)
	fmt.Printf("[Config] Loaded: kubeconfigPaths=%q\n", cfg.KubeconfigPaths)
	return cfg
}

// normalizeKubeconfigPaths drops empty entries and repeats, keeping the first
// occurrence: the order is the precedence. Returns nil for no path.
func normalizeKubeconfigPaths(paths []string) []string {
	var out []string
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// LoadAppConfig reads config.json and returns AppConfig.
// Returns zero-value AppConfig (no kubeconfig selected) on first run or parse error.
// This is a package-level function called from main.go before ScoutBackend is created.
func LoadAppConfig() AppConfig {
	configPath := appConfigPath()
	fmt.Printf("[Config] Config path: %s\n", configPath)
	return LoadAppConfigFrom(configPath)
}

// === ApplyKubeconfig ===

// ApplyKubeconfig sets or unsets the KUBECONFIG env variable based on the saved
// selection: the files as one list (filepath.ListSeparator apart) in precedence order.
// Must be called before NewScoutBackend() so Scout picks up the correct kubeconfig.
//
// IMPORTANT: os.Unsetenv is required when nothing is selected to clear any inherited env
// from the parent process (RestartApp() inherits parent env without explicit cmd.Env).
func ApplyKubeconfig(paths []string) {
	var err error
	paths = normalizeKubeconfigPaths(paths)
	if len(paths) > 0 {
		list := strings.Join(paths, string(filepath.ListSeparator))
		fmt.Printf("[Config] Override: KUBECONFIG=%s\n", list)
		err = os.Setenv("KUBECONFIG", list)
	} else {
		fmt.Printf("[Config] Reset: KUBECONFIG unset (system default)\n")
		err = os.Unsetenv("KUBECONFIG")
	}
	if err != nil {
		fmt.Printf("[Config] KUBECONFIG not applied: %v\n", err)
	}
}

// === Config persistence helpers ===

// appConfigMu serialises every read-modify-write of config.json: Settings and
// the add-from-cloud wizard both change it, and an unguarded pair of writers
// would each save over the other's change.
var appConfigMu sync.Mutex

// updateAppConfig reads config.json, lets mutate change it and saves it when
// mutate reports a change, all under appConfigMu.
func updateAppConfig(mutate func(*AppConfig) bool) error {
	appConfigMu.Lock()
	defer appConfigMu.Unlock()
	cfg := LoadAppConfigFrom(appConfigPath())
	if !mutate(&cfg) {
		return nil
	}
	return saveAppConfig(cfg)
}

// appConfigFileMode: the file names the person's cloud clusters and accounts
// (CloudSettings), so only they read it. An older file readable by others
// gets this mode the next time it is saved.
const appConfigFileMode = 0o600

// saveAppConfig writes the given AppConfig to config.json: a complete
// temporary file renamed over it, so a crash mid-write never leaves half a
// file (which the next start would read as defaults, dropping the selection).
// Creates the config directory if it doesn't exist. Callers hold appConfigMu.
func saveAppConfig(cfg AppConfig) error {
	configPath := appConfigPath()
	if configPath == "" {
		return fmt.Errorf("cannot determine config path")
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		fmt.Printf("[Config] Error: failed to create config dir: %v\n", err)
		return fmt.Errorf("failed to create config directory: %v", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal config: %v", err)
	}
	if err := writeFileAtomic(configPath, data, appConfigFileMode); err != nil {
		fmt.Printf("[Config] Error: failed to save config: %v\n", err)
		return fmt.Errorf("failed to save config: %v", err)
	}
	return nil
}

// writeFileAtomic replaces path with data through a synced temporary file in
// the same directory (a rename does not cross volumes).
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	name := file.Name()
	_, writeErr := file.Write(data)
	chmodErr := file.Chmod(mode)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, chmodErr, syncErr, closeErr); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := renameOver(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// renameAttempts and renameRetryDelay: on Windows a rename over a file that
// another reader holds open (a config read without the lock, an antivirus
// scan) is refused until it closes, which takes milliseconds.
const (
	renameAttempts   = 10
	renameRetryDelay = 20 * time.Millisecond
)

// renameOver renames from over to, retrying a refusal on Windows.
func renameOver(from, to string) error {
	err := os.Rename(from, to)
	for attempt := 1; err != nil && runtime.GOOS == "windows" && attempt < renameAttempts; attempt++ {
		time.Sleep(renameRetryDelay)
		err = os.Rename(from, to)
	}
	return err
}

// validateKubeconfigFile checks that path is a valid, readable kubeconfig file.
// Uses client-go's clientcmd.LoadFromFile for full YAML + structure validation.
// A path holding the list separator is refused: KUBECONFIG would split it in two.
// The error reaches the Settings page and the log, so a load failure is told
// by its class only: client-go's own text may quote the file's credentials.
func validateKubeconfigFile(path string) error {
	if strings.ContainsRune(path, filepath.ListSeparator) {
		return fmt.Errorf("path contains %q, which separates the files of KUBECONFIG: %s", filepath.ListSeparator, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		// Not always "not found": a folder the system keeps the app out of
		// refuses even the stat.
		return fmt.Errorf("%s: %s", path, kubernetes.DescribeKubeconfigLoadError(err))
	}
	if info.IsDir() {
		return fmt.Errorf("path is a directory: %s", path)
	}
	if _, err := clientcmd.LoadFromFile(path); err != nil {
		// Not "invalid": the class may be a permission the file lacks.
		return fmt.Errorf("the kubeconfig does not load: %s", kubernetes.DescribeKubeconfigLoadError(err))
	}
	return nil
}

// === Wails bindings on ScoutBackend ===

// GetKubeconfigSettings returns all data needed to render the kubeconfig section
// in SettingsPage. Scans ~/.kube/ for config-like files (max 50, sorted by mtime desc).
// Safe to call from frontend at any time -- read-only, no side effects.
func (b *ScoutBackend) GetKubeconfigSettings() KubeconfigSettings {
	// 1. Read current config
	cfg := LoadAppConfigFrom(appConfigPath())

	// 2. The system default: with nothing selected ApplyKubeconfig unsets
	// KUBECONFIG, so client-go reads ~/.kube/config (an inherited KUBECONFIG
	// never survives). envVal is what this run applied.
	envVal := os.Getenv("KUBECONFIG")
	defaultPath := ""
	if home, err := os.UserHomeDir(); err == nil {
		defaultPath = filepath.Join(home, ".kube", "config")
	}

	// 3. Scan ~/.kube/
	files := scanKubeDir()
	// Ensure Files is never nil (scanKubeDir returns nil if ~/.kube/ missing)
	if files == nil {
		files = []KubeconfigFile{}
	}

	// 4. Append custom paths from config.json with Custom: true.
	// Skip duplicates (custom path may also be inside ~/.kube/).
	for _, cp := range cfg.CustomPaths {
		if !containsFile(files, cp) {
			_, statErr := os.Stat(cp)
			files = append(files, KubeconfigFile{
				Path:   cp,
				Name:   filepath.Base(cp),
				Exists: statErr == nil,
				Custom: true,
			})
		}
	}

	// 5. A selected file the list lacks (deleted from ~/.kube/ since) stays
	// listed, so the selection can still be cleared of it.
	for _, sp := range cfg.KubeconfigPaths {
		if !containsFile(files, sp) {
			_, statErr := os.Stat(sp)
			files = append(files, KubeconfigFile{
				Path:   sp,
				Name:   filepath.Base(sp),
				Exists: statErr == nil,
			})
		}
	}

	fmt.Printf("[Config] Scanned ~/.kube/: found %d files\n", len(files))
	currentPaths := cfg.KubeconfigPaths
	if currentPaths == nil {
		currentPaths = []string{}
	}
	return KubeconfigSettings{
		CurrentPaths: currentPaths,
		DefaultPath:  defaultPath,
		EnvValue:     envVal,
		Files:        files,
	}
}

// scanKubeDir scans ~/.kube/ for kubeconfig-like files.
// Returns up to kubeconfigScanMax files sorted by mtime desc.
// Filters: config*, *.yaml, *.yml (excludes directories, .lock, cache/).
func scanKubeDir() []KubeconfigFile {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	kubeDir := filepath.Join(home, ".kube")
	entries, err := os.ReadDir(kubeDir)
	if err != nil {
		return nil
	}

	type fileWithTime struct {
		file KubeconfigFile
		mod  int64
	}
	var candidates []fileWithTime

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		// Skip lock files, hidden files
		if strings.HasSuffix(name, ".lock") || strings.HasPrefix(name, ".") {
			continue
		}
		// Filter: config*, *.yaml, *.yml
		isConfig := strings.HasPrefix(name, "config")
		isYaml := strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
		if !isConfig && !isYaml {
			continue
		}

		absPath := filepath.Join(kubeDir, name)
		info, err := entry.Info()
		modTime := int64(0)
		if err == nil {
			modTime = info.ModTime().UnixMilli()
		}

		candidates = append(candidates, fileWithTime{
			file: KubeconfigFile{Path: absPath, Name: name, Exists: true},
			mod:  modTime,
		})
	}

	// Sort by mtime desc
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].mod > candidates[j].mod
	})

	// Limit
	if len(candidates) > kubeconfigScanMax {
		candidates = candidates[:kubeconfigScanMax]
	}

	result := make([]KubeconfigFile, len(candidates))
	for i, c := range candidates {
		result[i] = c.file
	}
	return result
}

// containsFile reports whether files lists path.
func containsFile(files []KubeconfigFile, path string) bool {
	for _, f := range files {
		if f.Path == path {
			return true
		}
	}
	return false
}

// SetKubeconfigPaths saves the selected kubeconfig files to config.json, in
// precedence order (the first file to define a name wins). Empty entries and
// repeats are dropped; no path resets to system default (clears override).
// Validates every file (exists, readable, not a directory, a kubeconfig) before saving.
// Preserves CustomPaths by loading existing config before saving.
// Returns error on validation or write failure; Wails maps error to rejected Promise.
func (b *ScoutBackend) SetKubeconfigPaths(paths []string) error {
	paths = normalizeKubeconfigPaths(paths)
	for _, path := range paths {
		if err := validateKubeconfigFile(path); err != nil {
			fmt.Printf("[Config] Validation failed for %s: %v\n", path, err)
			return err
		}
	}

	// The rest of the config (CustomPaths) is kept as saved.
	if err := updateAppConfig(func(cfg *AppConfig) bool {
		cfg.KubeconfigPaths = paths
		return true
	}); err != nil {
		return err
	}

	if len(paths) > 0 {
		fmt.Printf("[Config] Set kubeconfig: %q\n", paths)
	} else {
		fmt.Printf("[Config] Reset kubeconfig to system default\n")
	}
	return nil
}

// kubeconfigConflictKinds are the kinds of names client-go merges, in the
// order conflicts are reported.
var kubeconfigConflictKinds = []string{"context", "cluster", "user"}

// KubeconfigConflicts names what more than one of the given files defines: a
// context, cluster or user name. client-go keeps the first file's definition
// of each name, so a context of a later file can end up with the cluster or
// user of an earlier one. Files are taken in the given order (empty entries
// and repeats dropped); a file that cannot be read is skipped, SetKubeconfigPaths
// reports it. Sorted by kind, then name. Read-only.
func (b *ScoutBackend) KubeconfigConflicts(paths []string) []KubeconfigConflict {
	defined := map[string]map[string][]string{}
	for _, kind := range kubeconfigConflictKinds {
		defined[kind] = map[string][]string{}
	}
	for _, path := range normalizeKubeconfigPaths(paths) {
		config, err := clientcmd.LoadFromFile(path)
		if err != nil {
			continue
		}
		for name := range config.Contexts {
			defined["context"][name] = append(defined["context"][name], path)
		}
		for name := range config.Clusters {
			defined["cluster"][name] = append(defined["cluster"][name], path)
		}
		for name := range config.AuthInfos {
			defined["user"][name] = append(defined["user"][name], path)
		}
	}

	conflicts := []KubeconfigConflict{}
	for _, kind := range kubeconfigConflictKinds {
		var names []string
		for name, files := range defined[kind] {
			if len(files) > 1 {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			conflicts = append(conflicts, KubeconfigConflict{Kind: kind, Name: name, Files: defined[kind][name]})
		}
	}
	return conflicts
}

// KubeconfigLoadProblem tells why the kubeconfig files in use do not load,
// in DescribeKubeconfigLoadError's words ("" when they load): Scout then runs
// with no clusters (StartWithUnloadableKubeconfig), or — files broken while
// it runs — with the clusters of the last load; the page shown with no cluster
// and the cluster switcher say why. The files are read as Scout reads
// them — client-go's default loading rules over the KUBECONFIG ApplyKubeconfig
// set. Read-only.
func (b *ScoutBackend) KubeconfigLoadProblem() string {
	if _, err := kubernetes.LoadKubeconfig(); err != nil {
		return err.Error()
	}
	return ""
}

// AddCustomKubeconfigPath validates and persists a custom kubeconfig path in config.json.
// Called by frontend after BrowseKubeconfigFile returns a path.
// Rejects invalid kubeconfig files (uses client-go validation). Skips duplicates.
// Returns error on validation or write failure; Wails maps error to rejected Promise.
func (b *ScoutBackend) AddCustomKubeconfigPath(path string) error {
	if err := validateKubeconfigFile(path); err != nil {
		fmt.Printf("[Config] Add custom path rejected for %s: %v\n", path, err)
		return err
	}

	added := false
	if err := updateAppConfig(func(cfg *AppConfig) bool {
		for _, p := range cfg.CustomPaths {
			if p == path {
				return false // already present
			}
		}
		cfg.CustomPaths = append(cfg.CustomPaths, path)
		added = true
		return true
	}); err != nil {
		return err
	}
	if added {
		fmt.Printf("[Config] Added custom path: %s\n", path)
	} else {
		fmt.Printf("[Config] Custom path already exists: %s\n", path)
	}
	return nil
}

// RemoveCustomKubeconfigPath removes a custom kubeconfig path from config.json,
// and from the selection: the others stay selected in their order, and when
// it was the only one the selection resets to system default.
// Returns error on write failure; Wails maps error to rejected Promise.
func (b *ScoutBackend) RemoveCustomKubeconfigPath(path string) error {
	if err := updateAppConfig(func(cfg *AppConfig) bool {
		cfg.CustomPaths = withoutPath(cfg.CustomPaths, path)
		// The removed path leaves the selection too
		selected := withoutPath(cfg.KubeconfigPaths, path)
		if len(selected) != len(cfg.KubeconfigPaths) {
			fmt.Printf("[Config] Removed path was selected: %q left\n", selected)
		}
		cfg.KubeconfigPaths = selected
		return true
	}); err != nil {
		return err
	}
	fmt.Printf("[Config] Removed custom path: %s\n", path)
	return nil
}

// withoutPath returns paths without path, in order (nil when none is left).
func withoutPath(paths []string, path string) []string {
	var kept []string
	for _, p := range paths {
		if p != path {
			kept = append(kept, p)
		}
	}
	return kept
}

// BrowseKubeconfigFile opens a native OS file picker for selecting a kubeconfig file.
// Returns the selected absolute path, or "" if the user cancelled.
// No extension filters: kubeconfigs are canonically extensionless (~/.kube/config),
// and macOS NSOpenPanel filters by extension/UTI, so any YAML filter would grey out
// the most common case. An unfiltered dialog keeps every file selectable.
// Returns error on dialog failure; Wails maps error to rejected Promise.
func (b *ScoutBackend) BrowseKubeconfigFile() (string, error) {
	home, _ := os.UserHomeDir()
	defaultDir := filepath.Join(home, ".kube")
	// If ~/.kube/ doesn't exist, let OS pick the default directory
	if _, err := os.Stat(defaultDir); err != nil {
		defaultDir = ""
	}

	path, err := wailsRuntime.OpenFileDialog(b.wailsCtx, wailsRuntime.OpenDialogOptions{
		Title:            "Select Kubeconfig File",
		DefaultDirectory: defaultDir,
	})
	if err != nil {
		fmt.Printf("[Config] Browse error: %v\n", err)
		return "", fmt.Errorf("file dialog error: %v", err)
	}
	if path == "" {
		fmt.Printf("[Config] Browse: cancelled\n")
		return "", nil
	}
	fmt.Printf("[Config] Browse: selected %s\n", path)
	return path, nil
}
