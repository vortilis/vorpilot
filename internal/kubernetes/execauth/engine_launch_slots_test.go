// engine_launch_slots_test.go — coverage for the bounded exec-plugin launch
// concurrency.
//
// Most of these are deliberately PURE-ENGINE tests that never spawn a plugin. Every
// shell-based helper in this package skips on Windows (shPlugin, hangingPlugin), and
// Windows is the platform this feature exists for — a plugin-driven-only suite would
// leave the fix untested exactly where it matters. The plugin-driven tests below add
// the end-to-end wiring proof on POSIX.
//
// The property that gets the most attention here is the one the design turns on: a
// launch that hangs must NOT hold its slot, or six stuck plugins would block every
// other cluster for the engine's 300s ceiling.
package execauth

import (
	"context"
	"sync"
	"testing"
	"time"
)

// newSlotEngine builds an engine with the launch limit armed. Timeouts are generous
// so nothing but the test itself ends a launch.
func newSlotEngine(t *testing.T, width int, maxHold time.Duration, log TypedLogger) *Engine {
	t.Helper()
	return NewEngine(context.Background(), 30*time.Second, 30*time.Second, time.Second, log,
		WithMaxConcurrentLaunches(width),
		WithLaunchSlotMaxHold(maxHold),
	)
}

// assertNoSlotsHeld is THE leak detector for this feature: a slot that is taken and
// never given back silently shrinks capacity for the rest of the process's life, and
// nothing else in the codebase would notice. Call it at the end of every slot test.
func assertNoSlotsHeld(t *testing.T, e *Engine) {
	t.Helper()
	if held := len(e.launchSlots); held != 0 {
		t.Errorf("%d launch slot(s) still held — a lost release shrinks capacity forever", held)
	}
}

// waitForFreeSlots polls until every slot is free, or the deadline passes.
func waitForFreeSlots(e *Engine, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if len(e.launchSlots) == 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return len(e.launchSlots) == 0
}

