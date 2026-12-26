// gvr_resolve_direct_test.go covers the tiers of a DIRECT cluster against a real
// client-go discovery client and an httptest API server: a replica without a
// cache the validator keeps fresh resolves through its own snapshot (one fetch
// for many lookups, the extended format, scope and Kind), a covered miss is
// NotFound and a miss in a failed group is unavailable; only a validator-fresh
// cache answers first (GetAPIGroups' fill and an old stamp do not count, a
// manager without an interval trusts any cache); a failed fill falls back to
// the cache of any age, and so does a partial fill for a type of a failed
// group; a key that names no context fails with the absent answer and is never
// fetched; a full snapshot is offered to a direct cache that exists and holds
// nothing newer, never a partial one or one for a key the remote provider
// claims; a paused cluster is fetched through its credential as before, a
// context gone during the fetch gets no snapshot; a sign-in ends the failure
// hold-back, and a removed context drops its snapshot. Where the validator
// runs here, the tiers are the ones Desktop, Server CE and the leader always
// had: any cache first, a fetch per miss (a joined fetch older than the request
// is repeated when it lacks the type), no fetch for a scope, only a found
// answer kept in the cache, under the same guards.
package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
)

// legacyDiscoveryServer serves legacy discovery: core pods/nodes,
// discovery.k8s.io/v1 endpointslices, metrics.k8s.io/v1beta1 pods — the latter
// failing with 503 when metricsDown (a stale APIService) — and zoo.example.com/v1
// mice (Kind Mouse) when withCRD is set. walks counts discovery walks (one /api
// request each); a non-nil gate holds every walk until it is closed.
type legacyDiscoveryServer struct {
	*httptest.Server
	walks       atomic.Int64
	metricsDown atomic.Bool
	withCRD     atomic.Bool
	failAll     atomic.Bool
	gate        chan struct{}
	entered     chan struct{}
}

func newLegacyDiscoveryServer(t *testing.T, metricsDown bool) *legacyDiscoveryServer {
	t.Helper()
	s := &legacyDiscoveryServer{entered: make(chan struct{}, 16)}
	s.metricsDown.Store(metricsDown)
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
		s.walks.Add(1)
		s.entered <- struct{}{}
		if s.gate != nil {
			<-s.gate
		}
		if s.failAll.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		write(w, metav1.APIVersions{TypeMeta: metav1.TypeMeta{Kind: "APIVersions"}, Versions: []string{"v1"}})
	})
	mux.HandleFunc("/apis", func(w http.ResponseWriter, _ *http.Request) {
		groups := []metav1.APIGroup{group("discovery.k8s.io", "v1"), group("metrics.k8s.io", "v1beta1")}
		if s.withCRD.Load() {
			groups = append(groups, group("zoo.example.com", "v1"))
		}
		write(w, metav1.APIGroupList{TypeMeta: metav1.TypeMeta{Kind: "APIGroupList", APIVersion: "v1"}, Groups: groups})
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
		if s.metricsDown.Load() {
			http.Error(w, "the server is currently unable to handle the request", http.StatusServiceUnavailable)
			return
		}
		write(w, resources("metrics.k8s.io/v1beta1",
			metav1.APIResource{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: verbs}))
	})
	mux.HandleFunc("/apis/zoo.example.com/v1", func(w http.ResponseWriter, _ *http.Request) {
		write(w, resources("zoo.example.com/v1",
			metav1.APIResource{Name: "mice", Kind: "Mouse", Verbs: verbs}))
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// newDirectTestManager is an embedded-style manager whose only context,
// contextName, points at server, with the default (60 s) validation interval.
func newDirectTestManager(t *testing.T, server *legacyDiscoveryServer, contextName string) *ClusterManager {
	t.Helper()
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: server.URL}, contextName)
	require.NoError(t, err)
	cm.managerConfig.DiscoveryTimeout = 5 * time.Second
	t.Cleanup(func() { _ = cm.Stop() })
	require.False(t, cm.IsRemoteCluster(contextName))
	require.Positive(t, cm.managerConfig.ValidationInterval)
	return cm
}

