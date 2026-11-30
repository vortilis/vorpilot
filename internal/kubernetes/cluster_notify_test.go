package kubernetes

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestRegisterWatcher(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Initially no watchers
	assert.Equal(t, 0, len(cm.watchers))

	// Register first watcher
	ch1 := make(chan *pbv1.ClusterUpdate, 10)
	cm.RegisterWatcher(ch1)
	assert.Equal(t, 1, len(cm.watchers))

	// Register second watcher
	ch2 := make(chan *pbv1.ClusterUpdate, 10)
	cm.RegisterWatcher(ch2)
	assert.Equal(t, 2, len(cm.watchers))
}

func TestUnregisterWatcher(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register two watchers
	ch1 := make(chan *pbv1.ClusterUpdate, 10)
	ch2 := make(chan *pbv1.ClusterUpdate, 10)
	cm.RegisterWatcher(ch1)
	cm.RegisterWatcher(ch2)
	assert.Equal(t, 2, len(cm.watchers))

	// Unregister first watcher
	cm.UnregisterWatcher(ch1)
	assert.Equal(t, 1, len(cm.watchers))

	// Unregister second watcher
	cm.UnregisterWatcher(ch2)
	assert.Equal(t, 0, len(cm.watchers))
}

func TestUnregisterNonExistentWatcher(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register one watcher
	ch1 := make(chan *pbv1.ClusterUpdate, 10)
	cm.RegisterWatcher(ch1)

	// Try to unregister non-existent watcher (should not panic)
	ch2 := make(chan *pbv1.ClusterUpdate, 10)
	cm.UnregisterWatcher(ch2)

	// Still should have 1 watcher
	assert.Equal(t, 1, len(cm.watchers))
}

func TestNotifyWatchers(t *testing.T) {
	t.Run("broadcasts to all watchers", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))

		// Register multiple watchers
		ch1 := make(chan *pbv1.ClusterUpdate, 10)
		ch2 := make(chan *pbv1.ClusterUpdate, 10)
		ch3 := make(chan *pbv1.ClusterUpdate, 10)

		cm.RegisterWatcher(ch1)
		cm.RegisterWatcher(ch2)
		cm.RegisterWatcher(ch3)

		// Send notification
		update := &pbv1.ClusterUpdate{
			Action: pbv1.ClusterUpdate_ADDED,
			Cluster: &pbv1.Cluster{
				Id:     "test-cluster",
				Name:   "test",
				Server: "https://test.com",
				Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
			},
		}

		cm.NotifyWatchers(update)

		// All watchers should receive the update
		select {
		case u := <-ch1:
			assert.Equal(t, "test-cluster", u.Cluster.Id)
		case <-time.After(100 * time.Millisecond):
			t.Fatal("ch1 did not receive update")
		}

		select {
		case u := <-ch2:
			assert.Equal(t, "test-cluster", u.Cluster.Id)
		case <-time.After(100 * time.Millisecond):
			t.Fatal("ch2 did not receive update")
		}

		select {
		case u := <-ch3:
			assert.Equal(t, "test-cluster", u.Cluster.Id)
		case <-time.After(100 * time.Millisecond):
			t.Fatal("ch3 did not receive update")
		}
	})

	t.Run("non-blocking send with slow consumer", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))

		// Register watcher with very small buffer
		slowCh := make(chan *pbv1.ClusterUpdate, 1)
		fastCh := make(chan *pbv1.ClusterUpdate, 10)

		cm.RegisterWatcher(slowCh)
		cm.RegisterWatcher(fastCh)

		// Fill slow watcher's buffer
		slowCh <- &pbv1.ClusterUpdate{}

		// Send notification - should not block
		update := &pbv1.ClusterUpdate{
			Action: pbv1.ClusterUpdate_MODIFIED,
			Cluster: &pbv1.Cluster{
				Id: "test",
			},
		}

		// This should complete quickly (non-blocking)
		done := make(chan struct{})
		go func() {
			cm.NotifyWatchers(update)
			close(done)
		}()

		select {
		case <-done:
			// OK, completed without blocking
		case <-time.After(100 * time.Millisecond):
			t.Fatal("NotifyWatchers blocked on slow consumer")
		}

		// Fast watcher should have received the update
		select {
		case u := <-fastCh:
			assert.Equal(t, "test", u.Cluster.Id)
		case <-time.After(100 * time.Millisecond):
			t.Fatal("fast watcher did not receive update")
		}
	})

	t.Run("no watchers registered", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))

		// Should not panic with no watchers
		update := &pbv1.ClusterUpdate{
			Action: pbv1.ClusterUpdate_ADDED,
			Cluster: &pbv1.Cluster{
				Id: "test",
			},
		}

		cm.NotifyWatchers(update)
	})
}

