// gvr_resolve.go resolves a request's resource type to its GVR and scope —
// the single resolution every data path uses (unary API, watches, informers,
// operations, topology).
//
// Tiers, per routed owner (direct and remote discovery never share a cache or
// a resolver, even for the same key). A cache is created only to keep an
// answer that found its type for a context that exists (a cache per requested
// ID would grow with every typo); a failed lookup is kept only through the
// resolver's short failure hold-back.
//
//	remote cluster: installed cache (an extension's, only where it fills one)
//	                → this replica's snapshot → static fallback → this
//	                replica's fill
//	direct cluster, the validator runs here (Desktop, Server CE, the leader):
//	                discovery cache of any age → static fallback → one fetch
//	                per missing type, kept in the cache; a scope lookup never
//	                fetches — the tiers these deployments have always had
//	direct cluster, elsewhere (a follower, a former leader, the port-forward
//	                replica): discovery cache, only while the validator kept it
//	                fresh (directCacheTrusted) → this replica's snapshot →
//	                static fallback → this replica's fill → the discovery cache
//	                of any age when the fill failed or was partial without the
//	                type
//
// The snapshots and fills are replica_discovery_resolver.go, one instance per
// owner (replica_discovery.go). A direct cluster is checked by the cache of the
// replica that validates it (the leader of a multi-replica deployment) and is
// served by every replica: a replica without the validator resolves through
// its own snapshot instead of a stale or missing cache, a new CRD appears
// within the miss interval, and a type nobody serves costs one fetch per
// interval, not one per request.
//
// A direct key that names no kubeconfig context fails before the fill with
// the missing-context error (absentClusterError), never a fill — exactly the
// answer a hidden cluster gets. A remote key is known to name nothing only
// once its fill asks the provider: a fill that fails with ErrClusterContextNotFound
// gets the same answer.
//
// Both resource-type formats are understood in every tier: the plain name
// ("pods") and the extended "{group}.{resource}" key the UI sends for grouped
// types ("discovery.k8s.io.endpointslices").
//
// A caller the visibility gate refuses (access_gate.go) never reads the cache
// or snapshot tiers and never starts a fill: it gets the static tier and
// otherwise the answer of an absent context (absentClusterError), so neither the
// content nor the text of an error reveals that the cluster exists.
//
// ResolveKindContext walks the same tiers for a Kind within its group (apply
// resolves a manifest by apiVersion + kind); a miss is classified by that group
// (DiscoverySnapshot.CoversGroup), since it is known.
//
// Errors carry a sentinel the gRPC layer classifies (internal/k8sstatus):
// ErrResourceTypeNotFound when discovery answered, covering the type, without
// it; ErrDiscoveryUnavailable when it did not answer, or answered partially
// without the type (DiscoverySnapshot.Covers).
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/kubernetes/resources"
)

var (
	// ErrResourceTypeNotFound: the cluster's discovery answered and does not
	// serve the requested resource type. The text keeps "not found": metric
	// labels and topology error codes still classify by it.
	ErrResourceTypeNotFound = errors.New("resource type not found in cluster discovery")
	// ErrDiscoveryUnavailable: the cluster's discovery could not be read, so
	// whether it serves the type is unknown. The cause stays in the chain.
	ErrDiscoveryUnavailable = errors.New("cluster discovery is unavailable")
)

// ParseGVR is ParseGVRContext without a request context: a wait for discovery
// is bounded only by the discovery fetch itself (a pass of several requests,
// each bounded by SCOUT_DISCOVERY_TIMEOUT).
func (cm *ClusterManager) ParseGVR(clusterID, resourceType string) (schema.GroupVersionResource, error) {
	return cm.ParseGVRContext(context.Background(), clusterID, resourceType)
}

// ParseGVRContext resolves resourceType ("pods", "apps.deployments",
// "discovery.k8s.io.endpointslices", a CRD plural) for clusterID through the
// tiers above. ctx bounds only this caller's wait for a discovery fetch; a
// shared fetch keeps running for its other waiters.
func (cm *ClusterManager) ParseGVRContext(ctx context.Context, clusterID, resourceType string) (schema.GroupVersionResource, error) {
	return resolveType(ctx, cm, clusterID, resourceType, gvrLookups)
}

