// Package subscription contains workload metrics update callbacks.
package subscription

func workloadKindToResourceType(kind string) string {
	switch kind {
	case "Deployment":
		return "deployments"
	case "DaemonSet":
		return "daemonsets"
	case "StatefulSet":
		return "statefulsets"
	default:
		return ""
	}
}

func (sm *SubscriptionManager) onWorkloadMetricsChanged(clusterName string, refs []WorkloadRef) {
	if sm.ctx.Err() != nil || len(refs) == 0 {
		return
	}
	grouped := groupWorkloadRefs(refs)
	var counts metricsInjectionCounts
	for resourceType, typedRefs := range grouped {
		targets := sm.metricSubscriptions(clusterName, true, func(subscription *Subscription) bool {
			return subscription.usesWorkloadMetricsEnrichment && subscription.resourceType == resourceType
		})
		if len(targets) == 0 {
			continue
		}
		for _, ref := range typedRefs {
			counts.add(sm.injectFromOwnCaches(ref.Namespace+"/"+ref.Name, ref.Namespace, targets, false))
		}
	}
	sm.logMetricsInjection(clusterName, "workloads", len(refs), counts, clusterMetricsUpdateConfig{
		droppedMessage:  "Some workload-metrics-triggered MODIFIED events dropped (channel full or closed)",
		injectedMessage: "Injected workload-metrics-triggered MODIFIED events",
	})
}

func groupWorkloadRefs(refs []WorkloadRef) map[string][]WorkloadRef {
	grouped := make(map[string][]WorkloadRef, 3)
	for _, ref := range refs {
		if resourceType := workloadKindToResourceType(ref.Kind); resourceType != "" {
			grouped[resourceType] = append(grouped[resourceType], ref)
		}
	}
	return grouped
}

func (sm *SubscriptionManager) onWorkloadMetricsDegradation(clusterName string, isDegraded bool) {
	sm.broadcastMetricsDegradation(clusterName, isDegraded, func(subscription *Subscription) bool {
		return subscription.usesWorkloadMetricsEnrichment
	}, "Workload metrics degradation event broadcast")
}
