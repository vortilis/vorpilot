// cluster_watcher_test.go — the kubeconfig files the watcher follows: every
// file KUBECONFIG lists (as client-go loads them), ~/.kube/config without it,
// the file an event is about, and which file events queue a reload (a
// kubelet-updated Secret or ConfigMap volume does, a deleted file does not).
package kubernetes

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestDefaultKubeconfigPaths_List(t *testing.T) {
	a := filepath.Join(t.TempDir(), "in-cluster")
	b := filepath.Join(t.TempDir(), "clusters") + string(filepath.Separator) // cleaned
	list := strings.Join([]string{a, "", b}, string(filepath.ListSeparator))
	t.Setenv("KUBECONFIG", list)

	got, err := defaultKubeconfigPaths()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{a, filepath.Clean(b)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v (each file of the list, empty entries dropped)", got, want)
	}
}

func TestDefaultKubeconfigPaths_Single(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	t.Setenv("KUBECONFIG", path)

	got, err := defaultKubeconfigPaths()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{path}) {
		t.Fatalf("paths = %v, want [%s]", got, path)
	}
}

func TestDefaultKubeconfigPaths_Unset(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows
	t.Setenv("KUBECONFIG", "")

	got, err := defaultKubeconfigPaths()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(home, ".kube", "config")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

// client-go loads nothing for a KUBECONFIG of separators only, so there is
// nothing to watch either (not ~/.kube/config, which it does not read then).
func TestDefaultKubeconfigPaths_OnlySeparators(t *testing.T) {
	t.Setenv("KUBECONFIG", string(filepath.ListSeparator))

	got, err := defaultKubeconfigPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("paths = %v, want none", got)
	}
}

// startTestWatch watches path as startFileWatcher does and feeds its events to
// the debouncer until the test ends.
func startTestWatch(t *testing.T, cm *ClusterManager, path string) {
	t.Helper()
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	if err := watcher.Add(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		debouncer := &kubeconfigDebouncer{manager: cm, watcher: watcher, paths: []string{path}, all: []string{path}}
		cm.watchKubeconfigEvents(ctx, watcher, debouncer, false)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = watcher.Close()
	})
}

// changeQueued reports whether a reload was queued within wait.
func changeQueued(cm *ClusterManager, wait time.Duration) bool {
	select {
	case <-cm.changeCh:
		return true
	case <-time.After(wait):
		return false
	}
}

// writeKubeletVolume lays out dir as the kubelet's atomic writer does for a
// Secret or ConfigMap volume: the file is a link into ..data, ..data a link
// to a timestamped directory holding the content.
func writeKubeletVolume(t *testing.T, dir, version, content string) {
	t.Helper()
	ts := filepath.Join(dir, "..2026_"+version)
	if err := os.Mkdir(ts, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ts, "kubeconfig"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "..data_tmp")
	if err := os.Symlink(filepath.Base(ts), tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
}

// A Secret or ConfigMap update swaps ..data and deletes the old directory:
// the watched file (the link's old target) is removed, nothing is written or
// created under its name. The watcher must re-read the kubeconfig all the same.
func TestKubeconfigWatch_KubeletVolumeUpdateQueuesReload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("kubelet volumes are a Linux layout; symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	writeKubeletVolume(t, dir, "a", "v1")
	path := filepath.Join(dir, "kubeconfig")
	if err := os.Symlink(filepath.Join("..data", "kubeconfig"), path); err != nil {
		t.Fatal(err)
	}
	cm := createTestClusterManager(t, nil)
	startTestWatch(t, cm, path)

	writeKubeletVolume(t, dir, "b", "v2")
	if err := os.RemoveAll(filepath.Join(dir, "..2026_a")); err != nil {
		t.Fatal(err)
	}

	if !changeQueued(cm, 3*time.Second) {
		t.Fatal("no reload queued after the volume was updated")
	}
	// The watch follows the new target: the next update is seen too.
	writeKubeletVolume(t, dir, "c", "v3")
	if err := os.RemoveAll(filepath.Join(dir, "..2026_b")); err != nil {
		t.Fatal(err)
	}
	if !changeQueued(cm, 3*time.Second) {
		t.Fatal("no reload queued after the second update: the watch did not move to the new file")
	}
}

// A file deleted for good is not a change to reload: the clusters stay as
// they are, as before.
func TestKubeconfigWatch_DeletedFileQueuesNoReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	cm := createTestClusterManager(t, nil)
	startTestWatch(t, cm, path)

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if changeQueued(cm, time.Second) {
		t.Fatal("a reload was queued for a deleted kubeconfig")
	}
}

func TestWatchedPath(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	paths := []string{a, b}

	if got, ok := watchedPath(paths, b); !ok || got != b {
		t.Fatalf("watchedPath(b) = %q, %v; want %q, true", got, ok, b)
	}
	if got, ok := watchedPath(paths, dir+string(os.PathSeparator)+"."+string(os.PathSeparator)+"a"); !ok || got != a {
		t.Fatalf("watchedPath(./a) = %q, %v; want %q, true (names are compared cleaned)", got, ok, a)
	}
	if _, ok := watchedPath(paths, filepath.Join(dir, "c")); ok {
		t.Fatal("watchedPath(c) matched a file that is not watched")
	}
}