// setValidatedAt sets the validation stamp as it is, older or not (markValidated
// only moves it forward).
func setValidatedAt(cache *DiscoveryCache, at time.Time) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.validatedAt = at
}

// fillValidatedCache fills contextName's direct cache as the health validator
// does (updateDiscoveryCache stamps it), with resources.
func fillValidatedCache(t *testing.T, cm *ClusterManager, contextName string, resources ...string) *DiscoveryCache {
	t.Helper()
	cache := cm.GetOrCreateDiscoveryCache(contextName)
	require.NoError(t, cache.UpdateFromCluster(createMockDiscoveryClientWithResources(resources)))
	cache.markValidated(time.Now())
	return cache
}

func TestDirectResolve_ReplicaWithoutTheValidatorUsesItsSnapshot(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	server.withCRD.Store(true)
	cm := newDirectTestManager(t, server, name)

	gvr, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.Equal(t, "discovery.k8s.io", gvr.Group)
	assert.Equal(t, "v1", gvr.Version)
	namespaced, err := cm.IsNamespaced(name, "zoo.example.com.mice")
	require.NoError(t, err, "the scope of a CRD comes from the snapshot")
	assert.False(t, namespaced)
	plural, err := cm.ResolveKindContext(context.Background(), name, "zoo.example.com", "Mouse")
	require.NoError(t, err)
	assert.Equal(t, "mice", plural)
	assert.Equal(t, int64(1), server.walks.Load(), "one fill serves every later lookup, no walk per request")

	_, err = cm.ParseGVR(name, "example.com.widgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound, "a complete answer covers its misses")
	assert.Equal(t, int64(1), server.walks.Load(), "a miss within the interval does not refetch")
	_, ok := cm.LookupDiscoveryCache(name)
	assert.False(t, ok, "a replica that only serves the data path gets no cache")
}

func TestDirectResolve_PartialAnswer(t *testing.T) {
	const name = "direct"
	cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, true), name)

	_, err := cm.ParseGVR(name, "metrics.k8s.io.pods")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "a type of the failed group is not known to be absent")
	require.NotErrorIs(t, err, ErrResourceTypeNotFound)
	gvr, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err, "a partial answer still serves the groups it has")
	assert.Equal(t, "discovery.k8s.io", gvr.Group)
}

func TestDirectResolve_OnlyAValidatorFreshCacheAnswersFirst(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	cm := newDirectTestManager(t, server, name)

	cache := fillValidatedCache(t, cm, name, "widgets")
	_, err := cm.ParseGVR(name, "widgets")
	require.NoError(t, err)
	assert.Zero(t, server.walks.Load(), "the validator's fresh cache answers without a fetch")

	setValidatedAt(cache, time.Now().Add(-3*cm.managerConfig.ValidationInterval))
	_, err = cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err, "an old stamp: the snapshot answers")
	assert.Equal(t, int64(1), server.walks.Load())

	unstamped := newDirectTestManager(t, server, "other")
	other := unstamped.GetOrCreateDiscoveryCache("other")
	require.NoError(t, other.UpdateFromCluster(createMockDiscoveryClientWithResources([]string{"gadgets"})))
	_, err = unstamped.ParseGVR("other", "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.Equal(t, int64(2), server.walks.Load(), "a cache the validator never filled (GetAPIGroups) is not trusted")

	noInterval := createTestClusterManager(t, map[string]*Cluster{})
	noInterval.managerConfig.ValidationInterval = 0
	noInterval.GetOrCreateDiscoveryCache("lit").ApplySnapshot(remoteTestSnapshot("widgets"))
	_, err = noInterval.ParseGVR("lit", "widgets")
	require.NoError(t, err, "a manager without an interval trusts any cache")
}

