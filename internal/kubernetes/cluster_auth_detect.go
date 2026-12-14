// cluster_auth_detect.go — exec credential plugin detection + UNVERIFIED
// status management. The classifier (Silent / LikelyInteractive
// / Unknown) decides whether a kubeconfig user with exec-auth should defer probing
// at startup. Silent plugins acquire silently on the background path; every other
// class is treated conservatively as interactive (gate → soft-hold → click) by the
// UX predicates here. The BACKGROUND acquire gate is behavioral: one silent
// attempt, then a post-timeout-kill cooldown — no per-plugin / token-age prediction
// (an earlier token-age resolver measured the wrong lifetime and let
// a dead-session cluster storm a browser). Legacy auth-provider is intentionally
// NOT considered.
package kubernetes

import (
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// clusterRequiresInteractiveAuth reports whether the user bound to contextName
// has an exec credential plugin that may prompt the user (open a browser /
// block stdin). Tri-state classifier short-circuits on Silent; every other
// class (Unknown included — conservatively treated as interactive) is treated as
// interactive.
//
// Nil-receiver safe (returns false) for callers that may probe before the CM
// is fully wired — mirrors Config.DeferExecAuthProbeEnabled.
func (cm *ClusterManager) clusterRequiresInteractiveAuth(cfg *clientcmdapi.Config, contextName string) bool {
	if cm == nil {
		return false
	}
	if cfg == nil {
		return false
	}
	ctx, ok := cfg.Contexts[contextName]
	if !ok || ctx == nil {
		return false
	}
	if ctx.AuthInfo == "" {
		return false
	}
	authInfo, ok := cfg.AuthInfos[ctx.AuthInfo]
	if !ok || authInfo == nil {
		return false
	}
	if authInfo.Exec == nil {
		return false
	}
	return cm.execRequiresInteractiveAcquire(authInfo.Exec)
}

// execRequiresInteractiveAcquire reports whether refreshing this exec plugin's
// EXPIRED credentials may PROMPT the user (open a browser / block stdin). It is
// the single shared class policy behind BOTH the click-to-connect
// decision (clusterRequiresInteractiveAuth, above) and the no-acquire gate
// (GetClientForContextWithTimeout / GetRestConfigForContext): a background
// data-path / informer / watch client for such a plugin must REFUSE the refresh
// (acquireAllowed=false → ErrAcquireDisallowed → soft-hold + red) so a relist or
// metrics poll never spawns a browser. true for every class EXCEPT Silent.
//
// Sharing one predicate fixes the gate that originally checked only the narrower
// `== LikelyInteractive`, which missed the Unknown class (a browser-open storm).
//
// This is the UX / validator-skip predicate (click-to-connect), distinct from the
// behavioral BACKGROUND gate (backgroundAcquireAllowed). It MUST stay true for
// Unknown so a cluster the background gate eventually cools down on still re-auths on
// an explicit click — the formerly-SilentIfCached plugins (nebius/tsh/oidc-login/
// pinniped) now classify Unknown and are covered by this same branch.
//
// Nil-safe (returns false) for cm==nil / exec==nil — keeps callers that may run
// before the CM is fully wired safe (mirrors clusterRequiresInteractiveAuth's cm
// guard, which MUST remain ahead of the delegation above for the same reason).
func (cm *ClusterManager) execRequiresInteractiveAcquire(exec *clientcmdapi.ExecConfig) bool {
	if cm == nil || exec == nil {
		return false
	}
	switch ClassifyExecPlugin(exec) {
	case Silent:
		return false
	case LikelyInteractive, Unknown:
		return true
	}
	// Defensive — compiler doesn't know switch is exhaustive over a typed int.
	return true
}

// backgroundAcquireAllowed decides whether a BACKGROUND data-path client (informer
// relist / on-demand poller / discovery) for this exec plugin may run the plugin to
// acquire fresh credentials. BEHAVIORAL gate — it does NOT predict whether a
// plugin will open a browser (token-age was the wrong signal: it measured the k8s
// token lifetime, not federation-session liveness, so a dead-session cluster sailed
// through and re-opened a browser every tick). Instead:
//
//   - In COOLDOWN ⇒ refuse. This caps a dead-session storm at the ONE tab that
//     already opened; the cooldown is cleared by a successful background refresh
//     (clearOnSuccess), by ProbeCluster success (ClearCooldown), or by the
//     silent revalidation — and by nothing else. There is NO TTL.
//   - LikelyInteractive ⇒ refuse: those plugins ALWAYS prompt (browser / devicecode
//     stdin), so a background silent attempt is provably doomed — it could only open
//     one immediately-killed tab. Skip it (0 background tabs, straight to soft-hold).
//   - Everything else — Silent AND Unknown (every unrecognized / cache plugin) ⇒
//     allow exactly ONE silent attempt. A live session re-mints silently (0 tabs); a
//     dead session opens one tab and the cooldown stops the next launch.
//
// ⚠️ THIS COMMENT USED TO SAY the cooldown is armed by markTimeoutKill, i.e. only
// AFTER a launch hung and was killed. That is false: it is armed
// at the LAUNCH moment by markLaunchCooldown (the SetNewCmd closure,
// execauth/engine.go), before the plugin has produced anything. The difference is
// not academic — it means a launch that fails FAST (gcloud with a revoked grant
// exits in milliseconds) also arms it, and for a Silent-class cluster, whose owner
// never becomes NeedsAuth and whose only exit is a successful launch, that is a
// permanent lockout from background validation. The fix lives in the engine, not
// here. Read the gate as "one launch per episode", never as "post-kill only".
//
// MUST agree with probeExecInteractive in the load-bearing direction: a cluster the
// background refuses is exactly one the explicit click keeps interactive
// (execRequiresInteractiveAcquire stays true for Unknown) so it CAN re-auth.
// Nil-safe; the engine!=nil guard wraps ONLY the cooldown read — a nil engine
// (embedded/non-exec) must still let Silent self-mint, matching prior behavior.
func (cm *ClusterManager) backgroundAcquireAllowed(exec *clientcmdapi.ExecConfig, contextName string) bool {
	if cm == nil || exec == nil {
		return false
	}
	if cm.execAuthEngine != nil && cm.execAuthEngine.InCooldown(contextName) {
		return false
	}
	return ClassifyExecPlugin(exec) != LikelyInteractive
}

// shouldBypassBuiltinAuth reports whether Scout's Layer-2 ExecAuthRoundTripper
// should replace the upstream client-go built-in exec authenticator for a
// given PluginClass. The answer is YES for EVERY class:
//
//   - The vendored execfork Engine is ctx-killable for ALL exec-plugin classes,
//     including LikelyInteractive (browser sign-in). Orphan-safety is therefore
//     UNIVERSAL — the classifier no longer gates it; the built-in (unkillable)
//     client-go authenticator is never activated on any path (Decided #7).
//   - LikelyInteractive previously kept the built-in authenticator so browser
//     prompts ran through upstream's IfAvailable/Always machinery. The fork now
//     drives interactive sign-in on the user-driven data-path with a generous
//     timeout + procgroup kill, so the built-in is no
//     longer needed for any class. There is NO remaining wedge surface
//     (closed by the fork).
//
// The classifier (ClassifyExecPlugin) survives ONLY for UX — auto-probe vs
// click-to-connect, and keeping interactive plugins outside the periodic
// validator — NOT for orphan-safety.
//
// Pure function over the existing PluginClass enum. Single decision site for
// the bypass policy — consumed by cluster_client.go:wrapExecAuthIfBypass.
func shouldBypassBuiltinAuth(class PluginClass) bool {
	switch class {
	case Silent, Unknown, LikelyInteractive:
		return true
	}
	// Defensive — the switch is exhaustive over the PluginClass enum (all four
	// named classes bypass), so this is unreachable for any valid class; the
	// compiler just doesn't know the switch is exhaustive over a typed int.
	return false
}

// initialStatusForCluster returns the starting ClusterStatus for a freshly-
// registered cluster, given the parsed kubeconfig and the CM-bound appConfig.
// UNVERIFIED iff defer-exec-auth-probe is enabled AND the cluster's exec
// plugin classifies as requiring user interaction.
//
// It is a method (not a free function) so the wire-in has
// appConfig access. Single caller: cluster_watcher.go ADDED branch.
func (cm *ClusterManager) initialStatusForCluster(cfg *clientcmdapi.Config, contextName string) pbv1.ClusterStatus {
	if cm != nil && cm.appConfig != nil && cm.appConfig.DeferExecAuthProbeEnabled() && cm.clusterRequiresInteractiveAuth(cfg, contextName) {
		return pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED
	}
	return pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN
}

// markUnverifiedClustersLocked flips UNKNOWN → UNVERIFIED for clusters whose
// user has an interactive (or stale-cached) exec credential plugin, when
// defer-exec-auth-probe is enabled. Idempotent. UNKNOWN-only guard so
// RefreshConfig never downgrades a previously-HEALTHY cluster.
//
// PRECONDITION: caller holds cm.clustersMutex.Lock(). Used by RefreshConfig
// (which already holds the lock). External callers go through
// markUnverifiedClusters (the public wrapper) which acquires the lock.
func (cm *ClusterManager) markUnverifiedClustersLocked() {
	if cm.appConfig == nil || !cm.appConfig.DeferExecAuthProbeEnabled() {
		return
	}
	var marked int
	for ctxName, cluster := range cm.clusters {
		if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN {
			continue
		}
		if cm.clusterRequiresInteractiveAuth(cm.config, ctxName) {
			cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED
			marked++
		}
	}
	if marked > 0 {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"marked_unverified": marked,
		}).Info("Deferred exec-auth probe — marked clusters as UNVERIFIED")
	}
}