// ServesType says whether clusterID serves resourceType, for a type few
// clusters have and a caller that does without it (Gateway API, a CNI's own
// policies). It answers from the discovery at hand: ParseGVRContext would fetch
// the whole discovery on every miss where the validator runs. Only a cluster
// without any is asked, once. False also when the caller may not see the
// cluster or its discovery cannot be read.
func (cm *ClusterManager) ServesType(ctx context.Context, clusterID, resourceType string) bool {
	if cm.CheckAccess(ctx, clusterID) != nil {
		return false
	}
	owner := cm.discoveryOwnerOf(clusterID)
	cache := owner.trusted
	if cache == nil && owner.walkPerMiss && !owner.absent {
		cache, _ = cm.EnsureDiscoveryCache(ctx, clusterID)
	}
	if cache != nil {
		_, err := cache.ParseGVR(resourceType)
		return err == nil
	}
	if owner.absent || owner.walkPerMiss {
		return false
	}
	_, err := cm.ParseGVRContext(ctx, clusterID, resourceType)
	return err == nil
}

// ResolveKindContext resolves the plural resource name of kind in group for
// clusterID through the tiers of ParseGVRContext. Apply names a type
// by its manifest's apiVersion + kind; matching the Kind together with its
// group is what keeps a CRD that reuses a built-in Kind (Knative's Service) out
// of the built-in resource, and an irregular plural from being guessed. The
// version is not resolved here: the caller keeps the manifest's own.
func (cm *ClusterManager) ResolveKindContext(ctx context.Context, clusterID, group, kind string) (string, error) {
	return resolveType(ctx, cm, clusterID, kindKey(group, kind), kindLookups)
}

// IsNamespaced is IsNamespacedContext without a request context.
func (cm *ClusterManager) IsNamespaced(clusterID, resourceType string) (bool, error) {
	return cm.IsNamespacedContext(context.Background(), clusterID, resourceType)
}

// IsNamespacedContext reports whether resourceType is namespaced in clusterID,
// through the tiers of ParseGVRContext; the static tier answers the scope of
// the fallback types (resources.FallbackNamespaced), so the first watch of pods
// never waits for discovery. Where the validator runs, a direct cluster's
// scope miss is not fetched (scopeUnknownError), as it never was there: a
// watch asks for the scope before it resolves the type, so a fetch here would
// add a walk to every watch of a type the cluster does not serve.
func (cm *ClusterManager) IsNamespacedContext(ctx context.Context, clusterID, resourceType string) (bool, error) {
	return resolveType(ctx, cm, clusterID, resourceType, scopeLookups)
}

// kindKey is the "{group}/{Kind}" form a Kind lookup travels through the shared
// tiers in; neither part can contain a slash.
func kindKey(group, kind string) string {
	return group + "/" + kind
}

func splitKindKey(key string) (group, kind string) {
	slash := strings.LastIndex(key, "/")
	return key[:slash], key[slash+1:]
}

// typeLookups is what one answer (a GVR, a scope, a Kind's plural) reads in
// each tier.
type typeLookups[V any] struct {
	cache    func(*DiscoveryCache, string) (V, error)
	snapshot func(*DiscoverySnapshot, string) (V, bool)
	fallback func(string) (V, bool)
	// miss builds the error for a type a fresh answer lacks.
	miss func(*DiscoverySnapshot, string, string) error
	// unfetched, when set, is the answer to a miss where the validator runs
	// (walkPerMiss) instead of a fetch: the lookup never fetched there.
	unfetched func(clusterID, key string) error
}

var gvrLookups = typeLookups[schema.GroupVersionResource]{
	cache:    (*DiscoveryCache).ParseGVR,
	snapshot: (*DiscoverySnapshot).LookupGVR,
	fallback: func(resourceType string) (schema.GroupVersionResource, bool) {
		gvr, err := resources.ParseGVRFallback(resourceType)
		return gvr, err == nil
	},
	miss: missError,
}

