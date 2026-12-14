// cluster_auth_state.go is the single authoritative per-cluster auth-state
// owner. It consolidates what were three fragmented stores
// — engine cooldown (engine.go), informer suspended-set (informer/pool.go),
// cluster.Reason (cluster.go) — into ONE state machine; those stores become
// PROJECTIONS driven from here. The transition table:
//
//	OK ──OnResolveStart──▶ Acquiring
//	Acquiring ──OnSuccess──▶ OK
//	OK/Acquiring ──OnAuthFailure(IsSignInExpired ∧ class!=Silent)──▶ NeedsAuth(reason)   [indefinite, user-gated]
//	* ──engine.InCooldown──▶ Cooldown          [Silent: until(arm+TTL); else indefinite, STICKY]
//	NeedsAuth ──OnSuccess(probe|silent)──▶ OK                                             [the ONLY exits]
//
// ⚠️ COOLDOWN IS CLASS-SCOPED: TRANSIENT FOR SILENT, STICKY FOR EVERY OTHER CLASS.
//
// This table originally wrote it as `Cooldown(until) [transient, auto-resumes]`. That
// promise did not exist in the code, so it was replaced with an honest STICKY. Now
// the original wording is TRUE AGAIN — but only for Silent, and the
// distinction is the whole design, not a caveat.
//
// The engine stores a per-cluster DEADLINE (execauth/engine_cooldown_state.go), armed
// at LAUNCH by markLaunchCooldown:
//
//   - SILENT class → the deadline is now+CooldownTTL (SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS,
//     default 60s). The gate opens BY ITSELF, so a locked cluster re-enters the
//     validation pass with no click and no banner. That closes the catch-22 this note
//     used to describe: a Silent cluster's owner never becomes NeedsAuth, so its only
//     door out was a successful plugin launch — which the cooldown itself forbade on
//     the background path.
//   - EVERY OTHER CLASS → the deadline is the zero-time FOREVER sentinel, opened only
//     by an explicit clear (a successful background refresh via clearOnSuccess,
//     ProbeCluster success via ClearCooldown, the silent revalidation, or
//     ForgetCluster). This is the original behaviour, kept deliberately and
//     load-bearing: class Unknown covers nebius, tsh, oidc-login and pinniped,
//     Unknown is already allowed to launch in the background, and
//     the cooldown is its ONLY brake. Giving Unknown a TTL returns the
//     browser-popup storm at TTL cadence.
//
// The class decision is made in ONE place — cooldownTTLForClass (exec_resolve.go) — as
// a POSITIVE `== Silent` whitelist. It is NOT made here, and NOT in
// backgroundAcquireAllowed or backgroundPauseReason: those readers heal purely because
// the state beneath them expires. Adding a class term to
// a reader was considered and rejected.
//
// ⚠️ A comment that describes behaviour the code does not have is not a documentation
// defect; it is how a live bug survives a review. If a future change alters the gate's lifetime,
// this block is part of that change, not a follow-up to it.
//
// IsBackgroundPaused(clusterID) == (state is NeedsAuth OR Cooldown). It is the
// read-only predicate every background vector (A1–A7, B1) consults; user-intent
// paths never consult it. The per-cluster
// entry is guarded by ONE mutex (ClusterManager.authStatesMu, cluster.go) — NOT
// an atomic.Bool beside a mutated field; readers enumerated below:
//
//	readers of authStates (RLock):  IsBackgroundPaused
//	writers of authStates (Lock):   OnAuthFailure, OnResolveStart, OnSuccess
//	                                 (all via authStateLocked, which mutates *entry)
//
// Cooldown is a READ-THROUGH of engine.InCooldown, NOT owned here.
// "Timer" is the wrong word for what it reads today:
// see the sticky note on the transition table above.
package kubernetes

