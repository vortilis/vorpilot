// Package session — unit tests for PortForwardSession reap notifier.
//
// Exercises the SetErrorNotifier/CallErrorNotifier pair.
// Focus: concurrent safety under -race.
package session

import (
	"sync"
	"sync/atomic"
	"testing"
)

// TestPortForwardSession_ErrorNotifier_NilByDefault asserts CallErrorNotifier
// on a fresh session is a no-op (no panic, no crash).
func TestPortForwardSession_ErrorNotifier_NilByDefault(t *testing.T) {
	pfs := &PortForwardSession{}
	pfs.CallErrorNotifier("idle_timeout") // must not panic
}

// TestPortForwardSession_ErrorNotifier_SetAndCall asserts a set callback is
// invoked with the supplied reason.
func TestPortForwardSession_ErrorNotifier_SetAndCall(t *testing.T) {
	pfs := &PortForwardSession{}

	var got string
	pfs.SetErrorNotifier(func(reason string) {
		got = reason
	})

	pfs.CallErrorNotifier("idle_timeout")
	if got != "idle_timeout" {
		t.Fatalf("expected reason=%q, got=%q", "idle_timeout", got)
	}

	pfs.CallErrorNotifier("health_grace_exceeded")
	if got != "health_grace_exceeded" {
		t.Fatalf("expected reason=%q, got=%q", "health_grace_exceeded", got)
	}
}

// TestPortForwardSession_ErrorNotifier_SetNilClears asserts SetErrorNotifier(nil)
// reverts to the no-op state (documented behaviour: defer clear from
// AttachPortForward handler).
func TestPortForwardSession_ErrorNotifier_SetNilClears(t *testing.T) {
	pfs := &PortForwardSession{}

	var invoked int32
	pfs.SetErrorNotifier(func(reason string) {
		atomic.AddInt32(&invoked, 1)
	})
	pfs.CallErrorNotifier("idle_timeout")
	if atomic.LoadInt32(&invoked) != 1 {
		t.Fatalf("expected invoked=1 before clear, got=%d", invoked)
	}

	pfs.SetErrorNotifier(nil)
	pfs.CallErrorNotifier("idle_timeout")
	if atomic.LoadInt32(&invoked) != 1 {
		t.Fatalf("expected invoked=1 after clear (no-op), got=%d", invoked)
	}
}

// TestPortForwardSession_ErrorNotifier_Concurrent asserts concurrent Set+Call
// is race-safe. Spawns 100 goroutines that alternate between setting a fresh
// callback, clearing it, and invoking it. Must pass with `-race`.
func TestPortForwardSession_ErrorNotifier_Concurrent(t *testing.T) {
	pfs := &PortForwardSession{}

	var wg sync.WaitGroup
	const goroutines = 100
	const iterations = 200

	var invocations int64
	callback := func(reason string) {
		atomic.AddInt64(&invocations, 1)
	}

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				switch j % 3 {
				case 0:
					pfs.SetErrorNotifier(callback)
				case 1:
					pfs.CallErrorNotifier("idle_timeout")
				case 2:
					pfs.SetErrorNotifier(nil)
				}
			}
		}(i)
	}

	wg.Wait()
	// Total invocation count is non-deterministic under concurrent Set(nil);
	// we only care that nothing panicked and the race detector is happy.
	_ = atomic.LoadInt64(&invocations)
}