var scopeLookups = typeLookups[bool]{
	cache:     (*DiscoveryCache).IsNamespaced,
	snapshot:  (*DiscoverySnapshot).LookupNamespaced,
	fallback:  resources.FallbackNamespaced,
	miss:      missError,
	unfetched: scopeUnknownError,
}

// scopeUnknownError is a direct cluster's scope miss where the validator runs:
// neither its cache nor the static tier knows the type.
func scopeUnknownError(clusterID, resourceType string) error {
	return fmt.Errorf("%w: no discovery holds the scope of %q in cluster %s",
		ErrDiscoveryUnavailable, resourceType, clusterID)
}

// kindLookups resolve a kindKey to its plural resource name.
var kindLookups = typeLookups[string]{
	cache: func(cache *DiscoveryCache, key string) (string, error) {
		group, kind := splitKindKey(key)
		if resource, ok := cache.LookupKind(group, kind); ok {
			return resource, nil
		}
		return "", fmt.Errorf("kind %q not in discovery cache", key)
	},
	snapshot: func(snapshot *DiscoverySnapshot, key string) (string, bool) {
		return snapshot.LookupKind(splitKindKey(key))
	},
	fallback: func(key string) (string, bool) {
		return resources.FallbackResourceForKind(splitKindKey(key))
	},
	miss: kindMissError,
}

// discoveryOwner is what the tiers of one lookup read: the routed owner's
// cache, resolver and whether the key names a cluster at all.
type discoveryOwner struct {
	trusted  *DiscoveryCache // first tier; nil when there is none to trust
	fallback *DiscoveryCache // answers after a failed or partial fill; nil when none
	resolver *replicaDiscoveryResolver
	absent   bool // the key names no cluster of this owner: no fill
	// walkPerMiss: the tiers of a replica with the health validator — its
	// caches of any age, then one fetch per missing type (no snapshot tier, no
	// intervals, nothing kept by the resolver), the answer kept in the cache.
	walkPerMiss bool
}

// discoveryOwnerOf routes clusterID to its owner. A remote cluster's installed
// cache is trusted at any age: an extension keeps it current, and where it
// does not fill one there is none.
//
// A direct cluster on a replica where the health validator runs (Desktop,
// Server CE, the leader) keeps the tiers it has always had there — any
// non-empty cache answers first, a missing type is fetched on every miss
// (a missing scope is not), and only a found answer reaches the cache — so
// nothing changes where the caches are the validator's and the UI's
// (Desktop's exec clusters the validator checks only for reachability
// included). Elsewhere (a follower, a former leader, the port-forward replica)
// a cache is trusted only while the validator kept it fresh; otherwise it
// answers only after this replica's fill failed or came back partial (the last
// snapshot beats none, as in EnsureDiscoveryCache).
func (cm *ClusterManager) discoveryOwnerOf(clusterID string) discoveryOwner {
	if cm.IsRemoteCluster(clusterID) {
		owner := discoveryOwner{resolver: cm.remoteDiscovery()}
		if cache, ok := cm.LookupRemoteDiscoveryCache(clusterID); ok && !cache.IsEmpty() {
			owner.trusted = cache
		}
		return owner
	}
	owner := discoveryOwner{resolver: cm.directDiscovery(), absent: !cm.clusterExists(clusterID)}
	cache, ok := cm.LookupDiscoveryCache(clusterID)
	if cm.validatorRunning.Load() {
		owner.walkPerMiss = true
		if ok && !cache.IsEmpty() {
			owner.trusted = cache
		}
		return owner
	}
	if ok && !cache.IsEmpty() {
		if cm.directCacheTrusted(cache) {
			owner.trusted = cache
		} else {
			owner.fallback = cache
		}
	}
	return owner
}

