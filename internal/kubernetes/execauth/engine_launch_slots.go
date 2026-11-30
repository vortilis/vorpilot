// engine_launch_slots.go — bounded concurrency for exec-plugin LAUNCHES.
//
// What this throttles, and what it deliberately does not: NOT the validation
// worker pool: the cheap checks (TCP dial / GET /version) stay
// fully parallel — on the measured desktop kubeconfig 79 of 110 clusters finish in
// ~6s and have no reason to queue. What gets a semaphore is the one expensive
// operation, spawning a process. A Windows trace showed: 25 gke-gcloud-auth-plugin
// (a Python gcloud wrapper) + 6 aws launched at once kept 24-28 live processes for
// 25 seconds and left the WebView renderer ~1/26 of the CPU, so the app window
// appeared 14 seconds after start.
//
// Why a slot is released early (max-hold) — the core design decision.
// Every launch runs under a 300s ctx (engine.interactiveTimeout — GetCredsEager
// ignores the caller's ctx by design). So a slot held for the LIFETIME of a
// launch would let six hung plugins head-of-line-block every other cluster for five
// minutes. That is unacceptable, and it is also unnecessary: the goal is to not
// saturate the CPU, and a plugin's cost is concentrated in its first seconds
// (process spawn, interpreter start, imports). A plugin blocked on a browser or on
// the network costs nothing.
//
// Hence: the slot is held for min(completion, LaunchSlotMaxHold). This converts a
// concurrency cap into an ADMISSION RATE guarantee of >= width/maxHold launches per
// second regardless of how many plugins hang — which is the property that matters,
// because the first frame only needs the first few seconds protected.
//
// The honest cost, so nobody is surprised later: past maxHold the live-process count
// can exceed the width, growing by `width` every maxHold. The ceiling stays small
// (one live launch per Authenticator — the fork single-flights under a.mu — and a
// repeat launch of the same cluster is refused by the cooldown gate), so the worst
// case degrades to today's behaviour, never past it.
package execauth

import (
	"context"
	"sync"
	"time"

	"vortilis.com/vorpilot/pkg/logger"
)

// EngineOption customises a NewEngine call. Variadic rather than positional
// parameters: NewEngine has 2 production callers and 20 test call sites, and a
// sixth positional argument would have meant 22 edits for a feature that only the
// desktop host turns on.
type EngineOption func(*Engine)

// WithMaxConcurrentLaunches caps how many exec-plugin launches may run their
// startup window concurrently. n <= 0 leaves the engine unlimited — no channel is
// allocated, so the default path costs nothing at all (see acquireLaunchSlot).
//
// ⚠️ The n <= 0 clamp lives HERE, not in LifecycleConfig.Validate(): Validate() is
// never called on the embedded path (its one prod caller is
// LoadLifecycleConfigFromEnv), which is exactly the path the desktop host uses.
func WithMaxConcurrentLaunches(n int) EngineOption {
	return func(e *Engine) {
		if n <= 0 {
			e.launchSlots = nil
			return
		}
		e.launchSlots = make(chan struct{}, n)
	}
}

// WithClock injects the engine's clock. Used by the cooldown-TTL
// tests to assert the deadline boundary without a real-time sleep; production never
// calls it, because NewEngine already defaults the field to time.Now.
//
// A nil f is IGNORED rather than stored: a mis-wired option must not be able to leave
// the engine with a nil clock, because every InCooldown read would then panic — on a
// path that is only reached once a cluster is already broken.
//
// ⚠️ HONEST LIMIT — this does NOT make the sign-in-detect tests deterministic.
// armSignInDetectLocked schedules with time.AfterFunc, which is not routed through
// this seam; engine_signin_detect_test.go keeps its real-time small-budget harness.
// The seam exists for the engine-package TTL-boundary unit tests only.
func WithClock(f func() time.Time) EngineOption {
	return func(e *Engine) {
		if f == nil {
			return
		}
		e.now = f
	}
}

// WithLaunchSlotMaxHold sets how long ONE launch may hold a slot. d <= 0 means "hold
// for the whole life of the plugin", which is only legal when there is no limit at
// all — NewEngine rejects the combination (see newEngineWithOptions).
func WithLaunchSlotMaxHold(d time.Duration) EngineOption {
	return func(e *Engine) { e.launchMaxHold = d }
}

// noopRelease is the release func handed back when no slot was taken. It is a
// package-level singleton so the unlimited path (every server deployment and all 20
// test call sites) allocates nothing per launch.
//
// ⚠️ It must stay a no-op FUNCTION rather than a nil the caller has to check: the
// onLaunchDone callback invokes whatever acquireLaunchSlot returned, and a nil there
// would be a panic under the fork's a.mu.
func noopRelease() {}

