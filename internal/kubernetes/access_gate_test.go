// access_gate_test.go covers the cluster visibility gate of
// ClusterManager (access_gate.go) and the gated points of this package:
// execRestConfig (every per-user rest.Config), ParseGVRContext,
// IsNamespacedContext and ResolveKindContext. Each point refuses a hidden
// cluster with exactly the answer of an absent kubeconfig context, passes a
// visible / admin / system (identity-less) caller, keeps the shared discovery
// caches, the replica snapshots and their fills out of a refused caller's
// reach, and reports a policy that is not loaded with
// clusteraccess.ErrVisibilityNotLoaded.
package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/identity"
)

const gateTestAdminGroup = "scout-admins"

// fakeAccessGate follows the AccessGate contract the production gate (T6)
// implements: no OIDC identity → visible, admin group → visible, otherwise the
// configured outcome per cluster ID (missing = invisible).
type fakeAccessGate struct {
	mu       sync.Mutex
	outcomes map[string]clusteraccess.Outcome
	keys     []clusteraccess.Key
}

func newFakeAccessGate(outcomes map[string]clusteraccess.Outcome) *fakeAccessGate {
	return &fakeAccessGate{outcomes: outcomes}
}

func (g *fakeAccessGate) Check(ctx context.Context, key clusteraccess.Key) clusteraccess.Outcome {
	g.mu.Lock()
	g.keys = append(g.keys, key)
	outcome := g.outcomes[key.ID]
	g.mu.Unlock()
	if identity.UserFromContext(ctx) == "" {
		return clusteraccess.OutcomeVisible
	}
	for _, group := range identity.GroupsFromContext(ctx) {
		if group == gateTestAdminGroup {
			return clusteraccess.OutcomeVisible
		}
	}
	return outcome
}

func (g *fakeAccessGate) seenKeys() []clusteraccess.Key {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]clusteraccess.Key(nil), g.keys...)
}

func userCtx() context.Context {
	return identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"dev"})
}

func adminCtx() context.Context {
	return identity.ContextWithIdentity(context.Background(), "root@example.com", []string{gateTestAdminGroup})
}

// countingDiscoveryServer is an API server that only counts requests: a
// refused caller must never reach it.
func countingDiscoveryServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

// newGateTestManager is an embedded-style manager whose only context is
// contextName, pointing at host.
func newGateTestManager(t *testing.T, host, contextName string) *ClusterManager {
	t.Helper()
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: host}, contextName)
	require.NoError(t, err)
	cm.managerConfig.DiscoveryTimeout = 2 * time.Second
	t.Cleanup(func() { _ = cm.Stop() })
	return cm
}

// fakeRemoteProvider serves every remote-* key and counts the calls.
type fakeRemoteProvider struct {
	calls atomic.Int64
}

func (p *fakeRemoteProvider) OwnsRemoteCluster(clusterID string) bool {
	return testRemoteKey(clusterID)
}

func (p *fakeRemoteProvider) ResolveRemoteRestConfig(_ context.Context, clusterID string, _ RemoteRestConfigProfile) (*rest.Config, bool, error) {
	if !testRemoteKey(clusterID) {
		return nil, false, nil
	}
	p.calls.Add(1)
	return &rest.Config{Host: "https://remote.invalid"}, true, nil
}

func TestAccessRefusedError_SameTextAsMissingContext(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")

	_, missing := cm.rawRestConfigForContext("absent", profileTick)
	require.Error(t, missing)
	refused := NewAccessRefusedError("absent")

	assert.Equal(t, missing.Error(), refused.Error(), "a refusal reads exactly like a missing context")
	assert.ErrorIs(t, refused, ErrClusterContextNotFound)
	assert.ErrorIs(t, refused, clusteraccess.ErrNotVisible)
	assert.True(t, IsAccessRefusal(refused))
	assert.False(t, IsAccessRefusal(missing), "a genuinely absent context is not a refusal")
	assert.True(t, IsAccessRefusal(clusteraccess.ErrVisibilityNotLoaded))
}

