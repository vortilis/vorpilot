// engine_cooldown_test.go — unit coverage for the behavioral-gate cooldown
// (armed on-LAUNCH, not on the timeout-kill), split
// into two questions that used to be one bool:
//
//   - the GATE — "may a background launch run right now?" Stored as a per-cluster
//     DEADLINE. The zero time.Time is the FOREVER sentinel: shut until an explicit
//     ClearCooldown, which is what every NON-Silent class gets and what every case in
//     this file exercises by passing ttl=0. The finite-deadline boundary is covered by
//     the TTL cases (newClockedTestEngine), not by these.
//   - the EPISODE — "is this cluster still in the same dead-session episode?" A
//     per-cluster generation, ended by ClearCooldown.
//
// markLaunchCooldown arms the gate at the LAUNCH moment (the SetNewCmd closure);
// markTimeoutKill NO LONGER arms it (the kill fires at the uniform 300s ceiling, too
// late to cap a per-tick storm) — it keeps only the one-shot timeoutKills marker.
// InCooldown reads without consuming. A silent-success refresh and ProbeCluster success
// (ClearCooldown) end the episode; ForgetCluster prunes everything. Per-cluster, no
// cross-talk. Pure in-memory state — no subprocess, no transport.
package execauth

import (
	"context"
	"sync"
	"testing"
	"time"
)

// ttlClock is a manually-advanced clock for the TTL-boundary cases. It is
// mutex-guarded because the engine reads e.now() under killMu on one goroutine while
// the test advances it on another; an unguarded time.Time field would trip -race even
// though the cases below are sequential.
//
// NOT named fakeClock: exec_reaper_test.go:29 already owns that name in this package,
// and its version is deliberately different — unguarded and with no Advance, because
// the reaper cases never mutate it from a second goroutine. Reusing it here would
// reintroduce the data race this type exists to avoid.
type ttlClock struct {
	mu sync.Mutex
	t  time.Time
}