// Only the validator's fill stamps a cache; GetAPIGroups' read-through fill
// does not, and the stamp never moves back.
func TestDirectCache_OnlyTheValidatorsFillStamps(t *testing.T) {
	server := newLegacyDiscoveryServer(t, false)
	validator := newDirectTestManager(t, server, "direct")
	validator.updateDiscoveryCache(context.Background(), "direct")
	cache, ok := validator.LookupDiscoveryCache("direct")
	require.True(t, ok)
	stamped := cache.ValidatedAt()
	assert.False(t, stamped.IsZero(), "updateDiscoveryCache stamps")
	cache.markValidated(stamped.Add(-time.Minute))
	assert.Equal(t, stamped, cache.ValidatedAt(), "an older stamp (a straggler) does not move it back")

	apiGroups := newDirectTestManager(t, server, "direct")
	filled, err := apiGroups.EnsureDiscoveryCache(context.Background(), "direct")
	require.NoError(t, err)
	assert.True(t, filled.ValidatedAt().IsZero(), "EnsureDiscoveryCache (GetAPIGroups) does not")
	assert.False(t, apiGroups.directCacheTrusted(filled))
}

func TestDirectCacheTrusted_Window(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.managerConfig.ValidationInterval = time.Minute
	cm.managerConfig.ValidationHardTimeout = 30 * time.Second
	cm.managerConfig.DiscoveryTimeout = 5 * time.Second
	cache := NewDiscoveryCache("c", testDiscoveryLogger)

	assert.False(t, cm.directCacheTrusted(cache), "never validated")
	setValidatedAt(cache, time.Now().Add(-115*time.Second))
	assert.True(t, cm.directCacheTrusted(cache), "within 2 × interval")
	setValidatedAt(cache, time.Now().Add(-125*time.Second))
	assert.False(t, cm.directCacheTrusted(cache))

	cm.managerConfig.ValidationInterval = 10 * time.Second
	setValidatedAt(cache, time.Now().Add(-40*time.Second))
	assert.True(t, cm.directCacheTrusted(cache), "a short interval is not shorter than a pass that ran to its hard timeout")

	cm.managerConfig = nil
	assert.True(t, cm.directCacheTrusted(NewDiscoveryCache("c", testDiscoveryLogger)), "no config: trusted")
}

func TestDirectResolve_FailedFillFallsBackToTheCacheOfAnyAge(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	server.failAll.Store(true)
	cm := newDirectTestManager(t, server, name)

	_, err := cm.ParseGVR(name, "widgets")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "no cache: the failure")

	cache := fillValidatedCache(t, cm, name, "widgets")
	setValidatedAt(cache, time.Now().Add(-time.Hour))
	cm.directDiscovery().clearFailure(name)
	gvr, err := cm.ParseGVR(name, "widgets")
	require.NoError(t, err, "the last snapshot beats none")
	assert.Equal(t, "widgets", gvr.Resource)
	_, err = cm.ParseGVR(name, "gadgets")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "a type the old cache lacks still fails")
}

func TestDirectResolve_AbsentContextAnswersAsHiddenWithoutAFetch(t *testing.T) {
	server := newLegacyDiscoveryServer(t, false)
	cm := newDirectTestManager(t, server, "prod")
	ctx := context.Background()

	_, err := cm.ParseGVRContext(ctx, "ghost", "widgets")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.ErrorIs(t, err, ErrClusterContextNotFound)
	_, err = cm.IsNamespacedContext(ctx, "ghost", "widgets")
	require.ErrorIs(t, err, ErrClusterContextNotFound)
	_, err = cm.ResolveKindContext(ctx, "ghost", "zoo.example.com", "Mouse")
	require.ErrorIs(t, err, ErrClusterContextNotFound)
	assert.Zero(t, server.walks.Load())
	assert.False(t, cm.directDiscovery().hasEntry("ghost"))

	fillValidatedCache(t, cm, "ghost", "widgets")
	gvr, err := cm.ParseGVRContext(ctx, "ghost", "widgets")
	require.NoError(t, err, "a validator-fresh cache answers before the existence check")
	assert.Equal(t, "widgets", gvr.Resource)
}

