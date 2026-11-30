// engine_signin_detect_test.go — unit coverage for the EARLY sign-in-expiry
// detect timer. markLaunchCooldown arms a per-cluster
// time.AfterFunc(nonInteractiveTimeout); if the cooldown is STILL armed when it fires
// (a healthy silent refresh would have cleared it via ClearCooldown first), the engine
// invokes the SetOnSignInExpired callback so Scout soft-holds + reds the cluster
// ~budget after expiry — instead of waiting for the data-plane RPC blocked behind the
// in-flight 300s launch. ClearCooldown / ForgetCluster / Shutdown cancel a pending
// timer. nil callback (detector unwired) schedules nothing. Real-time (small budgets),
// matching the package's no-fake-clock harness; the callback sends to a buffered
// channel so the timer goroutine stays -race-clean.
package execauth

import (
	"testing"
	"time"
)

// TestSignInDetect_FiresWhenCooldownStaysArmed: arm via markLaunchCooldown, never clear,
// expect exactly ONE callback with the cluster id after the detect budget.
func TestSignInDetect_FiresWhenCooldownStaysArmed(t *testing.T) {
	e := newTestEngine(t, time.Second, 20*time.Millisecond)
	fired := make(chan string, 4)
	e.SetOnSignInExpired(func(c string) { fired <- c })

	e.markLaunchCooldown("dead-cluster", 0)

	select {
	case got := <-fired:
		if got != "dead-cluster" {
			t.Fatalf("detector fired for %q, want dead-cluster", got)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("detector did not fire within budget+slack")
	}

	// Must NOT fire again (one-shot per arm).
	select {
	case x := <-fired:
		t.Fatalf("detector fired twice (spurious): %q", x)
	case <-time.After(80 * time.Millisecond):
	}
}

// TestSignInDetect_ClearCooldownCancels: a silent-success/ProbeCluster ClearCooldown
// before the budget must STOP the timer (no red flicker on a healthy refresh).
func TestSignInDetect_ClearCooldownCancels(t *testing.T) {
	e := newTestEngine(t, time.Second, 60*time.Millisecond)
	fired := make(chan string, 4)
	e.SetOnSignInExpired(func(c string) { fired <- c })

	e.markLaunchCooldown("healthy-cluster", 0)
	e.ClearCooldown("healthy-cluster") // refresh succeeded < budget

	select {
	case x := <-fired:
		t.Fatalf("ClearCooldown must cancel the detect timer, but it fired: %q", x)
	case <-time.After(150 * time.Millisecond): // > budget
	}
}

// TestSignInDetect_FireOncePerEpisode: re-launches WITHIN the same still-armed
// cooldown episode do NOT re-arm the timer (it fires exactly once) — this is the
// regression guard: the user's ProbeCluster re-auth re-enters markLaunchCooldown while
// the cluster is still soft-held, and a re-arm would re-fire the soft-hold mid-recovery
// (suspend↔resume flapping). After a ClearCooldown, the NEXT launch is a fresh arm for a
// new episode and fires again.
func TestSignInDetect_FireOncePerEpisode(t *testing.T) {
	e := newTestEngine(t, time.Second, 40*time.Millisecond)
	fired := make(chan string, 8)
	e.SetOnSignInExpired(func(c string) { fired <- c })

	// Episode 1: first launch arms; subsequent launches in the SAME armed episode
	// (e.g. the user's ProbeCluster re-auth launch) must NOT re-arm.
	e.markLaunchCooldown("ep-cluster", 0)
	e.markLaunchCooldown("ep-cluster", 0) // re-launch, cooldown already armed → no re-arm
	e.markLaunchCooldown("ep-cluster", 0)

	select {
	case <-fired:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("detector did not fire on the fresh arm")
	}
	select {
	case x := <-fired:
		t.Fatalf("fire-once-per-episode violated — re-launch re-armed, fired again: %q", x)
	case <-time.After(100 * time.Millisecond):
	}

	// Episode 2: recovery cleared the cooldown; a fresh launch re-arms and fires again.
	e.ClearCooldown("ep-cluster")
	e.markLaunchCooldown("ep-cluster", 0)
	select {
	case <-fired:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("detector did not re-arm for a new episode after ClearCooldown")
	}
}

// TestSignInDetect_ShutdownCancels: Shutdown stops pending detect timers (no
// fire-after-teardown).
func TestSignInDetect_ShutdownCancels(t *testing.T) {
	e := newTestEngine(t, time.Second, 60*time.Millisecond)
	fired := make(chan string, 4)
	e.SetOnSignInExpired(func(c string) { fired <- c })

	e.markLaunchCooldown("shutdown-cluster", 0)
	e.Shutdown()

	select {
	case x := <-fired:
		t.Fatalf("Shutdown must stop pending detect timers, but it fired: %q", x)
	case <-time.After(150 * time.Millisecond):
	}
}

// TestSignInDetect_NilCallbackSchedulesNothing: with no SetOnSignInExpired wiring the
// detector is disabled — markLaunchCooldown still arms the cooldown but schedules no
// timer and never panics.
func TestSignInDetect_NilCallbackSchedulesNothing(t *testing.T) {
	e := newTestEngine(t, time.Second, 10*time.Millisecond)

	e.markLaunchCooldown("no-detector", 0)
	if !e.InCooldown("no-detector") {
		t.Fatal("cooldown must still arm even when the detector is unwired")
	}
	time.Sleep(40 * time.Millisecond) // > budget — must not panic / fire anything

	// Re-arm + clear stay safe with a nil detector.
	e.markLaunchCooldown("no-detector", 0)
	e.ClearCooldown("no-detector")
	if e.InCooldown("no-detector") {
		t.Fatal("ClearCooldown must drop the cooldown")
	}
}

// TestSignInDetect_ForgetClusterCancels: cluster removal prunes a pending detect timer.
func TestSignInDetect_ForgetClusterCancels(t *testing.T) {
	e := newTestEngine(t, time.Second, 60*time.Millisecond)
	fired := make(chan string, 4)
	e.SetOnSignInExpired(func(c string) { fired <- c })

	e.markLaunchCooldown("gone-cluster", 0)
	e.ForgetCluster("gone-cluster")

	select {
	case x := <-fired:
		t.Fatalf("ForgetCluster must stop the detect timer, but it fired: %q", x)
	case <-time.After(150 * time.Millisecond):
	}
}

// TestSignInDetect_LapsedGateDoesNotReopenTheEpisode: when a finite TTL lapses with no
// ClearCooldown, the cluster has NOT recovered — nothing succeeded, the deadline merely
// passed. So the detector must still fire for the ORIGINAL episode.
//
// This is the case a naive TTL breaks in the invisible direction: if the timer body
// re-read the GATE instead of the episode, a TTL shorter than the detect budget would
// make it read "not armed" and skip the callback entirely — the early detect silently off, with the
// default numbers (TTL 60s, budget 5s) hiding it from every test run.
func TestSignInDetect_LapsedGateDoesNotReopenTheEpisode(t *testing.T) {
	e := newTestEngine(t, time.Second, 60*time.Millisecond)
	fired := make(chan string, 8)
	e.SetOnSignInExpired(func(c string) { fired <- c })

	// A TTL far shorter than the detect budget: the gate lapses long before the timer.
	e.markLaunchCooldown("lapse-cluster", 5*time.Millisecond)

	select {
	case <-fired:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("the detector must fire for the original episode even though the gate lapsed first")
	}
}

// TestSignInDetect_StaleTimerFromOldEpisodeDoesNotFire: a timer armed for episode N must
// not fire once that episode has ended, even if it was already past its Stop(). t.Stop()
// cannot un-schedule an AfterFunc goroutine that has already fired and is blocked on
// killMu; the generation comparison is what makes that goroutine a no-op.
//
// Constructed by arming and then clearing, which ends episode N, stops the timer and
// bumps the generation. Any fire arriving in the window below could only come from the
// ended episode's timer.
func TestSignInDetect_StaleTimerFromOldEpisodeDoesNotFire(t *testing.T) {
	e := newTestEngine(t, time.Second, 40*time.Millisecond)
	fired := make(chan string, 8)
	e.SetOnSignInExpired(func(c string) { fired <- c })

	e.markLaunchCooldown("stale-cluster", 0)
	e.ClearCooldown("stale-cluster") // episode N ends: gate dropped, generation bumped

	select {
	case c := <-fired:
		t.Fatalf("a cleared episode must not fire the detector: %q", c)
	case <-time.After(200 * time.Millisecond):
	}

	// ⚠️ The block above does NOT reach the generation comparison, and pretending it
	// does would make this case vacuous. ClearCooldown calls
	// stopSignInTimerLocked, and that Stop() WINS here — the timer had not fired yet,
	// so nothing was ever scheduled to arrive and the assertion holds even if the
	// comparison is deleted outright. Verified: mutating the timer body to
	// `sameEpisode := true` leaves the block above GREEN.
	//
	// The real contract is the goroutine Stop() CANNOT catch — one already past its
	// Stop() and blocked on killMu. That race is not reproducible on demand, so drive
	// the same code path deterministically instead: arm a timer for a generation that
	// is not live and never will be. Nothing but the comparison can suppress it, so
	// this half DOES go red under `sameEpisode := true`.
	e.killMu.Lock()
	staleGen := e.cooldownGens["stale-cluster"] + 99
	e.armSignInDetectLocked("stale-cluster", staleGen)
	e.killMu.Unlock()

	select {
	case c := <-fired:
		t.Fatalf("a timer armed for a dead episode generation must not fire: %q", c)
	case <-time.After(200 * time.Millisecond):
	}
}
