// Package subscription contains node metrics update callbacks.
package subscription

func (sm *SubscriptionManager) onNodeMetricsChanged(clusterName string, pendingNodes []string) {
	sm.onClusterMetricsChanged(clusterName, pendingNodes, clusterMetricsUpdateConfig{
		countField:      "nodes",
		droppedMessage:  "Some node-metrics-triggered MODIFIED events dropped (channel full or closed)",
		injectedMessage: "Injected node-metrics-triggered MODIFIED events",
		subscriptionMatch: func(subscription *Subscription) bool {
			return subscription.usesNodeMetricsEnrichment
		},
	})
}

func (sm *SubscriptionManager) onNodeMetricsDegradation(clusterName string, isDegraded bool) {
	sm.broadcastMetricsDegradation(clusterName, isDegraded, func(subscription *Subscription) bool {
		return subscription.usesNodeMetricsEnrichment
	}, "Node metrics degradation event broadcast")
}