func TestDirectResolve_OfferFillsAnExistingCacheOnly(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	cm := newDirectTestManager(t, server, name)

	stream := cm.GetOrCreateDiscoveryCache(name) // the UI's discovery stream created it
	_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	_, err = stream.ParseGVR("discovery.k8s.io.endpointslices")
	require.NoError(t, err, "an empty cache gets the full snapshot (the sidebar sees the CRD)")
	assert.True(t, stream.ValidatedAt().IsZero(), "an offer is not a validation")

	newer := NewDiscoveryCache(name, testDiscoveryLogger)
	require.NoError(t, newer.UpdateFromCluster(createMockDiscoveryClientWithResources([]string{"widgets"})))
	assert.False(t, newer.applySnapshotIfOlder(remoteTestSnapshot(), time.Now().Add(-time.Second)),
		"a cache filled after the fetch began is not replaced")
	_, err = newer.ParseGVR("widgets")
	require.NoError(t, err)
	assert.True(t, newer.applySnapshotIfOlder(remoteTestSnapshot(), time.Now().Add(time.Second)))
}

func TestDirectResolve_PartialOrProviderClaimedSnapshotIsNotOffered(t *testing.T) {
	t.Run("partial", func(t *testing.T) {
		const name = "direct"
		cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, true), name)
		stream := cm.GetOrCreateDiscoveryCache(name)
		_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
		require.NoError(t, err)
		assert.True(t, stream.IsEmpty(), "a partial answer is never offered")
	})
	// A direct context whose name the installed remote provider also claims can
	// switch owners, so its snapshot is not offered; without a provider the same
	// name is a plain direct cluster and gets it.
	const name = "remote-direct-context"
	for _, tc := range []struct {
		name         string
		withProvider bool
		wantOffered  bool
	}{
		{name: "claimed by the provider", withProvider: true, wantOffered: false},
		{name: "no provider", withProvider: false, wantOffered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, false), name)
			if tc.withProvider {
				cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
				require.True(t, cm.IsRemoteClusterKey(name))
				require.False(t, cm.IsRemoteCluster(name), "the kubeconfig context wins")
			}
			stream := cm.GetOrCreateDiscoveryCache(name)
			_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
			require.NoError(t, err)
			assert.Equal(t, tc.wantOffered, !stream.IsEmpty())
		})
	}
}

// A paused cluster is fetched through the credential path as the former
// per-request walk did: the pause is the credential's to answer, not a skip.
func TestDirectResolve_PausedClusterIsFetchedAsBefore(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	cm := newDirectTestManager(t, server, name)
	cm.authStatesMu.Lock()
	cm.authStateLocked(name).phase = authNeedsAuth
	cm.authStatesMu.Unlock()
	require.True(t, cm.IsBackgroundPaused(name))

	_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err, "a token-less embedded config needs no credential")
	assert.Equal(t, int64(1), server.walks.Load())
}

// A sign-in — ProbeCluster (ClearAuthCooldown) or a silent re-mint
// (ResumeOnSilentSuccess) — ends the hold-back of a failed fill: the next
// request fetches at once.
func TestDirectResolve_SignInEndsTheHoldBack(t *testing.T) {
	for signInName, signIn := range map[string]func(*ClusterManager, string){
		"probe":  func(cm *ClusterManager, id string) { cm.OnSuccess(id); cm.ClearAuthCooldown(id) },
		"silent": func(cm *ClusterManager, id string) { cm.ResumeOnSilentSuccess(id) },
	} {
		t.Run(signInName, func(t *testing.T) {
			const name = "direct"
			server := newLegacyDiscoveryServer(t, false)
			server.failAll.Store(true)
			cm := newDirectTestManager(t, server, name)

			_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
			require.ErrorIs(t, err, ErrDiscoveryUnavailable)
			server.failAll.Store(false)
			_, err = cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
			require.ErrorIs(t, err, ErrDiscoveryUnavailable, "the failure is held back")
			assert.Equal(t, int64(1), server.walks.Load())

			signIn(cm, name)
			_, err = cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
			require.NoError(t, err, "the first request after the sign-in fetches at once")
			assert.Equal(t, int64(2), server.walks.Load())
		})
	}
}