// markUnverifiedClusters is the lock-acquiring wrapper around
// markUnverifiedClustersLocked. Used by startHealthValidator at startup
// (before the inline initial validateAllClusters call). RefreshConfig must
// call the *Locked variant directly (it already holds the write lock).
func (cm *ClusterManager) markUnverifiedClusters() {
	cm.clustersMutex.Lock()
	defer cm.clustersMutex.Unlock()
	cm.markUnverifiedClustersLocked()
}

// RecordProbeResult is the public side-effect surface for the ProbeCluster
// gRPC handler. Wraps the unexported processValidationResult so
// the service layer does not need access to internal status-transition logic.
// nil err → HEALTHY; non-nil err → UNHEALTHY (error message preserved on
// Cluster.ErrorMessage). NotifyWatchers fires on status change. The data path
// marks its clusters through it too; where no validator runs, an UNHEALTHY
// verdict joins the mark re-check (processValidationResult).
func (cm *ClusterManager) RecordProbeResult(clusterID string, err error) {
	cm.processValidationResult(clusterID, err, false)
}

// SoftHoldOnSignInExpired is the ONE convergence seam for the EARLY (data-plane)
// sign-in-expiry signal: the metrics poller and GetNodeStats observe the
// session death ~30s/on-demand, well before the informer watch-break backstop
// (~2.5min, the informer's error-monitoring watch wrapper). On a positive IsSignInExpired
// classification at one of those data-plane sites, the caller invokes this method to drive
// the SAME soft-hold + red pair the informer path uses (InformerPool.bindInformerErrorCallbacks):
// SuspendCluster (stop reflectors, keep cache) + RecordProbeResult(NewSignInExpiredError())
// (UNHEALTHY + NEEDS_AUTH). Both ops are idempotent — InformerPool.SuspendCluster
// early-returns on p.suspended, RecordProbeResult→processValidationResult is
// last-writer-wins — so a repeat (or a later backstop double-fire) is a safe no-op;
// no debounce state is needed. New classified data-path callers use
// ProjectDataPathAuthFailure, which supplies the original cause to the same helper.
func (cm *ClusterManager) SoftHoldOnSignInExpired(clusterID string) {
	cm.softHoldOnSignInExpired(clusterID, NewSignInExpiredError())
}

