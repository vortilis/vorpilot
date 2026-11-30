// gvr_resolve_direct_test.go covers the last tier of a DIRECT cluster against a
// real client-go discovery client and an httptest API server: the
// extended type format resolves through the live answer, a covered miss is
// NotFound and a miss in a failed group is unavailable, the answer is kept in
// the direct cache only when it found its type, only for an existing context
// the remote provider does not also claim, and a partial answer never replaces
// a cache that has content.
package kubernetes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// newLegacyDiscoveryServer serves legacy discovery: core pods/nodes,
// discovery.k8s.io/v1 endpointslices and metrics.k8s.io/v1beta1 pods — the
// latter failing with 503 when metricsDown (a stale APIService).
func newLegacyDiscoveryServer(t *testing.T, metricsDown bool) *httptest.Server {
	t.Helper()
	write := func(w http.ResponseWriter, body any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
	group := func(name, version string) metav1.APIGroup {
		gv := metav1.GroupVersionForDiscovery{GroupVersion: name + "/" + version, Version: version}
		return metav1.APIGroup{Name: name, Versions: []metav1.GroupVersionForDiscovery{gv}, PreferredVersion: gv}
	}
	resources := func(groupVersion string, list ...metav1.APIResource) metav1.APIResourceList {
		return metav1.APIResourceList{
			TypeMeta:     metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"},
			GroupVersion: groupVersion, APIResources: list,
		}
	}
	verbs := metav1.Verbs{"get", "list", "watch"}
	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, _ *http.Request) {
		write(w, metav1.APIVersions{TypeMeta: metav1.TypeMeta{Kind: "APIVersions"}, Versions: []string{"v1"}})
	})
	mux.HandleFunc("/apis", func(w http.ResponseWriter, _ *http.Request) {
		write(w, metav1.APIGroupList{
			TypeMeta: metav1.TypeMeta{Kind: "APIGroupList", APIVersion: "v1"},
			Groups:   []metav1.APIGroup{group("discovery.k8s.io", "v1"), group("metrics.k8s.io", "v1beta1")},
		})
	})
	mux.HandleFunc("/api/v1", func(w http.ResponseWriter, _ *http.Request) {
		write(w, resources("v1",
			metav1.APIResource{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: verbs},
			metav1.APIResource{Name: "nodes", Kind: "Node", Verbs: verbs}))
	})
	mux.HandleFunc("/apis/discovery.k8s.io/v1", func(w http.ResponseWriter, _ *http.Request) {
		write(w, resources("discovery.k8s.io/v1",
			metav1.APIResource{Name: "endpointslices", Kind: "EndpointSlice", Namespaced: true, Verbs: verbs}))
	})
	mux.HandleFunc("/apis/metrics.k8s.io/v1beta1", func(w http.ResponseWriter, _ *http.Request) {
		if metricsDown {
			http.Error(w, "the server is currently unable to handle the request", http.StatusServiceUnavailable)
			return
		}
		write(w, resources("metrics.k8s.io/v1beta1",
			metav1.APIResource{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: verbs}))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// newDirectTestManager is an embedded-style manager whose only context,
// contextName, points at server.
func newDirectTestManager(t *testing.T, server *httptest.Server, contextName string) *ClusterManager {
	t.Helper()
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: server.URL}, contextName)
	require.NoError(t, err)
	cm.managerConfig.DiscoveryTimeout = 5 * time.Second
	t.Cleanup(func() { _ = cm.Stop() })
	require.False(t, cm.IsRemoteCluster(contextName))
	return cm
}

func TestParseGVR_DirectLastTierResolvesTheExtendedFormatAndKeepsTheAnswer(t *testing.T) {
	const name = "direct"
	cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, false), name)

	gvr, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.Equal(t, "discovery.k8s.io", gvr.Group)
	assert.Equal(t, "v1", gvr.Version)

	cache, ok := cm.LookupDiscoveryCache(name)
	require.True(t, ok, "a found type keeps the answer for the next request")
	cached, err := cache.ParseGVR("discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.Equal(t, gvr, cached)
	namespaced, err := cm.IsNamespaced(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.True(t, namespaced)

	_, err = cm.ParseGVR(name, "example.com.widgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound, "a complete answer covers its misses")
}

func TestParseGVR_DirectPartialAnswer(t *testing.T) {
	const name = "direct"
	cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, true), name)

	_, err := cm.ParseGVR(name, "metrics.k8s.io.pods")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "a type of the failed group is not known to be absent")
	require.NotErrorIs(t, err, ErrResourceTypeNotFound)
	_, ok := cm.LookupDiscoveryCache(name)
	assert.False(t, ok, "a miss keeps nothing")

	// A cache with content (the health validator's) is never replaced by a
	// partial answer, even one that found its type.
	health := cm.GetOrCreateDiscoveryCache(name)
	require.NoError(t, health.UpdateFromCluster(createMockDiscoveryClientWithResources([]string{"widgets"})))
	gvr, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.Equal(t, "discovery.k8s.io", gvr.Group)
	_, err = health.ParseGVR("discovery.k8s.io.endpointslices")
	assert.Error(t, err, "the partial answer did not replace the full cache")
	_, err = health.ParseGVR("widgets")
	assert.NoError(t, err)
}

// A direct context whose name the installed remote provider also claims can
// switch owners, so its live answer is not kept; without a provider the same
// name is a plain direct cluster and keeps it.
func TestParseGVR_DirectContextOwnedByTheProviderNeverKeepsTheAnswer(t *testing.T) {
	const name = "remote-direct-context"
	for _, tc := range []struct {
		name         string
		withProvider bool
		wantKept     bool
	}{
		{name: "claimed by the provider", withProvider: true, wantKept: false},
		{name: "no provider", withProvider: false, wantKept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, false), name)
			if tc.withProvider {
				cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
				require.True(t, cm.IsRemoteClusterKey(name))
				require.False(t, cm.IsRemoteCluster(name), "the kubeconfig context wins")
			}

			_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
			require.NoError(t, err)
			_, ok := cm.LookupDiscoveryCache(name)
			assert.Equal(t, tc.wantKept, ok)
		})
	}
}