// Where the health validator runs (Desktop, Server CE, the leader) the tiers
// are the ones these deployments have always had: any non-empty cache answers
// first (the UI's or GetAPIGroups' fill of an exec cluster the validator only
// checks for reachability included), every miss fetches — no miss interval,
// no failure hold-back — and a found answer is kept in the cache.
func TestDirectResolve_WithTheValidatorHereTheTiersAreAsBefore(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	cm := newDirectTestManager(t, server, name)
	cm.validatorRunning.Store(true)

	cache := cm.GetOrCreateDiscoveryCache(name)
	require.NoError(t, cache.UpdateFromCluster(createMockDiscoveryClientWithResources([]string{"widgets"})))
	require.True(t, cache.ValidatedAt().IsZero())
	_, err := cm.ParseGVR(name, "widgets")
	require.NoError(t, err)
	assert.Zero(t, server.walks.Load(), "an unstamped cache answers without a fetch")

	_, err = cm.ParseGVR(name, "example.com.gadgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound)
	_, err = cm.ParseGVR(name, "example.com.gadgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound)
	assert.Equal(t, int64(2), server.walks.Load(), "every miss fetches, as the per-request walk did")

	server.withCRD.Store(true)
	plural, err := cm.ResolveKindContext(context.Background(), name, "zoo.example.com", "Mouse")
	require.NoError(t, err, "a CRD created a moment ago is found at once")
	assert.Equal(t, "mice", plural)
	_, err = cache.ParseGVR("zoo.example.com.mice")
	require.NoError(t, err, "the answer is kept in the cache")
	walks := server.walks.Load()
	_, err = cm.IsNamespaced(name, "zoo.example.com.mice")
	require.NoError(t, err)
	assert.Equal(t, walks, server.walks.Load(), "and answers from there")

	server.failAll.Store(true)
	_, err = cm.ParseGVR(name, "example.com.gizmos")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	_, err = cm.ParseGVR(name, "example.com.gizmos")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	assert.Equal(t, walks+2, server.walks.Load(), "a failure is not held back")

	absent := newDirectTestManager(t, server, "other")
	absent.validatorRunning.Store(true)
	_, err = absent.ParseGVR("ghost", "example.com.gizmos")
	require.ErrorIs(t, err, ErrClusterContextNotFound, "an absent context is still never fetched")
	assert.Equal(t, walks+2, server.walks.Load())
}

// Whether a cluster serves a type few have is answered from the discovery at
// hand; a cluster without any is asked once.
func TestServesType(t *testing.T) {
	const name = "direct"
	for _, validator := range []bool{true, false} {
		server := newLegacyDiscoveryServer(t, false)
		server.withCRD.Store(true)
		cm := newDirectTestManager(t, server, name)
		cm.validatorRunning.Store(validator)

		assert.True(t, cm.ServesType(context.Background(), name, "zoo.example.com.mice"))
		for range 3 {
			assert.False(t, cm.ServesType(context.Background(), name, "gateway.networking.k8s.io.gateways"))
		}
		assert.Equal(t, int64(1), server.walks.Load())
		assert.False(t, cm.ServesType(context.Background(), "ghost", "zoo.example.com.mice"))
		assert.Equal(t, int64(1), server.walks.Load(), "an absent context is not fetched")
	}
}

// Where the validator runs, a scope the cache and the static tier cannot answer
// is not fetched, as it never was there: a watch asks for the scope before it
// resolves the type, so a type the cluster does not serve would cost every
// watch one more walk.
func TestDirectResolve_WithTheValidatorHereAScopeMissIsNotFetched(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	server.withCRD.Store(true)
	cm := newDirectTestManager(t, server, name)
	cm.validatorRunning.Store(true)

	_, err := cm.IsNamespaced(name, "zoo.example.com.mice")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	assert.Contains(t, err.Error(), "no discovery holds the scope")
	namespaced, err := cm.IsNamespaced(name, "pods")
	require.NoError(t, err)
	assert.True(t, namespaced, "the static tier answers")
	_, err = cm.IsNamespaced("ghost", "zoo.example.com.mice")
	require.ErrorIs(t, err, ErrClusterContextNotFound, "an absent context keeps the absent answer")
	assert.Zero(t, server.walks.Load())
}

// Where the validator runs, a fetch keeps nothing of its own: a type it does
// not find leaves the cache as it was (no offer, so no snapshot for the UI) and
// the resolver without an entry; only a found answer reaches the cache.
func TestDirectResolve_WithTheValidatorHereAFetchKeepsNothing(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	cm := newDirectTestManager(t, server, name)
	cm.validatorRunning.Store(true)
	cache := cm.GetOrCreateDiscoveryCache(name)
	require.NoError(t, cache.UpdateFromCluster(createMockDiscoveryClientWithResources([]string{"widgets"})))

	_, err := cm.ParseGVR(name, "example.com.gadgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound)
	assert.Equal(t, int64(1), server.walks.Load())
	_, err = cache.ParseGVR("widgets")
	require.NoError(t, err, "a miss leaves the cache as it was")
	assert.False(t, cm.directDiscovery().hasEntry(name), "and keeps no snapshot")

	_, err = cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	_, err = cache.ParseGVR("discovery.k8s.io.endpointslices")
	require.NoError(t, err, "a found answer is kept in the cache")
	assert.False(t, cm.directDiscovery().hasEntry(name))
}

// Where the validator runs, a request that joined a fetch begun before it
// fetches once more when that answer lacks its type: a CRD created a moment
// ago is not missed for arriving during another request's fetch.
func TestDirectResolve_WithTheValidatorHereAJoinedStaleFetchIsRepeated(t *testing.T) {
	const name = "direct"
	cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, false), name)
	cm.validatorRunning.Store(true)
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	resolver := newReplicaDiscoveryResolver(directDiscoveryKind, fetch.fetch,
		resolverTiming(time.Minute, time.Hour, time.Hour), testDiscoveryLogger)
	cm.replicaDiscoveryMu.Lock()
	cm.directDiscoveryResolver = resolver
	cm.replicaDiscoveryMu.Unlock()

	first := make(chan error, 1)
	go func() {
		_, err := cm.ParseGVR(name, "example.com.mice")
		first <- err
	}()
	fetch.waitStarted(t)
	joined := make(chan error, 1)
	go func() {
		_, err := cm.ParseGVR(name, "example.com.mice")
		joined <- err
	}()
	require.Eventually(t, func() bool { return resolver.fillWaiters(name) == 2 }, 5*time.Second, time.Millisecond)

	fetch.set(func(f *fakeRemoteFetch) { // the CRD appears; the running fetch read the list before
		f.extra = []string{"mice"}
		close(f.gate)
		f.gate = nil
	})
	require.ErrorIs(t, <-first, ErrResourceTypeNotFound, "the request that began the fetch has its answer")
	require.NoError(t, <-joined, "the joined request fetched again and found the CRD")
	assert.Equal(t, 2, fetch.callCount())
}

// Where the validator runs, keepDirectDiscovery's guards hold as they always
// did: no cache for a key the remote provider also claims, none for a context
// gone during the fetch, and a partial answer starts a cache but never
// replaces one with content.
func TestDirectResolve_WithTheValidatorHereTheCacheGuardsHold(t *testing.T) {
	t.Run("claimed by the provider", func(t *testing.T) {
		const name = "remote-direct-context"
		cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, false), name)
		cm.validatorRunning.Store(true)
		cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
		require.True(t, cm.IsRemoteClusterKey(name))
		_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
		require.NoError(t, err)
		_, ok := cm.LookupDiscoveryCache(name)
		assert.False(t, ok)
	})
	t.Run("context gone during the fetch", func(t *testing.T) {
		const name = "direct"
		server := newLegacyDiscoveryServer(t, false)
		server.gate = make(chan struct{})
		cm := newDirectTestManager(t, server, name)
		cm.validatorRunning.Store(true)
		result := make(chan error, 1)
		go func() {
			_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
			result <- err
		}()
		<-server.entered
		cm.clustersMutex.Lock()
		delete(cm.clusters, name)
		cm.clustersMutex.Unlock()
		close(server.gate)
		require.ErrorIs(t, <-result, ErrClusterContextNotFound)
		_, ok := cm.LookupDiscoveryCache(name)
		assert.False(t, ok)
	})
	t.Run("partial answer", func(t *testing.T) {
		const name = "direct"
		server := newLegacyDiscoveryServer(t, true) // metrics.k8s.io is down
		cm := newDirectTestManager(t, server, name)
		cm.validatorRunning.Store(true)
		_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
		require.NoError(t, err)
		started, ok := cm.LookupDiscoveryCache(name)
		require.True(t, ok, "without a cache the partial answer starts one")
		_, err = started.ParseGVR("discovery.k8s.io.endpointslices")
		require.NoError(t, err)

		other := newDirectTestManager(t, server, name)
		other.validatorRunning.Store(true)
		cache := other.GetOrCreateDiscoveryCache(name)
		require.NoError(t, cache.UpdateFromCluster(createMockDiscoveryClientWithResources([]string{"widgets"})))
		_, err = other.ParseGVR(name, "discovery.k8s.io.endpointslices")
		require.NoError(t, err)
		_, err = cache.ParseGVR("discovery.k8s.io.endpointslices")
		require.Error(t, err, "a partial answer does not replace a cache with content")
		_, err = cache.ParseGVR("widgets")
		require.NoError(t, err)
	})
}

