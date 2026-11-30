// Package kubernetes - notification system for WatchClusters.
//
// Two kinds of subscribers share one non-blocking fan-out (NotifyWatchers):
//   - plain watchers (RegisterWatcher): a full buffer drops the update — the
//     historical WatchClusters behaviour;
//   - overflow watchers (RegisterOverflowWatcher): a full buffer still
//     drops the update, but the drop is SIGNALLED so the consumer can rebuild
//     its view from ListClusters instead of silently diverging.
//
// Registration-side invalidation callbacks live here too.
package kubernetes

import (
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// overflowWatcher pairs an update channel with its drop signal.
type overflowWatcher struct {
	ch       chan<- *pbv1.ClusterUpdate
	overflow chan<- struct{}
}

// RegisterOverflowWatcher registers ch for cluster updates with a drop signal.
//
// Delivery is the same non-blocking send NotifyWatchers uses for plain
// watchers: NotifyWatchers never blocks on this consumer. When ch is full the
// update is dropped and a NON-BLOCKING send is attempted on overflow; give
// overflow a buffer of at least 1 so repeated drops coalesce into one pending
// signal. On the signal the consumer must resynchronise from ListClusters —
// the dropped update itself is not recoverable.
//
// Returns an idempotent unregister function. Neither channel is closed by the
// ClusterManager (the caller owns both). Thread-safe (watchersMutex).
func (cm *ClusterManager) RegisterOverflowWatcher(ch chan<- *pbv1.ClusterUpdate, overflow chan<- struct{}) func() {
	cm.watchersMutex.Lock()
	cm.overflowWatchers = append(cm.overflowWatchers, overflowWatcher{ch: ch, overflow: overflow})
	count := len(cm.overflowWatchers)
	cm.watchersMutex.Unlock()

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"overflow_watchers_count": count,
	}).Debug("Overflow watcher registered")

	return func() { cm.unregisterOverflowWatcher(ch) }
}

func (cm *ClusterManager) unregisterOverflowWatcher(ch chan<- *pbv1.ClusterUpdate) {
	cm.watchersMutex.Lock()
	defer cm.watchersMutex.Unlock()
	for i, watcher := range cm.overflowWatchers {
		if watcher.ch == ch {
			last := len(cm.overflowWatchers) - 1
			cm.overflowWatchers[i] = cm.overflowWatchers[last]
			cm.overflowWatchers[last] = overflowWatcher{}
			cm.overflowWatchers = cm.overflowWatchers[:last]
			return
		}
	}
}

// notifyOverflowWatchersLocked is the overflow-watcher half of NotifyWatchers.
// CALLER MUST HOLD watchersMutex (read). Returns how many updates were dropped.
func (cm *ClusterManager) notifyOverflowWatchersLocked(update *pbv1.ClusterUpdate) int {
	dropped := 0
	for _, watcher := range cm.overflowWatchers {
		select {
		case watcher.ch <- update:
		default:
			dropped++
			select {
			case watcher.overflow <- struct{}{}:
			default: // a signal is already pending — coalesced
			}
		}
	}
	return dropped
}

// RegisterWatcher registers a new watcher channel to receive cluster updates.
//
// Used by the gRPC WatchClusters to subscribe to cluster changes.
// The channel must be buffered to avoid blocking the broadcast.
//
// Parameters:
//   - ch: buffered channel for sending ClusterUpdate events
//
// Thread-safe: uses watchersMutex.
func (cm *ClusterManager) RegisterWatcher(ch chan<- *pbv1.ClusterUpdate) {
	cm.watchersMutex.Lock()
	defer cm.watchersMutex.Unlock()

	cm.watchers = append(cm.watchers, ch)

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"watchers_count": len(cm.watchers),
	}).Debug("Watcher registered")
}

// UnregisterWatcher removes a watcher channel from the list of active watchers.
//
// Called when a gRPC client disconnects (defer in WatchClusters).
// It does NOT close the channel - that is the caller's responsibility.
//
// Parameters:
//   - ch: the channel to remove
//
// Thread-safe: uses watchersMutex.
func (cm *ClusterManager) UnregisterWatcher(ch chan<- *pbv1.ClusterUpdate) {
	cm.watchersMutex.Lock()
	defer cm.watchersMutex.Unlock()

	// Find and remove the watcher
	for i, watcher := range cm.watchers {
		if watcher == ch {
			// Remove by swapping with last element
			cm.watchers[i] = cm.watchers[len(cm.watchers)-1]
			cm.watchers = cm.watchers[:len(cm.watchers)-1]

			cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"watchers_count": len(cm.watchers),
			}).Debug("Watcher unregistered")
			return
		}
	}
}

