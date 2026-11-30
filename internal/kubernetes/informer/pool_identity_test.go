// pool_identity_test.go pins, in the pool, that an informer keyed without an
// identity reads as Scout's ServiceAccount whoever creates or revives it, a
// user informer revives as the user it was built for, a user Scout
// impersonates is never keyed onto the hash-less entry, and a client that
// does not read as an entry's identity never serves it. The identity a build
// uses is observed through a recording AccessGate: the build resolves the GVR
// through ParseGVRContext, which consults the gate with the build context —
// also on the testClients arm, which otherwise ignores the context. A user
// informer's build carries an informer identity, which the gate does not judge:
// there the absence of a build-time check is the observation.
package informer

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
)

type seenIdentity struct {
	user   string
	groups []string
}

// identityRecorder is an AccessGate that lets everyone through and records
// the identity of every context it is asked about, in order.
type identityRecorder struct {
	mu   sync.Mutex
	seen []seenIdentity
}

func (r *identityRecorder) Check(ctx context.Context, _ clusteraccess.Key) clusteraccess.Outcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, seenIdentity{identity.UserFromContext(ctx), append([]string(nil), identity.GroupsFromContext(ctx)...)})
	return clusteraccess.OutcomeVisible
}

func (r *identityRecorder) take() []seenIdentity {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := r.seen
	r.seen = nil
	return seen
}

// newIdentityPool is a pool over one cluster with a fake pods client.
// impersonating wires an entitled licence and a server deployment, so the
// ClusterManager impersonates callers that carry a user.
func newIdentityPool(t *testing.T, impersonating bool) (*InformerPool, *identityRecorder) {
	t.Helper()
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "prod")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	recorder := &identityRecorder{}
	cm.SetAccessGate(recorder)
	if impersonating {
		cm.SetCallerCredential(testCallerCredential{})
		cm.SetAppConfig(&config.Config{})
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{{Version: "v1", Resource: "pods"}: "PodList"},
	)
	pool := NewInformerPool(nil, cm, poolSeamLogger(t))
	pool.SetDynamicClientForTesting("prod", client)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	return pool, recorder
}

func userCtx(user string, groups ...string) context.Context {
	return identity.ContextWithIdentity(context.Background(), user, groups)
}

// buildIdentities drops the entry-gate check (GetOrCreate's first, with the
// caller's own context) and returns what the build itself ran as.
func buildIdentities(t *testing.T, seen []seenIdentity) []seenIdentity {
	t.Helper()
	require.GreaterOrEqual(t, len(seen), 2, "entry gate + at least one build-time check expected, got %+v", seen)
	return seen[1:]
}

// U2: a hash-less key is built without the caller's identity.
func TestGetOrCreate_HashlessKeyBuildsWithoutIdentity(t *testing.T) {
	pool, recorder := newIdentityPool(t, true)

	mi, err := pool.GetOrCreate(userCtx("alice@example.com", "dev"), "prod", "pods", "default")
	require.NoError(t, err)

	seen := recorder.take()
	assert.Equal(t, "alice@example.com", seen[0].user, "the visibility gate still sees the caller")
	for _, build := range buildIdentities(t, seen) {
		assert.Empty(t, build.user, "a hash-less informer must be built as Scout's ServiceAccount")
		assert.Empty(t, build.groups)
	}
	assert.Empty(t, mi.identityUser, "no identity is kept for a hash-less informer")
	assert.Empty(t, mi.identityGroups)
}