// On a replica without the validator, a partial answer that may lack a type
// only because its group failed leaves the type to the last cache; a group
// that answered without the type is authoritative.
func TestDirectResolve_PartialAnswerFallsBackToTheCache(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, true) // metrics.k8s.io is down
	cm := newDirectTestManager(t, server, name)
	cache := cm.GetOrCreateDiscoveryCache(name) // GetAPIGroups' fill: unstamped
	require.NoError(t, cache.UpdateFromCluster(&mockDiscoveryClient{resources: []*metav1.APIResourceList{
		{GroupVersion: "metrics.k8s.io/v1beta1", APIResources: []metav1.APIResource{{Name: "pods", Kind: "PodMetrics", Namespaced: true}}},
		{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget"}}},
	}}))

	gvr, err := cm.ParseGVR(name, "metrics.k8s.io.pods")
	require.NoError(t, err, "the failed group's type comes from the last cache")
	assert.Equal(t, "metrics.k8s.io", gvr.Group)
	_, err = cm.ParseGVR(name, "example.com.widgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound, "a group that answered without it: gone, whatever the cache says")
}

// A caller the gate refuses never reads this replica's snapshot either: it gets
// the absent answer although a visible caller's fill left one.
func TestDirectResolve_HiddenCallerSkipsTheSnapshot(t *testing.T) {
	server := newLegacyDiscoveryServer(t, false)
	server.withCRD.Store(true)
	cm := newDirectTestManager(t, server, "prod")
	absent := newDirectTestManager(t, server, "other")
	_, err := cm.ParseGVRContext(context.Background(), "prod", "zoo.example.com.mice")
	require.NoError(t, err)
	require.NotNil(t, cm.directDiscovery().current("prod"))
	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeInvisible}))
	walks := server.walks.Load()

	_, wantErr := absent.ParseGVRContext(userCtx(), "prod", "zoo.example.com.mice")
	require.Error(t, wantErr)
	_, err = cm.ParseGVRContext(userCtx(), "prod", "zoo.example.com.mice")
	require.Error(t, err, "the snapshot of a hidden cluster is not served")
	assert.Equal(t, wantErr.Error(), err.Error())
	_, err = cm.IsNamespacedContext(userCtx(), "prod", "zoo.example.com.mice")
	require.ErrorIs(t, err, ErrClusterContextNotFound)
	assert.Equal(t, walks, server.walks.Load(), "and starts no fill")
}