func TestCheckAccess_NoGateIsUnchanged(t *testing.T) {
	var nilManager *ClusterManager
	assert.NoError(t, nilManager.CheckAccess(userCtx(), "prod"), "nil receiver")

	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	assert.NoError(t, cm.CheckAccess(userCtx(), "prod"), "no gate installed")

	cm.SetAccessGate(newFakeAccessGate(nil)) // everything invisible to a non-admin
	require.Error(t, cm.CheckAccess(userCtx(), "prod"))
	cm.SetAccessGate(nil)
	assert.NoError(t, cm.CheckAccess(userCtx(), "prod"), "removing the gate restores the old behaviour")
}

func TestCheckAccess_KeyClassification(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "remote-direct")
	cm.SetRemoteRestConfigProvider(&fakeRemoteProvider{})
	gate := newFakeAccessGate(map[string]clusteraccess.Outcome{})
	cm.SetAccessGate(gate)

	_ = cm.CheckAccess(userCtx(), "remote-direct") // kubeconfig context of a remote key's name: direct wins
	_ = cm.CheckAccess(userCtx(), "remote-a")      // no context, the provider's key: remote
	assert.NoError(t, cm.CheckAccess(userCtx(), "plain-absent"), "a non-member takes the normal not-found path")
	assert.NoError(t, cm.CheckAccess(userCtx(), "remote-"), "not the provider's key")

	assert.Equal(t, []clusteraccess.Key{
		{ID: "remote-direct"},
		{ID: "remote-a", Remote: true},
	}, gate.seenKeys(), "non-members never reach the gate")
}

// Without a remote provider no key is remote and nothing serves one: a key
// shaped like an extension's is a non-member that resolves to "not found",
// never a cluster the gate was not asked about.
func TestCheckAccess_NoProviderFailsClosed(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	gate := newFakeAccessGate(map[string]clusteraccess.Outcome{})
	cm.SetAccessGate(gate)

	_, member := cm.AccessKey("remote-a")
	assert.False(t, member)
	assert.NoError(t, cm.CheckAccess(userCtx(), "remote-a"))
	assert.Empty(t, gate.seenKeys())
	_, err := cm.GetExecRestConfig(userCtx(), "remote-a", ExecIntentUser)
	assert.ErrorIs(t, err, ErrClusterContextNotFound, "nothing serves a remote key without a provider")
}

// A provider that would answer any key is offered only the keys it owns —
// the membership the gate decides by — so a key it does not own is never
// served past a gate that was not asked.
func TestGetExecRestConfig_ProviderGetsOnlyItsOwnKeys(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	provider := &fakeRemoteRestConfigProvider{config: &rest.Config{Host: "https://remote.test"}, handled: true}
	cm.SetRemoteRestConfigProvider(provider)
	gate := newFakeAccessGate(map[string]clusteraccess.Outcome{"remote-a": clusteraccess.OutcomeVisible})
	cm.SetAccessGate(gate)

	_, err := cm.GetExecRestConfig(userCtx(), "other-key", ExecIntentUser)
	assert.ErrorIs(t, err, ErrClusterContextNotFound, "a key the provider does not own is not offered to it")
	assert.Empty(t, provider.calls, "the provider was asked about a key it does not own")
	assert.Empty(t, gate.seenKeys())

	config, err := cm.GetExecRestConfig(userCtx(), "remote-a", ExecIntentUser)
	require.NoError(t, err)
	assert.Equal(t, "https://remote.test", config.Host)
	assert.Equal(t, []clusteraccess.Key{{ID: "remote-a", Remote: true}}, gate.seenKeys())
}

// TestAccessKey_IsWhatCheckAccessHandsTheGate pins the exported classifier
// the visibility closure (internal/app) shares with CheckAccess: its table,
// and for every member the very key CheckAccess hands to the gate (a
// non-member never reaches the gate).
func TestAccessKey_IsWhatCheckAccessHandsTheGate(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "remote-direct")
	cm.SetRemoteRestConfigProvider(&fakeRemoteProvider{})
	tests := []struct {
		id         string
		wantKey    clusteraccess.Key
		wantMember bool
	}{
		{"remote-direct", clusteraccess.Key{ID: "remote-direct"}, true},
		{"remote-3f2b", clusteraccess.Key{ID: "remote-3f2b", Remote: true}, true},
		{"absent", clusteraccess.Key{}, false},
		{"remote-", clusteraccess.Key{}, false},
		{"", clusteraccess.Key{}, false},
	}
	for _, tc := range tests {
		key, member := cm.AccessKey(tc.id)
		assert.Equal(t, tc.wantKey, key, tc.id)
		assert.Equal(t, tc.wantMember, member, tc.id)

		gate := newFakeAccessGate(map[string]clusteraccess.Outcome{})
		cm.SetAccessGate(gate)
		_ = cm.CheckAccess(userCtx(), tc.id)
		if member {
			assert.Equal(t, []clusteraccess.Key{key}, gate.seenKeys(), "%q: CheckAccess decides by AccessKey", tc.id)
		} else {
			assert.Empty(t, gate.seenKeys(), "%q: a non-member never reaches the gate", tc.id)
		}
	}

	var nilManager *ClusterManager
	_, member := nilManager.AccessKey("remote-3f2b")
	assert.False(t, member, "nil manager serves nothing")
}

