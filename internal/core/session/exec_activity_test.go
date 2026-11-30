// Package session — exec_activity_test.go
//
// Unit tests for execActivity atomic tracker.
package session

import (
	"sync"
	"testing"
	"time"
)

// TestExecActivity_ZeroValueReturnsZeroTime verifies that a freshly zero-valued
// execActivity returns time.Time{} so callers can fall back to createdAt.
func TestExecActivity_ZeroValueReturnsZeroTime(t *testing.T) {
	var ea execActivity
	got := ea.getLastActivity()
	if !got.IsZero() {
		t.Fatalf("expected zero time, got %v", got)
	}
}

// TestExecActivity_TouchRecordsNow verifies getLastActivity returns a time
// at-or-after the moment before touchActivity was called.
func TestExecActivity_TouchRecordsNow(t *testing.T) {
	var ea execActivity
	before := time.Now()
	ea.touchActivity()
	got := ea.getLastActivity()
	if got.Before(before) {
		t.Fatalf("getLastActivity=%v before touch time=%v", got, before)
	}
}

// TestExecActivity_ConcurrentTouches exercises the atomic store under -race
// with N goroutines and asserts the final observed activity is monotonically
// >= start time (no torn write).
func TestExecActivity_ConcurrentTouches(t *testing.T) {
	var ea execActivity
	start := time.Now()

	const (
		workers = 32
		iters   = 100
	)

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				ea.touchActivity()
			}
		}()
	}
	wg.Wait()

	got := ea.getLastActivity()
	if got.Before(start) {
		t.Fatalf("final activity=%v before start=%v", got, start)
	}
}