func TestDirectResolve_ContextGoneDuringTheFetchGetsNoSnapshot(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	server.gate = make(chan struct{})
	cm := newDirectTestManager(t, server, name)

	result := make(chan error, 1)
	go func() {
		_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
		result <- err
	}()
	<-server.entered
	cm.clustersMutex.Lock()
	removed := cm.clusters[name]
	delete(cm.clusters, name)
	cm.clustersMutex.Unlock()
	close(server.gate)
	err := <-result
	require.ErrorIs(t, err, ErrClusterContextNotFound, "a context removed meanwhile answers as absent")
	assert.Equal(t, absentClusterError(context.Background(), name, "discovery.k8s.io.endpointslices",
		NewClusterNotFoundError(name)).Error(), err.Error())
	assert.Nil(t, cm.directDiscovery().current(name), "a context removed meanwhile gets no snapshot")

	// Back again: the fetch before it now declines a context that is gone.
	cm.clustersMutex.Lock()
	cm.clusters[name] = removed
	cm.clustersMutex.Unlock()
	snapshot, err := cm.fetchDirectDiscovery(context.Background(), name)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	cm.clustersMutex.Lock()
	delete(cm.clusters, name)
	cm.clustersMutex.Unlock()
	_, err = cm.fetchDirectDiscovery(context.Background(), name)
	require.ErrorIs(t, err, errDiscoveryFillSkipped)
}

