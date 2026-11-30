// engine_cooldown_state.go owns the per-cluster COOLDOWN state machine of the
// execauth Engine — the background-acquire gate and the
// episode marker that is no longer the same thing as the gate.
//
// Two distinct questions live here, and the whole file exists to keep them apart:
//
//   - the GATE (cooldowns, a per-cluster DEADLINE): "may a background launch run for
//     this cluster right now?" Refreshed on every launch, read by
//     backgroundAcquireAllowed and, through backgroundPauseReason, by eleven
//     background vectors. For a Silent-class cluster it expires on its own after
//     CooldownTTL; for every other class it is the zero-time FOREVER sentinel and
//     opens only on an explicit ClearCooldown.
//   - the EPISODE (cooldownGens, a per-cluster generation): "is this cluster still in
//     the same dead-session episode?" Bumped at both boundaries. It is what keeps the
//     detect timer firing once per episode rather than once per TTL, and what
//     makes a stale AfterFunc goroutine harmless.
//
// The fields themselves stay on the Engine struct in engine.go (Go has no partial
// struct declaration); this file owns every method that touches them. All access is
// under killMu, which stays a leaf lock.
package execauth

import (
	"time"

	"vortilis.com/vorpilot/pkg/logger"
)

// markLaunchCooldown arms the per-cluster cooldown at the LAUNCH moment,
// sibling of markTimeoutKill. Called from the SetNewCmd closure BEFORE the plugin
// runs, so a sibling poller's NEXT getCreds (re-queried under the fork's a.mu) sees
// InCooldown==true and bails ErrAcquireDisallowed instantly — capping the live
// browser-tab count at 1 even for the FIRST sibling (not only post-kill siblings).
// Arming at the real exec moment — not at client-build time — is what avoids the
// reused-informer-client gap. All access stays under killMu.
//
// TWO QUESTIONS, NOT ONE. This used to read a single bool to decide both
// "was the gate shut?" and "is this a new episode?". Those coincided only because a
// gate could not open by itself. They are now separate:
//
//   - the GATE is refreshed on EVERY launch, unconditionally, so a relaunch inside a
//     live episode keeps siblings failing fast;
//   - the EPISODE opens only on the gate's clear→shut edge, and freshEpisode is the
//     ONLY value the two once-per-episode consumers below may read.
//
// Reading the gate directly in either consumer is the regression this split exists to
// prevent: once the gate carries a finite TTL it re-opens by itself, so a gate-keyed
// read would re-fire both consumers roughly once per TTL per broken cluster.
//
// The gate deadline is REFRESHED on every launch. ttl <= 0 stores the FOREVER
// sentinel — today's behaviour, and what every non-Silent class gets. A finite ttl
// stores now+ttl. Note wasGated is the PREDICATE, not "is the key present": an
// EXPIRED entry is still in the map, and treating it as gated would suppress the
// fresh-episode WARN and the detect re-arm for exactly the relaunch that opens a new
// episode after a lapse.
func (e *Engine) markLaunchCooldown(contextName string, ttl time.Duration) {
	e.killMu.Lock()
	defer e.killMu.Unlock()

	wasGated := e.inCooldownLocked(contextName)
	if ttl <= 0 {
		e.cooldowns[contextName] = time.Time{}
	} else {
		e.cooldowns[contextName] = e.now().Add(ttl)
	}

	freshEpisode := !wasGated
	if freshEpisode {
		e.cooldownGens[contextName]++
	}

	// Log the EPISODE, not the launch. This used to fire TypedError on every
	// launch — including re-launches inside an already-open episode — which made a
	// startup on a large kubeconfig emit dozens of ERROR lines for an entirely
	// routine event, and duplicated the launch-start marker in the SetNewCmd
	// closure. A fresh episode is the real signal: a cluster's session just died.
	// Warn, so it still reaches a production INFO log; per-launch detail is Debug.
	//
	// This MUST stay keyed on freshEpisode — that is, on the gate as
	// read BEFORE the write above. Never on key-presence (an expired entry is still in
	// the map) and never on a re-read after the write (always shut). What the key buys
	// is suppression of the PER-LAUNCH re-emission: the probe, user and forced-pass
	// routes are not gated, so several launches can land inside ONE open episode, and
	// a per-launch line already had to be deleted because it fired on every one of them — roughly 18
	// lines/minute on the reported 9-locked-cluster kubeconfig.
	//
	// ⚠️ IT DOES NOT MAKE THE LINE RARER THAN ONCE PER TTL, and no comment here should
	// claim otherwise. A lapsed finite gate IS a fresh episode by construction, so a
	// broken SILENT cluster re-emits this once per open gate. MEASURED (in a
	// live desktop run): that is once per TWO passes for an IDLE cluster — the gate is
	// armed from inside a pass and lapses just after the next one has already sorted
	// its buckets, so that pass skips and only the following one takes it. Flat 120s
	// cadence on a 60s TTL, i.e. about 4.5 lines/minute on the 9-locked-cluster
	// kubeconfig, not the 9 this comment used to claim. A SUBSCRIBED cluster is the
	// upper bound at roughly one per minute, because its informer re-mints on its own
	// cadence rather than the pass's. That residual is an ACCEPTED cost; the
	// episode split does not remove it. Every non-Silent class gets ttl <= 0, so for
	// them the line stays once per episode.
	if freshEpisode {
		e.log.TypedWarnf(logger.LogTypeAuth,
			"execauth: sign-in episode started — cooldown armed, siblings fail-fast until success (cluster=%s)", contextName)
	}

	// Early-detect: arm the detect timer ONLY on a fresh EPISODE, NOT on every
	// launch. Re-launches within the same open episode — crucially the user's
	// explicit ProbeCluster re-auth, whose own exec launch re-enters here while the
	// cluster is still soft-held — must NOT re-arm the timer: a re-arm would re-fire
	// SoftHoldOnSignInExpired ~budget later and re-suspend/re-red the cluster
	// mid-recovery (observed regression: suspend↔resume flapping, the pods
	// subscription never settling). The episode ends at ClearCooldown, after which
	// the NEXT launch opens a NEW episode.
	if freshEpisode {
		e.armSignInDetectLocked(contextName, e.cooldownGens[contextName])
	}
}