// directCacheTrusted reports whether a direct cache is fresh enough to answer
// before this replica's snapshot: the health validator filled it within
// max(2 × interval, interval + hard timeout + discovery timeout) — one missed
// refill, or a pass that ran to its hard timeout, does not drop it. A cache it
// never filled (GetAPIGroups, the resolver's offer) is not trusted: its age is
// nobody's promise. A manager without a validation interval (no config, a test
// literal) trusts every cache, as before the resolver existed.
func (cm *ClusterManager) directCacheTrusted(cache *DiscoveryCache) bool {
	cfg := cm.managerConfig
	if cfg == nil || cfg.ValidationInterval <= 0 {
		return true
	}
	validated := cache.ValidatedAt()
	if validated.IsZero() {
		return false
	}
	window := max(2*cfg.ValidationInterval,
		cfg.ValidationInterval+cfg.ValidationHardTimeout+cfg.DiscoveryTimeout)
	return time.Since(validated) < window
}

// resolveType walks the tiers of the routed owner (see the file comment). A
// refused caller gets the static tier and the answer of an absent context.
func resolveType[V any](ctx context.Context, cm *ClusterManager, clusterID, key string, lookups typeLookups[V]) (V, error) {
	var zero V
	if refusal := cm.CheckAccess(ctx, clusterID); refusal != nil {
		if value, ok := lookups.fallback(key); ok {
			return value, nil
		}
		return zero, absentClusterError(ctx, clusterID, key, refusal)
	}
	owner := cm.discoveryOwnerOf(clusterID)
	if value, ok := answerWithoutFetch(owner, clusterID, key, lookups); ok {
		return value, nil
	}
	if owner.absent {
		return zero, absentClusterError(ctx, clusterID, key, NewClusterNotFoundError(clusterID))
	}
	if owner.walkPerMiss && lookups.unfetched != nil {
		return zero, lookups.unfetched(clusterID, key)
	}
	return resolveByFill(ctx, cm, owner, clusterID, key, lookups)
}

// answerWithoutFetch is the tiers before a fill: the trusted cache, this
// replica's snapshot (not where the validator runs: there a miss fetches), the
// static fallback.
func answerWithoutFetch[V any](owner discoveryOwner, clusterID, key string, lookups typeLookups[V]) (V, bool) {
	if owner.trusted != nil {
		if value, err := lookups.cache(owner.trusted, key); err == nil {
			return value, true
		}
	}
	if !owner.walkPerMiss {
		if snapshot := owner.resolver.current(clusterID); snapshot != nil {
			if value, ok := lookups.snapshot(snapshot, key); ok {
				return value, true
			}
		}
	}
	return lookups.fallback(key)
}

// resolveByFill is the last tier: this replica's fill (fillForMiss), then the
// last cache for a type the fill could not settle.
func resolveByFill[V any](ctx context.Context, cm *ClusterManager, owner discoveryOwner, clusterID, key string, lookups typeLookups[V]) (V, error) {
	var zero V
	snapshot, err := fillForMiss(ctx, owner, clusterID, key, lookups)
	if err != nil {
		if errors.Is(err, ErrClusterContextNotFound) {
			// The fill found no such cluster (a remote provider without it, a
			// context removed meanwhile): the absent answer, not the fill's
			// wrapping — otherwise the text would tell it from a hidden one.
			return zero, absentClusterError(ctx, clusterID, key, NewClusterNotFoundError(clusterID))
		}
		if value, ok := fromFallbackCache(owner, key, lookups); ok {
			return value, nil
		}
		return zero, fmt.Errorf("resolve resource type %q for cluster %s: %w", key, clusterID, err)
	}
	if value, ok := lookups.snapshot(snapshot, key); ok {
		if owner.walkPerMiss {
			cm.keepDirectDiscovery(clusterID, snapshot)
		}
		return value, nil
	}
	missErr := lookups.miss(snapshot, clusterID, key)
	if errors.Is(missErr, ErrDiscoveryUnavailable) {
		// A partial answer that may lack the type only because its group
		// failed (a stale APIService): the last cache may still know it.
		if value, ok := fromFallbackCache(owner, key, lookups); ok {
			return value, nil
		}
	}
	return zero, missErr
}

