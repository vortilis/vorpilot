// sync_checker_test.go — the cache.DoneChecker behind HasSyncedChecker of
// Scout's own registrations.
package informer

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/tools/cache"
)

func TestSyncedChecker_DoneAtOnce(t *testing.T) {
	checker := SyncedChecker("source")
	if !cache.IsDone(checker) {
		t.Fatal("SyncedChecker is not done")
	}
	if checker.Name() != "source" {
		t.Fatalf("Name = %q", checker.Name())
	}
}

func TestPollingChecker_DoneWhenSynced(t *testing.T) {
	var synced atomic.Bool
	checker := newPollingChecker("set", synced.Load, make(chan struct{}))
	if cache.IsDone(checker) {
		t.Fatal("done before sync")
	}
	synced.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !cache.WaitFor(ctx, "", checker) {
		t.Fatal("not done after sync")
	}
	synced.Store(false)
	if !cache.IsDone(checker) {
		t.Fatal("done must stay done: it reports the first sync")
	}
}

func TestPollingChecker_SyncedBeforeFirstDone(t *testing.T) {
	checker := newPollingChecker("set", func() bool { return true }, make(chan struct{}))
	if !cache.IsDone(checker) {
		t.Fatal("a synced source must be done at the first Done call")
	}
}

func TestPollingChecker_StopEndsThePoll(t *testing.T) {
	var polls atomic.Int32
	stop := make(chan struct{})
	checker := newPollingChecker("set", func() bool { polls.Add(1); return false }, stop)
	done := checker.Done()
	close(stop)
	time.Sleep(3 * syncCheckPollInterval)
	settled := polls.Load()
	time.Sleep(3 * syncCheckPollInterval)
	if polls.Load() != settled {
		t.Fatal("the poll goes on after stop")
	}
	select {
	case <-done:
		t.Fatal("a source closed before its sync must not report done")
	default:
	}
}
