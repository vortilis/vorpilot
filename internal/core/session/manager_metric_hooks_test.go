// Package session — manager_metric_hooks_test.go
//
// Unit tests for SetMetricHooks / observeRegister / observeUnregister /
// observeReaped wiring. Verifies:
//   - SetMetricHooks accepts nil without panic.
//   - Register/Unregister fire hooks with expected labels and ageSeconds > 0.
//   - reapOnce's reapedByReason loop fires observeReaped with correct counts.
//
// All tests reset the package-level hooks to no-op defaults in t.Cleanup so
// state doesn't leak across tests in the same binary.
package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/config"
)

// resetMetricHooksForTest restores the package-level hooks to no-op. Safe to
// call in t.Cleanup — SetMetricHooks explicitly skips nil args, so we write
// the no-ops directly.
func resetMetricHooksForTest() {
	observeRegister = func(string) {}
	observeUnregister = func(string, float64) {}
	observeReaped = func(string, int) {}
}

func TestSetMetricHooks_NilArgsNoPanic(t *testing.T) {
	t.Cleanup(resetMetricHooksForTest)
	// Must not panic and must leave existing no-op defaults in place.
	SetMetricHooks(nil, nil, nil)
	// Exercising the defaults should also not panic.
	observeRegister("test")
	observeUnregister("test", 1.5)
	observeReaped("idle_timeout", 2)
}

func TestSetMetricHooks_RegisterUnregisterFireHooks(t *testing.T) {
	t.Cleanup(resetMetricHooksForTest)

	var registerCount, unregisterCount int32
	var lastRegisterType, lastUnregisterType string
	var lastUnregisterAge float64

	SetMetricHooks(
		func(tp string) {
			atomic.AddInt32(&registerCount, 1)
			lastRegisterType = tp
		},
		func(tp string, age float64) {
			atomic.AddInt32(&unregisterCount, 1)
			lastUnregisterType = tp
			lastUnregisterAge = age
		},
		nil,
	)

	sm := NewSessionManager()
	es := newTestExecSession(t)
	// Backdate createdAt so Unregister's age computation produces a positive
	// value (> 0) — verifies the CreatedAt type-probe path works.
	es.createdAt = time.Now().Add(-2 * time.Second)

	if err := sm.Register(es); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got := atomic.LoadInt32(&registerCount); got != 1 {
		t.Errorf("registerCount=%d, want 1", got)
	}
	if lastRegisterType != string(SessionTypeExec) {
		t.Errorf("lastRegisterType=%q, want %q", lastRegisterType, SessionTypeExec)
	}

	if err := sm.Unregister(es.ID()); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	if got := atomic.LoadInt32(&unregisterCount); got != 1 {
		t.Errorf("unregisterCount=%d, want 1", got)
	}
	if lastUnregisterType != string(SessionTypeExec) {
		t.Errorf("lastUnregisterType=%q, want %q", lastUnregisterType, SessionTypeExec)
	}
	if lastUnregisterAge <= 0 {
		t.Errorf("lastUnregisterAge=%v, want > 0", lastUnregisterAge)
	}
}

func TestSetMetricHooks_ReapObserved(t *testing.T) {
	t.Cleanup(resetMetricHooksForTest)

	reapCounts := make(map[string]int)
	SetMetricHooks(
		nil, nil,
		func(reason string, n int) {
			reapCounts[reason] += n
		},
	)

	sm := NewSessionManager()
	sm.cfg = &config.SessionsConfig{
		ExecIdleTTL:    100 * time.Millisecond,
		ReaperInterval: time.Minute,
	}
	sm.logger = testLogger(t)

	// Two idle exec sessions → should both be reaped in a single reapOnce
	// sweep → observeReaped should fire once with n=2 for idle_timeout.
	for i := 0; i < 2; i++ {
		s := newTestExecSession(t)
		s.createdAt = time.Now().Add(-time.Hour)
		if err := sm.Register(s); err != nil {
			t.Fatalf("Register %d: %v", i, err)
		}
	}

	sm.reapOnce(context.Background())

	if got := reapCounts["idle_timeout"]; got != 2 {
		t.Errorf("reapCounts[idle_timeout]=%d, want 2", got)
	}
}
