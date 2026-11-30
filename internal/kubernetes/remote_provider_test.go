// remote_provider_test.go verifies explicit remote rest.Config resolution while
// preserving exact-name priority for direct and embedded cluster contexts.
package kubernetes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

type fakeRemoteRestConfigProvider struct {
	config  *rest.Config
	handled bool
	err     error
	calls   []RemoteRestConfigProfile
}

// testRemoteKey is this package's tests' remote key shape — remote-<non-empty>,
// the shape the test provider owns.
func testRemoteKey(clusterID string) bool {
	return len(clusterID) > len("remote-") && strings.HasPrefix(clusterID, "remote-")
}

func (p *fakeRemoteRestConfigProvider) OwnsRemoteCluster(clusterID string) bool {
	return testRemoteKey(clusterID)
}

func (p *fakeRemoteRestConfigProvider) ResolveRemoteRestConfig(_ context.Context, _ string, profile RemoteRestConfigProfile) (*rest.Config, bool, error) {
	p.calls = append(p.calls, profile)
	return p.config, p.handled, p.err
}

func TestRemoteRestConfigProvider_ResolvesAbsentDirectContextByLifetime(t *testing.T) {
	providerConfig := &rest.Config{Host: "https://route.remote.test:443"}
	provider := &fakeRemoteRestConfigProvider{config: providerConfig, handled: true}
	manager := &ClusterManager{clusters: make(map[string]*Cluster)}
	manager.SetRemoteRestConfigProvider(provider)

	requestConfig, err := manager.GetExecRestConfig(context.Background(), "remote-remote", ExecIntentBackground)
	if err != nil {
		t.Fatal(err)
	}
	longLivedConfig, err := manager.GetExecRestConfigLongLived(context.Background(), "remote-remote", ExecIntentBackground)
	if err != nil {
		t.Fatal(err)
	}
	if len(provider.calls) != 2 || provider.calls[0] != RemoteRestConfigProfileRequest || provider.calls[1] != RemoteRestConfigProfileLongLived {
		t.Fatalf("provider profiles = %#v", provider.calls)
	}
	if requestConfig == providerConfig || longLivedConfig == providerConfig || requestConfig == longLivedConfig {
		t.Fatal("ClusterManager did not return caller-owned remote config clones")
	}
	requestConfig.Host = "https://mutated.invalid"
	if providerConfig.Host != "https://route.remote.test:443" || longLivedConfig.Host != providerConfig.Host {
		t.Fatal("remote config mutation escaped its caller-owned clone")
	}
}

func TestRemoteRestConfigProvider_DirectExactNameWins(t *testing.T) {
	provider := &fakeRemoteRestConfigProvider{
		config: &rest.Config{Host: "https://remote.invalid"}, handled: true,
	}
	embedded := &rest.Config{Host: "https://embedded.direct.test"}
	manager := &ClusterManager{
		clusters:           map[string]*Cluster{"remote-shadowed": {ID: "remote-shadowed"}},
		embeddedRestConfig: embedded,
	}
	manager.SetRemoteRestConfigProvider(provider)

	config, err := manager.GetExecRestConfig(context.Background(), "remote-shadowed", ExecIntentBackground)
	if err != nil {
		t.Fatal(err)
	}
	if config.Host != embedded.Host {
		t.Fatalf("resolved host = %q, want direct %q", config.Host, embedded.Host)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("remote provider called for direct context: %#v", provider.calls)
	}
}

func TestRemoteRestConfigProvider_UnhandledAndErrorsRemainExplicit(t *testing.T) {
	manager := &ClusterManager{clusters: make(map[string]*Cluster)}
	manager.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: false})
	if _, err := manager.GetExecRestConfig(context.Background(), "unknown", ExecIntentBackground); err == nil {
		t.Fatal("unknown cluster unexpectedly resolved")
	}

	wantErr := errors.New("registry unavailable")
	manager.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true, err: wantErr})
	if _, err := manager.GetExecRestConfig(context.Background(), "remote-failed", ExecIntentBackground); !errors.Is(err, wantErr) {
		t.Fatalf("provider error = %v, want %v", err, wantErr)
	}

	manager.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
	if _, err := manager.GetExecRestConfig(context.Background(), "remote-empty", ExecIntentBackground); err == nil {
		t.Fatal("handled nil config was accepted")
	}
}
