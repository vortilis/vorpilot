// gvr_resolve.go resolves a request's resource type to its GVR and scope —
// the single resolution every data path uses (unary API, watches, informers,
// operations, topology).
//
// Tiers, per routed owner (direct and remote discovery never share a
// cache, even for the same key). No tier creates a cache it only reads
// (the former getOrCreate here grew a cache and notifier per requested
// ID): a direct cache is created only to keep a live answer for a context that
// exists, and the remote resolver keeps a failed lookup only through its short
// failure hold-back.
//
//	remote cluster: installed cache (an extension's, only where it fills one)
//	                → this replica's snapshot → static fallback → this
//	                replica's fill (remote_discovery_resolver.go)
//	direct cluster: discovery cache (the health validator's where it runs;
//	                elsewhere only what the last tier kept) →
//	                static fallback → one live snapshot
//
// Scope (IsNamespaced) walks the same tiers; the static tier answers the scope
// of the fallback types (resources.FallbackNamespaced), so the first watch of
// pods never waits for discovery.
//
// Both resource-type formats are understood in every tier: the plain name
// ("pods") and the extended "{group}.{resource}" key the UI sends for grouped
// types ("discovery.k8s.io.endpointslices"). The former live lookup compared
// only the plain name and never found an extended key.
//
// A caller the visibility gate refuses (access_gate.go) never reads
// the cache or snapshot tiers: it gets the static tier and otherwise the
// live-tier failure of an absent context (parseGVRRefused), because the live
// direct tier builds its client on a Background context the gate cannot see.
//
// ResolveKindContext walks the same tiers for a Kind within its group (apply
// resolves a manifest by apiVersion + kind); a miss is classified by
// that group (DiscoverySnapshot.CoversGroup), since it is known.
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

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes/resources"
	logpkg "vortilis.com/vorpilot/pkg/logger"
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
	if refusal := cm.CheckAccess(ctx, clusterID); refusal != nil {
		return parseGVRRefused(ctx, clusterID, resourceType, refusal)
	}
	if cm.IsRemoteCluster(clusterID) {
		return resolveRemoteType(ctx, cm, clusterID, resourceType, remoteGVRLookups)
	}
	if cache, ok := cm.LookupDiscoveryCache(clusterID); ok && !cache.IsEmpty() {
		if gvr, err := cache.ParseGVR(resourceType); err == nil {
			return gvr, nil
		}
	}
	if gvr, err := resources.ParseGVRFallback(resourceType); err == nil {
		return gvr, nil
	}
	snapshot, err := cm.liveDirectDiscovery(ctx, clusterID, resourceType)
	if err != nil {
		return schema.GroupVersionResource{}, err
	}
	gvr, ok := snapshot.LookupGVR(resourceType)
	if !ok {
		return schema.GroupVersionResource{}, missError(snapshot, clusterID, resourceType)
	}
	cm.keepDirectDiscovery(clusterID, snapshot)
	cm.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"ParseGVR: found %s via live Discovery (cluster: %s)", resourceType, clusterID)
	return gvr, nil
}

