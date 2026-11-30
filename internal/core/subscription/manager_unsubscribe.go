// Package subscription - manager_unsubscribe.go
//
// Unsubscribe path for SubscriptionManager. Complements manager_subscribe.go.
//
//   - Unsubscribe: idempotent teardown — transitions to DISCONNECTED, cancels
//     subscription ctx, releases exactly the informer it acquired (once),
//     releases all acquired enrichers/pollers, clears hybrid buffer, closes
//     event channel, removes from collection
//   - UnsubscribeByStream: lookup subscription by its gRPC stream then
//     delegate to Unsubscribe (used when the stream handler exits without
//     an explicit subscription ID)
package subscription

import (
	"fmt"

	"google.golang.org/grpc"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Unsubscribe ends a subscription cleanly and frees its resources.
// Idempotent: safe to call again for an already removed subscription.
func (sm *SubscriptionManager) Unsubscribe(subscriptionID string) error {
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{"subscription_id": subscriptionID}).Info("Unsubscribing")

	// Get the subscription
	subscription, exists := sm.getSubscription(subscriptionID)
	if !exists {
		// Already unsubscribed - idempotent behavior
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscriptionID,
		}).Debug("Unsubscribe called for non-existent subscription (already cleaned up)")
		return nil
	}

	sm.disconnectSubscription(subscription)
	subscription.cancel()
	sm.releaseSubscriptionInformer(subscription)
	sm.deregisterSubscriptionHandler(subscription)
	sm.releaseSubscriptionEnrichers(subscription)

	// Remove the subscription from the collection
	sm.removeSubscription(subscriptionID)

	// Close the buffer
	if subscription.hybridBuffer != nil {
		subscription.hybridBuffer.Clear()
	}

	// Close the event channel (sets the eventChannelClosed flag)
	subscription.CloseEventChannel()

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{"subscription_id": subscriptionID}).Info("Subscription removed successfully")
	return nil
}

func (sm *SubscriptionManager) disconnectSubscription(subscription *Subscription) {
	stateManager := subscription.GetStateManager()
	if stateManager == nil {
		subscription.SetStatus(DISCONNECTED)
		return
	}
	if err := stateManager.TransitionTo(STATE_DISCONNECTED, "Subscription unsubscribed"); err != nil {
		sm.logger.WithFields(map[string]any{
			"subscription_id": subscription.subscriptionID, "error": err.Error(),
		}).Warn("Failed to transition to DISCONNECTED state")
	}
	stateManager.Stop()
}

// releaseSubscriptionInformer drops the reference this subscription acquired,
// once, whoever calls first. A subscription that never acquired one (its
// Subscribe failed, or a test built it by hand) has nothing to release.
func (sm *SubscriptionManager) releaseSubscriptionInformer(subscription *Subscription) {
	subscription.releaseSource()
}

// releaseAcquiredInformer is the release Subscribe records: exactly the
// informer it acquired. After an invalidation removed that informer
// from the pool there is nothing left to release, and a fresh entry under the
// same key is not touched.
func (sm *SubscriptionManager) releaseAcquiredInformer(subscription *Subscription, mi *informer.ManagedInformer) {
	if sm.informerPool == nil {
		return
	}
	if err := sm.informerPool.ReleaseInformer(mi); err != nil {
		sm.logger.WithFields(map[string]any{
			"subscription_id": subscription.subscriptionID, "informer_key": mi.GetKey(), "error": err,
		}).Warn("Failed to release informer")
	}
}

func (sm *SubscriptionManager) deregisterSubscriptionHandler(subscription *Subscription) {
	if err := subscription.boundSource().remove(); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "error": err.Error(),
		}).Debug("Failed to deregister subscription event handler")
	}
}

// UnsubscribeByStream finds a subscription by its gRPC stream and cancels it.
func (sm *SubscriptionManager) UnsubscribeByStream(stream grpc.ServerStream) error {
	// First find the subscription ID
	var foundSubscriptionID string

	sm.mutex.RLock()
	for subscriptionID, subscription := range sm.subscriptions {
		if subscription.stream == stream {
			foundSubscriptionID = subscriptionID
			break
		}
	}
	sm.mutex.RUnlock()

	if foundSubscriptionID == "" {
		return fmt.Errorf("subscription with provided stream not found")
	}

	// Now call the regular Unsubscribe
	return sm.Unsubscribe(foundSubscriptionID)
}
