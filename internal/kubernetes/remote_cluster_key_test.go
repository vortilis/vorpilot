// remote_cluster_key_test.go pins that the core knows no remote key format:
// IsRemoteClusterKey and IsRemoteCluster ask the installed provider, a
// kubeconfig context of the same name wins, and without a provider nothing is
// remote — a kubeconfig context named like an extension's key is a plain
// direct cluster. The key shape itself is the extension's and tested there.
package kubernetes

import (
	"testing"

	"k8s.io/client-go/rest"
)

func TestIsRemoteCluster_AsksTheProvider(t *testing.T) {
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "remote-direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })

	for _, id := range []string{"remote-direct", "remote-3f2b", "prod", ""} {
		if cm.IsRemoteClusterKey(id) || cm.IsRemoteCluster(id) {
			t.Fatalf("no provider: %q must not be remote", id)
		}
	}

	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
	for _, tc := range []struct {
		id              string
		wantKey, remote bool
	}{
		{"remote-3f2b", true, true},
		{"remote-direct", true, false}, // a kubeconfig context of that name wins
		{"remote-", false, false},
		{"prod", false, false},
		{"", false, false},
	} {
		if got := cm.IsRemoteClusterKey(tc.id); got != tc.wantKey {
			t.Errorf("IsRemoteClusterKey(%q) = %v, want %v", tc.id, got, tc.wantKey)
		}
		if got := cm.IsRemoteCluster(tc.id); got != tc.remote {
			t.Errorf("IsRemoteCluster(%q) = %v, want %v", tc.id, got, tc.remote)
		}
	}
	var nilManager *ClusterManager
	if nilManager.IsRemoteCluster("remote-3f2b") || nilManager.IsRemoteClusterKey("remote-3f2b") {
		t.Fatal("nil manager: nothing is remote")
	}
}