// ResolveKindContext resolves the plural resource name of kind in group for
// clusterID through the tiers of ParseGVRContext. Apply names a type
// by its manifest's apiVersion + kind; matching the Kind together with its
// group is what keeps a CRD that reuses a built-in Kind (Knative's Service) out
// of the built-in resource, and an irregular plural from being guessed. The
// version is not resolved here: the caller keeps the manifest's own.
func (cm *ClusterManager) ResolveKindContext(ctx context.Context, clusterID, group, kind string) (string, error) {
	key := kindKey(group, kind)
	if refusal := cm.CheckAccess(ctx, clusterID); refusal != nil {
		// Same rule as parseGVRRefused: the static tier only.
		if resource, ok := resources.FallbackResourceForKind(group, kind); ok {
			return resource, nil
		}
		cause := refusal
		if err := ctx.Err(); err != nil {
			cause = err
		}
		return "", fmt.Errorf("resolve kind %q for cluster %s: %w: %w",
			key, clusterID, ErrDiscoveryUnavailable, cause)
	}
	if cm.IsRemoteCluster(clusterID) {
		return resolveRemoteType(ctx, cm, clusterID, key, remoteKindLookups)
	}
	if cache, ok := cm.LookupDiscoveryCache(clusterID); ok && !cache.IsEmpty() {
		if resource, ok := cache.LookupKind(group, kind); ok {
			return resource, nil
		}
	}
	if resource, ok := resources.FallbackResourceForKind(group, kind); ok {
		return resource, nil
	}
	snapshot, err := cm.liveDirectDiscovery(ctx, clusterID, key)
	if err != nil {
		return "", err
	}
	resource, ok := snapshot.LookupKind(group, kind)
	if !ok {
		return "", kindMissError(snapshot, clusterID, key)
	}
	cm.keepDirectDiscovery(clusterID, snapshot)
	cm.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"ResolveKind: found %s via live Discovery (cluster: %s)", key, clusterID)
	return resource, nil
}

// kindKey is the "{group}/{Kind}" form a Kind lookup travels through the shared
// remote tiers in; neither part can contain a slash.
func kindKey(group, kind string) string {
	return group + "/" + kind
}

