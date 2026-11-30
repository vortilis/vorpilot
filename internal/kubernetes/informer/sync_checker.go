// sync_checker.go — cache.DoneChecker for Scout's own registrations and
// informer stand-ins. client-go 0.35 added HasSyncedChecker to
// cache.ResourceEventHandlerRegistration and cache.SharedIndexInformer: the
// sync wait of cache.WaitFor, without polling. Scout itself still waits by
// polling HasSynced; these checkers keep the method true to its contract for a
// caller that waits through cache.WaitFor.
package informer

import (
	"sync"
	"time"

	"k8s.io/client-go/tools/cache"
)

// syncCheckPollInterval — as ManagedInformer.WaitForCacheSync.
const syncCheckPollInterval = 100 * time.Millisecond

// closedChannel is Done of every checker with nothing to wait for.
var closedChannel = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

type syncedChecker struct{ name string }

func (c syncedChecker) Name() string        { return c.name }
func (syncedChecker) Done() <-chan struct{} { return closedChannel }

// SyncedChecker returns a DoneChecker that is already done — for a source
// whose HasSynced is always true.
func SyncedChecker(name string) cache.DoneChecker { return syncedChecker{name: name} }

// pollingChecker is done once hasSynced first reports true. Done starts one
// poll on its first call (nothing runs while nobody waits); the poll ends at
// sync or when stop closes, and Done then never closes: the source was closed
// before it synced.
type pollingChecker struct {
	name      string
	hasSynced func() bool
	stop      <-chan struct{}

	once sync.Once
	done chan struct{}
}

func newPollingChecker(name string, hasSynced func() bool, stop <-chan struct{}) *pollingChecker {
	return &pollingChecker{name: name, hasSynced: hasSynced, stop: stop, done: make(chan struct{})}
}

func (c *pollingChecker) Name() string { return c.name }

func (c *pollingChecker) Done() <-chan struct{} {
	c.once.Do(func() {
		if c.hasSynced() {
			close(c.done)
			return
		}
		go c.poll()
	})
	return c.done
}

func (c *pollingChecker) poll() {
	ticker := time.NewTicker(syncCheckPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-ticker.C:
			if c.hasSynced() {
				close(c.done)
				return
			}
		}
	}
}