func (cm *ClusterManager) softHoldOnSignInExpired(clusterID string, cause error) {
	// FLIP-ORDERING. The owner is the SINGLE SOURCE OF TRUTH;
	// the informer is a PROJECTION. So the former combined guard
	// `if cm == nil || cm.informerPool == nil` is SPLIT: only the cm==nil receiver
	// guard precedes the owner-flip; the informerPool==nil guard moves DOWN to
	// protect just the informer projection. The owner must be authoritative even
	// when there is no informer projection — the skip-tick vectors (A2–A7, B1) read
	// the owner via IsBackgroundPaused, not via the informer.
	if cm == nil {
		return
	}

	// Resolve the cluster's exec config for the class signal (the engine callback
	// only hands us clusterID). rawRestConfigForContext is the same raw helper the
	// resolver uses; its .ExecProvider is exactly the type ClassifyExecPlugin and
	// the DO-NOT-TOUCH backgroundAcquireAllowed consume. err / nil ExecProvider
	// (non-exec/embedded) → classSilent stays false. Callers must classify base
	// credential rejection before entering this sign-in-only seam.
	classSilent := false
	if rc, rcErr := cm.rawRestConfigForContext(clusterID, profileInspect); rcErr == nil && rc != nil && rc.ExecProvider != nil {
		classSilent = ClassifyExecPlugin(rc.ExecProvider) == Silent
	}

	// FLIP-IN: the engine callback fires ONLY on the sign-in-expiry path, so
	// signInExpired is true here; OnAuthFailure no-ops if classSilent.
	// Runs REGARDLESS of informerPool — the owner is authoritative.
	cm.OnAuthFailure(clusterID, true /* signInExpired */, classSilent)

	// GATE the data-plane projection on the SAME classSilent local
	// the owner flip used. A Silent routine expiry (GKE/AWS exec over a network timeout)
	// must leave the informer LIVE and the visible status OK — it re-resolves silently +
	// recovers via ordinary health validation. Skipping the WHOLE projection here
	// (SuspendCluster + RecordProbeResult(NEEDS_AUTH) + the applied-log below) is the
	// only placement that achieves that. Interactive/Unknown fall through
	// unchanged: a genuine 401/403 still suspends + reds (Unavailable ≠ NeedsAuth;
	// do NOT widen this gate past classSilent).
	if classSilent {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
		}).Info("Silent routine sign-in-expiry: owner stays OK, projection skipped")
		return
	}

	// Informer PROJECTION of the owner (unchanged behavior — still suspends the
	// informer; now invoked as a projection of NeedsAuth, not as the source of
	// truth). Guarded by the informer's own availability — the projection is a
	// no-op without a pool, but the owner-flip above already happened.
	if cm.informerPool == nil {
		return
	}
	if err := cm.informerPool.SuspendCluster(clusterID); err != nil {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Warn("SoftHoldOnSignInExpired: SuspendCluster failed")
	}
	if cause == nil {
		cause = NewSignInExpiredError()
	}
	cm.RecordProbeResult(clusterID, cause)
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": clusterID,
	}).Info("Data-plane sign-in-expiry soft-hold applied (suspended + NEEDS_AUTH)")
}

