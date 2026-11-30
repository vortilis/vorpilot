// access_backend_test.go covers the ClusterManager side of the access scope
// — cluster-removal listeners, the AccessBackend adapter's context
// namespace and invalidation wiring, whom its clients act as, and its
// clients' request rate.
package kubernetes

import (
	"context"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
)

func TestOnClusterRemoved_NotifiedOnRemoval(t *testing.T) {
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1", BearerToken: "token"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	var removed []string
	cm.OnClusterRemoved(func(id string) { removed = append(removed, id) })
	cm.OnClusterRemoved(nil) // ignored

	cm.processRemovedCluster(ClusterChange{ClusterID: "direct", Old: &Cluster{ID: "direct"}})
	if len(removed) != 1 || removed[0] != "direct" {
		t.Fatalf("listeners saw %v, want [direct]", removed)
	}
}

// A remote cluster has an access scope too; a remote-shaped key without
// a remote provider, or an absent direct name, does not.
func TestAccessBackend_HasClusterServesRemoteClusters(t *testing.T) {
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1", BearerToken: "token"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	backend := NewAccessBackend(cm, 0)
	const remote = "remote-3f2b9c1e-0000-4000-8000-000000000001"
	if backend.HasCluster(remote) {
		t.Fatal("without a remote provider a remote-shaped key is not a remote cluster")
	}
	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
	for id, want := range map[string]bool{"direct": true, remote: true, "absent": false} {
		if got := backend.HasCluster(id); got != want {
			t.Errorf("HasCluster(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestAccessBackend_ContextNamespaceAndInvalidation(t *testing.T) {
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1", BearerToken: "token"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	backend := NewAccessBackend(cm, 0)
	if got := backend.ContextNamespace("absent"); got != "" {
		t.Fatalf("ContextNamespace(absent) = %q, want empty", got)
	}

	calls := 0
	backend.RegisterInvalidation("direct", "access_scope", func() { calls++ })
	cm.notifyInvalidation("direct", 0, "test")
	if calls != 1 {
		t.Fatalf("invalidation callback ran %d times, want 1", calls)
	}
	backend.UnregisterInvalidation("direct", "access_scope")
	cm.notifyInvalidation("direct", 0, "test")
	if calls != 1 {
		t.Fatal("an unregistered callback must not run")
	}
}

func serverClusterManager(t *testing.T, host string, credential CallerCredential) *ClusterManager {
	t.Helper()
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: host, BearerToken: "token"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	if credential != nil {
		cm.SetCallerCredential(credential)
	}
	cm.appConfig = &config.Config{}
	return cm
}

// ClientForWithInfo tells whom the client acts as: the caller the credential
// takes, nobody without one — what an extension's review client checks before
// it reviews.
func TestAccessBackend_ClientForWithInfoReportsTheCaller(t *testing.T) {
	alice := identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"team-a"})
	for name, tc := range map[string]struct {
		credential CallerCredential
		wantUser   string
	}{
		"acting":    {stampingCredential{prefix: "vp:"}, "alice@example.com"},
		"no acting": {nil, ""},
		"declining": {decliningCredential{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			backend := NewAccessBackend(serverClusterManager(t, "https://127.0.0.1:1", tc.credential), 0)
			_, info, err := backend.ClientForWithInfo(alice, "direct")
			if err != nil {
				t.Fatal(err)
			}
			if info.IsImpersonated() != (tc.wantUser != "") || info.ImpersonatedUser() != tc.wantUser {
				t.Fatalf("info = impersonated %v as %q, want %q", info.IsImpersonated(), info.ImpersonatedUser(), tc.wantUser)
			}
		})
	}
}

// Every access-scope client is rate-limited by the review concurrency, not by
// client-go's default of 5 per second and API group, on both of the
// API groups an evaluation uses — direct and remote clusters alike — and its
// burst is twice the rate. The provider's own config is not changed.
func TestAccessBackend_ClientsRateFollowsTheReviewConcurrency(t *testing.T) {
	const remote = "remote-3f2b9c1e-0000-4000-8000-000000000001"
	cm := serverClusterManager(t, "https://127.0.0.1:1", stampingCredential{prefix: "vp:"})
	providerConfig := &rest.Config{Host: "https://route.remote.test:443"}
	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{config: providerConfig, handled: true})
	alice := identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"team-a"})
	for _, tc := range []struct {
		concurrency int
		qps         float32
	}{{0, 100}, {4, 40}} {
		backend := NewAccessBackend(cm, tc.concurrency)
		clients := map[string]func() (kubernetes.Interface, error){
			"ClientFor": func() (kubernetes.Interface, error) { return backend.ClientFor(alice, "direct") },
			"ClientForWithInfo": func() (kubernetes.Interface, error) {
				client, _, err := backend.ClientForWithInfo(alice, "direct")
				return client, err
			},
			"remote ClientFor": func() (kubernetes.Interface, error) { return backend.ClientFor(alice, remote) },
		}
		for name, build := range clients {
			client, err := build()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for group, limiter := range map[string]flowcontrol.RateLimiter{
				"authorization": client.AuthorizationV1().RESTClient().GetRateLimiter(),
				"core":          client.CoreV1().RESTClient().GetRateLimiter(),
			} {
				if got := limiter.QPS(); got != tc.qps {
					t.Errorf("concurrency %d: %s %s QPS = %v, want %v", tc.concurrency, name, group, got, tc.qps)
				}
			}
			// Burst 2 × QPS: that many requests pass at once on a fresh client,
			// one more does not (refill within the loop is far below a token).
			limiter := client.AuthorizationV1().RESTClient().GetRateLimiter()
			burst := int(2 * tc.qps)
			for i := range burst {
				if !limiter.TryAccept() {
					t.Fatalf("concurrency %d: %s refused request %d of a burst of %d", tc.concurrency, name, i+1, burst)
				}
			}
			if limiter.TryAccept() {
				t.Errorf("concurrency %d: %s burst exceeds %d", tc.concurrency, name, burst)
			}
		}
	}
	if providerConfig.QPS != 0 || providerConfig.Burst != 0 {
		t.Fatalf("the provider's config was changed: QPS %v burst %d", providerConfig.QPS, providerConfig.Burst)
	}
}
