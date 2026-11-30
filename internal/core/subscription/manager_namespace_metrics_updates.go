// Package subscription contains namespace metrics update callbacks.
package subscription

func (sm *SubscriptionManager) onNamespaceMetricsChanged(clusterName string, pendingNamespaces []string) {
	sm.onClusterMetricsChanged(clusterName, pendingNamespaces, clusterMetricsUpdateConfig{
		countField:      "namespaces",
		droppedMessage:  "Some namespace-metrics-triggered MODIFIED events dropped (channel full or closed)",
		injectedMessage: "Injected namespace-metrics-triggered MODIFIED events",
		subscriptionMatch: func(subscription *Subscription) bool {
			return subscription.usesNamespaceMetricsEnrichment
		},
	})
}

func (sm *SubscriptionManager) onNamespaceMetricsDegradation(clusterName string, isDegraded bool) {
	sm.broadcastMetricsDegradation(clusterName, isDegraded, func(subscription *Subscription) bool {
		return subscription.usesNamespaceMetricsEnrichment
	}, "Namespace metrics degradation event broadcast")
}
