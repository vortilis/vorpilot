// informer_identity.go — the identity a subscription's informers read as.
// With an access registry for callers it comes from the registry, which asks
// its extension's grants (access.GrantSource): the caller's groups the grants
// of the request's scope name, or the caller with them, or every group the
// caller carries. The subscription keeps the caller's verified identity, so
// the identity can be recomputed when the grants change, and holds the
// cluster's grants while it is open.
//
// Without such a registry nothing changes: Scout's own identity when no
// extension acts as the caller, and otherwise the caller with every group —
// never an identity taken from whoever created a shared informer.
package subscription

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
)

// identityWaitFallback bounds the wait for grants not read yet when the
// registry carries no SingleTimeout (tests).
const identityWaitFallback = 5 * time.Second

// subscriptionIdentity is the caller behind a subscription and the hold on
// its cluster's grants.
type subscriptionIdentity struct {
	clusterID string
	user      string
	groups    []string
	release   func()
	once      sync.Once

	mu sync.Mutex
	// current: the identity the single source was acquired with; generation:
	// the bindings it was computed from (rekey.go compares them).
	current    informer.Identity
	generation access.SubjectsGeneration
}

// newSubscriptionIdentity captures the caller of ctx and, with a registry for
// callers, holds clusterID's grants (released by releaseHold).
func (sm *SubscriptionManager) newSubscriptionIdentity(ctx context.Context, clusterID string) *subscriptionIdentity {
	identity := &subscriptionIdentity{
		clusterID: clusterID,
		user:      identity.UserFromContext(ctx),
		groups:    append([]string(nil), identity.GroupsFromContext(ctx)...),
		release:   func() {},
	}
	// Only for a cluster the caller may see: holding the grants may start
	// reading them.
	if sm.callerRegistry() != nil && sm.informerPool.CallerKeyFor(ctx) != "" {
		if cm := sm.informerPool.GetClusterManager(); cm != nil && cm.CheckAccess(ctx, clusterID) == nil {
			identity.release = sm.accessRegistry.HoldSubjects(clusterID)
		}
	}
	return identity
}

// releaseHold gives the grants back; idempotent, nil-safe.
func (si *subscriptionIdentity) releaseHold() {
	if si == nil {
		return
	}
	si.once.Do(si.release)
}

// callerContext rebuilds the caller's identity on ctx; nil-safe (no caller).
func (si *subscriptionIdentity) callerContext(ctx context.Context) context.Context {
	ctx = identity.ContextWithoutIdentity(ctx)
	if si == nil || si.user == "" {
		return ctx
	}
	return identity.ContextWithIdentity(ctx, si.user, append([]string(nil), si.groups...))
}

// callerRegistry is the access registry for callers, nil otherwise.
func (sm *SubscriptionManager) callerRegistry() *access.Registry {
	if !sm.accessRegistry.ForCallers() {
		return nil
	}
	return sm.accessRegistry
}

// resolveIdentity is the identity the caller reads a list of the
// subscription's cluster as — of namespace, or across the cluster when
// namespace is "". A retryable ServiceUnavailable when the bindings cannot be
// read now. Scout's own identity when no extension acts as the caller; the
// caller with every group it carries when one does but gives no grants (no
// registry for callers) — the neutral default, never a shared identity.
func (sm *SubscriptionManager) resolveIdentity(
	ctx context.Context,
	si *subscriptionIdentity,
	namespace string,
) (informer.Identity, access.IdentityDecision, error) {
	caller := si.callerContext(ctx)
	if sm.informerPool.CallerKeyFor(caller) == "" {
		return informer.Identity{}, access.IdentityDecision{}, nil
	}
	registry := sm.callerRegistry()
	if registry == nil {
		return informer.Identity{Kind: informer.IdentityFull, User: si.user, Groups: append([]string(nil), si.groups...)},
			access.IdentityDecision{}, nil
	}
	wait := registry.Config().SingleTimeout
	if wait <= 0 {
		wait = identityWaitFallback
	}
	waitCtx, cancel := context.WithTimeout(caller, wait)
	defer cancel()
	id, decision, err := registry.InformerIdentity(waitCtx, si.clusterID, namespace)
	if errors.Is(err, access.ErrSubjectsUnavailable) {
		perf.InformerIdentityFallbacks.WithLabelValues("index_cold").Inc()
		return informer.Identity{}, decision, apierrors.NewServiceUnavailable(fmt.Sprintf(
			"the RBAC bindings of cluster %s could not be read now; retry", si.clusterID))
	}
	return id, decision, err
}

// countIdentity counts a fallback to every group the caller carries.
func countIdentity(decision access.IdentityDecision) {
	if decision.Fallback != "" {
		perf.InformerIdentityFallbacks.WithLabelValues(decision.Fallback).Inc()
	}
}

// currentIdentity returns what setCurrent recorded.
func (si *subscriptionIdentity) currentIdentity() (informer.Identity, access.SubjectsGeneration) {
	si.mu.Lock()
	defer si.mu.Unlock()
	return si.current, si.generation
}

// setCurrent records the identity the single source was acquired with.
func (si *subscriptionIdentity) setCurrent(id informer.Identity, generation access.SubjectsGeneration) {
	si.mu.Lock()
	defer si.mu.Unlock()
	si.current, si.generation = id, generation
}