// armSignInDetectLocked schedules the EARLY sign-in-expiry detect timer for one
// cluster. PRECONDITION: caller holds killMu. No-op when the detector is unwired
// (onSignInExpired == nil — tests / embedded). Re-arm supersedes any prior timer
// (Stop is a no-op on an already-fired one). The timer fires after the detect budget
// (nonInteractiveTimeout) and invokes onSignInExpired OUTSIDE killMu — the callback
// takes informer/CM locks and never execauth killMu, so there is no inversion. The
// fired timer stays in signInTimers until a lifecycle op (re-arm / ClearCooldown /
// ForgetCluster / Shutdown) clears it — bounded by cluster count.
//
// WHAT THE TIMER RE-CHECKS, AND WHY IT IS NOT THE GATE.
//
// It used to re-read the raw cooldown map and ask "is the gate still shut?". Once the
// gate carries a finite TTL that question answers the wrong thing: a TTL shorter than
// the detect budget lets the gate lapse before the timer fires, the timer reads "not
// gated", and the early detect silently stops working in exactly the case it
// exists for — a dead session that never recovered. A lapsed TTL is not evidence of
// recovery; only ClearCooldown is. The default numbers (TTL 60s, budget 5s) hide this,
// so no test run would have caught it.
//
// So the timer compares the EPISODE generation it was armed for against the live one.
// A mismatch means the episode this timer belongs to has already ended — recovery
// happened, or a newer timer owns a newer episode. That also closes a race t.Stop()
// cannot: an AfterFunc goroutine already past its Stop() and blocked on killMu
// proceeds anyway, and without the generation it would fire for a dead episode.
func (e *Engine) armSignInDetectLocked(contextName string, gen uint64) {
	if e.onSignInExpired == nil {
		return
	}
	if t := e.signInTimers[contextName]; t != nil {
		t.Stop()
	}
	e.signInTimers[contextName] = time.AfterFunc(e.nonInteractiveTimeout, func() {
		e.killMu.Lock()
		sameEpisode := e.cooldownGens[contextName] == gen
		cb := e.onSignInExpired
		e.killMu.Unlock()
		if sameEpisode && cb != nil {
			cb(contextName)
		}
	})
}

