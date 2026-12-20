// cloud_selection_test.go — the wizard's target in the selection, and the
// restart rule:
//   - nothing selected: ~/.kube/config stays first when it exists, the target
//     follows; ~/.kube/config itself as the target changes nothing;
//   - a selection keeps its files (a gone one included) and gets the target last;
//   - a target selected already, or not loadable, changes nothing;
//   - a file is watched when it was in the list and existed at the start.
package backend

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const minimalTestKubeconfig = "apiVersion: v1\nkind: Config\n"

func writeKubeconfigFile(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(minimalTestKubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func savedSelection(t *testing.T) []string {
	t.Helper()
	return LoadAppConfigFrom(appConfigPath()).KubeconfigPaths
}

func TestSelectKubeconfigTarget_NothingSelected(t *testing.T) {
	isolateAppConfig(t)
	target := writeKubeconfigFile(t, cloudTargetPath(cloudTargetOwn))
	if err := selectKubeconfigTarget(target); err != nil {
		t.Fatal(err)
	}
	if got := savedSelection(t); !reflect.DeepEqual(got, []string{target}) {
		t.Fatalf("no ~/.kube/config: selection = %q", got)
	}

	isolateAppConfig(t)
	defaultPath := writeKubeconfigFile(t, defaultKubeconfigPath())
	target = writeKubeconfigFile(t, cloudTargetPath(cloudTargetOwn))
	if err := selectKubeconfigTarget(target); err != nil {
		t.Fatal(err)
	}
	if got := savedSelection(t); !reflect.DeepEqual(got, []string{defaultPath, target}) {
		t.Fatalf("with ~/.kube/config: selection = %q", got)
	}
}

func TestSelectKubeconfigTarget_DefaultNeedsNothing(t *testing.T) {
	path := isolateAppConfig(t)
	target := writeKubeconfigFile(t, cloudTargetPath(cloudTargetDefault))
	if err := selectKubeconfigTarget(target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("config.json was written though ~/.kube/config is in use already")
	}
}

func TestSelectKubeconfigTarget_KeepsSelection(t *testing.T) {
	isolateAppConfig(t)
	gone := filepath.Join(t.TempDir(), "gone.yaml")
	kept := writeKubeconfigFile(t, filepath.Join(t.TempDir(), "kept.yaml"))
	if err := updateAppConfig(func(cfg *AppConfig) bool {
		cfg.KubeconfigPaths = []string{kept, gone}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	target := writeKubeconfigFile(t, cloudTargetPath(cloudTargetOwn))
	if err := selectKubeconfigTarget(target); err != nil {
		t.Fatal(err)
	}
	want := []string{kept, gone, target}
	if got := savedSelection(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("selection = %q, want %q", got, want)
	}
	if err := selectKubeconfigTarget(target); err != nil {
		t.Fatal(err)
	}
	if got := savedSelection(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("selecting it again: %q", got)
	}
}

func TestSelectKubeconfigTarget_InvalidTarget(t *testing.T) {
	path := isolateAppConfig(t)
	target := cloudTargetPath(cloudTargetOwn)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("{not yaml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := selectKubeconfigTarget(target); err == nil {
		t.Fatal("a target that does not load was selected")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("config.json was written")
	}
}

func TestWatchedAtStart(t *testing.T) {
	dir := t.TempDir()
	existing := writeKubeconfigFile(t, filepath.Join(dir, "a.yaml"))
	missing := filepath.Join(dir, "b.yaml")
	t.Setenv("KUBECONFIG", existing+string(filepath.ListSeparator)+missing)
	t.Cleanup(func() {
		watchedKubeconfigs.mu.Lock()
		watchedKubeconfigs.paths = nil
		watchedKubeconfigs.mu.Unlock()
	})
	recordWatchedKubeconfigs()
	writeKubeconfigFile(t, missing) // created after the start
	if !watchedAtStart(existing) || watchedAtStart(missing) || watchedAtStart(filepath.Join(dir, "c.yaml")) {
		t.Fatalf("watched: a %v, b %v", watchedAtStart(existing), watchedAtStart(missing))
	}
}