func TestCheckAccess_Outcomes(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	cases := []struct {
		name    string
		outcome clusteraccess.Outcome
		ctx     context.Context
		check   func(t *testing.T, err error)
	}{
		{"visible", clusteraccess.OutcomeVisible, userCtx(), func(t *testing.T, err error) { assert.NoError(t, err) }},
		{"invisible", clusteraccess.OutcomeInvisible, userCtx(), func(t *testing.T, err error) {
			assert.ErrorIs(t, err, ErrClusterContextNotFound)
			assert.ErrorIs(t, err, clusteraccess.ErrNotVisible)
			assert.Equal(t, NewAccessRefusedError("prod").Error(), err.Error())
		}},
		{"not loaded", clusteraccess.OutcomeNotLoaded, userCtx(), func(t *testing.T, err error) {
			assert.ErrorIs(t, err, clusteraccess.ErrVisibilityNotLoaded)
			assert.NotErrorIs(t, err, ErrClusterContextNotFound, "not loaded must not look like a missing cluster")
		}},
		{"admin", clusteraccess.OutcomeInvisible, adminCtx(), func(t *testing.T, err error) { assert.NoError(t, err) }},
		{"system ctx", clusteraccess.OutcomeInvisible, context.Background(), func(t *testing.T, err error) { assert.NoError(t, err) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": tc.outcome}))
			tc.check(t, cm.CheckAccess(tc.ctx, "prod"))
		})
	}
}

// TestCheckAccess_InformerIdentityIsNotJudged: an informer's identity carries
// only the RBAC-named groups, so the gate — which already passed
// the caller — must not refuse its build; a plain identity with the same user
// and groups still is.
func TestCheckAccess_InformerIdentityIsNotJudged(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeInvisible}))
	informerCtx := identity.ContextWithInformerIdentity(context.Background(), "test:shared", []string{"dev"})

	assert.NoError(t, cm.CheckAccess(informerCtx, "prod"))
	_, err := cm.GetExecRestConfig(informerCtx, "prod", ExecIntentBackground)
	assert.NoError(t, err, "the informer's rest.Config is built")
	assert.Error(t, cm.CheckAccess(identity.ContextWithIdentity(informerCtx, "alice@example.com", []string{"dev"}), "prod"),
		"a caller identity derived from an informer context is judged again")
	assert.Error(t, cm.CheckAccess(userCtx(), "prod"))
}

func TestExecRestConfig_HiddenClusterAnswersAsAbsent(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	absent := newGateTestManager(t, "https://127.0.0.1:1", "other")
	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeInvisible}))

	_, wantErr := absent.GetExecRestConfig(userCtx(), "prod", ExecIntentBackground)
	require.ErrorIs(t, wantErr, ErrClusterContextNotFound)

	_, err := cm.GetExecRestConfig(userCtx(), "prod", ExecIntentBackground)
	require.Error(t, err)
	assert.Equal(t, wantErr.Error(), err.Error())
	assert.ErrorIs(t, err, ErrClusterContextNotFound)

	_, err = cm.GetExecRestConfigLongLived(userCtx(), "prod", ExecIntentUser)
	assert.Equal(t, wantErr.Error(), err.Error(), "the long-lived entry point is gated too")
	_, err = cm.GetCallerClientNoTimeout(userCtx(), "prod")
	assert.ErrorIs(t, err, ErrClusterContextNotFound, "impersonated clients route through execRestConfig")

	for name, ctx := range map[string]context.Context{"admin": adminCtx(), "system": context.Background()} {
		cfg, err := cm.GetExecRestConfig(ctx, "prod", ExecIntentBackground)
		require.NoError(t, err, name)
		assert.NotNil(t, cfg, name)
	}
}