// TestLaunchSlots_WidthRespected: N concurrent acquires fit, the N+1st waits, and it
// proceeds the moment one of the others gives its slot back.
func TestLaunchSlots_WidthRespected(t *testing.T) {
	// maxHold far longer than the test so the ONLY thing that frees a slot here is an
	// explicit release — this test is about the width, not about max-hold.
	e := newSlotEngine(t, 2, time.Hour, noopLogger{})
	t.Cleanup(e.Shutdown)
	ctx := context.Background()

	relA, _, okA := e.acquireLaunchSlot(ctx, "cluster-a")
	relB, _, okB := e.acquireLaunchSlot(ctx, "cluster-b")
	if !okA || !okB {
		t.Fatalf("both acquires within the width must succeed, got %v %v", okA, okB)
	}
	if got := len(e.launchSlots); got != 2 {
		t.Fatalf("width 2 fully taken should show 2 held slots, got %d", got)
	}

	third := make(chan time.Duration, 1)
	go func() {
		_, waited, ok := e.acquireLaunchSlot(ctx, "cluster-c")
		if !ok {
			t.Errorf("the third acquire must eventually succeed, not fail")
		}
		third <- waited
	}()

	select {
	case <-third:
		t.Fatalf("the third launch must WAIT while the width is fully taken")
	case <-time.After(50 * time.Millisecond):
	}

	relA()
	select {
	case waited := <-third:
		if waited <= 0 {
			t.Errorf("waited_ms must report the real queue time, got %v", waited)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("the third launch must proceed once a slot is returned")
	}

	relB()
	// The third launch's own release is intentionally dropped on the floor above; it
	// stands in for a lost release and max-hold is an hour here, so drain it by hand
	// rather than leaving the goroutine's slot held.
	<-e.launchSlots
	assertNoSlotsHeld(t, e)
}

// TestLaunchSlots_MaxHoldFreesSlotWhileStillHeld is the requirement test: a launch
// that never completes must not keep its slot. Without max-hold, six hung plugins
// would head-of-line-block every exec cluster for the 300s engine ceiling.
func TestLaunchSlots_MaxHoldFreesSlotWhileStillHeld(t *testing.T) {
	const maxHold = 60 * time.Millisecond
	e := newSlotEngine(t, 1, maxHold, noopLogger{})
	t.Cleanup(e.Shutdown)
	ctx := context.Background()

	// Acquire and NEVER release — the stand-in for a plugin blocked on a browser.
	if _, _, ok := e.acquireLaunchSlot(ctx, "stuck-cluster"); !ok {
		t.Fatalf("first acquire must succeed")
	}

	start := time.Now()
	rel, waited, ok := e.acquireLaunchSlot(ctx, "next-cluster")
	elapsed := time.Since(start)
	if !ok {
		t.Fatalf("the next launch must proceed after max-hold, not fail")
	}
	if elapsed < maxHold/2 {
		t.Errorf("it proceeded in %v — that is faster than max-hold %v, so the width was never enforced", elapsed, maxHold)
	}
	if elapsed > 5*time.Second {
		t.Errorf("waited %v for a %v max-hold — the slot was not force-released", elapsed, maxHold)
	}
	if waited <= 0 {
		t.Errorf("waited_ms must report the queue time actually spent")
	}

	rel()
	if !waitForFreeSlots(e, 2*time.Second) {
		t.Errorf("both slots must end up free: the second by release, the first by max-hold")
	}
	assertNoSlotsHeld(t, e)
}

// TestLaunchSlots_MaxHoldHealsLostRelease pins the claim that max-hold makes a LOST
// release self-healing. Two real ways to lose one: a panic inside the SetNewCmd
// closure after the acquire but before the fork registers its completion defer, and a
// foreign onLaunchDone installed ahead of the engine's own (both setters are
// set-if-nil, so the first install wins).
func TestLaunchSlots_MaxHoldHealsLostRelease(t *testing.T) {
	const maxHold = 40 * time.Millisecond
	e := newSlotEngine(t, 1, maxHold, noopLogger{})
	t.Cleanup(e.Shutdown)

	// Acquire and drop the release entirely.
	if _, _, ok := e.acquireLaunchSlot(context.Background(), "lost-release"); !ok {
		t.Fatalf("acquire must succeed")
	}
	if !waitForFreeSlots(e, 2*time.Second) {
		t.Fatalf("a lost release must heal within max-hold — otherwise capacity ratchets to zero")
	}
}

// TestLaunchSlots_ReleaseIsIdempotent: the max-hold timer and the completion callback
// race by design, so a double release must not inflate capacity beyond the width.
func TestLaunchSlots_ReleaseIsIdempotent(t *testing.T) {
	e := newSlotEngine(t, 1, 30*time.Millisecond, noopLogger{})
	t.Cleanup(e.Shutdown)

	rel, _, ok := e.acquireLaunchSlot(context.Background(), "double-release")
	if !ok {
		t.Fatalf("acquire must succeed")
	}
	time.Sleep(80 * time.Millisecond) // let the max-hold timer fire first
	rel()                             // ... then the completion callback
	rel()                             // ... and a third for good measure

	if held := len(e.launchSlots); held != 0 {
		t.Errorf("held slots = %d, want 0", held)
	}
	// Capacity must still be exactly 1: an over-release would let two launches in.
	if _, _, ok := e.acquireLaunchSlot(context.Background(), "x"); !ok {
		t.Fatalf("the freed slot must be reusable")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if _, _, ok := e.acquireLaunchSlot(ctx, "y"); ok {
			t.Errorf("capacity inflated: a second launch got in past width 1")
		}
	}()
	<-done
}

// TestLaunchSlots_NotAcquired_ReleaseIsSafe: when the acquire fails (engine going
// down), the returned release must be a harmless no-op. An unconditional
// `<-launchSlots` on this path would block the caller forever while it holds the
// fork's a.mu — killing the cluster's data plane along with the launch.
func TestLaunchSlots_NotAcquired_ReleaseIsSafe(t *testing.T) {
	e := newSlotEngine(t, 1, 30*time.Millisecond, noopLogger{})
	t.Cleanup(e.Shutdown)

	// Fill the width, then acquire under an already-dead ctx.
	if _, _, ok := e.acquireLaunchSlot(context.Background(), "holder"); !ok {
		t.Fatalf("first acquire must succeed")
	}
	dead, cancel := context.WithCancel(context.Background())
	cancel()

	rel, _, ok := e.acquireLaunchSlot(dead, "loser")
	if ok {
		t.Fatalf("acquire under a dead ctx must report failure")
	}
	if rel == nil {
		t.Fatalf("release must never be nil — the completion callback calls it unconditionally")
	}

	returned := make(chan struct{})
	go func() { rel(); close(returned) }()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatalf("releasing a slot that was never acquired must not block")
	}
}