// U3: identityContext — the informer's own identity, never the caller's.
func TestIdentityContext_UsesTheInformersIdentityOnly(t *testing.T) {
	caller := userCtx("alice@example.com", "dev")

	sa := (&ManagedInformer{}).identityContext(caller)
	assert.Empty(t, identity.UserFromContext(sa), "a ServiceAccount informer drops the caller's user")
	assert.Empty(t, identity.GroupsFromContext(sa), "…and the caller's groups")

	noGroups := (&ManagedInformer{identityUser: "bob@example.com"}).identityContext(caller)
	assert.Equal(t, "bob@example.com", identity.UserFromContext(noGroups))
	assert.Empty(t, identity.GroupsFromContext(noGroups), "the informer's empty group set, not the caller's groups")

	withGroups := (&ManagedInformer{identityUser: "bob@example.com", identityGroups: []string{"ops"}}).identityContext(context.Background())
	assert.Equal(t, "bob@example.com", identity.UserFromContext(withGroups))
	assert.Equal(t, []string{"ops"}, identity.GroupsFromContext(withGroups))
	assert.True(t, identity.IsInformerIdentity(withGroups), "a user informer's identity is marked for the gate")
	assert.False(t, identity.IsInformerIdentity(sa), "Scout's own credential carries no identity at all")
}

// U3: revive through GetOrCreate (Suspend → Resume → next subscriber).
func TestGetOrCreate_ReviveKeepsTheInformersIdentity(t *testing.T) {
	revive := func(t *testing.T, pool *InformerPool, recorder *identityRecorder, acquire func() error) []seenIdentity {
		t.Helper()
		require.NoError(t, pool.SuspendCluster("prod"))
		pool.ResumeCluster("prod")
		recorder.take()
		require.NoError(t, acquire())
		return recorder.take()
	}

	t.Run("a ServiceAccount informer revived by a user", func(t *testing.T) {
		pool, recorder := newIdentityPool(t, true)
		_, err := pool.GetOrCreate(context.Background(), "prod", "pods", "default")
		require.NoError(t, err)
		seen := revive(t, pool, recorder, func() error {
			_, err := pool.GetOrCreate(userCtx("alice@example.com", "dev"), "prod", "pods", "default")
			return err
		})
		for _, build := range buildIdentities(t, seen) {
			assert.Empty(t, build.user, "revived as the caller instead of the ServiceAccount")
		}
	})

	// A revive as the background caller would reach the gate with no user; a
	// revive as the informer's identity is not judged by it.
	t.Run("a user informer revived by a background caller", func(t *testing.T) {
		pool, recorder := newIdentityPool(t, true)
		id := Identity{Kind: IdentityFull, User: "bob@example.com", Groups: []string{"ops"}}
		_, err := pool.GetOrCreateAs(userCtx("bob@example.com", "ops"), "prod", "pods", "default", id)
		require.NoError(t, err)
		seen := revive(t, pool, recorder, func() error {
			_, err := pool.GetOrCreateAs(context.Background(), "prod", "pods", "default", id)
			return err
		})
		assert.Len(t, seen, 1, "only the entry gate: a revive as the background caller would reach the gate with no user")
	})
}

// U4: the collision itself — a user without groups must not land on the
// background (ServiceAccount) entry.
func TestGetOrCreateAs_UserWithoutGroupsIsNotKeyedOntoTheServiceAccountInformer(t *testing.T) {
	pool, _ := newIdentityPool(t, true)
	background, err := pool.GetOrCreate(context.Background(), "prod", "pods", "default")
	require.NoError(t, err)

	noGroups := userCtx("nogroups@example.com")
	user, err := pool.GetOrCreateAs(noGroups, "prod", "pods", "default",
		Identity{Kind: IdentityFull, User: "nogroups@example.com"})
	require.NoError(t, err)
	assert.NotSame(t, background, user, "the user shares the ServiceAccount informer")
}

// Scout's own identity chosen for a caller the extension acts as would serve
// the caller Scout's view: refused, retryably, before any entry is touched.
func TestGetOrCreateAs_ScoutIdentityForAnActedCallerIsRefused(t *testing.T) {
	pool, _ := newIdentityPool(t, true)
	caller := userCtx("alice@example.com", "dev")

	_, err := pool.GetOrCreateAs(caller, "prod", "pods", "default", Identity{})
	require.ErrorIs(t, err, ErrIdentityNotActed)
	assert.True(t, apierrors.IsServiceUnavailable(err), "retryable: a subscription fails and reconnects")
	_, err = pool.GetOrCreateObjectAs(caller, "prod", "pods", "default", "a", Identity{})
	require.ErrorIs(t, err, ErrIdentityNotActed)
	count := 0
	pool.informers.Range(func(_, _ any) bool { count++; return true })
	assert.Zero(t, count)

	_, err = pool.GetOrCreateAs(context.Background(), "prod", "pods", "default", Identity{})
	require.NoError(t, err, "a background caller reads as Scout")
}