// fillForMiss is the owner's fill for a missing type: refresh with its
// intervals, or — where the validator runs — fetchNow. A fetchNow that joined
// a fill begun before this request may predate the type (a CRD created a
// moment ago): an answer from it without the type is fetched once more, which
// is what the walk of its own every request made there used to give. The
// second fill began after the first ended, so after this request.
func fillForMiss[V any](ctx context.Context, owner discoveryOwner, clusterID, key string, lookups typeLookups[V]) (*DiscoverySnapshot, error) {
	if !owner.walkPerMiss {
		return owner.resolver.refresh(ctx, clusterID)
	}
	snapshot, joined, err := owner.resolver.fetchNow(ctx, clusterID)
	if err != nil || !joined {
		return snapshot, err
	}
	if _, ok := lookups.snapshot(snapshot, key); ok {
		return snapshot, nil
	}
	snapshot, _, err = owner.resolver.fetchNow(ctx, clusterID)
	return snapshot, err
}

// fromFallbackCache answers from the cache kept for a fill that could not
// settle the type; false without one or without the type.
func fromFallbackCache[V any](owner discoveryOwner, key string, lookups typeLookups[V]) (V, bool) {
	var zero V
	if owner.fallback == nil {
		return zero, false
	}
	value, err := lookups.cache(owner.fallback, key)
	return value, err == nil
}

// keepDirectDiscovery installs a fetched answer that found its type into the
// direct cache, so the next request on a replica with the validator hits it —
// what such a replica has always done. Not for a key of the remote provider's
// shape, which can switch between the direct and remote owners; not for a
// context gone since the fetch began (its cache must not come back); and a
// partial answer never replaces a cache that has content, such as the
// validator's full one.
func (cm *ClusterManager) keepDirectDiscovery(clusterID string, snapshot *DiscoverySnapshot) {
	if cm.IsRemoteClusterKey(clusterID) || !cm.clusterExists(clusterID) {
		return
	}
	if snapshot.Partial() {
		if cache, ok := cm.LookupDiscoveryCache(clusterID); ok && !cache.IsEmpty() {
			return
		}
	}
	cm.GetOrCreateDiscoveryCache(clusterID).ApplySnapshot(snapshot)
}

// absentClusterError is the one answer for a key that names no cluster and for
// a cluster the visibility gate hides from the caller — the same text, so the
// error does not reveal which. cause is the missing-context error or the
// refusal (the same text, access_gate.go), a not-loaded policy keeps its own
// sentinel (Unavailable); a done ctx replaces either, as it would end a fill.
func absentClusterError(ctx context.Context, clusterID, key string, cause error) error {
	if err := ctx.Err(); err != nil {
		cause = err
	}
	return fmt.Errorf("resolve resource type %q for cluster %s: %w: %w",
		key, clusterID, ErrDiscoveryUnavailable, cause)
}

// missError is the error for a type a fresh answer does not hold: NotFound
// when the answer covers the type, discovery unavailable when it was partial
// and the type may live in a group that failed.
func missError(snapshot *DiscoverySnapshot, clusterID, resourceType string) error {
	if snapshot.Covers(resourceType) {
		return fmt.Errorf("%w: %q in cluster %s", ErrResourceTypeNotFound, resourceType, clusterID)
	}
	return fmt.Errorf("%w: discovery of cluster %s was partial and may lack %q",
		ErrDiscoveryUnavailable, clusterID, resourceType)
}

// kindMissError is missError for a Kind lookup: the group is known, so coverage
// is judged by it rather than by the last dot of a resource key.
func kindMissError(snapshot *DiscoverySnapshot, clusterID, key string) error {
	group, _ := splitKindKey(key)
	if snapshot.CoversGroup(group) {
		return fmt.Errorf("%w: kind %q in cluster %s", ErrResourceTypeNotFound, key, clusterID)
	}
	return fmt.Errorf("%w: discovery of cluster %s was partial and may lack kind %q",
		ErrDiscoveryUnavailable, clusterID, key)
}
