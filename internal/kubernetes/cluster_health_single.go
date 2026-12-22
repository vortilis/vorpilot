// Package kubernetes — single-cluster forced validation (ForceRevalidate with a
// cluster name). Kept out of cluster_health.go; the route
// sorts its cluster exactly like a FORCED pass does.
package kubernetes

import (
	"context"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// singleValidationRoute sorts ONE cluster with the FORCED pass's routing, for
// TriggerSingleValidation. Exactly one bucket of the result holds the
// cluster: FORCED never skips (a background pause goes to full). exists is false
// for an unknown cluster.
func (cm *ClusterManager) singleValidationRoute(clusterID string) (route validationBuckets, exists bool) {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()

	cluster, exists := cm.clusters[clusterID]
	if !exists {
		return validationBuckets{}, false
	}
	route = validationBuckets{registered: 1, skips: newPassSkips()}
	cm.routeValidationCluster(&route, clusterID, cluster, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED)
	return route, true
}

// TriggerSingleValidation runs health validation for a single cluster.
//
// It does NOT use the validatingNow gate — single cluster validation is lightweight enough
// and does not conflict with periodic/force-all validation (processValidationResult is thread-safe).
//
// Called from a goroutine in the ForceRevalidate handler.
// It uses cm.ctx to support graceful shutdown.
//
// The cluster is routed exactly as a FORCED pass would route it: only a
// cluster the pass validates in full gets the full validation here; UNVERIFIED,
// NeedsAuth and interactive-auth clusters get the pass's own reachability-only
// worker, which never launches an exec plugin. Desktop calls this route on wake
// for the cluster the user has open, so a launch here would pop a browser the
// moment the lid opens. A NeedsAuth cluster therefore gets a reachability check
// and a silent revalidation from the cached token, not a plugin re-run — a
// future per-cluster "Recheck" in the UI inherits that.
//
// When the all-clusters request that accompanies it on wake does start a pass,
// the cluster is validated twice; both verdicts are fresh, so it costs one GET.
//
// Returns:
//   - found: true if the cluster exists
func (cm *ClusterManager) TriggerSingleValidation(clusterName string) (found bool) {
	route, exists := cm.singleValidationRoute(clusterName)
	if !exists {
		return false
	}

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": clusterName,
		"trigger":    "force_revalidate",
		"full":       len(route.full) > 0,
	}).Info("Starting forced validation of single cluster")

	start := time.Now()
	if len(route.full) == 0 {
		// The reachability workers stamp through the generation guard like
		// they do inside a pass; a pass that starts meanwhile owns the verdict.
		d := &validationDispatcher{
			manager: cm, ctx: cm.ctx, gen: cm.validationGen.Load(),
			kind: pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED,
		}
		switch {
		case len(route.needsAuth) > 0:
			d.runNeedsAuthReachability(clusterName)
		case len(route.unverifiedReach) > 0:
			d.runUnverifiedReachability(clusterName)
		case len(route.healthyReach) > 0:
			d.runHealthyReachability(clusterName)
		}
		cm.logSingleValidationDone(clusterName, false, start, nil)
		return true
	}

	// The same pattern as the worker in validateAllClusters, gate included: a
	// wake with the VPN still down must not launch the open cluster's plugin.
	if gateErr := cm.execLaunchGate(clusterName); gateErr != nil {
		cm.processValidationResult(clusterName, gateErr, false)
		cm.logSingleValidationDone(clusterName, true, start, gateErr)
		return true
	}
	validationCtx, cancel := context.WithTimeout(cm.ctx, cm.managerConfig.ValidationTimeout)
	defer cancel()

	// The per-cluster route resolves with the FORCED-PASS intent, not
	// ExecIntentBackground. On ExecIntentBackground a cooldown-gated Silent cluster
	// validates with the token it already has, which is the dead one, and the
	// revalidation returns a red verdict instead of a cure. Interactive classes
	// (LikelyInteractive, Unknown) never get here — the routing above sends them to
	// reachability — so the forced intent can only launch a Silent plugin.
	err := cm.validateClusterHealthForcedPass(validationCtx, clusterName)
	cm.processValidationResult(clusterName, err, false)
	cm.logSingleValidationDone(clusterName, true, start, err)

	// Discovery update for healthy clusters (consistent with periodic validation)
	if err == nil {
		cm.updateDiscoveryCache(cm.ctx, clusterName)
	}

	return true
}

// logSingleValidationDone pairs "Starting forced validation of single cluster"
// — on a wake it shows when the open cluster got its verdict, which the
// pass's Debug work-item lines cannot (they belong to the pass). A reachability
// arm reports failed=false — its outcome is the overlay or stamp it wrote.
func (cm *ClusterManager) logSingleValidationDone(clusterName string, full bool, start time.Time, err error) {
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":  clusterName,
		"full":        full,
		"duration_ms": time.Since(start).Milliseconds(),
		"failed":      err != nil,
	}).Info("Finished forced validation of single cluster")
}