func TestIdentityActed(t *testing.T) {
	impersonating := func(user string) kubernetes.AuthRequestInfo {
		return kubernetes.AuthRequestInfoFromConfig(&rest.Config{Impersonate: rest.ImpersonationConfig{UserName: user}})
	}
	for name, test := range map[string]struct {
		identityKey, identityUser string
		info                      kubernetes.AuthRequestInfo
		want                      bool
	}{
		"Scout's own entry, own credential":  {"", "", kubernetes.AuthRequestInfo{}, true},
		"Scout's own entry, impersonating":   {"", "", impersonating("alice"), true},
		"identity entry, its user":           {"c:1", "alice", impersonating("alice"), true},
		"identity entry, Scout's credential": {"c:1", "alice", kubernetes.AuthRequestInfo{}, false},
		"identity entry, another user":       {"c:1", "alice", impersonating("bob"), false},
		"identity entry without a user":      {"c:1", "", impersonating(""), false},
		"identity entry, only groups impersonated": {"c:1", "alice", kubernetes.AuthRequestInfoFromConfig(&rest.Config{
			Impersonate: rest.ImpersonationConfig{Groups: []string{"dev"}}}), false},
	} {
		assert.Equal(t, test.want, identityActed(test.identityKey, test.identityUser, test.info), name)
	}
}

// decliningCredential never acts: the extension's caller credential stopped
// acting after the identity was chosen.
type decliningCredential struct{}

func (decliningCredential) ForCaller(context.Context, *rest.Config) string { return "" }
func (decliningCredential) CallerKey(context.Context) string               { return "" }

// Through a real ClusterManager (no test client): an entry keyed by an
// identity whose client does not impersonate it is never built; one whose
// client does is (a built-in type needs no discovery; the reflector, not the
// build, meets the unreachable server).
func TestBuild_RefusesAClientThatDoesNotActAsTheIdentity(t *testing.T) {
	id := Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"dev"}}
	acquire := func(t *testing.T, credential kubernetes.CallerCredential) error {
		t.Helper()
		cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "prod")
		require.NoError(t, err)
		t.Cleanup(func() { _ = cm.Stop() })
		if credential != nil {
			cm.SetCallerCredential(credential)
			cm.SetAppConfig(&config.Config{})
		}
		pool := NewInformerPool(nil, cm, poolSeamLogger(t))
		t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err = pool.GetOrCreateAs(ctx, "prod", "pods", "default", id)
		return err
	}

	for name, credential := range map[string]kubernetes.CallerCredential{
		"no caller credential": nil, "a declining one": decliningCredential{},
	} {
		err := acquire(t, credential)
		require.ErrorIs(t, err, ErrIdentityNotActed, name)
		assert.True(t, apierrors.IsServiceUnavailable(err), name)
	}
	require.NoError(t, acquire(t, testCallerCredential{}), "a client impersonating the identity is built")
}

// switchableCredential acts as testCallerCredential until it declines.
type switchableCredential struct{ declines atomic.Bool }

func (c *switchableCredential) ForCaller(ctx context.Context, cfg *rest.Config) string {
	if c.declines.Load() {
		return ""
	}
	return testCallerCredential{}.ForCaller(ctx, cfg)
}

func (c *switchableCredential) CallerKey(ctx context.Context) string {
	if c.declines.Load() {
		return ""
	}
	return testCallerCredential{}.CallerKey(ctx)
}

// recordingCredential acts as testCallerCredential and records whom it was
// asked to act as.
type recordingCredential struct {
	mu    sync.Mutex
	asked []string
}

func (c *recordingCredential) ForCaller(ctx context.Context, cfg *rest.Config) string {
	c.mu.Lock()
	c.asked = append(c.asked, identity.UserFromContext(ctx)+"|"+strings.Join(identity.GroupsFromContext(ctx), ","))
	c.mu.Unlock()
	return testCallerCredential{}.ForCaller(ctx, cfg)
}