func newTTLClock() *ttlClock {
	return &ttlClock{t: time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *ttlClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *ttlClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// newClockedTestEngine is newTestEngine plus an injected clock. Detect budgets stay
// generous so no case below accidentally depends on the detect-timer AfterFunc, which is NOT
// routed through this seam and stays on the real clock.
func newClockedTestEngine(t *testing.T) (*Engine, *ttlClock) {
	t.Helper()
	clk := newTTLClock()
	e := NewEngine(context.Background(), 300*time.Second, 30*time.Second, time.Second, noopLogger{}, WithClock(clk.Now))
	return e, clk
}

// TestEngine_Cooldown_TTLExpiresOnTheInjectedClock is the TTL boundary: a finite
// TTL gates until its deadline and opens by itself afterwards, with no ClearCooldown
// and no real-time sleep. This is the case the clock seam exists for.
func TestEngine_Cooldown_TTLExpiresOnTheInjectedClock(t *testing.T) {
	e, clk := newClockedTestEngine(t)
	const c = "ttl-cluster"

	e.markLaunchCooldown(c, 60*time.Second)
	if !e.InCooldown(c) {
		t.Fatalf("a fresh finite arm must gate %q", c)
	}

	clk.Advance(59 * time.Second)
	if !e.InCooldown(c) {
		t.Fatalf("the gate must still hold one second before its deadline")
	}

	// AT the deadline the gate is already open: the predicate is now().Before(deadline),
	// strictly. Pinned so a rewrite to !After() is caught rather than absorbed.
	clk.Advance(time.Second)
	if e.InCooldown(c) {
		t.Fatalf("the gate must be open AT the deadline, not one tick later")
	}
}

// TestEngine_Cooldown_RelaunchRefreshesGateNotEpisode: a relaunch INSIDE a live episode
// extends the gate deadline but must NOT open a new episode. The two questions used to
// share one bool; if they are re-conflated, the once-per-episode WARN and the
// fire-once-per-episode contract both regress, and neither shows up as a compile error.
func TestEngine_Cooldown_RelaunchRefreshesGateNotEpisode(t *testing.T) {
	e, clk := newClockedTestEngine(t)
	const c = "refresh-cluster"

	e.markLaunchCooldown(c, 60*time.Second)
	e.killMu.Lock()
	gen1 := e.cooldownGens[c]
	e.killMu.Unlock()

	clk.Advance(30 * time.Second)
	e.markLaunchCooldown(c, 60*time.Second)

	e.killMu.Lock()
	gen2 := e.cooldownGens[c]
	e.killMu.Unlock()
	if gen2 != gen1 {
		t.Fatalf("a relaunch inside a live episode must not bump the generation: %d → %d", gen1, gen2)
	}

	// The GATE, in contrast, was refreshed: 70s after the first arm the original
	// deadline would have lapsed, but the second arm pushed it out to 30+60.
	clk.Advance(40 * time.Second)
	if !e.InCooldown(c) {
		t.Fatalf("the relaunch must have refreshed the gate deadline")
	}
}

// TestEngine_Cooldown_ZeroTTLNeverExpires pins the FOREVER sentinel: ttl <= 0 stores the
// zero time.Time and the gate stays shut no matter how far the clock moves. This is what
// every NON-Silent class gets (gateForIntent hands them 0), so it is the guarantee that
// class Unknown — nebius, tsh, oidc-login, pinniped — keeps its
// original behaviour and cannot storm at TTL cadence.
func TestEngine_Cooldown_ZeroTTLNeverExpires(t *testing.T) {
	e, clk := newClockedTestEngine(t)
	const c = "sticky-cluster"

	e.markLaunchCooldown(c, 0)
	clk.Advance(24 * time.Hour)
	if !e.InCooldown(c) {
		t.Fatalf("ttl=0 is the FOREVER sentinel — %q must still be gated a day later", c)
	}

	e.ClearCooldown(c)
	if e.InCooldown(c) {
		t.Fatalf("an explicit ClearCooldown is the only door out of the FOREVER gate")
	}
}

// TestEngine_Cooldown_ClearEndsTheEpisode: ClearCooldown drops the deadline AND bumps
// the generation, so the next launch is a genuinely fresh episode rather than a
// continuation. Without the bump a timer armed for the old episode would still match.
func TestEngine_Cooldown_ClearEndsTheEpisode(t *testing.T) {
	e, _ := newClockedTestEngine(t)
	const c = "clear-episode-cluster"

	e.markLaunchCooldown(c, 60*time.Second)
	e.killMu.Lock()
	before := e.cooldownGens[c]
	e.killMu.Unlock()

	e.ClearCooldown(c)

	e.killMu.Lock()
	after := e.cooldownGens[c]
	e.killMu.Unlock()
	if after <= before {
		t.Fatalf("ClearCooldown must end the episode: generation %d → %d", before, after)
	}
	if e.InCooldown(c) {
		t.Fatalf("ClearCooldown must also drop the gate")
	}
}

// TestEngine_Cooldown_ForgetDropsEpisodeGeneration pins the bounded-growth half of
// the bounded-growth rule: every per-cluster engine map is dropped on cluster removal, and the
// episode generation is one of them. A removed-then-readded cluster must start from
// zero, not inherit a stale generation that an in-flight timer could still match.
func TestEngine_Cooldown_ForgetDropsEpisodeGeneration(t *testing.T) {
	e, _ := newClockedTestEngine(t)
	const c = "forget-gen-cluster"

	e.markLaunchCooldown(c, 60*time.Second)
	e.killMu.Lock()
	_, hadGen := e.cooldownGens[c]
	e.killMu.Unlock()
	if !hadGen {
		t.Fatalf("precondition: a launch must have created an episode generation for %q", c)
	}

	e.ForgetCluster(c)

	e.killMu.Lock()
	_, stillThere := e.cooldownGens[c]
	_, gateThere := e.cooldowns[c]
	e.killMu.Unlock()
	if stillThere || gateThere {
		t.Fatalf("ForgetCluster must drop BOTH the episode generation and the gate for %q", c)
	}
}

// TestEngine_Cooldown_ArmReadClear covers the GATE lifecycle through the REAL
// on-launch arming path (markLaunchCooldown) and the read/clear accessors, on the
// FOREVER sentinel (ttl=0) — the path every non-Silent class takes.
func TestEngine_Cooldown_ArmReadClear(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	const c = "cool-cluster"

	if e.InCooldown(c) {
		t.Fatalf("a fresh engine must not report cooldown for %q", c)
	}

	// A launch arms the gate (armed on-launch, not on the timeout-kill).
	e.markLaunchCooldown(c, 0)
	if !e.InCooldown(c) {
		t.Fatalf("markLaunchCooldown must arm cooldown for %q", c)
	}

	// NON-consuming, and under the FOREVER sentinel also non-expiring: repeated reads
	// stay true until ClearCooldown (contrast LastKillWasTimeout, which is one-shot).
	if !e.InCooldown(c) || !e.InCooldown(c) {
		t.Fatalf("InCooldown must be non-consuming — every read stays true until ClearCooldown")
	}

	// ClearCooldown (ProbeCluster success) drops it.
	e.ClearCooldown(c)
	if e.InCooldown(c) {
		t.Fatalf("ClearCooldown must drop the cooldown for %q", c)
	}
}

// TestEngine_Cooldown_IndependentOfTimeoutKillConsume proves the GATE is SEPARATE
// from the consuming timeoutKills marker: the cooldown is armed
// by markLaunchCooldown, while markTimeoutKill only sets the one-shot timeoutKills
// marker. Consuming the timeoutKills marker via LastKillWasTimeout must not disturb
// the independently-armed cooldown.
func TestEngine_Cooldown_IndependentOfTimeoutKillConsume(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	const c = "independent-cluster"

	// Arm the gate on-launch; separately record a timeout-kill marker.
	e.markLaunchCooldown(c, 0)
	e.markTimeoutKill(c)

	// Consume the one-shot timeout-kill marker.
	if !e.LastKillWasTimeout(c) {
		t.Fatalf("LastKillWasTimeout must be true after markTimeoutKill")
	}
	if e.LastKillWasTimeout(c) {
		t.Fatalf("LastKillWasTimeout must be consumed on read (one-shot)")
	}

	// The cooldown survives the timeoutKills consume — it is independent state.
	if !e.InCooldown(c) {
		t.Fatalf("cooldown must persist after the timeoutKills marker was consumed")
	}
}

// TestEngine_Cooldown_PerCluster_NoCrossTalk verifies the GATE is keyed per cluster.
// Orthogonal to the value type: keying is unaffected by bool → deadline.
func TestEngine_Cooldown_PerCluster_NoCrossTalk(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	e.markLaunchCooldown("cluster-a", 0)

	if !e.InCooldown("cluster-a") {
		t.Fatalf("cluster-a must be in cooldown")
	}
	if e.InCooldown("cluster-b") {
		t.Fatalf("a sibling cluster-b must NOT be tainted by cluster-a's launch (no cross-talk)")
	}
}

// TestEngine_Cooldown_ForgetClusterClears proves cluster removal prunes the GATE
// (bounded-growth hygiene + a removed-then-readded cluster starts clean). The EPISODE
// half of that contract is TestEngine_Cooldown_ForgetDropsEpisodeGeneration.
func TestEngine_Cooldown_ForgetClusterClears(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	const c = "forget-cluster"

	e.markLaunchCooldown(c, 0)
	if !e.InCooldown(c) {
		t.Fatalf("precondition: %q must be in cooldown", c)
	}

	e.ForgetCluster(c)
	if e.InCooldown(c) {
		t.Fatalf("ForgetCluster must prune the cooldown for %q", c)
	}
}

// TestEngine_Cooldown_MarkLaunchArms — GATE: markLaunchCooldown arms it at the launch
// moment, BEFORE any kill, so a sibling poller fails fast.
func TestEngine_Cooldown_MarkLaunchArms(t *testing.T) {
	e := newTestEngine(t, 300*time.Second, 30*time.Second)
	const c = "launch-cluster"

	if e.InCooldown(c) {
		t.Fatalf("a fresh engine must not report cooldown for %q", c)
	}
	e.markLaunchCooldown(c, 0)
	if !e.InCooldown(c) {
		t.Fatalf("markLaunchCooldown must arm cooldown for %q at launch", c)
	}
	// NON-consuming: repeated reads stay true (a sibling polls repeatedly).
	if !e.InCooldown(c) || !e.InCooldown(c) {
		t.Fatalf("InCooldown must stay true until cleared")
	}
}

// TestEngine_Cooldown_TimeoutKillDoesNotArm — GATE: markTimeoutKill no longer arms it
// (decoupled); it still sets the one-shot timeoutKills marker. This case never
// calls markLaunchCooldown.
func TestEngine_Cooldown_TimeoutKillDoesNotArm(t *testing.T) {
	e := newTestEngine(t, 300*time.Second, 30*time.Second)
	const c = "kill-no-arm-cluster"

	e.markTimeoutKill(c)
	if e.InCooldown(c) {
		t.Fatalf("markTimeoutKill must NOT arm cooldown — only markLaunchCooldown arms")
	}
	// The one-shot timeoutKills marker IS still set (UX/detect signal).
	if !e.LastKillWasTimeout(c) {
		t.Fatalf("markTimeoutKill must still set the one-shot timeoutKills marker")
	}
}

// TestEngine_Cooldown_ClearOnSilentSuccess — EPISODE: clear-on-silent-success is the
// episode terminator, and it drops an on-launch-armed gate. Models the fork's
// clearOnSuccess closure = func() { e.ClearCooldown(c) }.
func TestEngine_Cooldown_ClearOnSilentSuccess(t *testing.T) {
	e := newTestEngine(t, 300*time.Second, 30*time.Second)
	const c = "silent-success-cluster"

	e.markLaunchCooldown(c, 0)                      // launch armed it
	clearOnSuccess := func() { e.ClearCooldown(c) } // what cluster_client.go builds
	clearOnSuccess()                                // silent refresh returned nil
	if e.InCooldown(c) {
		t.Fatalf("clear-on-silent-success must drop the cooldown (no permanent gate)")
	}
}

// TestEngine_Cooldown_ProbeClusterBackstopClear — EPISODE: ProbeCluster success
// (ClearCooldown) is the same terminator via the user-click route, and it clears an
// on-launch-armed gate as the backstop.
func TestEngine_Cooldown_ProbeClusterBackstopClear(t *testing.T) {
	e := newTestEngine(t, 300*time.Second, 30*time.Second)
	const c = "backstop-cluster"

	e.markLaunchCooldown(c, 0)
	e.ClearCooldown(c) // existing ProbeCluster-success path
	if e.InCooldown(c) {
		t.Fatalf("ClearCooldown (ProbeCluster backstop) must drop an on-launch-armed cooldown")
	}
}