func TestExecRestConfig_VisibleAndNotLoaded(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	gate := newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeVisible})
	cm.SetAccessGate(gate)
	cfg, err := cm.GetExecRestConfig(userCtx(), "prod", ExecIntentBackground)
	require.NoError(t, err)
	assert.NotNil(t, cfg)

	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeNotLoaded}))
	_, err = cm.GetExecRestConfig(userCtx(), "prod", ExecIntentBackground)
	assert.ErrorIs(t, err, clusteraccess.ErrVisibilityNotLoaded)
}

func TestExecRestConfig_HiddenRemoteClusterNeverReachesTheProvider(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	provider := &fakeRemoteProvider{}
	cm.SetRemoteRestConfigProvider(provider)
	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"remote-visible": clusteraccess.OutcomeVisible}))

	_, err := cm.GetExecRestConfig(userCtx(), "remote-hidden", ExecIntentBackground)
	require.ErrorIs(t, err, ErrClusterContextNotFound)
	assert.Equal(t, NewAccessRefusedError("remote-hidden").Error(), err.Error())
	assert.Zero(t, provider.calls.Load(), "no registry / tunnel work for a hidden remote cluster")

	_, err = cm.GetExecRestConfig(userCtx(), "remote-visible", ExecIntentBackground)
	require.NoError(t, err)
	assert.Equal(t, int64(1), provider.calls.Load())
}

func TestParseGVRContext_HiddenDirectSkipsCacheAndFill(t *testing.T) {
	server, hits := countingDiscoveryServer(t)
	cm := newGateTestManager(t, server.URL, "prod")
	absent := newGateTestManager(t, server.URL, "other")
	require.NoError(t, cm.GetOrCreateDiscoveryCache("prod").UpdateFromCluster(
		createMockDiscoveryClientWithResources([]string{"widgets"})))
	cm.GetOrCreateDiscoveryCache("prod").markValidated(time.Now())
	gate := newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeInvisible})
	cm.SetAccessGate(gate)

	_, wantErr := absent.ParseGVRContext(userCtx(), "prod", "widgets")
	require.Error(t, wantErr)
	before := hits.Load()

	_, err := cm.ParseGVRContext(userCtx(), "prod", "widgets")
	require.Error(t, err, "the cached type of a hidden cluster is not served")
	assert.Equal(t, wantErr.Error(), err.Error(), "same wrapped text as an absent context")
	assert.ErrorIs(t, err, ErrDiscoveryUnavailable)
	assert.ErrorIs(t, err, ErrClusterContextNotFound)
	assert.Equal(t, before, hits.Load(), "a refused caller never reaches discovery")

	gvr, err := cm.ParseGVRContext(userCtx(), "prod", "pods")
	require.NoError(t, err, "the static tier still answers, as for an absent context")
	assert.Equal(t, "pods", gvr.Resource)

	for name, ctx := range map[string]context.Context{"admin": adminCtx(), "system": context.Background()} {
		gvr, err := cm.ParseGVRContext(ctx, "prod", "widgets")
		require.NoError(t, err, name)
		assert.Equal(t, "widgets", gvr.Resource, name)
	}
	gate.outcomes["prod"] = clusteraccess.OutcomeVisible
	gvr, err = cm.ParseGVRContext(userCtx(), "prod", "widgets")
	require.NoError(t, err)
	assert.Equal(t, "widgets", gvr.Resource)
}

func TestParseGVRContext_NotLoadedKeepsTheSentinel(t *testing.T) {
	server, hits := countingDiscoveryServer(t)
	cm := newGateTestManager(t, server.URL, "prod")
	require.NoError(t, cm.GetOrCreateDiscoveryCache("prod").UpdateFromCluster(
		createMockDiscoveryClientWithResources([]string{"widgets"})))
	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeNotLoaded}))

	_, err := cm.ParseGVRContext(userCtx(), "prod", "widgets")
	require.ErrorIs(t, err, clusteraccess.ErrVisibilityNotLoaded)
	assert.NotErrorIs(t, err, ErrClusterContextNotFound)
	assert.Zero(t, hits.Load())
}

