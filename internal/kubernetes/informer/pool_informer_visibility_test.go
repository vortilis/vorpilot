// pool_informer_visibility_test.go covers the visibility gate at the top
// of InformerPool.GetOrCreate: a live cache hit never builds a rest.Config, so
// the gate must run before it — a caller the policy hides the cluster from
// must not share an informer someone else opened. The refusal carries the
// same wrapping as an absent context's natural chain; a background caller
// (no identity) and an admin pass; a policy not loaded keeps its sentinel.
package informer

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
)

const poolGateAdminGroup = "scout-admins"

// poolGate follows the production AccessGate contract: no identity or the
// admin group → visible, otherwise the current outcome.
type poolGate struct {
	outcome atomic.Uint32
}

func (g *poolGate) set(outcome clusteraccess.Outcome) { g.outcome.Store(uint32(outcome)) }

func (g *poolGate) Check(ctx context.Context, _ clusteraccess.Key) clusteraccess.Outcome {
	if identity.UserFromContext(ctx) == "" {
		return clusteraccess.OutcomeVisible
	}
	for _, group := range identity.GroupsFromContext(ctx) {
		if group == poolGateAdminGroup {
			return clusteraccess.OutcomeVisible
		}
	}
	return clusteraccess.Outcome(g.outcome.Load())
}

func newGatedPool(t *testing.T, clusterName string) (*InformerPool, *poolGate) {
	t.Helper()
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, clusterName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	gate := &poolGate{}
	gate.set(clusteraccess.OutcomeVisible)
	cm.SetAccessGate(gate)

	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{{Version: "v1", Resource: "pods"}: "PodList"},
	)
	pool := NewInformerPool(nil, cm, poolSeamLogger(t))
	pool.SetDynamicClientForTesting(clusterName, client)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	return pool, gate
}

func gateUserCtx() context.Context {
	return identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"dev"})
}

func TestGetOrCreate_CacheHitDoesNotBypassVisibility(t *testing.T) {
	pool, gate := newGatedPool(t, "prod")

	mi, err := pool.GetOrCreate(gateUserCtx(), "prod", "pods", "default")
	require.NoError(t, err, "visible caller creates the informer")
	require.Equal(t, int32(1), atomic.LoadInt32(&mi.refCount))

	gate.set(clusteraccess.OutcomeInvisible)
	_, err = pool.GetOrCreate(gateUserCtx(), "prod", "pods", "default")
	require.Error(t, err, "the live entry under the same key is not handed to a hidden caller")
	assert.ErrorIs(t, err, kubernetes.ErrClusterContextNotFound)
	assert.Equal(t,
		`failed to get rest config for cluster prod: context "prod" not found: cluster context not found`,
		err.Error(), "same chain as an absent context")
	assert.Equal(t, int32(1), atomic.LoadInt32(&mi.refCount), "a refusal takes no reference")

	gate.set(clusteraccess.OutcomeNotLoaded)
	_, err = pool.GetOrCreate(gateUserCtx(), "prod", "pods", "default")
	assert.ErrorIs(t, err, clusteraccess.ErrVisibilityNotLoaded)
	assert.NotErrorIs(t, err, kubernetes.ErrClusterContextNotFound)

	gate.set(clusteraccess.OutcomeInvisible)
	admin := identity.ContextWithIdentity(context.Background(), "root@example.com", []string{poolGateAdminGroup})
	for name, ctx := range map[string]context.Context{"admin": admin, "background": context.Background()} {
		got, err := pool.GetOrCreate(ctx, "prod", "pods", "default")
		require.NoError(t, err, name)
		assert.Same(t, mi, got, name)
	}
}

// The build of a caller-chosen identity is not gated: the gate
// must judge the caller at GetOrCreateAs, on a create and on a cache hit.
func TestGetOrCreateAs_GatesTheCallerNotTheIdentity(t *testing.T) {
	pool, gate := newGatedPool(t, "prod")
	id := Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"dev"}}

	mi, err := pool.GetOrCreateAs(gateUserCtx(), "prod", "pods", "default", id)
	require.NoError(t, err, "a visible caller creates the informer although its identity names no visibility group")

	gate.set(clusteraccess.OutcomeInvisible)
	_, err = pool.GetOrCreateAs(gateUserCtx(), "prod", "pods", "default", id)
	require.ErrorIs(t, err, kubernetes.ErrClusterContextNotFound, "the live entry is not handed to a hidden caller")
	assert.Equal(t, int32(1), atomic.LoadInt32(&mi.refCount), "a refusal takes no reference")
	_, err = pool.GetOrCreateAs(gateUserCtx(), "prod", "pods", "team-a", id)
	require.ErrorIs(t, err, kubernetes.ErrClusterContextNotFound, "nor is a new one built for it")
}

func TestGetOrCreate_HiddenClusterCreatesNothing(t *testing.T) {
	pool, gate := newGatedPool(t, "prod")
	gate.set(clusteraccess.OutcomeInvisible)

	_, err := pool.GetOrCreate(gateUserCtx(), "prod", "pods", "")
	require.ErrorIs(t, err, kubernetes.ErrClusterContextNotFound)
	count := 0
	pool.informers.Range(func(_, _ any) bool { count++; return true })
	assert.Zero(t, count, "a refused caller never builds an informer")

	// An enricher path (Background ctx) is unaffected by the policy.
	_, err = pool.GetOrCreate(context.Background(), "prod", "pods", "")
	require.NoError(t, err)
}
