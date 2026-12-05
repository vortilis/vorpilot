// kubeconfig_loader_test.go — Scout's kubeconfig loads (newKubeconfigClientConfig)
// on a file with a user listed twice, whose client-go error prints every
// credential of the file: the manager's start, the watcher's reload, a client
// built for a context (in its fixed frame) and the loader's GetStartingConfig
// fail with the description only; a client config's own refusal (a context
// gone from files that load) is client-go's as before, a refused proxy-url's
// credentials hidden in every shape. With StartWithUnloadableKubeconfig the
// manager starts with no clusters, takes the fixed file on the next reload,
// and — once started — polls while broken: a permission granted, a file
// missing at start watched once it appears, nothing queued while it stays
// broken.
package kubernetes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"k8s.io/client-go/tools/clientcmd"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// loaderGoodKubeconfig: one context whose server refuses at once (a health
// check of it fails fast instead of waiting on DNS).
const loaderGoodKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster: {server: "https://127.0.0.1:1"}
contexts:
- name: ctx
  context: {cluster: c, user: u}
current-context: ctx
users:
- name: u
  user: {token: t}
`

// useKubeconfig makes KUBECONFIG one file holding content and returns its path.
func useKubeconfig(t *testing.T, content string) string {
	t.Helper()
	path := writeLoadErrorFile(t, t.TempDir(), "config", content)
	t.Setenv("KUBECONFIG", path)
	return path
}

// newLoaderTestManager builds a manager on the KUBECONFIG in use; it is stopped when the test ends.
func newLoaderTestManager(t *testing.T, startUnloadable bool) (*ClusterManager, error) {
	t.Helper()
	managerConfig := config.DefaultLifecycleConfig().ClusterManager
	managerConfig.StartWithUnloadableKubeconfig = startUnloadable
	logger, err := logpkg.New(logpkg.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	cm, err := NewClusterManager(&managerConfig, logger)
	if cm != nil {
		t.Cleanup(func() { _ = cm.Stop() })
	}
	return cm, err
}

// assertDescribedLoadError checks err is a KubeconfigLoadError naming path and
// the duplicated user, with no secret of the file.
func assertDescribedLoadError(t *testing.T, err error, path string) {
	t.Helper()
	var unloadable *KubeconfigLoadError
	if !errors.As(err, &unloadable) {
		t.Fatalf("not a KubeconfigLoadError: %v", err)
	}
	want := path + `: user "dev" is defined more than once in this file`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not say %q", err, want)
	}
	assertNoLoadErrorSecrets(t, err.Error())
}

func TestNewClusterManagerDescribesAnUnloadableKubeconfig(t *testing.T) {
	path := useKubeconfig(t, duplicateUserKubeconfig)
	cm, err := newLoaderTestManager(t, false)
	if cm != nil || err == nil {
		t.Fatal("the manager started on a kubeconfig that does not load")
	}
	assertDescribedLoadError(t, err, path)
}

func TestNewClusterManagerStartsWithUnloadableKubeconfigWhenAsked(t *testing.T) {
	path := useKubeconfig(t, duplicateUserKubeconfig)
	cm, err := newLoaderTestManager(t, true)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if n := len(cm.ListClusters()); n != 0 || !cm.kubeconfigBroken.Load() {
		t.Fatalf("at start: %d clusters, broken %v; want none, broken", n, cm.kubeconfigBroken.Load())
	}
	writeLoadErrorFile(t, filepath.Dir(path), "config", loaderGoodKubeconfig)
	if err := cm.RefreshConfig(); err != nil {
		t.Fatalf("reload of the fixed file: %v", err)
	}
	if n := len(cm.ListClusters()); n != 1 || cm.GetCurrentContext() != "ctx" || cm.kubeconfigBroken.Load() {
		t.Fatalf("after the fix: %d clusters, current %q, broken %v", n, cm.GetCurrentContext(), cm.kubeconfigBroken.Load())
	}
}

// TestUnloadableKubeconfigIsPolledUntilItLoads: a file the app may not read
// does not load, and granting the permission is no write the watcher reacts
// to (on Linux the file cannot even be watched; on macOS it is, but a mode
// change is no reload); the started manager polls and lists the file's
// cluster once it loads.
func TestUnloadableKubeconfigIsPolledUntilItLoads(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not stop this user")
	}
	path := useKubeconfig(t, loaderGoodKubeconfig)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	cm, err := newLoaderTestManager(t, true)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	cm.unloadablePoll = 20 * time.Millisecond
	if err := cm.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(cm.ListClusters()) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the cluster of the file made readable was never listed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestPollWatchesAFileMissingAtStart: a file of the list that did not exist
// at start could not be watched; while the kubeconfig does not load, the poll
// watches it once it appears, so after the fix an edit of it is reloaded by
// its file event (the poll stops once the files load).
func TestPollWatchesAFileMissingAtStart(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.yaml")
	broken := writeLoadErrorFile(t, dir, "broken.yaml", duplicateUserKubeconfig)
	t.Setenv("KUBECONFIG", missing+string(os.PathListSeparator)+broken)
	cm, err := newLoaderTestManager(t, true)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	cm.unloadablePoll = 20 * time.Millisecond
	if err := cm.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForClusters := func(want int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for len(cm.ListClusters()) != want {
			if time.Now().After(deadline) {
				t.Fatalf("clusters = %d, want %d", len(cm.ListClusters()), want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	writeLoadErrorFile(t, dir, "missing.yaml", loaderGoodKubeconfig)
	time.Sleep(300 * time.Millisecond) // polls enough to watch the new file
	writeLoadErrorFile(t, dir, "broken.yaml", strings.ReplaceAll(loaderGoodKubeconfig, "ctx", "ctx2"))
	waitForClusters(2)
	if cm.kubeconfigBroken.Load() {
		t.Fatal("still broken after the fix")
	}
	writeLoadErrorFile(t, dir, "missing.yaml", strings.ReplaceAll(loaderGoodKubeconfig, "ctx", "ctx3"))
	waitForClusters(2) // ctx replaced by ctx3, ctx2 kept
	deadline := time.Now().Add(10 * time.Second)
	for cm.GetCurrentContext() != "ctx3" {
		if time.Now().After(deadline) {
			t.Fatalf("the edit of the file missing at start was not reloaded: current %q", cm.GetCurrentContext())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestPollQueuesNothingWhileBroken: a kubeconfig that stays broken queues no
// reload (no failing reload, no log line every tick), a fixed one does, and a
// manager whose kubeconfig loads does not poll at all.
func TestPollQueuesNothingWhileBroken(t *testing.T) {
	path := useKubeconfig(t, duplicateUserKubeconfig)
	cm, err := newLoaderTestManager(t, true)
	if err != nil {
		t.Fatal(err)
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watcher.Close() })
	debouncer := &kubeconfigDebouncer{manager: cm, watcher: watcher, all: []string{path}}

	debouncer.pollUnloadable()
	if changeQueued(cm, 50*time.Millisecond) {
		t.Fatal("a broken kubeconfig queued a reload")
	}
	writeLoadErrorFile(t, filepath.Dir(path), "config", loaderGoodKubeconfig)
	debouncer.pollUnloadable()
	if !changeQueued(cm, time.Second) {
		t.Fatal("the fixed kubeconfig queued no reload")
	}
	cm.kubeconfigBroken.Store(false)
	debouncer.pollUnloadable()
	if changeQueued(cm, 50*time.Millisecond) {
		t.Fatal("a manager whose kubeconfig loads polled")
	}
}

// TestRefreshAndClientDescribeAFileBrokenSinceStart: a file broken while
// Scout runs fails the watcher's reload, which keeps the clusters, and every
// client built for a context — the error the cluster's message is made of.
func TestRefreshAndClientDescribeAFileBrokenSinceStart(t *testing.T) {
	path := useKubeconfig(t, loaderGoodKubeconfig)
	cm, err := newLoaderTestManager(t, false)
	if err != nil {
		t.Fatal(err)
	}
	writeLoadErrorFile(t, filepath.Dir(path), "config", duplicateUserKubeconfig)

	err = cm.RefreshConfig()
	assertDescribedLoadError(t, err, path)
	if n := len(cm.ListClusters()); n != 1 || !cm.kubeconfigBroken.Load() {
		t.Fatalf("a failed reload left %d clusters (want the old one), broken %v", n, cm.kubeconfigBroken.Load())
	}

	_, err = cm.rawRestConfigForContext("ctx", profileInspect)
	assertDescribedLoadError(t, err, path)
}

// TestClientConfigRefusalIsClientGos: only a load error is described. A
// context the manager knows but the files, which still load, no longer hold
// is refused by client-go's own client config, with its text.
func TestClientConfigRefusalIsClientGos(t *testing.T) {
	path := useKubeconfig(t, loaderGoodKubeconfig)
	cm, err := newLoaderTestManager(t, false)
	if err != nil {
		t.Fatal(err)
	}
	// No reload: the manager still lists ctx.
	writeLoadErrorFile(t, filepath.Dir(path), "config", strings.ReplaceAll(loaderGoodKubeconfig, "ctx", "other"))

	_, err = cm.rawRestConfigForContext("ctx", profileInspect)
	var unloadable *KubeconfigLoadError
	if err == nil || errors.As(err, &unloadable) {
		t.Fatalf("context gone from the files: %v", err)
	}
	if !strings.Contains(err.Error(), `context "ctx" does not exist`) {
		t.Fatalf("not client-go's refusal: %v", err)
	}
}

// TestClientConfigRefusalHidesProxyCredentials: client-go's validation quotes
// a proxy-url it refuses — refused because malformed, so in any shape: no
// scheme, a "/" or a space or an "@" in the password — user and password
// included; the refusal keeps the reason and the host, not the credentials.
func TestClientConfigRefusalHidesProxyCredentials(t *testing.T) {
	const password = "S3cr"
	cases := map[string]string{
		"no scheme":       `puser:` + password + `-PW@proxy:8080`,
		"no scheme, //":   `//puser:` + password + `-PW@proxy:8080`,
		"slash":           `http://puser:` + password + `/PW@proxy:8080`,
		"space":           `http://puser:` + password + ` PW@proxy:8080`,
		"at sign":         `htp://puser:p@` + password + `@proxy:8080`,
		"unknown scheme":  `htp://puser:` + password + `@proxy:8080`,
		"quote character": `htp://puser:` + password + `"q@proxy:8080`,
	}
	for name, proxy := range cases {
		t.Run(name, func(t *testing.T) {
			useKubeconfig(t, strings.Replace(loaderGoodKubeconfig, `server: "https://127.0.0.1:1"`,
				`server: "https://127.0.0.1:1", proxy-url: `+strconv.Quote(proxy), 1))
			cm, err := newLoaderTestManager(t, false)
			if err != nil {
				t.Fatal(err)
			}
			_, err = cm.rawRestConfigForContext("ctx", profileInspect)
			if err == nil {
				t.Fatal("expected client-go to refuse the proxy-url")
			}
			if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), "puser") {
				t.Fatalf("the refusal quotes the proxy's credentials: %v", err)
			}
			if !strings.Contains(err.Error(), "invalid 'proxy-url'") || !strings.Contains(err.Error(), "…@proxy:8080") {
				t.Fatalf("the refusal lost its reason or host: %v", err)
			}
		})
	}
	if redactCredentials(errors.New("no url here"), nil).Error() != "no url here" {
		t.Error("a text with no URL changed")
	}
}

// TestUnloadableKubeconfigClientErrorFrame: a client built while the files do
// not load fails in the fixed frame the UI's classifier keys on.
func TestUnloadableKubeconfigClientErrorFrame(t *testing.T) {
	path := useKubeconfig(t, loaderGoodKubeconfig)
	cm, err := newLoaderTestManager(t, false)
	if err != nil {
		t.Fatal(err)
	}
	writeLoadErrorFile(t, filepath.Dir(path), "config", duplicateUserKubeconfig)
	_, err = cm.rawRestConfigForContext("ctx", profileInspect)
	if err == nil || !strings.HasPrefix(err.Error(), `kubeconfig does not load for context "ctx": `+path+": ") {
		t.Fatalf("err = %v", err)
	}
}

// TestDescribingLoaderStartingConfig: GetStartingConfig, which client-go's
// loading rules serve by loading themselves, is described too.
func TestDescribingLoaderStartingConfig(t *testing.T) {
	path := writeLoadErrorFile(t, t.TempDir(), "config", duplicateUserKubeconfig)
	loader := describingLoader{&clientcmd.ClientConfigLoadingRules{Precedence: []string{path}}}
	_, err := loader.GetStartingConfig()
	assertDescribedLoadError(t, err, path)
}
