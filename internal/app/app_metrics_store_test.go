// app_metrics_store_test.go pins the metrics store's Watch on a real
// ClusterManager's classification: a key of the installed remote provider's
// shape gets no invalidation callback (the cluster layer never fires one for
// it), every other cluster does — and without a provider a context named like
// an extension's key is a plain kubeconfig cluster that does.
package app

import (
	"context"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/kubernetes"
)

// prefixRemoteProvider owns remote-* keys and serves none.
type prefixRemoteProvider struct{}

func (prefixRemoteProvider) OwnsRemoteCluster(clusterID string) bool {
	return len(clusterID) > len("remote-") && strings.HasPrefix(clusterID, "remote-")
}

func (prefixRemoteProvider) ResolveRemoteRestConfig(context.Context, string, kubernetes.RemoteRestConfigProfile) (*rest.Config, bool, error) {
	return nil, false, nil
}

// recordingClusters classifies with a real ClusterManager and records the
// callbacks registered through it.
type recordingClusters struct {
	*kubernetes.ClusterManager
	registered, unregistered []string
}

func (r *recordingClusters) RegisterInvalidationCallback(clusterID, callbackID string, _ kubernetes.InvalidationCallback) {
	r.registered = append(r.registered, clusterID+"/"+callbackID)
}

func (r *recordingClusters) UnregisterInvalidationCallback(clusterID, callbackID string) {
	r.unregistered = append(r.unregistered, clusterID+"/"+callbackID)
}

func TestMetricsStoreWatch_RemoteKeysGetNoCallback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		withProvider bool
		cluster      string
		wantCallback bool
	}{
		{"kubeconfig cluster", true, "prod", true},
		{"remote key", true, "remote-3f2b", false},
		{"kubeconfig context of a remote key's name", true, "remote-direct", false},
		{"no provider: a context named like a remote key", false, "remote-direct", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "remote-direct")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cm.Stop() })
			if tc.withProvider {
				cm.SetRemoteRestConfigProvider(prefixRemoteProvider{})
			}
			clusters := &recordingClusters{ClusterManager: cm}

			stop := metricsStoreWatch(clusters)(tc.cluster, func() {})
			stop()
			want := 0
			if tc.wantCallback {
				want = 1
			}
			if len(clusters.registered) != want || len(clusters.unregistered) != want {
				t.Fatalf("registered %v, unregistered %v, want %d each", clusters.registered, clusters.unregistered, want)
			}
		})
	}
}
