// cloud_selection.go — the add-from-cloud wizard's target file in the
// kubeconfig selection, and whether the app must restart to show its clusters.
//
// Scout reads the list of kubeconfig files once, at start, and watches each
// file of it that existed then (a missing file cannot be watched). The
// clusters of a file outside that set show only after a restart: a file just
// added to the selection, and also a selected file created after the start —
// by the wizard's write or by anyone. recordWatchedKubeconfigs notes the set
// before Scout starts; watchedAtStart answers from it.
//
// Selecting the target keeps the rest of the selection as it is (Settings
// keeps even selected files that are gone): only the target is checked. With
// nothing selected the app uses ~/.kube/config, so selecting the target keeps
// that file first when it exists; and ~/.kube/config as the target needs no
// change at all.
package backend

import (
	"os"
	"path/filepath"
	"sync"

	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/homedir"
)

// cloudOwnFileName is the wizard's own kubeconfig file, in ~/.kube.
const cloudOwnFileName = "vorpilot-discovery-vendors.yaml"

// Target choices of the wizard.
const (
	cloudTargetOwn     = "own"
	cloudTargetDefault = "default"
)

// watchedKubeconfigs is the set recordWatchedKubeconfigs noted.
var watchedKubeconfigs struct {
	mu    sync.Mutex
	paths map[string]bool
}

// recordWatchedKubeconfigs notes the kubeconfig files Scout will watch: those
// of the list in effect that exist now. Call it right before Scout starts.
func recordWatchedKubeconfigs() {
	paths := map[string]bool{}
	for _, path := range clientcmd.NewDefaultClientConfigLoadingRules().Precedence {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			paths[filepath.Clean(path)] = true
		}
	}
	watchedKubeconfigs.mu.Lock()
	watchedKubeconfigs.paths = paths
	watchedKubeconfigs.mu.Unlock()
}

// watchedAtStart reports path among the files Scout watches since the start.
func watchedAtStart(path string) bool {
	watchedKubeconfigs.mu.Lock()
	defer watchedKubeconfigs.mu.Unlock()
	return watchedKubeconfigs.paths[filepath.Clean(path)]
}

// defaultKubeconfigPath is ~/.kube/config as client-go finds it with nothing
// selected (its home directory, which on Windows may be %HOME%); "" when
// there is no home.
func defaultKubeconfigPath() string {
	home := homedir.HomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, clientcmd.RecommendedHomeDir, clientcmd.RecommendedFileName)
}

// cloudTargetPath is the file of a target choice ("" for an unknown one).
func cloudTargetPath(target string) string {
	defaultPath := defaultKubeconfigPath()
	switch {
	case defaultPath == "":
		return ""
	case target == cloudTargetOwn:
		return filepath.Join(filepath.Dir(defaultPath), cloudOwnFileName)
	case target == cloudTargetDefault:
		return defaultPath
	}
	return ""
}

// selectKubeconfigTarget adds target to the saved selection unless the
// selection already uses it. Only target is validated.
func selectKubeconfigTarget(target string) error {
	if err := validateKubeconfigFile(target); err != nil {
		return err
	}
	defaultPath := defaultKubeconfigPath()
	return updateAppConfig(func(cfg *AppConfig) bool {
		paths := cfg.KubeconfigPaths
		if len(paths) == 0 {
			if filepath.Clean(target) == filepath.Clean(defaultPath) {
				return false // nothing selected: ~/.kube/config is in use already
			}
			if info, err := os.Stat(defaultPath); err == nil && !info.IsDir() {
				paths = []string{defaultPath}
			}
		}
		for _, path := range paths {
			if filepath.Clean(path) == filepath.Clean(target) {
				return false
			}
		}
		cfg.KubeconfigPaths = append(append([]string{}, paths...), target)
		return true
	})
}