// acquireLaunchSlot takes a launch slot and returns the func that gives it back.
//
// The returned release is safe to call more than once (sync.Once) and is ALWAYS
// non-nil, including on the not-acquired path — see the invariant on
// Engine.launchSlots about why an unconditional `<-e.launchSlots` in the completion
// callback would be fatal.
//
// ⚠️ It takes a cluster name and a ctx, never an *exec.Cmd. Reading
// cmd.Process/cmd.ProcessState anywhere outside the fork's onLaunchDone path is a
// real data race (caught by -race), and holding a *exec.Cmd here would also
// keep the command and its buffers alive past their registry entry.
func (e *Engine) acquireLaunchSlot(ctx context.Context, contextName string) (release func(), waited time.Duration, ok bool) {
	// Two fast paths, both allocation-free: no limit configured, and a launch that
	// the user is waiting on in person (see priorityAcquire).
	if e.launchSlots == nil || e.hasPriorityAcquire(contextName) {
		return noopRelease, 0, true
	}

	start := time.Now()
	select {
	case e.launchSlots <- struct{}{}:
	case <-ctx.Done():
		// Only reachable on engine shutdown in practice: max-hold guarantees slots
		// keep draining long before the 300s launch deadline.
		return noopRelease, time.Since(start), false
	}
	waited = time.Since(start)

	var once sync.Once
	release = func() { once.Do(func() { <-e.launchSlots }) }

	if e.launchMaxHold > 0 {
		// ⚠️ inner is a SNAPSHOT OF THE VALUE, taken before release is reassigned
		// below. Go closures capture the VARIABLE, so "tidying" either inner() call
		// into release() turns this into unbounded recursion on the timer goroutine —
		// a stack overflow with no frame able to recover it.
		inner := release
		engineCtx := e.engineCtx
		maxHold := e.launchMaxHold
		t := time.AfterFunc(maxHold, func() {
			// This timer is the one engine timer that outlives Shutdown (that path
			// stops signInTimers but knows nothing about these), so it can fire after
			// logger.Close(). Skip the log rather than write into a closed sink.
			if engineCtx.Err() == nil {
				e.log.TypedDebugf(logger.LogTypeAuth,
					"execauth: launch slot force-released after max-hold (cluster=%s, held_ms=%d)",
					contextName, maxHold.Milliseconds())
			}
			inner()
		})
		release = func() {
			t.Stop()
			inner()
		}
	}

	return release, waited, true
}

// beginPriorityAcquire marks a cluster as having a USER-DRIVEN credential resolve in
// flight and returns the func that clears it. Launches made while the mark is set
// bypass the limit entirely.
//
// Why this exists: gke-gcloud-auth-plugin and aws are classified Silent, so an
// explicit reconnect resolves with interactive=false and therefore lands on the SAME
// Never-mode Authenticator as the background sweep. Without a bypass a person's own
// sign-in would queue behind a batch of background launches — in the exact scenario
// this whole change is meant to make faster.
//
// ⚠️ The flag cannot live in the SetNewCmd closure: the fork's SetNewCmd /
// SetOnLaunchDone are set-if-nil, so only the FIRST installLaunchPlumbing's closures
// survive, and they have no idea which resolve is driving them. Hence a counter on
// the engine, keyed by cluster.
//
// ⚠️ Increment and defer belong on ONE line at ONE call site. If they ever drift into
// different branches a cluster keeps priority > 0 forever and its limit disappears
// silently — no log, no error.
func (e *Engine) beginPriorityAcquire(contextName string) func() {
	e.priorityMu.Lock()
	e.priorityAcquires[contextName]++
	e.priorityMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			e.priorityMu.Lock()
			defer e.priorityMu.Unlock()
			// Delete at zero — bounded-growth hygiene + multi-tenancy readiness, the
			// same contract ForgetCluster states for timeoutKills/cooldowns.
			if e.priorityAcquires[contextName]--; e.priorityAcquires[contextName] <= 0 {
				delete(e.priorityAcquires, contextName)
			}
		})
	}
}

// hasPriorityAcquire reports whether a user-driven resolve is in flight for a
// cluster. A mismatched contextName (two kubeconfig contexts sharing one
// Authenticator via an identical server+config cache key) fails SAFE: the bypass
// simply does not apply and the launch queues normally.
func (e *Engine) hasPriorityAcquire(contextName string) bool {
	e.priorityMu.Lock()
	defer e.priorityMu.Unlock()
	return e.priorityAcquires[contextName] > 0
}

// forgetPriorityAcquires drops a cluster's priority state. Called from
// ForgetCluster alongside the other per-cluster maps.
func (e *Engine) forgetPriorityAcquires(contextName string) {
	e.priorityMu.Lock()
	delete(e.priorityAcquires, contextName)
	e.priorityMu.Unlock()
}