// TestLaunchSlots_PriorityBypass: a person's own sign-in must not queue behind the
// background sweep. With every slot taken, a cluster marked as having a user-driven
// resolve in flight gets through immediately.
func TestLaunchSlots_PriorityBypass(t *testing.T) {
	e := newSlotEngine(t, 1, time.Hour, noopLogger{})
	t.Cleanup(e.Shutdown)
	const cluster = "user-cluster"

	holder, _, ok := e.acquireLaunchSlot(context.Background(), "background-cluster")
	if !ok {
		t.Fatalf("the background holder must acquire")
	}
	t.Cleanup(holder)

	done := e.beginPriorityAcquire(cluster)
	rel, waited, ok := e.acquireLaunchSlot(context.Background(), cluster)
	if !ok {
		t.Fatalf("a user-driven launch must bypass a full width, not fail")
	}
	if waited != 0 {
		t.Errorf("a bypassing launch must not queue at all, waited %v", waited)
	}
	rel() // no-op by construction; must not steal the holder's slot
	if held := len(e.launchSlots); held != 1 {
		t.Errorf("held slots = %d, want 1 (the bypass must not touch the channel)", held)
	}
	done()

	// Once the user resolve finishes, the same cluster queues like everyone else.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, _, ok := e.acquireLaunchSlot(ctx, cluster); ok {
		t.Errorf("after the priority resolve ends, the cluster must be subject to the limit again")
	}
}

// TestPriorityCounter_DrainsAndForgets: the counter map must not grow without bound —
// same contract ForgetCluster states for timeoutKills/cooldowns/signInTimers.
func TestPriorityCounter_DrainsAndForgets(t *testing.T) {
	e := newSlotEngine(t, 1, time.Second, noopLogger{})
	t.Cleanup(e.Shutdown)
	const cluster = "drain-cluster"

	first := e.beginPriorityAcquire(cluster)
	second := e.beginPriorityAcquire(cluster)
	if !e.hasPriorityAcquire(cluster) {
		t.Fatalf("nested user resolves must keep the bypass armed")
	}
	first()
	if !e.hasPriorityAcquire(cluster) {
		t.Errorf("one of two nested resolves ending must NOT disarm the bypass")
	}
	second()
	second() // idempotent: a double-fire must not push the counter negative
	if e.hasPriorityAcquire(cluster) {
		t.Errorf("the bypass must be disarmed once every resolve has ended")
	}

	e.priorityMu.Lock()
	_, present := e.priorityAcquires[cluster]
	e.priorityMu.Unlock()
	if present {
		t.Errorf("the key must be deleted at zero, not left holding a 0 value")
	}

	// ForgetCluster drops whatever is left, even mid-resolve.
	e.beginPriorityAcquire(cluster)
	e.ForgetCluster(cluster)
	e.priorityMu.Lock()
	_, present = e.priorityAcquires[cluster]
	e.priorityMu.Unlock()
	if present {
		t.Errorf("ForgetCluster must drop the priority counter with the cluster's other state")
	}
}

