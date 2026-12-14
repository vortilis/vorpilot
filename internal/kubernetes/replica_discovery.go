// replica_discovery.go is the ClusterManager's side of the two replica
// discovery resolvers (replica_discovery_resolver.go) the type resolution
// reads (gvr_resolve.go): building them, their fetches, invalidating and
// stopping them.
//
//   - remote: remote clusters an extension serves through the remote
//     provider. Timing from the manager config's RemoteDiscovery* values or
//     ConfigureRemoteDiscovery (an extension's settings);
//   - direct: kubeconfig contexts. Timing follows the health validator: a
//     snapshot in use is refreshed every ValidationInterval (what the validator
//     does for the caches it fills), a missing type refetches after
//     directDiscoveryMissRefresh, an unused snapshot goes after three
//     intervals. The remote timing never applies to it. Where the validator
//     runs, the type resolution uses it only to fetch a missing type, without
//     these intervals and keeping nothing (fetchNow, gvr_resolve.go).
//
// Both are built on first use (ClusterManagers built as literals in tests get
// them too) and stopped for good by Stop; after Stop the accessors return the
// stopped resolver, or nil if none was ever built — both answer "no snapshot"
// and fail fetches.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"vortilis.com/vorpilot/internal/config"
)

// directDiscoveryMissRefresh: a type missing from a direct cluster's snapshot
// at least this old refetches it — a new CRD appears within it.
const directDiscoveryMissRefresh = 30 * time.Second

// replicaDiscoveryConfig is the manager config the resolvers are built from,
// the defaults for a manager built without one.
func (cm *ClusterManager) replicaDiscoveryConfig() config.ClusterManagerConfig {
	if cm.managerConfig != nil {
		return *cm.managerConfig
	}
	return config.DefaultLifecycleConfig().ClusterManager
}

// remoteDiscovery returns this replica's remote discovery resolver, created on
// first use.
func (cm *ClusterManager) remoteDiscovery() *replicaDiscoveryResolver {
	cm.replicaDiscoveryMu.Lock()
	defer cm.replicaDiscoveryMu.Unlock()
	if cm.remoteDiscoveryResolver == nil && !cm.replicaDiscoveryStopped {
		cfg := cm.replicaDiscoveryConfig()
		timing := replicaDiscoveryTiming{
			missRefresh: cfg.RemoteDiscoveryMissRefreshInterval,
			maxAge:      cfg.RemoteDiscoveryMaxAge,
			idleTTL:     cfg.RemoteDiscoveryIdleTTL,
			retryHold:   cfg.DiscoveryTimeout,
		}
		if configured := cm.remoteDiscoveryTiming; configured != nil {
			timing.missRefresh = configured.MissRefreshInterval
			timing.maxAge = configured.MaxAge
			timing.idleTTL = configured.IdleTTL
		}
		cm.remoteDiscoveryResolver = newReplicaDiscoveryResolver(remoteDiscoveryKind, cm.fetchDiscoveryOnce, timing, cm.logger)
	}
	return cm.remoteDiscoveryResolver
}