func splitKindKey(key string) (group, kind string) {
	slash := strings.LastIndex(key, "/")
	return key[:slash], key[slash+1:]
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

// IsNamespaced is IsNamespacedContext without a request context.
func (cm *ClusterManager) IsNamespaced(clusterID, resourceType string) (bool, error) {
	return cm.IsNamespacedContext(context.Background(), clusterID, resourceType)
}

// IsNamespacedContext reports whether resourceType is namespaced in clusterID.
// A remote cluster resolves like ParseGVRContext; a direct cluster answers
// from its discovery cache, then from the static scope, and never fetches.
func (cm *ClusterManager) IsNamespacedContext(ctx context.Context, clusterID, resourceType string) (bool, error) {
	// A refused caller skips both cache tiers and gets the static
	// answer an absent direct context gets: the caches would reveal the cluster.
	refused := cm.CheckAccess(ctx, clusterID) != nil
	if !refused && cm.IsRemoteCluster(clusterID) {
		return resolveRemoteType(ctx, cm, clusterID, resourceType, remoteScopeLookups)
	}
	if cache, ok := cm.LookupDiscoveryCache(clusterID); !refused && ok && !cache.IsEmpty() {
		if namespaced, err := cache.IsNamespaced(resourceType); err == nil {
			return namespaced, nil
		}
	}
	if namespaced, ok := resources.FallbackNamespaced(resourceType); ok {
		return namespaced, nil
	}
	return false, fmt.Errorf("%w: no discovery holds the scope of %q in cluster %s",
		ErrDiscoveryUnavailable, resourceType, clusterID)
}

// parseGVRRefused answers a caller the visibility gate refused the
// way an absent direct context is answered: the shared discovery cache and the
// remote snapshot are skipped (their content would reveal the cluster), the
// static tier still answers, and the live tier fails with the same wrapping
// liveDirectDiscovery puts around the missing-context error. A not-loaded
// policy takes the same route; its sentinel stays in the chain (Unavailable).
func parseGVRRefused(ctx context.Context, clusterID, resourceType string, refusal error) (schema.GroupVersionResource, error) {
	if gvr, err := resources.ParseGVRFallback(resourceType); err == nil {
		return gvr, nil
	}
	cause := refusal
	if err := ctx.Err(); err != nil {
		cause = err // liveDirectDiscovery checks the context before building a client
	}
	return schema.GroupVersionResource{}, fmt.Errorf("resolve resource type %q for cluster %s: %w: %w",
		resourceType, clusterID, ErrDiscoveryUnavailable, cause)
}

// remoteTypeLookups is what one answer (a GVR or a scope) reads in each remote tier.
type remoteTypeLookups[V any] struct {
	cache    func(*DiscoveryCache, string) (V, error)
	snapshot func(*DiscoverySnapshot, string) (V, bool)
	fallback func(string) (V, bool) // nil: no static tier
	// miss builds the error for a type a fresh answer lacks; nil: missError.
	miss func(*DiscoverySnapshot, string, string) error
}

var remoteGVRLookups = remoteTypeLookups[schema.GroupVersionResource]{
	cache:    (*DiscoveryCache).ParseGVR,
	snapshot: (*DiscoverySnapshot).LookupGVR,
	fallback: func(resourceType string) (schema.GroupVersionResource, bool) {
		gvr, err := resources.ParseGVRFallback(resourceType)
		return gvr, err == nil
	},
}

var remoteScopeLookups = remoteTypeLookups[bool]{
	cache:    (*DiscoveryCache).IsNamespaced,
	snapshot: (*DiscoverySnapshot).LookupNamespaced,
	fallback: resources.FallbackNamespaced,
}

// remoteKindLookups resolve a kindKey to its plural resource name.
var remoteKindLookups = remoteTypeLookups[string]{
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

// resolveRemoteType walks the remote tiers. The installed cache is read, never
// created: a stream late to a revocation must not resurrect it, and a
// replica where the extension does not fill it has none at all.
func resolveRemoteType[V any](ctx context.Context, cm *ClusterManager, clusterID, resourceType string,
	lookups remoteTypeLookups[V]) (V, error) {
	var zero V
	if cache, ok := cm.LookupRemoteDiscoveryCache(clusterID); ok && !cache.IsEmpty() {
		if value, err := lookups.cache(cache, resourceType); err == nil {
			return value, nil
		}
	}
	resolver := cm.remoteDiscovery()
	if snapshot := resolver.current(clusterID); snapshot != nil {
		if value, ok := lookups.snapshot(snapshot, resourceType); ok {
			return value, nil
		}
	}
	if lookups.fallback != nil {
		if value, ok := lookups.fallback(resourceType); ok {
			return value, nil
		}
	}
	snapshot, err := resolver.refresh(ctx, clusterID)
	if err != nil {
		return zero, fmt.Errorf("resolve resource type %q for cluster %s: %w", resourceType, clusterID, err)
	}
	if value, ok := lookups.snapshot(snapshot, resourceType); ok {
		return value, nil
	}
	if lookups.miss != nil {
		return zero, lookups.miss(snapshot, clusterID, resourceType)
	}
	return zero, missError(snapshot, clusterID, resourceType)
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

// keepDirectDiscovery installs a live answer that found its type into the
// direct cache, so the next request hits it (formerly a second walk in a
// goroutine). Not for a key of the remote provider's shape, which can switch
// between the direct and remote owners; not for a context gone since the walk
// began (its cache must not come back); and a partial answer never replaces a
// cache that has content, such as the health validator's full one.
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

// liveDirectDiscovery is the direct clusters' last tier: one discovery walk.
// ServerPreferredResources is context-less: ctx is checked before the walk;
// each of its requests is bounded by SCOUT_DISCOVERY_TIMEOUT. An empty answer
// is a failure, not "no such type".
func (cm *ClusterManager) liveDirectDiscovery(ctx context.Context, clusterID, resourceType string) (*DiscoverySnapshot, error) {
	unavailable := func(err error) error {
		return fmt.Errorf("resolve resource type %q for cluster %s: %w: %w",
			resourceType, clusterID, ErrDiscoveryUnavailable, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, unavailable(err)
	}
	cm.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"ParseGVR: cache miss for %s, attempting live Discovery lookup (cluster: %s)", resourceType, clusterID)
	client, err := cm.GetClientForContextBackground(clusterID, cm.managerConfig.DiscoveryTimeout)
	if err != nil {
		return nil, unavailable(err)
	}
	snapshot, err := FetchDiscoverySnapshot(clusterID, client.Discovery(), cm.logger)
	if err != nil {
		return nil, unavailable(err)
	}
	if snapshot.ResourceCount() == 0 {
		return nil, unavailable(errEmptyDiscovery)
	}
	return snapshot, nil
}

// remoteDiscovery returns this replica's remote discovery resolver, created on
// first use (ClusterManagers built as literals in tests get one too). After
// Stop it returns the stopped resolver, or nil if none was ever built; both
// answer "no snapshot" and fail fetches.
func (cm *ClusterManager) remoteDiscovery() *remoteDiscoveryResolver {
	cm.remoteDiscoveryMu.Lock()
	defer cm.remoteDiscoveryMu.Unlock()
	if cm.remoteDiscoveryResolver == nil && !cm.remoteDiscoveryStopped {
		var cfg config.ClusterManagerConfig
		if cm.managerConfig != nil {
			cfg = *cm.managerConfig
		} else {
			cfg = config.DefaultLifecycleConfig().ClusterManager
		}
		if timing := cm.remoteDiscoveryTiming; timing != nil {
			cfg.RemoteDiscoveryMissRefreshInterval = timing.MissRefreshInterval
			cfg.RemoteDiscoveryMaxAge = timing.MaxAge
			cfg.RemoteDiscoveryIdleTTL = timing.IdleTTL
		}
		cm.remoteDiscoveryResolver = newRemoteDiscoveryResolver(cm.fetchRemoteDiscovery, &cfg, cm.logger)
	}
	return cm.remoteDiscoveryResolver
}

// RemoteDiscoveryTiming is the timing of this replica's remote cluster discovery
// (config.ClusterManagerConfig RemoteDiscovery*): when a missing type refetches,
// when a hit refreshes in the background, when an unused snapshot is dropped.
type RemoteDiscoveryTiming struct {
	MissRefreshInterval time.Duration
	MaxAge              time.Duration
	IdleTTL             time.Duration
}

// ConfigureRemoteDiscovery replaces the manager config's remote discovery timing
// for this manager; the config itself is not touched. It must come before the
// resolver is built — the first remote cluster request or ClusterManager.Stop —
// so the process calls it while wiring, before it serves: later it is refused
// rather than silently ignored. Every value must be positive.
func (cm *ClusterManager) ConfigureRemoteDiscovery(timing RemoteDiscoveryTiming) error {
	if timing.MissRefreshInterval <= 0 || timing.MaxAge <= 0 || timing.IdleTTL <= 0 {
		return fmt.Errorf("remote discovery timing must be positive, got %+v", timing)
	}
	cm.remoteDiscoveryMu.Lock()
	defer cm.remoteDiscoveryMu.Unlock()
	if cm.remoteDiscoveryResolver != nil || cm.remoteDiscoveryStopped {
		return errors.New("remote discovery is already running: its timing is set before the cluster manager serves")
	}
	cm.remoteDiscoveryTiming = &timing
	return nil
}

// fetchRemoteDiscovery is the resolver's fetch: a one-shot private discovery
// client (NewDiscoveryClient), so a fill leaves no transport behind.
func (cm *ClusterManager) fetchRemoteDiscovery(ctx context.Context, clusterID string) (*DiscoverySnapshot, error) {
	client, err := cm.NewDiscoveryClient(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.Fetch(ctx)
}

// InvalidateRemoteDiscovery drops THIS REPLICA's discovery snapshot of a
// remote cluster (the resolver's): the next request fetches it again. An
// extension's credential lifecycle calls it on a non-routine invalidation
// (revocation, route change, expiry). The installed cache is not touched —
// that one goes with RemoveRemoteDiscoveryCache.
func (cm *ClusterManager) InvalidateRemoteDiscovery(clusterID string) {
	cm.remoteDiscoveryMu.Lock()
	resolver := cm.remoteDiscoveryResolver
	cm.remoteDiscoveryMu.Unlock()
	resolver.invalidate(clusterID)
}

// stopRemoteDiscovery stops the resolver for good (ClusterManager.Stop).
func (cm *ClusterManager) stopRemoteDiscovery() {
	cm.remoteDiscoveryMu.Lock()
	cm.remoteDiscoveryStopped = true
	resolver := cm.remoteDiscoveryResolver
	cm.remoteDiscoveryMu.Unlock()
	resolver.stop()
}