func TestWatcherLifecycle(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	ch := make(chan *pbv1.ClusterUpdate, 10)

	// Register
	cm.RegisterWatcher(ch)
	assert.Equal(t, 1, len(cm.watchers))

	// Send update
	update := &pbv1.ClusterUpdate{
		Action: pbv1.ClusterUpdate_MODIFIED,
		Cluster: &pbv1.Cluster{
			Id: "test",
		},
	}
	cm.NotifyWatchers(update)

	// Receive update
	select {
	case u := <-ch:
		assert.Equal(t, "test", u.Cluster.Id)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("did not receive update")
	}

	// Unregister
	cm.UnregisterWatcher(ch)
	assert.Equal(t, 0, len(cm.watchers))

	// Send another update - should not be received
	cm.NotifyWatchers(update)

	select {
	case <-ch:
		t.Fatal("received update after unregister")
	case <-time.After(50 * time.Millisecond):
		// OK, did not receive
	}
}

// TestRegisterInvalidationCallback checks the registration of invalidation callbacks.
func TestRegisterInvalidationCallback(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Initially no callbacks
	assert.Equal(t, 0, len(cm.invalidationCallbacks))

	// Register first callback
	called1 := false
	callback1 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called1 = true
	}
	cm.RegisterInvalidationCallback("cluster1", "component1", callback1)
	assert.Equal(t, 1, len(cm.invalidationCallbacks))
	assert.False(t, called1)

	// Register second callback for same cluster, different component
	callback2 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {}
	cm.RegisterInvalidationCallback("cluster1", "component2", callback2)
	assert.Equal(t, 2, len(cm.invalidationCallbacks))

	// Register callback for different cluster
	callback3 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {}
	cm.RegisterInvalidationCallback("cluster2", "component1", callback3)
	assert.Equal(t, 3, len(cm.invalidationCallbacks))
}

// TestRegisterInvalidationCallback_Replace checks the replacement of an existing callback.
func TestRegisterInvalidationCallback_Replace(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register initial callback
	called1 := false
	callback1 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called1 = true
	}
	cm.RegisterInvalidationCallback("cluster1", "component1", callback1)
	assert.Equal(t, 1, len(cm.invalidationCallbacks))

	// Replace with new callback (same cluster+component ID)
	called2 := false
	callback2 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called2 = true
	}
	cm.RegisterInvalidationCallback("cluster1", "component1", callback2)
	assert.Equal(t, 1, len(cm.invalidationCallbacks), "callback count should remain 1 after replacement")

	// Notify - only callback2 should be called
	cm.notifyInvalidation("cluster1", pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "test")
	assert.False(t, called1, "old callback should not be called")
	assert.True(t, called2, "new callback should be called")
}

// TestUnregisterInvalidationCallback checks the removal of invalidation callbacks.
func TestUnregisterInvalidationCallback(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register multiple callbacks
	callback1 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {}
	callback2 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {}
	callback3 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {}

	cm.RegisterInvalidationCallback("cluster1", "component1", callback1)
	cm.RegisterInvalidationCallback("cluster1", "component2", callback2)
	cm.RegisterInvalidationCallback("cluster2", "component1", callback3)
	assert.Equal(t, 3, len(cm.invalidationCallbacks))

	// Unregister first callback
	cm.UnregisterInvalidationCallback("cluster1", "component1")
	assert.Equal(t, 2, len(cm.invalidationCallbacks))

	// Unregister second callback
	cm.UnregisterInvalidationCallback("cluster1", "component2")
	assert.Equal(t, 1, len(cm.invalidationCallbacks))

	// Unregister third callback
	cm.UnregisterInvalidationCallback("cluster2", "component1")
	assert.Equal(t, 0, len(cm.invalidationCallbacks))
}

// TestUnregisterInvalidationCallback_NonExistent checks the removal of a non-existent callback.
func TestUnregisterInvalidationCallback_NonExistent(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register one callback
	callback := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {}
	cm.RegisterInvalidationCallback("cluster1", "component1", callback)
	assert.Equal(t, 1, len(cm.invalidationCallbacks))

	// Try to unregister non-existent callback (should not panic)
	cm.UnregisterInvalidationCallback("cluster1", "component2")
	assert.Equal(t, 1, len(cm.invalidationCallbacks), "callback count should remain 1")

	// Try with non-existent cluster
	cm.UnregisterInvalidationCallback("cluster2", "component1")
	assert.Equal(t, 1, len(cm.invalidationCallbacks), "callback count should remain 1")
}