func (c *recordingCredential) CallerKey(ctx context.Context) string {
	return testCallerCredential{}.CallerKey(ctx)
}

func (c *recordingCredential) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	asked := c.asked
	c.asked = nil
	return asked
}

// A routine credential swap and a refresh rebuild an identity entry's client
// as the entry's own identity — whoever triggers them, with whatever context —
// and the entry keeps running.
func TestIdentityEntry_SwapAndRefreshActAsTheEntrysIdentity(t *testing.T) {
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "prod")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	credential := &recordingCredential{}
	cm.SetCallerCredential(credential)
	cm.SetAppConfig(&config.Config{})
	pool := NewInformerPool(nil, cm, poolSeamLogger(t))
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	id := Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"dev"}}
	mi, err := pool.GetOrCreateAs(userCtx("alice@example.com", "dev", "mail-list"), "prod", "pods", "default", id)
	require.NoError(t, err)
	credential.take()
	want := sharedTestUser + "|dev"

	require.NoError(t, pool.SwapClusterCredential(context.Background(), "prod"))
	assert.Equal(t, []string{want}, credential.take(), "the swapped-in client acts as the entry's identity")
	_, running := pool.EntryState(mi)
	assert.True(t, running, "a swap keeps the entry running")

	require.NoError(t, pool.RefreshClusterCredential(userCtx("bob@example.com", "ops"), "prod", true))
	assert.Equal(t, []string{want}, credential.take(), "the refreshed client acts as the entry's identity, not the refresher")
	_, running = pool.EntryState(mi)
	assert.True(t, running, "a refresh of a held entry revives it")
}

// An entry built while the caller credential acted is never rebuilt, revived
// or given a new client once it stops acting: the credential swap of a
// routine renewal, a refresh and a revive are all refused, and the swap's
// fallback rebuild leaves the entry stopped instead of on Scout's credential.
func TestIdentityEntry_NotRebuiltOnceTheCredentialStopsActing(t *testing.T) {
	id := Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"dev"}}
	setup := func(t *testing.T) (*InformerPool, *switchableCredential, *ManagedInformer) {
		t.Helper()
		cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "prod")
		require.NoError(t, err)
		t.Cleanup(func() { _ = cm.Stop() })
		credential := &switchableCredential{}
		cm.SetCallerCredential(credential)
		cm.SetAppConfig(&config.Config{})
		pool := NewInformerPool(nil, cm, poolSeamLogger(t))
		t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
		mi, err := pool.GetOrCreateAs(context.Background(), "prod", "pods", "default", id)
		require.NoError(t, err)
		credential.declines.Store(true)
		return pool, credential, mi
	}

	t.Run("credential swap", func(t *testing.T) {
		pool, _, mi := setup(t)
		err := pool.SwapClusterCredential(context.Background(), "prod")
		require.ErrorIs(t, err, ErrIdentityNotActed)
		current, running := pool.EntryState(mi)
		assert.True(t, current, "the entry stays in the pool for a later revive")
		assert.False(t, running, "the entry is stopped, not left on the old client nor rebuilt as Scout")
	})
	t.Run("refresh", func(t *testing.T) {
		pool, _, mi := setup(t)
		require.ErrorIs(t, pool.RefreshClusterCredential(context.Background(), "prod", true), ErrIdentityNotActed)
		_, running := pool.EntryState(mi)
		assert.False(t, running)
	})
	t.Run("revive", func(t *testing.T) {
		pool, _, _ := setup(t)
		require.NoError(t, pool.SuspendCluster("prod"))
		pool.ResumeCluster("prod")
		_, err := pool.GetOrCreateAs(context.Background(), "prod", "pods", "default", id)
		require.ErrorIs(t, err, ErrIdentityNotActed)
		assert.True(t, apierrors.IsServiceUnavailable(err))
		assert.Equal(t, "cluster prod cannot be read as you right now; retry later", err.Error(),
			"the refusal as it is, without the entry's key")
	})
}
