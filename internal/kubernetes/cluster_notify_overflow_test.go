// cluster_notify_overflow_test.go covers the overflow-watcher half of the
// WatchClusters fan-out: delivery, the coalesced drop signal, the
// non-blocking guarantee and that plain watchers keep their historical shape.
package kubernetes

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func overflowTestUpdate(id string) *pbv1.ClusterUpdate {
	return &pbv1.ClusterUpdate{Action: pbv1.ClusterUpdate_MODIFIED, Cluster: &pbv1.Cluster{Id: id}}
}

func TestRegisterOverflowWatcher_DeliversWithoutTouchingPlainWatchers(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	ch := make(chan *pbv1.ClusterUpdate, 4)
	overflow := make(chan struct{}, 1)
	unregister := cm.RegisterOverflowWatcher(ch, overflow)

	assert.Equal(t, 0, len(cm.watchers), "overflow watchers live in their own field")
	cm.NotifyWatchers(overflowTestUpdate("a"))

	select {
	case got := <-ch:
		assert.Equal(t, "a", got.GetCluster().GetId())
	default:
		t.Fatal("overflow watcher did not receive the update")
	}
	assert.Empty(t, overflow, "no drop, no signal")

	unregister()
	unregister() // idempotent
	cm.NotifyWatchers(overflowTestUpdate("b"))
	assert.Empty(t, ch, "unregistered watcher receives nothing")
}

func TestNotifyWatchers_OverflowSignalledAndCoalesced(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	ch := make(chan *pbv1.ClusterUpdate, 1)
	overflow := make(chan struct{}, 1)
	defer cm.RegisterOverflowWatcher(ch, overflow)()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 5; i++ { // 1 delivered, 4 dropped
			cm.NotifyWatchers(overflowTestUpdate("x"))
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("NotifyWatchers blocked on a full overflow watcher")
	}

	assert.Len(t, ch, 1)
	assert.Len(t, overflow, 1, "four drops coalesce into one pending signal")
}

func TestNotifyWatchers_OverflowIsPerWatcher(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	slow := make(chan *pbv1.ClusterUpdate, 1)
	slowSignal := make(chan struct{}, 1)
	fast := make(chan *pbv1.ClusterUpdate, 8)
	fastSignal := make(chan struct{}, 1)
	defer cm.RegisterOverflowWatcher(slow, slowSignal)()
	defer cm.RegisterOverflowWatcher(fast, fastSignal)()
	plain := make(chan *pbv1.ClusterUpdate, 8)
	cm.RegisterWatcher(plain)
	defer cm.UnregisterWatcher(plain)

	for i := 0; i < 3; i++ {
		cm.NotifyWatchers(overflowTestUpdate("x"))
	}

	assert.Len(t, slowSignal, 1)
	assert.Empty(t, fastSignal)
	assert.Len(t, fast, 3)
	assert.Len(t, plain, 3, "plain watchers keep receiving")
}

// TestNotifyWatchers_OverflowConcurrentRegistration exercises register,
// notify and unregister concurrently under -race.
func TestNotifyWatchers_OverflowConcurrentRegistration(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch := make(chan *pbv1.ClusterUpdate, 2)
			overflow := make(chan struct{}, 1)
			unregister := cm.RegisterOverflowWatcher(ch, overflow)
			for i := 0; i < 20; i++ {
				cm.NotifyWatchers(overflowTestUpdate("x"))
			}
			unregister()
		}()
	}
	wg.Wait()

	cm.watchersMutex.RLock()
	defer cm.watchersMutex.RUnlock()
	require.Empty(t, cm.overflowWatchers)
}