func TestDirectResolve_RemovedContextDropsItsSnapshot(t *testing.T) {
	const name = "direct"
	server := newLegacyDiscoveryServer(t, false)
	cm := newDirectTestManager(t, server, name)
	_, err := cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	require.NotNil(t, cm.directDiscovery().current(name))

	cm.invalidateClusterCaches(name, pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, "test", true)
	assert.False(t, cm.directDiscovery().hasEntry(name))
	_, err = cm.ParseGVR(name, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.Equal(t, int64(2), server.walks.Load(), "a changed context is fetched again")
}

func TestDirectDiscovery_TimingFollowsTheValidator(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.managerConfig.ValidationInterval = 45 * time.Second
	cm.managerConfig.DiscoveryTimeout = 4 * time.Second
	cm.managerConfig.RemoteDiscoveryMaxAge = time.Hour
	t.Cleanup(cm.stopReplicaDiscovery)

	direct := cm.directDiscovery()
	require.NoError(t, cm.ConfigureRemoteDiscovery(RemoteDiscoveryTiming{
		MissRefreshInterval: time.Minute, MaxAge: 2 * time.Hour, IdleTTL: 3 * time.Hour}),
		"the direct resolver running does not lock the remote timing")
	assert.Equal(t, directDiscoveryMissRefresh, direct.missRefresh)
	assert.Equal(t, 45*time.Second, direct.maxAge)
	assert.Equal(t, 135*time.Second, direct.idleTTL)
	assert.Equal(t, 4*time.Second, direct.retryHold)
	assert.Equal(t, 2*time.Hour, cm.remoteDiscovery().maxAge, "the configured remote timing stays the remote resolver's")
}