// NotifyWatchers sends a ClusterUpdate to all active watchers.
//
// Used when:
// - A cluster's health status changes (health validator)
// - kubeconfig changes (file watcher: ADDED/MODIFIED/REMOVED)
//
// Non-blocking send:
//   - Uses select with default to avoid blocking
//   - Slow consumers do not block other watchers
//   - When the buffer is full the event is skipped (graceful degradation)
//   - Overflow watchers get the same non-blocking send; when it
//     overflows, a non-blocking loss signal is sent (see RegisterOverflowWatcher)
//
// Parameters:
//   - update: the ClusterUpdate event to broadcast
//
// Thread-safe: uses watchersMutex (RLock for read-only).
func (cm *ClusterManager) NotifyWatchers(update *pbv1.ClusterUpdate) {
	cm.watchersMutex.RLock()
	defer cm.watchersMutex.RUnlock()

	if len(cm.watchers) == 0 && len(cm.overflowWatchers) == 0 {
		return
	}

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"watchers_count":          len(cm.watchers),
		"overflow_watchers_count": len(cm.overflowWatchers),
		"action":                  update.Action.String(),
		"cluster_id":              update.Cluster.GetId(),
	}).Debug("Broadcasting cluster update to watchers")

	if signalled := cm.notifyOverflowWatchersLocked(update); signalled > 0 {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"signalled_count":         signalled,
			"overflow_watchers_count": len(cm.overflowWatchers),
		}).Warn("Cluster update dropped for overflow watchers; resync signalled")
	}

	// Broadcast to all watchers (non-blocking)
	droppedCount := 0
	for _, watcher := range cm.watchers {
		select {
		case watcher <- update:
			// Successfully sent
		default:
			// Channel buffer full, skip this watcher (slow consumer)
			droppedCount++
		}
	}

	if droppedCount > 0 {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"dropped_count":  droppedCount,
			"total_watchers": len(cm.watchers),
		}).Warn("Some cluster updates were dropped due to slow consumers")
	}
}

// RegisterInvalidationCallback registers a callback for notifications about an upcoming invalidation.
//
// The callback is called BEFORE the caches (ClientPool, InformerPool, etc) are actually invalidated.
// This lets components prepare for the invalidation and recover gracefully.
//
// Parameters:
//   - clusterID: ID of the cluster the callback is registered for
//   - callbackID: unique callback ID (for example, "aggregator_pool", "subscription_manager")
//   - callback: the function to call on invalidation
//
// Important:
//   - A component can register only one callback per cluster
//   - Registering again with the same callbackID replaces the old callback
//   - The callback is called SYNCHRONOUSLY and must be fast (< 100ms)
//
// Thread-safe: uses invalidationCallbacksMutex.
func (cm *ClusterManager) RegisterInvalidationCallback(clusterID, callbackID string, callback InvalidationCallback) {
	cm.invalidationCallbacksMutex.Lock()
	defer cm.invalidationCallbacksMutex.Unlock()

	// key = "clusterID:callbackID" for uniqueness
	key := clusterID + ":" + callbackID

	// Check whether a callback with this ID already exists
	if callbacks, exists := cm.invalidationCallbacks[key]; exists && len(callbacks) > 0 {
		// Replace existing callback
		cm.invalidationCallbacks[key] = []InvalidationCallback{callback}
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id":  clusterID,
			"callback_id": callbackID,
		}).Debug("Invalidation callback replaced")
	} else {
		// Register new callback
		cm.invalidationCallbacks[key] = []InvalidationCallback{callback}
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id":  clusterID,
			"callback_id": callbackID,
		}).Debug("Invalidation callback registered")
	}
}

// UnregisterInvalidationCallback removes a callback for a cluster.
//
// Called when a component is no longer interested in notifications
// (for example, when an aggregator is released from the pool).
//
// Parameters:
//   - clusterID: cluster ID
//   - callbackID: ID of the callback to remove
//
// Thread-safe: uses invalidationCallbacksMutex.
func (cm *ClusterManager) UnregisterInvalidationCallback(clusterID, callbackID string) {
	cm.invalidationCallbacksMutex.Lock()
	defer cm.invalidationCallbacksMutex.Unlock()

	key := clusterID + ":" + callbackID

	if _, exists := cm.invalidationCallbacks[key]; exists {
		delete(cm.invalidationCallbacks, key)
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id":  clusterID,
			"callback_id": callbackID,
		}).Debug("Invalidation callback unregistered")
	}
}

// notifyInvalidation notifies all registered callbacks about an upcoming invalidation.
//
// Called BEFORE the caches are actually invalidated in invalidateClusterCaches().
// The callbacks are called SYNCHRONOUSLY in the current goroutine, which guarantees they
// get the notification before the invalidation starts.
//
// Parameters:
//   - clusterID: ID of the cluster that will be invalidated
//   - changeType: type of change (CONFIGURATION or METADATA)
//   - reason: invalidation reason (for logging)
//
// Thread-safe: uses invalidationCallbacksMutex (RLock).
func (cm *ClusterManager) notifyInvalidation(clusterID string, changeType pbv1.ClusterUpdate_ChangeType, reason string) {
	cm.invalidationCallbacksMutex.RLock()
	defer cm.invalidationCallbacksMutex.RUnlock()

	// Collect all callbacks for this cluster
	var callbacksToInvoke []InvalidationCallback
	for key, callbacks := range cm.invalidationCallbacks {
		// key format: "clusterID:callbackID"
		if len(key) > len(clusterID) && key[:len(clusterID)] == clusterID && key[len(clusterID)] == ':' {
			callbacksToInvoke = append(callbacksToInvoke, callbacks...)
		}
	}

	if len(callbacksToInvoke) == 0 {
		return
	}

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":      clusterID,
		"change_type":     changeType.String(),
		"reason":          reason,
		"callbacks_count": len(callbacksToInvoke),
	}).Debug("Notifying invalidation callbacks")

	// Call the callbacks synchronously
	for _, callback := range callbacksToInvoke {
		callback(changeType, reason)
	}
}