// inCooldownLocked is THE gate predicate. PRECONDITION: caller holds killMu.
//
// ONE definition, deliberately: under a deadline map "the key is present" and "the
// gate is shut" stopped being the same question, and the arm path needs the answer
// while already holding killMu (calling InCooldown there would self-deadlock). Two
// copies of this comparison would drift, and the drift would be invisible — both
// copies compile and both look right.
//
// Three states, keep them straight:
//   - key absent          → not gated;
//   - zero time.Time      → FOREVER, shut until an explicit ClearCooldown. This is
//     the original behaviour, what every non-Silent class gets,
//     and what ArmCooldownForTest arms;
//   - non-zero time.Time  → shut until that instant, on the injected clock.
func (e *Engine) inCooldownLocked(contextName string) bool {
	deadline, gated := e.cooldowns[contextName]
	if !gated {
		return false
	}
	if deadline.IsZero() {
		return true
	}
	return e.now().Before(deadline)
}

// InCooldown reports whether contextName's background-acquire GATE is shut right now.
// NON-consuming (contrast LastKillWasTimeout). nil-safe is the CALLER's job
// (cm.execAuthEngine may be nil in embedded mode / non-exec CMs).
//
// The stored value is a DEADLINE, not a flag, so for a Silent-class cluster
// this can flip back to false WITHOUT any explicit clear — which is the entire point
// of the variant: every reader downstream (backgroundAcquireAllowed,
// backgroundPauseReason and its eleven consumers, bucket-sort arm 4) heals on its own,
// with no edit to any of them.
func (e *Engine) InCooldown(contextName string) bool {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	return e.inCooldownLocked(contextName)
}

// ClearCooldown ENDS THE EPISODE for one cluster: it opens the gate, bumps the episode
// generation and cancels the pending detect timer. All three together, because
// they are one event — "this cluster recovered". Called on ProbeCluster success (the
// user re-authenticated) and from the fork's clearOnSuccess closure on a silent-success
// refresh; ForgetCluster is the only other route that drops the state. nil-safe is the
// caller's job.
//
// DO NOT ADD A CONDITION HERE. The TTL is safe precisely because it
// is a MONOTONE RELAXATION of a previously infinite gate: the shut window goes from
// "arm → explicit clear" to "arm → min(clear, arm+TTL)" — strictly a subset — with this
// function untouched. That is the entire argument that the TTL can only make a
// re-mint arrive EARLIER than it would have, never later. (The two do NOT sit on separate
// axes: they compose serially inside one getCreds, cache exit then
// gate. The relaxation is the whole proof.) Any change that makes ClearCooldown
// fire less often, later, or conditionally breaks it and must be re-argued from scratch.
func (e *Engine) ClearCooldown(contextName string) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	delete(e.cooldowns, contextName)
	e.cooldownGens[contextName]++
	e.stopSignInTimerLocked(contextName)
}

// stopSignInTimerLocked stops + drops the per-cluster detect timer. PRECONDITION:
// caller holds killMu. A silent-success / ProbeCluster ClearCooldown thereby cancels a
// pending early soft-hold (the refresh succeeded → no sign-in needed). Idempotent.
func (e *Engine) stopSignInTimerLocked(contextName string) {
	if t := e.signInTimers[contextName]; t != nil {
		t.Stop()
		delete(e.signInTimers, contextName)
	}
}

// ArmCooldownForTest puts contextName into cooldown WITHOUT a real launch, so
// cross-package tests (the kubernetes backgroundAcquireAllowed gate) can exercise the
// gated branch without spawning a subprocess. TEST-ONLY — production arms on-LAUNCH
// via markLaunchCooldown, never via markTimeoutKill.
//
// It arms with the FOREVER sentinel (the zero time.Time), so "arm it
// and leave it there" survives the deadline type change and all EIGHT call sites keep
// their meaning with zero edits at any of them. Making this arm EXPIRE would have
// silently turned eight existing tests time-dependent — the kind of change that leaves
// a suite green today and flaky on a slow CI box six months from now. A test that
// genuinely wants the expiring flavour should add ArmCooldownForTestWithTTL rather
// than redefine this one.
func (e *Engine) ArmCooldownForTest(contextName string) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.cooldowns[contextName] = time.Time{}
}