// IsSilentClass reports whether the cluster's exec plugin is the Silent class,
// read the SAME disarm-safe way SoftHoldOnSignInExpired does (the raw exec config's
// ExecProvider classified by ClassifyExecPlugin). This is a READ that does NOT trigger
// a token acquire / does NOT touch backgroundAcquireAllowed (DO-NOT-TOUCH consume).
// err / nil ExecProvider (non-exec / embedded / server pod-SA) → false, so a genuine
// non-exec sign-in expiry still projects (no behavior change for non-Silent). Exported
// so the informer sub-package can consult the class without reaching the unexported
// rawRestConfigForContext, AND reused by the central funnel processValidationResult
// and the probe budget accessor — one disarm-safe class reader,
// multiple callers.
//
// The read goes through profileInspect, so it performs NO cert-file I/O at all.
// That is a CONTRACT, not an accident: this reader maps ANY error to false, so a
// transient cert-file read failure would silently reclassify a Silent cluster as
// non-Silent during exactly the credential episodes it exists to handle.
func (cm *ClusterManager) IsSilentClass(clusterID string) bool {
	if cm == nil {
		return false
	}
	if rc, err := cm.rawRestConfigForContext(clusterID, profileInspect); err == nil && rc != nil && rc.ExecProvider != nil {
		return ClassifyExecPlugin(rc.ExecProvider) == Silent
	}
	return false
}

// isStaticCredCluster reports whether the cluster POSITIVELY uses a static credential
// (client-certificate / static bearer-token) — i.e. it resolves a config that has NEITHER an
// exec plugin (ExecProvider) NOR an OIDC auth-provider (AuthProvider). Such a cluster has NO auth
// mechanism the app participates in, so a 401 / sign-in-shaped failure is a plain "credentials
// rejected" condition, NOT NEEDS_AUTH (which implies an in-app sign-in that does not exist here —
// the only fix is editing the kubeconfig). Disarm-safe RAW read (mirrors IsSilentClass; no token
// acquire, does NOT touch backgroundAcquireAllowed). err / nil config → FALSE: we suppress
// NEEDS_AUTH ONLY on a positively-resolved static config, never on uncertainty (an unresolvable
// config keeps the existing NEEDS_AUTH behaviour). Gates the central funnel processValidationResult
// so a static-cred rejection is not framed as "needs sign-in".
//
// Like IsSilentClass, this reader goes through profileInspect and therefore reads
// NO cert files — contractually, because its uncertainty arm maps any error to false and
// a transient cert-file failure would otherwise flip a static-cred cluster to app-driven
// (re-opening NEEDS_AUTH) precisely during a credential episode.
func (cm *ClusterManager) isStaticCredCluster(clusterID string) bool {
	if cm == nil {
		return false
	}
	rc, err := cm.rawRestConfigForContext(clusterID, profileInspect)
	if err != nil || rc == nil {
		return false // cannot confirm static → treat as app-driven (preserve existing NEEDS_AUTH)
	}
	return rc.ExecProvider == nil && rc.AuthProvider == nil
}