// TestWithMaxConcurrentLaunches_Unlimited: absent, zero and negative all mean "no
// limit", and the unlimited path must allocate no channel — that is what keeps every
// server deployment bit-for-bit unchanged.
func TestWithMaxConcurrentLaunches_Unlimited(t *testing.T) {
	cases := []struct {
		name string
		opts []EngineOption
	}{
		{"absent", nil},
		{"zero", []EngineOption{WithMaxConcurrentLaunches(0)}},
		{"negative", []EngineOption{WithMaxConcurrentLaunches(-4)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine(context.Background(), time.Second, time.Second, time.Second, noopLogger{}, tc.opts...)
			t.Cleanup(e.Shutdown)
			if e.launchSlots != nil {
				t.Fatalf("no limit must mean no channel at all")
			}
			// Nobody blocks, ever — well past any plausible width.
			var wg sync.WaitGroup
			for i := 0; i < 64; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if _, waited, ok := e.acquireLaunchSlot(context.Background(), "c"); !ok || waited != 0 {
						t.Errorf("unlimited acquire must succeed instantly, got ok=%v waited=%v", ok, waited)
					}
				}()
			}
			wg.Wait()
		})
	}
}

// TestNewEngine_WidthWithoutMaxHold_ForcesDefault: a width with no max-hold is the
// one combination that must never ship — head-of-line blocking returns AND lost
// releases stop healing, so capacity ratchets to zero and the last state is a sender
// blocked forever under the fork's a.mu. It is reachable from the environment, so
// NewEngine forces the default window and says so.
func TestNewEngine_WidthWithoutMaxHold_ForcesDefault(t *testing.T) {
	rec := &recordingLogger{}
	e := NewEngine(context.Background(), time.Second, time.Second, time.Second, rec,
		WithMaxConcurrentLaunches(3),
		WithLaunchSlotMaxHold(0),
	)
	t.Cleanup(e.Shutdown)

	if e.launchMaxHold <= 0 {
		t.Fatalf("a width without a max-hold must be corrected, got %v", e.launchMaxHold)
	}
	if e.launchMaxHold != LaunchSlotMaxHold() {
		t.Errorf("the forced value must be the configured default, got %v want %v", e.launchMaxHold, LaunchSlotMaxHold())
	}
	if rec.warnCount() == 0 {
		t.Errorf("silently correcting the combination hides a misconfiguration — it must warn")
	}

	// No max-hold means no correction is needed when there is no limit either.
	unlimited := NewEngine(context.Background(), time.Second, time.Second, time.Second, noopLogger{},
		WithLaunchSlotMaxHold(0))
	t.Cleanup(unlimited.Shutdown)
	if unlimited.launchMaxHold != 0 {
		t.Errorf("without a width there is nothing to hold — max-hold must stay 0, got %v", unlimited.launchMaxHold)
	}
}

// --- end-to-end through a real plugin launch (POSIX only) ---
//
// The tests above prove the slot mechanism; these prove it is actually WIRED into
// the launch path — that the SetNewCmd closure takes a slot and the fork's
// completion callback gives it back. They use a BACKGROUND-shaped resolve
// (reqInteractive=false, RespectCooldown+GateCooldown=true) on purpose: any other shape is
// user-driven and bypasses the limit by design.

