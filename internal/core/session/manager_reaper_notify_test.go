// Package session — unit tests for legacy embedded-PF RM-B notify semantics.
// Remote wire coverage lives with the remote port-forward owner:
// external sessions bypass this hook/drain path and finalize through their
// owner's attachment writer.
package session

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/config"
)

// TestReapOnce_PFInvokesNotifyHook asserts a PF candidate triggers the hook
// BEFORE Unregister (via the drain delay — the session must still be
// registered when the hook runs).
func TestReapOnce_PFInvokesNotifyHook(t *testing.T) {
	sm := setupReaperManager(t, &config.SessionsConfig{
		PfIdleTTL:           100 * time.Millisecond,
		PfAutoCloseEnabled:  true,
		PfHealthGraceProbes: 0,
		ReaperInterval:      time.Minute,
		ReapDrainDelay:      50 * time.Millisecond,
	})

	pf := newTestPFSession(t)
	pf.createdAt = time.Now().Add(-time.Hour)
	if err := sm.Register(pf); err != nil {
		t.Fatal(err)
	}
	pfID := pf.ID()

	var (
		hookCalls int32
		reason    string
		seenIDMu  sync.Mutex
		seenID    string
	)

	sm.SetNotifyHook(func(s Session, r string) {
		atomic.AddInt32(&hookCalls, 1)
		seenIDMu.Lock()
		seenID = s.ID()
		reason = r
		seenIDMu.Unlock()
	})

	sm.reapOnce(context.Background())

	if atomic.LoadInt32(&hookCalls) != 1 {
		t.Fatalf("expected hook invoked exactly once, got %d", hookCalls)
	}
	seenIDMu.Lock()
	defer seenIDMu.Unlock()
	if seenID != pfID {
		t.Fatalf("expected hook for session %s, got %s", pfID, seenID)
	}
	if reason != "idle_timeout" {
		t.Fatalf("expected reason=idle_timeout, got %q", reason)
	}
	if _, err := sm.Find(pfID); err == nil {
		t.Fatal("expected PF session reaped after hook")
	}
}

// TestReapOnce_ExecSkipsNotifyHook asserts an exec candidate is reaped
// without invoking the hook (Decision Q3 — abrupt close for exec).
func TestReapOnce_ExecSkipsNotifyHook(t *testing.T) {
	sm := setupReaperManager(t, &config.SessionsConfig{
		ExecIdleTTL:    100 * time.Millisecond,
		ReaperInterval: time.Minute,
		ReapDrainDelay: 50 * time.Millisecond,
	})

	s := newTestExecSession(t)
	s.createdAt = time.Now().Add(-time.Hour)
	if err := sm.Register(s); err != nil {
		t.Fatal(err)
	}

	var hookCalls int32
	sm.SetNotifyHook(func(_ Session, _ string) {
		atomic.AddInt32(&hookCalls, 1)
	})

	sm.reapOnce(context.Background())

	if atomic.LoadInt32(&hookCalls) != 0 {
		t.Fatalf("exec path must not invoke hook, got %d calls", hookCalls)
	}
	if _, err := sm.Find(s.ID()); err == nil {
		t.Fatal("exec session must still be reaped abruptly")
	}
}

// TestReapOnce_NilNotifyHookIsNoOp asserts a PF candidate with nil hook is
// reaped via the RM-A abrupt-close path (no hook, no drain).
func TestReapOnce_NilNotifyHookIsNoOp(t *testing.T) {
	sm := setupReaperManager(t, &config.SessionsConfig{
		PfIdleTTL:           100 * time.Millisecond,
		PfAutoCloseEnabled:  true,
		PfHealthGraceProbes: 0,
		ReaperInterval:      time.Minute,
		ReapDrainDelay:      500 * time.Millisecond,
	})

	pf := newTestPFSession(t)
	pf.createdAt = time.Now().Add(-time.Hour)
	if err := sm.Register(pf); err != nil {
		t.Fatal(err)
	}

	// No SetNotifyHook call — notifyHook is nil.

	start := time.Now()
	sm.reapOnce(context.Background())
	elapsed := time.Since(start)

	// With nil hook, the drain MUST be skipped — the sweep should finish
	// essentially immediately (well under 500ms).
	if elapsed >= 250*time.Millisecond {
		t.Fatalf("nil hook should skip drain; reapOnce took %s", elapsed)
	}
	if _, err := sm.Find(pf.ID()); err == nil {
		t.Fatal("PF session must still be reaped when hook is nil")
	}
}