// ResumeSuspendedInformers clears the sign-in-expiry soft-hold for a cluster
// on explicit ProbeCluster success (the ONLY acquire-allowed resume trigger). The
// probe client already stamps acquireAllowed=true. The cluster's
// soft-held informers are then REVIVED IN PLACE on the next GetOrCreate for each key:
// the existing *ManagedInformer is retained and its inner informer
// + stopCh rebuilt, errorState cleared, and its registered handlers re-attached — so the
// user subscription and the metrics co-holders recover on re-subscribe without a map
// swap or per-aggregator changes. Delegates to the InformerPool (nil-safe: embedded
// mode / CMs without a pool have nothing to resume). Returns the pool's error (if
// any) so the caller can log without failing the HEALTHY probe response.
func (cm *ClusterManager) ResumeSuspendedInformers(clusterID string) error {
	if cm.informerPool == nil {
		return nil
	}
	cm.informerPool.ResumeCluster(clusterID)
	return nil
}

// ResumeOnSilentSuccess is the RECOVERY twin of SoftHoldOnSignInExpired
// (the early-detect path): when a background exec re-mint SILENTLY succeeds — e.g. the
// user completes the auto-popped sign-in browser WITHOUT an explicit ProbeCluster
// click — it resumes + greens a cluster the early-detect timer soft-held. Without this,
// the early soft-hold would be a stuck-red regression (the only other resume trigger,
// ProbeCluster, would not have fired). Wired from the fork clearOnSuccess seam
// (cluster_client.go) and MUST be dispatched on a goroutine by the caller: clearOnSuccess
// runs under the fork a.mu, and pool work here would otherwise re-introduce the 300s
// block.
//
// INVARIANT: silent success may RESTORE a status that an auth-hold took away; it
// may never ESTABLISH one. A plugin exiting 0 proves only that it PRINTED a token string;
// whether the API server accepts that token is unproven here. So the owner flip
// (OnSuccess) is UNCONDITIONAL — the un-pause must always happen — while the visible
// PROJECTION (ResumeSuspendedInformers plus the status write) runs ONLY when a hold was in
// effect on entry, i.e. only when there is something to undo. Ungated, this seam is the
// FIRST writer of the status on a fresh UNKNOWN/UNVERIFIED cluster and paints it HEALTHY
// with no API evidence at all.
//
// "A HOLD EXISTS" IS TWO PREDICATES, NOT ONE. The obvious reading —
// "the auth-owner IS the auth-hold" — is FALSE for one seam: the informer relist backstop
// (informer/pool_informer.go, mi.onSignInExpired) suspends the cluster and stamps
// NEEDS_AUTH but NEVER calls OnAuthFailure, so the owner stays OK while the cluster is
// genuinely held. An owner-only gate would strip that cluster's only automatic recovery
// and force a manual ProbeCluster. Hence the OR with IsSuspended.
// DO NOT "simplify" this back to owner-only — that silently reopens the gap.
// Safe because SuspendCluster has exactly two callers (this file's data-plane seam and the
// relist backstop) and BOTH are sign-in-expiry auth-holds: there is no non-auth suspend,
// so the OR-term cannot admit a false green. A Silent-class cluster is never suspended by
// either seam (both return on Silent first), so defect A stays closed for that class.
//
// ORDERING IS LOAD-BEARING, and for TWO different reasons. wasNeedsAuth MUST be read
// BEFORE OnSuccess, which sets phase=authOK and armed=false (ClusterManager.OnSuccess)
// — a read placed after it always observes OK. wasSuspended MUST be read BEFORE
// ResumeSuspendedInformers, which clears the pool's soft-hold flag. Both are snapshotted
// up front so neither can drift below the call that destroys it.
//
// RESIDUAL, stated honestly: for a non-Silent cluster the RESTORED green is still keyed on
// a plugin exit code, not on an API response — exactly as it was before this change. That
// is an accepted trade-off. Making the restored green
// API-evidenced would be a follow-up.
//
// Idempotent + nil-safe. ProbeCluster's own resume (service/cluster.go) is unaffected; a
// double-resume is a safe no-op. The silent re-check callers (silentRevalidateNeedsAuth,
// and the data-path mark re-check, stamp_revalidation.go) still pass
// the gate: ClearAuthCooldown clears only the engine cooldown and the direct discovery's
// failure hold-back, never authStates, so the owner is still NeedsAuth when that resume lands.
func (cm *ClusterManager) ResumeOnSilentSuccess(clusterID string) {
	if cm == nil {
		return
	}
	// Snapshot BOTH hold predicates BEFORE anything clears either of them.
	// OnSuccess (below) destroys the owner answer; ResumeSuspendedInformers (further
	// below) destroys the pool answer. This is the "was there a hold to undo?" question.
	wasNeedsAuth := cm.IsNeedsAuth(clusterID)
	wasSuspended := cm.informerPool != nil && cm.informerPool.IsSuspended(clusterID)

	// FLIP-OUT: clear NeedsAuth on the owner FIRST so
	// IsBackgroundPaused flips to false and ALL skip-tick vectors (A2–A7, B1)
	// resume on their next tick — not just the informer. Resets the arm.
	// Runs regardless of informerPool (the owner is authoritative); the informer
	// PROJECTION below is guarded by pool availability. Deliberately UNCONDITIONAL:
	// gating this would strand a genuinely recovered cluster paused.
	cm.OnSuccess(clusterID)
	// A discovery fill refused while paused is not served back to the next
	// request for the rest of its hold-back.
	cm.clearDirectDiscoveryFailure(clusterID)

	// No hold of either kind was in place, so there is nothing to RESTORE and a
	// status write here would ESTABLISH an unproven HEALTHY. Skip the whole projection.
	// The wasSuspended arm covers the relist backstop, which holds without owning.
	if !wasNeedsAuth && !wasSuspended {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
		}).Info("Silent success with no auth-hold: owner cleared, projection skipped")
		return
	}

	if cm.informerPool == nil {
		return
	}
	_ = cm.ResumeSuspendedInformers(clusterID)
	cm.RecordProbeResult(clusterID, nil)
}

