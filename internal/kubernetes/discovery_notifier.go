// Package kubernetes contains the Scout integration with the Kubernetes API.
//
// DiscoveryNotifier provides a debounced notification mechanism
// for WatchApiDiscovery subscribers.
//
// Architecture:
//   - Timer-based debouncing (non-blocking)
//   - Batch multiple updates within the debounce window (default: 2s)
//   - Send a single notification after the window expires
//   - Thread-safe subscriber management
//
// Workflow:
//  1. Discovery cache update → NotifyDebounced() (non-blocking)
//  2. The timer resets on every update within the debounce window
//  3. After the window expires → sendNotifications() (async)
//  4. Subscribers receive a signal → fetch a snapshot from the cache
package kubernetes

import (
	"sync"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// DiscoveryNotifier manages debounced notifications for Discovery cache updates.
// Thread-safe for concurrent operations.
type DiscoveryNotifier struct {
	clusterID        string
	debounceInterval time.Duration
	logger           *logpkg.Logger

	mu          sync.Mutex
	timer       *time.Timer
	subscribers map[string]chan struct{} // subscriberID -> notification channel

	// For graceful shutdown
	stopped bool
}

// NewDiscoveryNotifier creates a new notifier for a cluster.
func NewDiscoveryNotifier(
	clusterID string,
	debounceInterval time.Duration,
	logger *logpkg.Logger,
) *DiscoveryNotifier {
	return &DiscoveryNotifier{
		clusterID:        clusterID,
		debounceInterval: debounceInterval,
		logger:           logger,
		subscribers:      make(map[string]chan struct{}),
		stopped:          false,
	}
}

// Subscribe adds a subscriber to receive notifications.
// It returns a channel for receiving notifications (signal only).
//
// The subscriber should:
//  1. Receive the signal from the channel
//  2. Fetch a snapshot from DiscoveryCache.GetSnapshot()
//  3. Send the snapshot to the client
func (dn *DiscoveryNotifier) Subscribe(subscriberID string) chan struct{} {
	dn.mu.Lock()
	defer dn.mu.Unlock()

	if dn.stopped {
		dn.logger.TypedWarnf(logpkg.LogTypeKubernetes,
			"Subscribe called on stopped notifier for cluster %s, subscriber %s",
			dn.clusterID, subscriberID)
		return nil
	}

	// Safety net: should never trigger with unique IDs from discovery.go.
	// Kept as defensive code — logs warning and reuses channel if duplicate ID somehow occurs.
	if ch, exists := dn.subscribers[subscriberID]; exists {
		dn.logger.TypedWarnf(logpkg.LogTypeKubernetes,
			"Subscriber %s already exists for cluster %s, reusing channel",
			subscriberID, dn.clusterID)
		return ch
	}

	// Buffered channel (size=1) for a non-blocking send
	ch := make(chan struct{}, 1)
	dn.subscribers[subscriberID] = ch

	dn.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Subscriber %s added to Discovery notifier for cluster %s (total: %d)",
		subscriberID, dn.clusterID, len(dn.subscribers))

	return ch
}

// Unsubscribe removes a subscriber.
func (dn *DiscoveryNotifier) Unsubscribe(subscriberID string) {
	dn.mu.Lock()
	defer dn.mu.Unlock()

	if ch, exists := dn.subscribers[subscriberID]; exists {
		close(ch)
		delete(dn.subscribers, subscriberID)

		dn.logger.TypedInfof(logpkg.LogTypeKubernetes,
			"Subscriber %s removed from Discovery notifier for cluster %s (remaining: %d)",
			subscriberID, dn.clusterID, len(dn.subscribers))
	}
}

// NotifyDebounced triggers a debounced notification.
// NON-BLOCKING: returns immediately, the notification is sent asynchronously after the debounce window.
//
// Logic:
//   - First call: creates a timer for debounceInterval
//   - Later calls within the window: reset the timer
//   - After the window expires: send the notifications (async)
func (dn *DiscoveryNotifier) NotifyDebounced() {
	dn.mu.Lock()
	defer dn.mu.Unlock()

	if dn.stopped {
		return
	}

	// Reset the existing timer or create a new one
	if dn.timer != nil {
		// Stop the timer and drain the channel if there is a pending event
		if !dn.timer.Stop() {
			select {
			case <-dn.timer.C:
			default:
			}
		}
		dn.timer.Reset(dn.debounceInterval)
	} else {
		// Create a new timer
		dn.timer = time.AfterFunc(dn.debounceInterval, func() {
			dn.sendNotifications()
		})
	}

	dn.logger.TypedDebugf(logpkg.LogTypeKubernetes,
		"Discovery notification debounced for cluster %s (window: %v)",
		dn.clusterID, dn.debounceInterval)
}

// sendNotifications sends notifications to all subscribers.
// Called asynchronously from the timer goroutine.
//
// Lock held during entire send loop: channels are buffered(1) + select/default → send never blocks,
// so holding the lock is safe and eliminates data race between send and Unsubscribe/Stop close.
func (dn *DiscoveryNotifier) sendNotifications() {
	dn.mu.Lock()
	defer dn.mu.Unlock()

	if dn.stopped {
		return
	}

	subscriberCount := len(dn.subscribers)
	if subscriberCount == 0 {
		dn.logger.TypedDebugf(logpkg.LogTypeKubernetes,
			"No subscribers for Discovery notifications in cluster %s",
			dn.clusterID)
		return
	}

	// Send the notifications (non-blocking via select/default)
	// recover is defense-in-depth in case external code closes the channel (not via Unsubscribe/Stop)
	sentCount := 0
	for _, ch := range dn.subscribers {
		sent := func() (sent bool) {
			defer func() {
				if r := recover(); r != nil {
					dn.logger.TypedWarnf(logpkg.LogTypeKubernetes,
						"Recovered from send on closed channel in cluster %s: %v",
						dn.clusterID, r)
				}
			}()
			select {
			case ch <- struct{}{}:
				return true
			default:
				return false
			}
		}()
		if sent {
			sentCount++
		}
	}

	dn.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Discovery notifications sent for cluster %s: %d/%d subscribers notified",
		dn.clusterID, sentCount, subscriberCount)
}

// SendNotificationsForTest exposes sendNotifications for deterministic testing.
// Production code uses NotifyDebounced() which triggers async via timer.
func (dn *DiscoveryNotifier) SendNotificationsForTest() {
	dn.sendNotifications()
}

// SubscriberCount returns the number of active subscribers.
func (dn *DiscoveryNotifier) SubscriberCount() int {
	dn.mu.Lock()
	defer dn.mu.Unlock()
	return len(dn.subscribers)
}

// Stop stops the notifier and closes all subscriber channels.
// For graceful shutdown.
func (dn *DiscoveryNotifier) Stop() {
	dn.mu.Lock()
	defer dn.mu.Unlock()

	if dn.stopped {
		return
	}

	dn.stopped = true

	// Stop the timer
	if dn.timer != nil {
		dn.timer.Stop()
		dn.timer = nil
	}

	// Close all subscriber channels
	for subscriberID, ch := range dn.subscribers {
		close(ch)
		dn.logger.TypedDebugf(logpkg.LogTypeKubernetes,
			"Closed subscriber channel for %s in cluster %s",
			subscriberID, dn.clusterID)
	}
	dn.subscribers = make(map[string]chan struct{})

	dn.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Discovery notifier stopped for cluster %s", dn.clusterID)
}