import (
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// clusterAuthPhase is the phase component of a ClusterAuthState.
type clusterAuthPhase uint8

const (
	authOK clusterAuthPhase = iota
	authAcquiring
	authNeedsAuth
	// authCooldown is a read-through of engine.InCooldown — NOT an owned timer,
	// and in fact not a timer at all today (the engine holds a sticky flag; see
	// the file header). It is NOT stored as a phase on an entry (the engine owns
	// the cooldown); backgroundPauseReason consults engine.InCooldown
	// directly. The constant exists to name the conceptual state in the table.
	authCooldown
)

// String renders the phase for status-stream / log projection. Covers
// all four named phases so the transition table is self-documenting; authCooldown
// is a read-through (engine.InCooldown) and never stored on an entry, but is named
// here for completeness.
func (p clusterAuthPhase) String() string {
	switch p {
	case authOK:
		return "OK"
	case authAcquiring:
		return "Acquiring"
	case authNeedsAuth:
		return "NeedsAuth"
	case authCooldown:
		return "Cooldown"
	}
	return "Unknown"
}

// ClusterAuthState is the per-cluster auth-state entry. All fields are read and
// written ONLY under ClusterManager.authStatesMu (cluster.go) — there is no
// atomic.Bool flag. `armed` is the fire-once guard:
// once a NeedsAuth episode is entered it stays armed=true until OnSuccess, so a
// re-auth's own in-flight launch cannot re-flip NeedsAuth (recovery-flap).
type ClusterAuthState struct {
	phase  clusterAuthPhase
	reason pbv1.ClusterStatusReason // projected to cluster.Reason; NEEDS_AUTH
	armed  bool                     // NeedsAuth episode already armed
}

// OnAuthFailure flips OK/Acquiring → NeedsAuth ONLY when the failure is a real
// sign-in expiry for a non-Silent class. A plain transient (no sentinel)
// or a Silent class leaves the state unchanged (false-banner avoidance).
// classSilent is ClassifyExecPlugin(exec) == Silent, passed by the caller
// (wired from the backgroundAcquireAllowed class signal). Idempotent
// under the arm guard: a second call while already NeedsAuth is a no-op. Where
// no validator runs, a new episode joins the mark re-check
// (stamp_revalidation.go): nothing else would ever end it there.
func (cm *ClusterManager) OnAuthFailure(clusterID string, signInExpired bool, classSilent bool) {
	if cm == nil {
		return
	}
	if !signInExpired || classSilent {
		return // never flip on a transient or a Silent class
	}
	cm.authStatesMu.Lock()
	st := cm.authStateLocked(clusterID)
	if st.armed { // already in this NeedsAuth episode — fire-once
		cm.authStatesMu.Unlock()
		return
	}
	st.phase = authNeedsAuth
	st.reason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH
	st.armed = true
	cm.authStatesMu.Unlock()
	cm.scheduleStampRevalidation(clusterID)
}

// OnResolveStart marks Acquiring on entry to the eager-resolve single-flight
// (execResolveSF). Pushed on the status stream but never required to
// drive a frontend spinner. Does NOT touch the arm flag, and does
// NOT downgrade an already-armed NeedsAuth episode (a resolve attempt while
// soft-held must not silently look "Acquiring" — the cluster stays NeedsAuth
// until a genuine OnSuccess).
func (cm *ClusterManager) OnResolveStart(clusterID string) {
	if cm == nil {
		return
	}
	cm.authStatesMu.Lock()
	defer cm.authStatesMu.Unlock()
	st := cm.authStateLocked(clusterID)
	if st.phase == authNeedsAuth {
		return // do not downgrade a soft-held episode
	}
	st.phase = authAcquiring
}

// ClearAcquiring neutrally clears a transient Acquiring left by an aborted/superseded
// resolve. It does NOT clear an armed NeedsAuth episode (no-downgrade
// symmetry with OnResolveStart): a soft-held cluster stays red until a genuine
// OnSuccess. Only the supersede-kill (context.Canceled) / build-error paths call
// this, so a reconnect's fresh Do can re-enter Acquiring without the no-downgrade
// guard (OnResolveStart) sticking the cluster red. Goes through authStatesMu,
// never an ad-hoc atomic flag.
func (cm *ClusterManager) ClearAcquiring(clusterID string) {
	if cm == nil {
		return
	}
	cm.authStatesMu.Lock()
	defer cm.authStatesMu.Unlock()
	st := cm.authStateLocked(clusterID)
	if st.phase == authAcquiring {
		st.phase = authOK
	}
}

// OnSuccess clears NeedsAuth/Acquiring → OK on BOTH resume triggers: probe
// (user click) and silent-success. Resets the arm flag so the next
// genuine expiry can flip again.
func (cm *ClusterManager) OnSuccess(clusterID string) {
	if cm == nil {
		return
	}
	cm.authStatesMu.Lock()
	defer cm.authStatesMu.Unlock()
	st := cm.authStateLocked(clusterID)
	st.phase = authOK
	st.reason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
	st.armed = false
}

// Pause reasons reported by backgroundPauseReason — the WHY behind a background
// pause, for the skip log. Values are log-facing strings, not state.
const (
	pauseReasonNeedsAuth = "needs_auth"
	pauseReasonCooldown  = "cooldown"
	// pauseReasonOther is NOT returned by backgroundPauseReason. It is the label
	// the skip accounting (passSkips.add) substitutes when a pause arrives with
	// an EMPTY reason — unreachable today by construction, and that is the
	// point: it is what a future third condition added to backgroundPauseReason
	// without naming itself would show up as, instead of an empty field or a
	// silent mislabel as cooldown.
	pauseReasonOther = "background_paused_other"
)

// backgroundPauseReason is IsBackgroundPaused plus the condition that DECIDED
// the pause, evaluated ONCE.
//
// ⚠️ WHY THE REASON IS NOT A SECOND, SEPARATE READ. The obvious shape — keep
// IsBackgroundPaused at the call site and ask a `whyPaused(id)` helper
// afterwards — races: clearOnSuccess fires from a fork goroutine
// (execauth.Engine.cooldownClosures) and can clear the cooldown between the two
// reads, so the second one would find nothing pausing and report
// pauseReasonOther — i.e. the "this predicate grew a third condition" signal
// would fire spuriously on a perfectly ordinary recovery. Returning the reason
// from the SAME evaluation that decided `paused` makes the label always name a
// condition that was actually true.
//
// The two halves are still not one atomic snapshot (authStatesMu is released
// before killMu is taken, exactly as before) — but that does not matter here:
// whichever half returns true is the half that is reported.
//
// Nil-safe: a nil receiver / unknown cluster → NOT paused, mirroring the
// existing engine!=nil guards. Reads LIVE CM state by clusterID — captures no
// per-session pointer, no stale closure.
func (cm *ClusterManager) backgroundPauseReason(clusterID string) (paused bool, reason string) {
	if cm == nil {
		return false, ""
	}
	cm.authStatesMu.RLock()
	st, ok := cm.authStates[clusterID]
	needsAuth := ok && st.phase == authNeedsAuth
	cm.authStatesMu.RUnlock()
	if needsAuth {
		return true, pauseReasonNeedsAuth
	}
	// Cooldown(until) = read-through of the engine timer.
	if cm.execAuthEngine != nil && cm.execAuthEngine.InCooldown(clusterID) {
		return true, pauseReasonCooldown
	}
	return false, ""
}

// IsBackgroundPaused is the read-only, nil-safe predicate consulted by every
// background vector. NeedsAuth (user-gated) OR Cooldown → paused. A nil
// receiver / unknown cluster → NOT paused (mirrors the existing engine!=nil
// guards). Reads LIVE CM state by clusterID — captures no per-session pointer,
// no stale closure.
//
// Kept as a bool-returning method on purpose: it is injected as a METHOD VALUE
// in several packages (metrics poller, portforward/spdy session config), so its
// signature is load-bearing beyond its direct callers. The body delegates to
// backgroundPauseReason so there is exactly ONE definition of "paused".
func (cm *ClusterManager) IsBackgroundPaused(clusterID string) bool {
	paused, _ := cm.backgroundPauseReason(clusterID)
	return paused
}

// IsNeedsAuth is the read-only, nil-safe NeedsAuth-only predicate.
// It is the FIRST-HALF mirror of IsBackgroundPaused — it returns true ONLY when
// the cluster is user-gated (st.phase == authNeedsAuth), and DELIBERATELY does
// NOT consult execAuthEngine.InCooldown. The dispatch split routes
// NeedsAuth clusters to a reachability-only work-item while Cooldown-only
// clusters keep their full background skip-tick. A nil receiver
// / unknown cluster → false (mirrors the existing guards). Reads LIVE CM state
// by clusterID — captures no per-session pointer, no stale closure.
func (cm *ClusterManager) IsNeedsAuth(clusterID string) bool {
	if cm == nil {
		return false
	}
	cm.authStatesMu.RLock()
	st, ok := cm.authStates[clusterID]
	needsAuth := ok && st.phase == authNeedsAuth
	cm.authStatesMu.RUnlock()
	return needsAuth
}

// authStateLocked returns the entry for clusterID, creating a zero-value (OK,
// unarmed) entry if absent. PRECONDITION: caller holds cm.authStatesMu.Lock().
// The returned pointer is mutated in place under the held lock. Lazily allocates
// the authStates map if a CM was built without going through the constructors
// (test helpers that assemble &ClusterManager{} directly) — a write path must
// never panic on a nil map (nil-safety; production inits it at both ctors).
func (cm *ClusterManager) authStateLocked(clusterID string) *ClusterAuthState {
	if cm.authStates == nil {
		cm.authStates = make(map[string]*ClusterAuthState)
	}
	st, ok := cm.authStates[clusterID]
	if !ok {
		st = &ClusterAuthState{phase: authOK}
		cm.authStates[clusterID] = st
	}
	return st
}