// CancelAllSignIn SIGKILLs EVERY in-flight exec-plugin launch for clusterID —
// the background blocker (A_bg, reqInteractive=false) that holds the fork a.mu
// AND any interactive/data-path launch — so an explicit ProbeCluster reconnect
// supersedes them all instead of queueing behind them, and the freed a.mu lets
// the data-plane read the freshly-signed-in token in seconds rather than at the
// 300s deadline. Thin nil-safe delegate to execAuthEngine.CancelAllForCluster
// — embedded mode / non-exec CMs have no engine and nothing to cancel. No-op when
// no launch is registered for the cluster.
func (cm *ClusterManager) CancelAllSignIn(clusterID string) {
	if cm == nil || cm.execAuthEngine == nil {
		return
	}
	cm.execAuthEngine.CancelAllForCluster(clusterID)
	// Break singleflight coalescing AFTER the kill.
	// This is ACCURATE — runProbeAttempt DOES build via the eager
	// GetExecRestConfig (ExecIntentProbe), so its fresh execResolveSF.Do (created inside
	// the probe goroutine, under the self-kill guard) is the reconnect's own resolve.
	// Forget breaks the dying SF so that fresh Do starts clean instead of joining the
	// dying one and inheriting its kill-error. Order is load-bearing: kill → Forget →
	// (fresh Do, later, inside the probe goroutine). execResolveSF is keyed by contextName;
	// CancelAllSignIn receives the same clusterID/contextName the resolver keys on.
	cm.execResolveSF.Forget(clusterID)
}

// ClearAuthCooldown drops the per-cluster behavioral-gate cooldown so the
// background data path may attempt a silent re-mint again. Called on ProbeCluster
// success (the user re-authenticated): the cooldown was armed by a prior
// timeout-kill to stop a dead-session storm, and a successful sign-in is the ONLY
// signal that the session is live again. Thin nil-safe delegate to
// execAuthEngine.ClearCooldown — embedded mode / non-exec CMs have no engine.
// The direct discovery's last failed fill is forgotten either way — after the
// cooldown, so a lookup in between is not paused again — and the first request
// after the sign-in fetches at once.
func (cm *ClusterManager) ClearAuthCooldown(clusterID string) {
	if cm == nil {
		return
	}
	if cm.execAuthEngine != nil {
		cm.execAuthEngine.ClearCooldown(clusterID)
	}
	cm.clearDirectDiscoveryFailure(clusterID)
}