// TestReapOnce_CtxCancelShortCircuitsDrain asserts that cancelling ctx during
// the drain-sleep aborts the sweep before all candidates are processed.
// Regression test for Decision D3 (pass-2 review).
func TestReapOnce_CtxCancelShortCircuitsDrain(t *testing.T) {
	sm := setupReaperManager(t, &config.SessionsConfig{
		PfIdleTTL:           100 * time.Millisecond,
		PfAutoCloseEnabled:  true,
		PfHealthGraceProbes: 0,
		ReaperInterval:      time.Minute,
		ReapDrainDelay:      500 * time.Millisecond,
	})

	// Register two stale PF sessions.
	pf1 := newTestPFSession(t)
	pf1.id = "pf-one"
	pf1.createdAt = time.Now().Add(-time.Hour)
	if err := sm.Register(pf1); err != nil {
		t.Fatal(err)
	}
	pf2 := newTestPFSession(t)
	pf2.id = "pf-two"
	pf2.createdAt = time.Now().Add(-time.Hour)
	if err := sm.Register(pf2); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	var hookCalls int32
	sm.SetNotifyHook(func(_ Session, _ string) {
		atomic.AddInt32(&hookCalls, 1)
		// Cancel ctx during the FIRST hook invocation — the drain select
		// should then observe ctx.Done() and abort before the second
		// candidate is processed.
		cancel()
	})

	start := time.Now()
	sm.reapOnce(ctx)
	elapsed := time.Since(start)

	if atomic.LoadInt32(&hookCalls) != 1 {
		t.Fatalf("expected hook invoked exactly once (sweep aborted), got %d", hookCalls)
	}
	// The drain should have short-circuited very quickly after cancel —
	// definitely below the full 500ms drain delay.
	if elapsed >= 400*time.Millisecond {
		t.Fatalf("expected ctx-cancel to short-circuit drain; elapsed=%s", elapsed)
	}

	// Second candidate must still be present — the sweep aborted before
	// reaching it.
	if _, err := sm.Find("pf-two"); err != nil {
		t.Fatalf("second candidate should survive aborted sweep, got %v", err)
	}
}

// TestReapOnce_ConcurrentUnregisterSuppressesNotFound asserts the "not found"
// swallow branch is preserved — a candidate explicitly Unregister'd between
// collect and act is silently ignored (no error log).
//
// Regression test for pass-1 review BLOCKING finding: earlier draft of the
// RM-B rewrite dropped this branch. See manager_reaper.go reapOnce loop.
func TestReapOnce_ConcurrentUnregisterSuppressesNotFound(t *testing.T) {
	sm := setupReaperManager(t, &config.SessionsConfig{
		PfIdleTTL:           100 * time.Millisecond,
		PfAutoCloseEnabled:  true,
		PfHealthGraceProbes: 0,
		ReaperInterval:      time.Minute,
		ReapDrainDelay:      0,
	})

	pf := newTestPFSession(t)
	pf.createdAt = time.Now().Add(-time.Hour)
	if err := sm.Register(pf); err != nil {
		t.Fatal(err)
	}
	pfID := pf.ID()

	// Hook yanks the session out mid-sweep, emulating an explicit Close/
	// Shutdown race with the reaper.
	sm.SetNotifyHook(func(s Session, _ string) {
		if err := sm.Unregister(s.ID()); err != nil {
			t.Errorf("unexpected Unregister error in hook: %v", err)
		}
	})

	// reapOnce MUST not return an error or panic; the inner Unregister call
	// will hit "not found" and be silently swallowed.
	sm.reapOnce(context.Background())

	// Sanity check — the session must indeed be gone.
	if _, err := sm.Find(pfID); err == nil {
		t.Fatal("session must be gone after concurrent Unregister")
	}
}