// TestLaunchSlots_EndToEnd_HungPluginReleasesSlot: the requirement, proven through a
// real process. A plugin that hangs holds its slot for max-hold and no longer, while
// the process itself keeps running under the engine's own ceiling.
func TestLaunchSlots_EndToEnd_HungPluginReleasesSlot(t *testing.T) {
	// Long enough that the "slot is held" assertion below cannot race the timer
	// (registration happens microseconds after the acquire, and the poll is 5ms).
	const maxHold = time.Second
	cfg := hangingPlugin(t) // skips on Windows
	e := newSlotEngine(t, 1, maxHold, noopLogger{})
	t.Cleanup(e.Shutdown) // backstop: reap the plugin group
	const id = "hung-plugin-cluster"

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.GetCredsEager(nil, false, true, id, cfg, nil, CooldownOpts{RespectCooldown: true, GateCooldown: true})
	}()

	if !waitForRegister(e, id, 5*time.Second) {
		t.Fatalf("the launch must register — without it this test proves nothing")
	}
	// Without this the test would pass vacuously if the launch path never took a slot
	// at all: it pins that the limit is actually WIRED, not merely harmless.
	if held := len(e.launchSlots); held != 1 {
		t.Fatalf("a real launch must hold a slot, got %d held", held)
	}
	if !waitForFreeSlots(e, 5*time.Second) {
		t.Fatalf("a hung plugin must NOT keep its slot: that is head-of-line blocking, the thing this feature exists to prevent")
	}
	// The process is still alive — the slot came back early, the launch did not end.
	if liveLaunchCount(e, id) == 0 {
		t.Errorf("the launch must still be live; a freed slot must not be read as a finished launch")
	}

	e.CancelAllForCluster(id)
	<-done
	assertNoSlotsHeld(t, e)
}

// TestLaunchSlots_EndToEnd_ReleasedOnAllPaths: the slot comes back whether the plugin
// succeeds or is killed out of band. max-hold is an hour here, so anything that frees
// a slot must be the completion callback doing its job.
func TestLaunchSlots_EndToEnd_ReleasedOnAllPaths(t *testing.T) {
	okCfg := shPlugin(t, tokenScript("slot-token")) // skips on Windows

	t.Run("successful launch", func(t *testing.T) {
		e := newSlotEngine(t, 2, time.Hour, noopLogger{})
		t.Cleanup(e.Shutdown)
		if _, err := e.GetCredsEager(nil, false, true, "ok-cluster", okCfg, nil, CooldownOpts{RespectCooldown: true, GateCooldown: true}); err != nil {
			t.Fatalf("plugin must succeed: %v", err)
		}
		assertNoSlotsHeld(t, e)
	})

	t.Run("killed by reconnect", func(t *testing.T) {
		e := newSlotEngine(t, 2, time.Hour, noopLogger{})
		t.Cleanup(e.Shutdown)
		const id = "kill-cluster"
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = e.GetCredsEager(nil, false, true, id, hangingPlugin(t), nil, CooldownOpts{RespectCooldown: true, GateCooldown: true})
		}()
		if !waitForRegister(e, id, 5*time.Second) {
			t.Fatalf("launch must register")
		}
		e.CancelAllForCluster(id)
		if !waitForEmpty(e, id, 5*time.Second) {
			t.Fatalf("CancelAllForCluster must drain the registry")
		}
		<-done
		// Check slots only after the registry drained: the release and the deregister
		// happen in the same callback, so asserting earlier would just race it.
		if !waitForFreeSlots(e, 2*time.Second) {
			t.Errorf("a killed launch must give its slot back — kill sites never reach it themselves")
		}
		assertNoSlotsHeld(t, e)
	})

	t.Run("cluster forgotten mid-launch", func(t *testing.T) {
		e := newSlotEngine(t, 2, time.Hour, noopLogger{})
		t.Cleanup(e.Shutdown)
		const id = "forget-cluster"
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = e.GetCredsEager(nil, false, true, id, hangingPlugin(t), nil, CooldownOpts{RespectCooldown: true, GateCooldown: true})
		}()
		if !waitForRegister(e, id, 5*time.Second) {
			t.Fatalf("launch must register")
		}
		e.ForgetCluster(id)
		<-done
		if !waitForFreeSlots(e, 2*time.Second) {
			t.Errorf("ForgetCluster must not strand a slot")
		}
		assertNoSlotsHeld(t, e)
	})
}
