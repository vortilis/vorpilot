// engine_cooldown_state_safety_test.go — the STATE-SAFETY half of the cooldown
// state machine, as opposed to engine_cooldown_test.go's BEHAVIOUR half.
//
// The cooldown TTL turned one guarded map[string]bool into two pieces of shared mutable state —
// a deadline map and an episode generation counter — both read and written under killMu
// from three different goroutines: the caller, the fork's SetNewCmd closure, and the
// detect-timer AfterFunc. Behaviour tests exercise the state machine one call at a time and
// would stay green through a lock that was dropped, a map that was forgotten in
// ForgetCluster, or an option that left the clock nil. What is pinned here:
//
//   - the shape ArmCooldownForTest arms (the FOREVER sentinel), on which eight
//     cross-package call sites silently depend;
//   - that ForgetCluster drops EVERY per-cluster map, not only the two the TTL added;
//   - that concurrent gate/episode access is race-free and leaves no residue;
//   - that WithClock cannot leave the engine with a nil clock.
//
// Pure in-memory state — no subprocess, no transport. Run with -race for the third one
// to mean anything.
package execauth

import (
	"context"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// TestEngine_Cooldown_ArmForTestIsStickyOnTheClock pins the sticky arm as
// an executable assertion.
//
// ArmCooldownForTest has EIGHT call sites across two packages and one integration
// package, and every one of them means "put this cluster in cooldown and leave it there"
// — none passes a duration and none advances a clock. The TTL change kept them all working, with
// zero edits, by arming the FOREVER sentinel (the zero time.Time) rather than
// now+CooldownTTL. That decision is what keeps those sites safe by design,
// and until now nothing failed if it were reversed: the eight sites would still
// compile, still pass on a fast machine, and start flaking on a loaded CI box once the
// gap between arm and assertion crossed the TTL.
//
// ⚠️ MUTATION-VERIFIED. Mutation: make ArmCooldownForTest store `e.now().Add(time.Minute)`
// instead of `time.Time{}`. This case goes RED at the post-advance assertion; nothing
// else in the repository goes red.
func TestEngine_Cooldown_ArmForTestIsStickyOnTheClock(t *testing.T) {
	e, clk := newClockedTestEngine(t)
	const c = "sticky-test-arm-cluster"

	e.ArmCooldownForTest(c)
	if !e.InCooldown(c) {
		t.Fatalf("ArmCooldownForTest must gate %q immediately", c)
	}

	// Far beyond any TTL an operator could configure.
	clk.Advance(72 * time.Hour)
	if !e.InCooldown(c) {
		t.Fatalf("ArmCooldownForTest must arm the FOREVER sentinel — it has become " +
			"time-dependent, and the eight call sites that only ever say 'arm it and " +
			"leave it there' are now flaky rather than deterministic")
	}

	// The one door out is still the explicit clear, exactly as for a non-Silent class.
	e.ClearCooldown(c)
	if e.InCooldown(c) {
		t.Fatalf("ClearCooldown must open a test-armed gate")
	}
}

// TestEngine_Cooldown_ForgetDropsEveryPerClusterMap is the bounded-growth contract for
// the WHOLE engine, not just for the two maps the TTL added.
//
// engine_cooldown_test.go's ForgetDropsEpisodeGeneration covers cooldowns + cooldownGens.
// ForgetCluster owns four more per-cluster structures across three different mutexes
// (killMu, priorityMu, signMu), and the failure mode of missing one is invisible: the
// suite stays green, nothing errors, and a long-running multi-tenant process leaks one
// entry per removed cluster forever. The TTL change added a map to this function, which is exactly
// the moment such a list stops being complete.
//
// ⚠️ MUTATION-VERIFIED, per line. Deleting any single line of ForgetCluster's body
// (`delete(e.timeoutKills…)`, `delete(e.cooldowns…)`, `delete(e.cooldownGens…)`,
// `e.stopSignInTimerLocked(…)`, `e.forgetPriorityAcquires(…)`, `delete(e.liveLaunches…)`)
// reddens this case on the corresponding line and on no other.
func TestEngine_Cooldown_ForgetDropsEveryPerClusterMap(t *testing.T) {
	// A long non-interactive budget so the detect timer is armed but never fires during
	// the case — this is about the timer being DROPPED, not about it firing.
	e := newTestEngine(t, 300*time.Second, 300*time.Second)
	const c = "forget-everything-cluster"

	// onSignInExpired must be wired or armSignInDetectLocked is a no-op and signInTimers
	// stays empty — the precondition below would then pass vacuously.
	e.SetOnSignInExpired(func(string) {})

	// timeoutKills
	e.markTimeoutKill(c)
	// cooldowns + cooldownGens + signInTimers
	e.markLaunchCooldown(c, 0)
	// priorityAcquires — the release func is deliberately dropped, so the counter stays
	// above zero and ForgetCluster is the only thing that can drop the key.
	e.beginPriorityAcquire(c)
	// liveLaunches
	e.registerLaunch(c, func() {}, "aws", exec.Command("true"))

	// Precondition: every structure genuinely holds an entry, so that a green run below
	// cannot mean "it was never populated".
	e.killMu.Lock()
	_, hadKill := e.timeoutKills[c]
	_, hadGate := e.cooldowns[c]
	_, hadGen := e.cooldownGens[c]
	_, hadTimer := e.signInTimers[c]
	e.killMu.Unlock()
	e.signMu.Lock()
	_, hadLaunch := e.liveLaunches[c]
	e.signMu.Unlock()
	if !hadKill || !hadGate || !hadGen || !hadTimer || !hadLaunch || !e.hasPriorityAcquire(c) {
		t.Fatalf("precondition: every per-cluster structure must hold an entry "+
			"(kill=%v gate=%v gen=%v timer=%v launch=%v priority=%v)",
			hadKill, hadGate, hadGen, hadTimer, hadLaunch, e.hasPriorityAcquire(c))
	}

	e.ForgetCluster(c)

	e.killMu.Lock()
	_, kill := e.timeoutKills[c]
	_, gate := e.cooldowns[c]
	_, gen := e.cooldownGens[c]
	_, timer := e.signInTimers[c]
	e.killMu.Unlock()
	e.signMu.Lock()
	_, launch := e.liveLaunches[c]
	e.signMu.Unlock()

	if kill {
		t.Fatalf("ForgetCluster left timeoutKills[%q] behind", c)
	}
	if gate {
		t.Fatalf("ForgetCluster left the cooldown deadline for %q behind", c)
	}
	if gen {
		t.Fatalf("ForgetCluster left the episode generation for %q behind — a re-added "+
			"cluster would inherit a stale generation an in-flight timer could still match", c)
	}
	if timer {
		t.Fatalf("ForgetCluster left the detect timer for %q behind", c)
	}
	if launch {
		t.Fatalf("ForgetCluster left liveLaunches[%q] behind", c)
	}
	if e.hasPriorityAcquire(c) {
		t.Fatalf("ForgetCluster left the priority counter for %q behind — that "+
			"cluster's launch cap is now disabled for the life of the process", c)
	}
}

// TestEngine_Cooldown_ConcurrentGateAndEpisodeAccess drives every mutator and reader of
// the deadline map and the episode counter from parallel goroutines, on a clock that a
// further goroutine advances underneath them.
//
// The TTL change replaced a bool with a deadline that is COMPARED against e.now() on the read
// path, so a read now dereferences the clock while an arm writes the map. All of it must
// stay under killMu; a single unguarded access is a data race that no behaviour test can
// see, because every one of them is sequential.
//
// This case asserts no outcome beyond "no panic, no residue" — it is a -race probe, and
// saying so is honest. It is NOT a substitute for the deterministic boundary cases in
// engine_cooldown_test.go.
//
// ⚠️ MUTATION-VERIFIED (under -race). Mutation: drop the killMu Lock/Unlock pair from
// InCooldown. `go test -race -run TestEngine_Cooldown_ConcurrentGateAndEpisodeAccess`
// reports a WARNING: DATA RACE between InCooldown's map read and markLaunchCooldown's
// write, and the case FAILS. Without -race it passes — which is the reason the doc
// says so out loud.
func TestEngine_Cooldown_ConcurrentGateAndEpisodeAccess(t *testing.T) {
	e, clk := newClockedTestEngine(t)
	e.SetOnSignInExpired(func(string) {})

	clusters := []string{"race-a", "race-b", "race-c"}

	const rounds = 200
	var wg sync.WaitGroup
	start := make(chan struct{})

	worker := func(fn func(c string)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < rounds; i++ {
				fn(clusters[i%len(clusters)])
			}
		}()
	}

	worker(func(c string) { e.markLaunchCooldown(c, 60*time.Second) })
	worker(func(c string) { e.markLaunchCooldown(c, 0) })
	worker(func(c string) { _ = e.InCooldown(c) })
	worker(func(c string) { e.ClearCooldown(c) })
	worker(func(c string) { e.ArmCooldownForTest(c) })
	worker(func(c string) { e.ForgetCluster(c) })
	worker(func(string) { clk.Advance(time.Second) })

	close(start)
	wg.Wait()

	// Bounded growth survives the storm: after forgetting every cluster the maps the
	// episode split introduced hold nothing.
	for _, c := range clusters {
		e.ForgetCluster(c)
	}
	e.killMu.Lock()
	gates, gens := len(e.cooldowns), len(e.cooldownGens)
	e.killMu.Unlock()
	if gates != 0 || gens != 0 {
		t.Fatalf("after ForgetCluster on every cluster the state must be empty, "+
			"got %d gate(s) and %d episode generation(s)", gates, gens)
	}
}