// TestNotifyInvalidation_NoCallbacks checks notifyInvalidation with no registered callbacks.
func TestNotifyInvalidation_NoCallbacks(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Should not panic with no callbacks
	cm.notifyInvalidation("cluster1", pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "test reason")
}

// TestNotifyInvalidation_SingleCallback checks a single callback invocation.
func TestNotifyInvalidation_SingleCallback(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register callback
	var receivedChangeType pbv1.ClusterUpdate_ChangeType
	var receivedReason string
	called := false

	callback := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called = true
		receivedChangeType = changeType
		receivedReason = reason
	}
	cm.RegisterInvalidationCallback("cluster1", "component1", callback)

	// Notify
	cm.notifyInvalidation("cluster1", pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "token rotation")

	// Verify callback was called with correct parameters
	assert.True(t, called, "callback should be called")
	assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, receivedChangeType)
	assert.Equal(t, "token rotation", receivedReason)
}

// TestNotifyInvalidation_MultipleCallbacks checks several callbacks for one cluster.
func TestNotifyInvalidation_MultipleCallbacks(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register multiple callbacks for same cluster
	called1 := false
	called2 := false
	called3 := false

	callback1 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called1 = true
		assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, changeType)
		assert.Equal(t, "server changed", reason)
	}
	callback2 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called2 = true
		assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, changeType)
		assert.Equal(t, "server changed", reason)
	}
	callback3 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called3 = true
		assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, changeType)
		assert.Equal(t, "server changed", reason)
	}

	cm.RegisterInvalidationCallback("cluster1", "component1", callback1)
	cm.RegisterInvalidationCallback("cluster1", "component2", callback2)
	cm.RegisterInvalidationCallback("cluster1", "component3", callback3)

	// Notify
	cm.notifyInvalidation("cluster1", pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, "server changed")

	// All callbacks for cluster1 should be called
	assert.True(t, called1, "callback1 should be called")
	assert.True(t, called2, "callback2 should be called")
	assert.True(t, called3, "callback3 should be called")
}

// TestNotifyInvalidation_DifferentClusters checks that callbacks of different clusters are isolated.
func TestNotifyInvalidation_DifferentClusters(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Register callbacks for different clusters
	called1 := false
	called2 := false
	called3 := false

	callback1 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called1 = true
	}
	callback2 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called2 = true
	}
	callback3 := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		called3 = true
	}

	cm.RegisterInvalidationCallback("cluster1", "component1", callback1)
	cm.RegisterInvalidationCallback("cluster2", "component1", callback2)
	cm.RegisterInvalidationCallback("cluster3", "component1", callback3)

	// Notify only cluster2
	cm.notifyInvalidation("cluster2", pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "test")

	// Only callback2 should be called
	assert.False(t, called1, "cluster1 callback should not be called")
	assert.True(t, called2, "cluster2 callback should be called")
	assert.False(t, called3, "cluster3 callback should not be called")
}

// TestNotifyInvalidation_ChangeTypes checks that different change types are passed through.
func TestNotifyInvalidation_ChangeTypes(t *testing.T) {
	tests := []struct {
		name       string
		changeType pbv1.ClusterUpdate_ChangeType
		reason     string
	}{
		{
			name:       "METADATA change (token rotation)",
			changeType: pbv1.ClusterUpdate_CHANGE_TYPE_METADATA,
			reason:     "token rotation",
		},
		{
			name:       "CONFIGURATION change (server URL)",
			changeType: pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION,
			reason:     "server URL changed",
		},
		{
			name:       "cluster removed",
			changeType: pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION,
			reason:     "cluster removed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := createTestClusterManager(t, make(map[string]*Cluster))

			var receivedChangeType pbv1.ClusterUpdate_ChangeType
			var receivedReason string
			called := false

			callback := func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
				called = true
				receivedChangeType = changeType
				receivedReason = reason
			}
			cm.RegisterInvalidationCallback("cluster1", "component1", callback)

			// Notify
			cm.notifyInvalidation("cluster1", tt.changeType, tt.reason)

			// Verify
			assert.True(t, called, "callback should be called")
			assert.Equal(t, tt.changeType, receivedChangeType)
			assert.Equal(t, tt.reason, receivedReason)
		})
	}
}
