// Package kubernetes — cluster_reachability.go houses the auth-free TCP
// reachability-demote apparatus shared by the NeedsAuth, UNVERIFIED,
// and HEALTHY (interactive, clicked) dispatch arms of the background
// validation worker pool. It is a behavior-preserving extraction out of
// cluster_health.go — the standalone helpers that
// decide whether a reachability verdict should be stamped:
//   - overlay-eligibility (which owner statuses the connectivity overlay re-projects),
//   - transition gating (overlay-bit / NeedsAuth-stamp change detection so a stable
//     RED cluster is not re-stamped/re-notified every tick),
//   - stamp-need computation for NeedsAuth clusters,
//   - silent (non-interactive) revalidation that OVERRIDES a just-stamped
//     NEEDS_AUTH to green on the down→up edge when a Background ServerVersion
//     confirms a valid cached token (stamp-then-override),
//   - and the SetUnreachableOverlayForTest test seam for package-external tests.
//
// The inline labeled dispatch arms inside validateAllClusters stay in
// cluster_health.go: they close over the worker pool (semaphore/wg/passCtx/gen)
// and are not standalone.
package kubernetes

import (
	"context"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// reachabilityStampNeeded reports whether a reachability verdict for a NeedsAuth
// cluster would CHANGE the visible status (transition-only).
// unreachable → desired connectivity-red (UNHEALTHY + reason UNSPECIFIED).
// reachable → desired NEEDS_AUTH (UNHEALTHY + reason NEEDS_AUTH) for app-driven
// creds, BUT a positively-static-cred cluster (no exec / no auth-provider) reds
// by connectivity (UNSPECIFIED) even on a sign-in signal — so its desired reason
// on the reachable branch is ALSO UNSPECIFIED. The desired model here MUST mirror
// what processValidationResult actually writes (cluster_health.go, the
// `authSignal && !isStaticCredCluster` gate); otherwise a static-cred NeedsAuth
// cluster that is reachable would forever see desired==NEEDS_AUTH while the stamp
// lands UNSPECIFIED — re-stamping + re-notifying watchers every tick (the exact
// storm). isStaticCredCluster is consulted ONLY on the reachable branch and
// ONLY when the cheap status/reason comparison cannot already short-circuit, so
// the common app-driven path pays no kubeconfig re-parse on a stable cluster.
// Returns true only when {Status,Reason} differ from the current cluster, so a
// stable RED cluster is not re-stamped/re-notified every tick.
func (cm *ClusterManager) reachabilityStampNeeded(clusterID string, reachable bool) bool {
	desiredReason := pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
	if reachable && !cm.isStaticCredCluster(clusterID) {
		// App-driven (exec / OIDC auth-provider) cred → a reachable controlplane
		// restores the visible NEEDS_AUTH. A static-cred cluster falls through to
		// UNSPECIFIED, matching processValidationResult's static-cred suppression.
		desiredReason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH
	}
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	cluster, exists := cm.clusters[clusterID]
	if !exists {
		return false
	}
	// A demote/restore always lands on UNHEALTHY; only the reason distinguishes
	// connectivity-red vs needs-auth. Re-stamp when status is not yet UNHEALTHY
	// OR the reason differs from desired.
	return cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		cluster.Reason != desiredReason
}

// isOverlayEligible reports whether the connectivity overlay re-projects this
// owner status. The set is the two owner statuses whose VISIBLE projection the
// overlay flips to UNHEALTHY: UNVERIFIED and HEALTHY (interactive,
// clicked). Keeps the reachability worker guards (dispatchUnverifiedReach /
// dispatchHealthyReach) in lock-step with effectiveStatus (cluster_helpers.go) —
// ONE status set on both sides, so the worker never sets a bit that the projection
// would not honour (or vice-versa).
func isOverlayEligible(status pbv1.ClusterStatus) bool {
	return status == pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED ||
		status == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
}

// SetUnreachableOverlayForTest sets/clears the transient connectivity overlay bit
// on a registered cluster from OUTSIDE package kubernetes (the field is unexported
// with json:"-"). It exists solely so package-external tests (e.g. internal/service
// ProbeCluster) can realize a true HEALTHY+overlay visible-UNHEALTHY state without
// reaching into the field — there is no other exported surface that sets the bit
// (the background reachability worker is the only production writer). Mirrors the
// existing *ForTest seams (ArmCooldownForTest, SendNotificationsForTest). Writes
// under clustersMutex like the worker; no NotifyWatchers (callers assert on the
// projected read, not on a watch event). No-op for an unknown cluster.
func (cm *ClusterManager) SetUnreachableOverlayForTest(clusterID string, unreachable bool) {
	cm.clustersMutex.Lock()
	defer cm.clustersMutex.Unlock()
	if cluster, ok := cm.clusters[clusterID]; ok {
		cluster.unreachableOverlay = unreachable
	}
}

// overlayTransitionNeeded reports whether applying the reachability verdict for an
// overlay-eligible cluster would CHANGE the connectivity overlay bit
// (transition-only). desired := unreachable; returns true only when
// the cluster's current unreachableOverlay differs from desired, so a stable RED
// cluster is not re-stamped/re-notified every validation tick. The caller (the
// reachability worker) has already re-checked the owner is still overlay-eligible
// (isOverlayEligible) under the lock; this guard reads only the overlay bit.
func (cm *ClusterManager) overlayTransitionNeeded(clusterID string, unreachable bool) bool {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	cluster, exists := cm.clusters[clusterID]
	if !exists {
		return false
	}
	return cluster.unreachableOverlay != unreachable
}

// silentValidate is the browserless health check of a held cluster: the exact
// Background-client + ServerVersion primitive (validateClusterFn test seam like
// the worker) on ExecIntentSilentReval — NOT Background. Background uses
// interactive=false ⇒ a DIFFERENT fork cache key (Never) than the click's
// (IfAvailable) ⇒ never sees the click's cached token ⇒ ErrAcquireDisallowed
// every time (compounded by the click-armed cooldown gating Background's
// acquireAllowed). SilentReval borrows the click's cache key (hits the token)
// with acquireAllowed=false (storm-safe: a real miss never launches a browser).
// Shared by silentRevalidateNeedsAuth and the data-path mark re-check
// (stamp_revalidation.go).
func (cm *ClusterManager) silentValidate(ctx context.Context, clusterID string) error {
	if cm.validateClusterFn != nil {
		return cm.validateClusterFn(ctx, clusterID)
	}
	return cm.validateClusterHealthWithIntent(ctx, clusterID, ExecIntentSilentReval)
}

// silentRevalidateNeedsAuth performs a NON-INTERACTIVE (browserless) health
// re-check for a NeedsAuth cluster on the reachability down→up edge and,
// on a confirmed valid token, OVERRIDES the just-stamped NEEDS_AUTH to green
// (stamp-then-override / last-writer-wins). It is the
// detached-goroutine body the dispatchReach up-edge kicks (cluster_health.go)
// — it MUST be called on its own goroutine, never inline in the
// bounded reachability worker pool.
//
// Browserless by construction: creds resolve via ExecIntentSilentReval
// (acquireAllowed=FALSE ⇒ a cache miss/expiry yields ErrAcquireDisallowed instead
// of running the plugin → no browser). It borrows ExecIntentProbe's cache
// key (interactive=probeExecInteractive) so it HITS the token the user's click
// cached under the IfAvailable InteractiveMode — ExecIntentBackground (interactive=
// false) used the Never key and never saw it, so it ErrAcquireDisallowed every time
// (the bug this revalidation is meant to fix). A dead session → ErrAcquireDisallowed
// → ServerVersion auth-fail → no-op, the cluster stays NEEDS_AUTH from the inline
// stamp (the hard guarantee). Auto-green is best-effort / plugin-dependent.
//
// Parented on cm.ctx (cancelled on full CM teardown via cm.cancel()) and bounded
// by ValidationTimeout (≤5s) so it cannot wedge or outlive the CM (no orphan
// goroutine). NOTE: Stop() does NOT cancel cm.ctx (intentional,
// see cluster.go); on Stop() this goroutine terminates via the ValidationTimeout
// bound and the engine SIGKILL of any in-flight exec plugin, NOT via ctx-cancel.
func (cm *ClusterManager) silentRevalidateNeedsAuth(clusterID string) {
	ctx, cancel := context.WithTimeout(cm.ctx, cm.managerConfig.ValidationTimeout)
	defer cancel()

	// A non-nil err already covers ErrAcquireDisallowed / 401
	// (MapAuthFailure → errSignInExpired) and dial/timeout failures, so a non-nil
	// err is the no-op branch — do NOT separately inspect the sentinel to green.
	if err := cm.silentValidate(ctx, clusterID); err != nil {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterID,
			"event":   "silent_reval_no_green",
			"reason":  "background revalidation failed/disallowed — stays NEEDS_AUTH",
			"error":   err.Error(),
		}).Info("silent revalidation did not green (NEEDS_AUTH preserved)")
		return // stays NEEDS_AUTH
	}

	// Owner-change re-check: a concurrent ProbeCluster click may have
	// already greened it. Re-check before acting; ResumeOnSilentSuccess is
	// idempotent/nil-safe regardless.
	if !cm.IsNeedsAuth(clusterID) {
		return
	}
	// Clear the cooldown the click-during-outage armed, MIRRORING the
	// ProbeCluster success path. Without this the tile greens but every data-plane
	// client (informers / subscriptions / enrichers) still resolves creds via
	// ExecIntentBackground, whose acquireAllowed is cooldown-gated → ErrAcquireDisallowed
	// on every relist → "green tile, dead subscriptions". A confirmed silent ServerVersion
	// 200 is the same live-session signal a probe success is, so clearing here is sound;
	// the now-ungated Background path runs the plugin once (non-interactive) to re-mint
	// from the plugin's disk cache (no browser). Order: clear BEFORE resume so the
	// resumed informers' first relist is no longer cooldown-blocked.
	cm.ClearAuthCooldown(clusterID)
	cm.ResumeOnSilentSuccess(clusterID) // OnSuccess (green) + ResumeSuspendedInformers
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": clusterID,
		"event":   "silent_reval_auto_green",
	}).Info("silent revalidation succeeded → auto-green + informers resumed")
}
