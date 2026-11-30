// Package subscription - SubscriptionManager endpoint update operations
//
// Contains:
// - onEndpointChanged() - callback handler for EndpointEnricher
//
// Handles synthetic MODIFIED events when endpoint data changes
// without corresponding service object changes. The service comes from each
// target subscription's own cache: the endpoint enricher reads
// with Scout's credential, which says nothing about who may see the service.
package subscription

import (
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// onEndpointChanged is called from EndpointEnricher debounce timer when endpoint data changes.
// Runs in time.AfterFunc goroutine — NOT in event loop.
// Finds matching service subscriptions and injects MODIFIED event via TrySendEvent.
//
// Injected event flow:
//
//	TrySendEvent → eventChannel → event loop (select case in subscriptionEventHandler) →
//	processSubscriptionEvent → applySubscriptionFilters (label/field selectors) →
//	sendEventToStream → enrichServiceStructuredData (reads FRESH cache) → client
func (sm *SubscriptionManager) onEndpointChanged(clusterID, namespace, serviceName string) {
	if sm.ctx.Err() != nil || serviceName == "" {
		return
	}
	targets := sm.metricSubscriptions(clusterID, true, func(subscription *Subscription) bool {
		return subscription.usesEndpointEnrichment &&
			(subscription.namespace == "" || subscription.namespace == namespace)
	})
	if len(targets) == 0 {
		return
	}
	counts := sm.injectFromOwnCaches(namespace+"/"+serviceName, "", targets, true)
	if counts.dropped > 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterID, "namespace": namespace, "service": serviceName, "dropped": counts.dropped,
		}).Warn("Some endpoint-triggered MODIFIED events dropped (channel full or closed)")
	}
	if counts.injected > 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterID, "namespace": namespace, "service": serviceName,
			"injected": counts.injected, "dropped": counts.dropped,
		}).Debug("Injected endpoint-triggered MODIFIED for service")
	}
}