// TestEngine_Cooldown_WithClockNilIsIgnored pins the option's nil guard.
//
// The clock is dereferenced on every gate READ, i.e. on a path only reached once a
// cluster is already broken — so an engine constructed with a nil clock would pass every
// happy-path test in the repository and panic in production, at the worst possible
// moment, for the very clusters this issue exists to rescue. WithClock therefore IGNORES
// a nil f rather than storing it.
//
// ⚠️ MUTATION-VERIFIED. Mutation: remove the `if f == nil { return }` guard from
// WithClock. This case then panics with a nil pointer dereference inside InCooldown and
// FAILS; no other case in the package is affected, because no other caller passes nil.
func TestEngine_Cooldown_WithClockNilIsIgnored(t *testing.T) {
	e := NewEngine(context.Background(), 300*time.Second, 30*time.Second, time.Second,
		noopLogger{}, WithClock(nil))
	const c = "nil-clock-cluster"

	e.markLaunchCooldown(c, 60*time.Second)
	if !e.InCooldown(c) {
		t.Fatalf("a finite arm must gate %q — WithClock(nil) must leave NewEngine's "+
			"time.Now default in place, not overwrite it", c)
	}

	// And the default clock is the real one, so a FOREVER arm still behaves.
	e.markLaunchCooldown(c, 0)
	if !e.InCooldown(c) {
		t.Fatalf("the FOREVER sentinel must gate %q on the default clock too", c)
	}
}