func TestParseGVRContext_HiddenRemoteSkipsInstalledCache(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	cm.SetRemoteRestConfigProvider(&fakeRemoteProvider{})
	require.True(t, cm.IsRemoteCluster("remote-a"))
	require.NoError(t, cm.getOrCreateDiscoveryCache("remote-a", true).UpdateFromCluster(
		createMockDiscoveryClientWithResources([]string{"widgets"})))
	gate := newFakeAccessGate(map[string]clusteraccess.Outcome{"remote-a": clusteraccess.OutcomeInvisible})
	cm.SetAccessGate(gate)

	_, err := cm.ParseGVRContext(userCtx(), "remote-a", "widgets")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrClusterContextNotFound)
	assert.ErrorIs(t, err, ErrDiscoveryUnavailable)

	gate.outcomes["remote-a"] = clusteraccess.OutcomeVisible
	gvr, err := cm.ParseGVRContext(userCtx(), "remote-a", "widgets")
	require.NoError(t, err)
	assert.Equal(t, "widgets", gvr.Resource)
}

// registryProvider owns every remote-* key but serves only the registered ones:
// an unregistered key gets the absent-cluster error, as an extension's provider
// answers when its registry has no such cluster.
type registryProvider struct {
	registered map[string]bool
}

func (p registryProvider) OwnsRemoteCluster(clusterID string) bool { return testRemoteKey(clusterID) }

func (p registryProvider) ResolveRemoteRestConfig(_ context.Context, clusterID string, _ RemoteRestConfigProfile) (*rest.Config, bool, error) {
	if !testRemoteKey(clusterID) {
		return nil, false, nil
	}
	if !p.registered[clusterID] {
		return nil, true, NewClusterNotFoundError(clusterID)
	}
	return &rest.Config{Host: "https://remote.invalid"}, true, nil
}

// A hidden remote cluster and a remote key the provider has no cluster for read
// alike: type resolution of all three kinds and the rest config, text and
// sentinel.
func TestRemoteKey_HiddenAndUnregisteredReadAlike(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	cm.SetRemoteRestConfigProvider(registryProvider{registered: map[string]bool{"remote-hidden": true}})
	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{
		"remote-hidden": clusteraccess.OutcomeInvisible,
		"remote-ghost":  clusteraccess.OutcomeVisible,
	}))
	sameAnswer := func(t *testing.T, lookup func(id string) error) {
		t.Helper()
		hidden, ghost := lookup("remote-hidden"), lookup("remote-ghost")
		require.Error(t, hidden)
		require.Error(t, ghost)
		hiddenText := strings.ReplaceAll(hidden.Error(), "remote-hidden", "ID")
		ghostText := strings.ReplaceAll(ghost.Error(), "remote-ghost", "ID")
		assert.Equal(t, hiddenText, ghostText)
		assert.ErrorIs(t, ghost, ErrClusterContextNotFound)
	}

	t.Run("ParseGVR", func(t *testing.T) {
		sameAnswer(t, func(id string) error {
			_, err := cm.ParseGVRContext(userCtx(), id, "example.com.widgets")
			return err
		})
	})
	t.Run("ResolveKind", func(t *testing.T) {
		sameAnswer(t, func(id string) error {
			_, err := cm.ResolveKindContext(userCtx(), id, "example.com", "Widget")
			return err
		})
	})
	t.Run("IsNamespaced", func(t *testing.T) {
		sameAnswer(t, func(id string) error {
			_, err := cm.IsNamespacedContext(userCtx(), id, "example.com.widgets")
			return err
		})
	})
	t.Run("rest config", func(t *testing.T) {
		sameAnswer(t, func(id string) error {
			_, err := cm.GetExecRestConfig(userCtx(), id, ExecIntentUser)
			return err
		})
	})
	t.Run("own credential rest config", func(t *testing.T) {
		sameAnswer(t, func(id string) error {
			_, err := cm.RestConfigOwnCredential(userCtx(), id)
			return err
		})
	})
}

