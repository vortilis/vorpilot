// Tests for BackgroundRestConfig: a remote cluster's per-use
// background client gets a transport of its own, a kubeconfig cluster's keeps
// client-go's shared one.
package kubernetes

import (
	"context"
	"net"
	"testing"

	"k8s.io/client-go/rest"
)

type backgroundTestRemoteProvider struct{}

func (backgroundTestRemoteProvider) OwnsRemoteCluster(clusterID string) bool {
	return testRemoteKey(clusterID)
}

func (backgroundTestRemoteProvider) ResolveRemoteRestConfig(
	context.Context, string, RemoteRestConfigProfile,
) (*rest.Config, bool, error) {
	return &rest.Config{
		Host: "https://route.remote.test:443",
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed },
	}, true, nil
}

func TestBackgroundRestConfig_PrivateTransportOnlyForRemoteClusters(t *testing.T) {
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	cm.SetRemoteRestConfigProvider(backgroundTestRemoteProvider{})

	remote, release, err := cm.BackgroundRestConfig(context.Background(), "remote-5d1e7a90")
	if err != nil || release == nil {
		t.Fatalf("remote config = %v, release nil=%v", err, release == nil)
	}
	// An explicit Proxy keeps client-go from sharing (and never evicting) the
	// transport built for the tunnel Dial — privateTransportConfig's mark.
	if remote.Proxy == nil {
		t.Fatal("a remote cluster's background config did not get a private transport")
	}
	release()

	direct, release, err := cm.BackgroundRestConfig(context.Background(), "direct")
	if err != nil || release == nil {
		t.Fatalf("direct config = %v, release nil=%v", err, release == nil)
	}
	if direct.Proxy != nil {
		t.Fatal("a kubeconfig cluster's background config lost the shared transport")
	}
	release()
}