// directDiscovery returns this replica's direct discovery resolver, created on
// first use.
func (cm *ClusterManager) directDiscovery() *replicaDiscoveryResolver {
	cm.replicaDiscoveryMu.Lock()
	defer cm.replicaDiscoveryMu.Unlock()
	if cm.directDiscoveryResolver == nil && !cm.replicaDiscoveryStopped {
		cfg := cm.replicaDiscoveryConfig()
		resolver := newReplicaDiscoveryResolver(directDiscoveryKind, cm.fetchDirectDiscovery, replicaDiscoveryTiming{
			missRefresh: directDiscoveryMissRefresh,
			maxAge:      cfg.ValidationInterval,
			idleTTL:     3 * cfg.ValidationInterval,
			retryHold:   cfg.DiscoveryTimeout,
		}, cm.logger)
		resolver.installed = cm.offerDirectDiscovery
		cm.directDiscoveryResolver = resolver
	}
	return cm.directDiscoveryResolver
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
// for this manager; the config itself is not touched, and the direct resolver
// never reads it. It must come before the remote resolver is built — the first
// remote cluster request or ClusterManager.Stop — so the process calls it while
// wiring, before it serves: later it is refused rather than silently ignored.
// Every value must be positive.
func (cm *ClusterManager) ConfigureRemoteDiscovery(timing RemoteDiscoveryTiming) error {
	if timing.MissRefreshInterval <= 0 || timing.MaxAge <= 0 || timing.IdleTTL <= 0 {
		return fmt.Errorf("remote discovery timing must be positive, got %+v", timing)
	}
	cm.replicaDiscoveryMu.Lock()
	defer cm.replicaDiscoveryMu.Unlock()
	if cm.remoteDiscoveryResolver != nil || cm.replicaDiscoveryStopped {
		return errors.New("remote discovery is already running: its timing is set before the cluster manager serves")
	}
	cm.remoteDiscoveryTiming = &timing
	return nil
}

// fetchDiscoveryOnce is the remote resolver's fetch: a one-shot private
// discovery client (NewDiscoveryClient), so a fill leaves no transport behind.
func (cm *ClusterManager) fetchDiscoveryOnce(ctx context.Context, clusterID string) (*DiscoverySnapshot, error) {
	client, err := cm.NewDiscoveryClient(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.Fetch(ctx)
}

// fetchDirectDiscovery is the direct resolver's fetch: a one-shot private
// client on the Background path the former per-request walk used (an
// interactive exec plugin is refused, an unknown one gets at most one attempt
// per episode, bounded by its cooldown), so a paused cluster fails it with the
// same error as before. As there, the credential is not bounded by
// SCOUT_DISCOVERY_TIMEOUT (buildDiscoveryClient) — only by ctx, the resolver's,
// which Stop cancels. It declines a key that no longer names a kubeconfig
// context — before the fetch, so a removed context is not fetched, and after
// it, so a context removed meanwhile gets no snapshot.
func (cm *ClusterManager) fetchDirectDiscovery(ctx context.Context, clusterID string) (*DiscoverySnapshot, error) {
	if !cm.clusterExists(clusterID) {
		return nil, fmt.Errorf("%w: %w", errDiscoveryFillSkipped, NewClusterNotFoundError(clusterID))
	}
	client, err := cm.buildDiscoveryClient(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	snapshot, err := client.Fetch(ctx)
	client.Close()
	if err != nil {
		return nil, err
	}
	if !cm.clusterExists(clusterID) {
		return nil, fmt.Errorf("%w: %w", errDiscoveryFillSkipped, NewClusterNotFoundError(clusterID))
	}
	return snapshot, nil
}

// offerDirectDiscovery hands a full snapshot the direct resolver installed to
// the direct cache of the same context, when that cache exists (the UI's
// discovery stream, the validator or GetAPIGroups created it) and holds nothing
// newer: so the sidebar of a replica that streams discovery still gets a CRD
// the validator has not refilled yet, while a replica that only serves the
// data path gets no cache. A partial answer is not offered (it would replace
// groups the cache holds), nor one for a key of the remote provider's shape,
// which can switch owners. The resolver calls it only for a fill it keeps and
// only while the snapshot's entry is current — a context removed or changed
// meanwhile was invalidated. fetchNow's fills are not kept, so where the
// validator runs only a found answer reaches the cache (keepDirectDiscovery).
func (cm *ClusterManager) offerDirectDiscovery(clusterID string, snapshot *DiscoverySnapshot, fetchStarted time.Time) {
	if snapshot.Partial() || cm.IsRemoteClusterKey(clusterID) {
		return
	}
	if cache, ok := cm.LookupDiscoveryCache(clusterID); ok {
		cache.applySnapshotIfOlder(snapshot, fetchStarted)
	}
}

// InvalidateRemoteDiscovery drops THIS REPLICA's discovery snapshot of a
// remote cluster (the resolver's): the next request fetches it again. An
// extension's credential lifecycle calls it on a non-routine invalidation
// (revocation, route change, expiry). The installed cache is not touched —
// that one goes with RemoveRemoteDiscoveryCache.
func (cm *ClusterManager) InvalidateRemoteDiscovery(clusterID string) {
	cm.replicaDiscoveryMu.Lock()
	resolver := cm.remoteDiscoveryResolver
	cm.replicaDiscoveryMu.Unlock()
	resolver.invalidate(clusterID)
}

// invalidateDirectDiscovery drops this replica's snapshot of a kubeconfig
// context that was removed or changed (invalidateClusterCaches). It does not
// build the resolver.
func (cm *ClusterManager) invalidateDirectDiscovery(clusterID string) {
	cm.replicaDiscoveryMu.Lock()
	resolver := cm.directDiscoveryResolver
	cm.replicaDiscoveryMu.Unlock()
	resolver.invalidate(clusterID)
}

// clearDirectDiscoveryFailure forgets the last failed fill of a direct
// cluster after a successful sign-in, so a request right after it fetches
// instead of getting the failure back for the rest of the hold-back. It does
// not build the resolver.
func (cm *ClusterManager) clearDirectDiscoveryFailure(clusterID string) {
	cm.replicaDiscoveryMu.Lock()
	resolver := cm.directDiscoveryResolver
	cm.replicaDiscoveryMu.Unlock()
	resolver.clearFailure(clusterID)
}

// stopReplicaDiscovery stops both resolvers for good (ClusterManager.Stop):
// neither is built afterwards.
func (cm *ClusterManager) stopReplicaDiscovery() {
	cm.replicaDiscoveryMu.Lock()
	cm.replicaDiscoveryStopped = true
	remote, direct := cm.remoteDiscoveryResolver, cm.directDiscoveryResolver
	cm.replicaDiscoveryMu.Unlock()
	remote.stop()
	direct.stop()
}