func TestIsNamespacedAndResolveKind_HiddenAnswersAsAbsent(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	absent := newGateTestManager(t, "https://127.0.0.1:1", "other")
	require.NoError(t, cm.GetOrCreateDiscoveryCache("prod").UpdateFromCluster(
		createMockDiscoveryClientWithResources([]string{"widgets"})))
	cm.GetOrCreateDiscoveryCache("prod").markValidated(time.Now())
	gate := newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeInvisible})
	cm.SetAccessGate(gate)

	_, wantErr := absent.IsNamespacedContext(userCtx(), "prod", "widgets")
	require.Error(t, wantErr)
	_, err := cm.IsNamespacedContext(userCtx(), "prod", "widgets")
	require.Error(t, err)
	assert.Equal(t, wantErr.Error(), err.Error())
	assert.ErrorIs(t, err, ErrClusterContextNotFound)

	_, wantErr = absent.ResolveKindContext(userCtx(), "prod", "example.com", "Widget")
	require.Error(t, wantErr)
	_, err = cm.ResolveKindContext(userCtx(), "prod", "example.com", "Widget")
	require.Error(t, err)
	assert.Equal(t, wantErr.Error(), err.Error(), "a Kind lookup reads the same for hidden and absent")

	namespaced, err := cm.IsNamespacedContext(userCtx(), "prod", "pods")
	require.NoError(t, err, "static scope still answers")
	assert.True(t, namespaced)

	gate.outcomes["prod"] = clusteraccess.OutcomeVisible
	namespaced, err = cm.IsNamespacedContext(userCtx(), "prod", "widgets")
	require.NoError(t, err)
	assert.True(t, namespaced)
}

// A path that serves a config routes by the key the gate decided, read once:
// a context removed and a provider installed while the gate decides a direct
// key leave that key not found (never handed to the provider), and a context
// added while it decides a remote key never serves the kubeconfig in its place.
func TestServingPaths_RouteByTheKeyTheGateDecided(t *testing.T) {
	serve := map[string]func(*ClusterManager, string) (*rest.Config, error){
		"exec": func(cm *ClusterManager, id string) (*rest.Config, error) {
			return cm.GetExecRestConfig(userCtx(), id, ExecIntentUser)
		},
		"own credential": func(cm *ClusterManager, id string) (*rest.Config, error) {
			return cm.RestConfigOwnCredential(userCtx(), id)
		},
	}
	for name, get := range serve {
		t.Run(name+": direct key", func(t *testing.T) {
			cm := newGateTestManager(t, "https://127.0.0.1:1", "remote-x")
			provider := &fakeRemoteProvider{}
			cm.SetAccessGate(AccessGateFunc(func(_ context.Context, key clusteraccess.Key) clusteraccess.Outcome {
				assert.Equal(t, clusteraccess.Key{ID: "remote-x"}, key)
				cm.clustersMutex.Lock()
				delete(cm.clusters, "remote-x")
				cm.clustersMutex.Unlock()
				cm.SetRemoteRestConfigProvider(provider)
				return clusteraccess.OutcomeVisible
			}))
			_, err := get(cm, "remote-x")
			assert.ErrorIs(t, err, ErrClusterContextNotFound)
			assert.Zero(t, provider.calls.Load(), "a direct decision handed to the provider")
		})
		t.Run(name+": remote key", func(t *testing.T) {
			cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
			provider := &fakeRemoteProvider{}
			cm.SetRemoteRestConfigProvider(provider)
			cm.SetAccessGate(AccessGateFunc(func(_ context.Context, key clusteraccess.Key) clusteraccess.Outcome {
				assert.Equal(t, clusteraccess.Key{ID: "remote-y", Remote: true}, key)
				cm.clustersMutex.Lock()
				cm.clusters["remote-y"] = &Cluster{ID: "remote-y", Name: "remote-y"}
				cm.clustersMutex.Unlock()
				return clusteraccess.OutcomeVisible
			}))
			config, err := get(cm, "remote-y")
			require.NoError(t, err)
			assert.Equal(t, "https://remote.invalid", config.Host, "a remote decision served from kubeconfig")
			assert.Equal(t, int64(1), provider.calls.Load())
		})
	}
}

// TestCheckAccess_ConcurrentSetAndCheck pins the lock-free gate swap under -race.
func TestCheckAccess_ConcurrentSetAndCheck(t *testing.T) {
	cm := newGateTestManager(t, "https://127.0.0.1:1", "prod")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				cm.SetAccessGate(AccessGateFunc(func(context.Context, clusteraccess.Key) clusteraccess.Outcome {
					return clusteraccess.OutcomeVisible
				}))
				cm.SetAccessGate(nil)
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if err := cm.CheckAccess(userCtx(), "prod"); err != nil && !errors.Is(err, clusteraccess.ErrNotVisible) {
					t.Errorf("unexpected error: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}
