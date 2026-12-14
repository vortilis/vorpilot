// discovery_refresh.go fills the direct (kubeconfig) discovery caches from the
// Kubernetes Discovery API: the health validator's inline fill
// (updateDiscoveryCache, the only one that stamps a cache as validated) and
// GetAPIGroups' read-through fill (EnsureDiscoveryCache). Both build their
// client on the validator's Background path. The data path (gvr_resolve.go)
// never stamps a cache: where the validator runs it keeps a fetch that found
// its type in the cache, creating it if need be (keepDirectDiscovery), as it
// always did; elsewhere it resolves through this replica's snapshots and only
// offers a full one to a cache that already exists (offerDirectDiscovery).
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/client-go/kubernetes"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// updateDiscoveryCache updates the Discovery cache of a cluster.
//
// An inline Discovery update inside the health validator.
//
// Parameters:
//   - ctx: parent context (may be cancelled on graceful shutdown)
//   - clusterID: cluster ID
//
// Logic:
//  1. Create a Discovery client
//  2. Get or create the Discovery cache
//  3. Update the cache from the Kubernetes Discovery API (with a timeout)
//  4. Errors are logged but do NOT affect the health status (error isolation)
//
// NON-BLOCKING: errors are not propagated, only logged
//
// Only this fill stamps the cache as validated (markValidated): its callers are
// the validator's paths (a pass, a single validation, an added context), which
// refill it every interval. The type resolution trusts a direct cache only
// while that stamp is fresh (gvr_resolve.go).
func (cm *ClusterManager) updateDiscoveryCache(ctx context.Context, clusterID string) {
	started := time.Now()
	cache, err := cm.refreshDiscoveryCache(ctx, clusterID)
	if errors.Is(err, errDiscoveryClientBuild) {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Warn("Failed to create Discovery client")
		return
	}
	if err != nil {
		// Error isolation: Discovery errors do NOT affect the health status.
		// Log at DEBUG (not WARN) because this can be normal
		// (for example, some API groups are unavailable)
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Debug("Discovery cache update failed (non-critical)")
		return
	}
	// The stamp is when the fetch began: the content is at least that fresh.
	cache.markValidated(started)

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":     clusterID,
		"resource_count": cache.ResourceCount(),
	}).Debug("Discovery cache updated successfully")
}

// discoveryStaleAfter: a cache this old is filled again when read through
// EnsureDiscoveryCache. The health validator refreshes the cache of a cluster
// it fully checks on every pass; one it checks only for reachability (an
// exec-auth cluster) is refreshed here, or by a snapshot the replica fetched
// for the data path (offerDirectDiscovery).
const discoveryStaleAfter = 5 * time.Minute

// EnsureDiscoveryCache returns the cluster's Discovery cache, filled first
// when it is empty or older than discoveryStaleAfter. A refresh that fails
// keeps a cache that has data (the last snapshot beats none). The fill uses
// the validator's Background build: an interactive exec plugin is refused, an
// unknown one gets at most one attempt, bounded by its cooldown. No cache is
// created before a client is built, so a key that stopped being a context
// meanwhile leaves nothing behind. The caller has checked that the cluster is
// a ready kubeconfig context the caller may see.
func (cm *ClusterManager) EnsureDiscoveryCache(ctx context.Context, clusterID string) (*DiscoveryCache, error) {
	cache, ok := cm.LookupDiscoveryCache(clusterID)
	if ok && !cache.IsEmpty() && time.Since(cache.LastUpdated()) < discoveryStaleAfter {
		return cache, nil
	}
	refreshed, err := cm.refreshDiscoveryCache(ctx, clusterID)
	if err != nil && ok && !cache.IsEmpty() {
		return cache, nil
	}
	return refreshed, err
}

// errDiscoveryClientBuild marks a refresh that failed before the Discovery
// request: no client could be built (exec credential, missing context).
var errDiscoveryClientBuild = errors.New("create Discovery client")

// refreshDiscoveryCache updates the cluster's Discovery cache from the
// Kubernetes Discovery API, bounded by the discovery timeout, and returns it.
func (cm *ClusterManager) refreshDiscoveryCache(ctx context.Context, clusterID string) (*DiscoveryCache, error) {
	// The discovery timeout is independent of the health validation timeout
	discoveryCtx, cancel := context.WithTimeout(ctx, cm.managerConfig.DiscoveryTimeout)
	defer cancel()

	// Build via eager BACKGROUND — NOT User. This is a background
	// health/discovery tick; interactive=true here (the old GetClientForContextWithTimeout
	// default) would let a LikelyInteractive cluster pop a browser on a background tick.
	// ExecIntentBackground = acquireAllowed(backgroundAcquireAllowed) + cooldown overlay,
	// no browser. The IsBackgroundPaused gate continues to short-circuit upstream.
	restConfig, err := cm.GetExecRestConfig(discoveryCtx, clusterID, ExecIntentBackground)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errDiscoveryClientBuild, err)
	}

	// Bound the Discovery GET. ServerPreferredResources()
	// (discovery_cache.go) is context-less, so restConfig.Timeout is the ONLY
	// effective bound — same pattern as ValidateClusterHealth (cluster_client.go)
	// and NewDiscoveryClient (discovery_populate.go). Config-sourced
	// (lifecycle_defaults.go, default 5s) — no new env.
	// Race-safe: GetExecRestConfig returns a per-call shallow copy (exec_resolve.go).
	restConfig.Timeout = cm.managerConfig.DiscoveryTimeout

	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errDiscoveryClientBuild, err)
	}

	cache := cm.GetOrCreateDiscoveryCache(clusterID)
	if err := cache.UpdateFromCluster(client.Discovery()); err != nil {
		return nil, err
	}
	return cache, nil
}
