// Package subscription contains shared metrics-driven subscription updates.
// Every injection reads the object from the target subscription's own cache
// (subscription_cache.go): the change itself comes from data Scout
// reads with its own credential and says nothing about who may see the object.
package subscription

import (
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

type metricsInjectionCounts struct {
	injected int
	dropped  int
	skipped  int
}

type clusterMetricsUpdateConfig struct {
	countField        string
	droppedMessage    string
	injectedMessage   string
	subscriptionMatch func(*Subscription) bool
}

// onClusterMetricsChanged injects a MODIFIED event for each changed
// cluster-scoped object (nodes, namespaces) into the matching subscriptions
// whose own cache holds it.
func (sm *SubscriptionManager) onClusterMetricsChanged(
	clusterName string,
	names []string,
	config clusterMetricsUpdateConfig,
) {
	if sm.ctx.Err() != nil || len(names) == 0 {
		return
	}
	targets := sm.metricSubscriptions(clusterName, true, config.subscriptionMatch)
	if len(targets) == 0 {
		return
	}

	var counts metricsInjectionCounts
	for _, name := range names {
		counts.add(sm.injectFromOwnCaches(name, "", targets, false))
	}
	sm.logMetricsInjection(clusterName, config.countField, len(names), counts, config)
}

// injectFromOwnCaches sends a MODIFIED event for key to every target whose own
// informer cache holds the object, carrying that cache's object: a subscription
// never receives an object its own informer did not list. A target without it
// counts as skipped.
//
// repairDropped marks an event dropped on a full channel for the subscription
// repair. Only endpoints need it: they change rarely, so a lost
// update would stay until the next change. A metrics update is replaced by the
// next poll, and marking those under load would only turn a slow client's
// repairs into recovery bulk syncs.
func (sm *SubscriptionManager) injectFromOwnCaches(
	key, namespace string,
	targets []*Subscription,
	repairDropped bool,
) metricsInjectionCounts {
	var counts metricsInjectionCounts
	for _, subscription := range targets {
		object := subscription.cachedObject(key)
		if object == nil {
			counts.skipped++
			continue
		}
		counts.add(sm.injectMetricsObject(object, subscription, namespace, repairDropped))
	}
	return counts
}

func (sm *SubscriptionManager) metricSubscriptions(
	clusterName string,
	skipBulkSync bool,
	matches func(*Subscription) bool,
) []*Subscription {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()
	var targets []*Subscription
	for _, subscription := range sm.subscriptions {
		if subscription.clusterName != clusterName || subscription.ctx.Err() != nil {
			continue
		}
		if skipBulkSync && subscription.bulkSyncPhase.Load() {
			continue
		}
		if matches(subscription) {
			targets = append(targets, subscription)
		}
	}
	return targets
}

// injectMetricsObject sends object to subscription. object is the
// subscription's own copy (the informer.Source contract: GetCachedObject
// returns a copy owned by the caller), so it is sent as is.
func (sm *SubscriptionManager) injectMetricsObject(
	object *unstructured.Unstructured,
	subscription *Subscription,
	namespace string,
	repairDropped bool,
) metricsInjectionCounts {
	var counts metricsInjectionCounts
	if namespace != "" && subscription.namespace != "" && subscription.namespace != namespace {
		counts.skipped++
		return counts
	}
	event := ResourceEvent{Type: "MODIFIED", Object: object}
	if filters := subscription.GetResourceFilters(); filters != nil && !filters.MatchesEvent(event) {
		counts.skipped++
		return counts
	}
	if subscription.TrySendEvent(event) {
		counts.injected++
	} else {
		counts.dropped++
		if repairDropped {
			recordDrop(subscription, dropPathEnrichment, string(object.GetUID()))
		}
	}
	return counts
}

func (c *metricsInjectionCounts) add(other metricsInjectionCounts) {
	c.injected += other.injected
	c.dropped += other.dropped
	c.skipped += other.skipped
}

func (sm *SubscriptionManager) logMetricsInjection(
	clusterName string,
	countField string,
	itemCount int,
	counts metricsInjectionCounts,
	config clusterMetricsUpdateConfig,
) {
	if counts.dropped > 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName, countField: itemCount,
			"dropped": counts.dropped, "injected": counts.injected,
		}).Warn(config.droppedMessage)
	}
	if counts.injected > 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName, countField: itemCount,
			"injected": counts.injected, "dropped": counts.dropped, "skipped": counts.skipped,
		}).Debug(config.injectedMessage)
	}
}

func (sm *SubscriptionManager) broadcastMetricsDegradation(
	clusterName string,
	isDegraded bool,
	matches func(*Subscription) bool,
	message string,
) {
	if sm.ctx.Err() != nil {
		return
	}
	targets := sm.metricSubscriptions(clusterName, false, matches)
	if len(targets) == 0 {
		return
	}
	eventType, eventTypeString := metricsDegradationEvent(isDegraded)
	var sent, dropped int
	for _, subscription := range targets {
		update := &pbv1.ResourceUpdate{
			EventType: eventType,
			Timestamp: timestamppb.Now(),
			Metadata: &pbv1.SubscriptionMetadata{
				SubscriptionId: subscription.GetSubscriptionID(),
				ClusterId:      subscription.GetClusterName(),
				ResourceType:   subscription.GetResourceType(),
				Namespace:      subscription.GetNamespace(),
			},
		}
		event := ResourceEvent{Type: eventTypeString, PrebuiltUpdate: update}
		if subscription.TrySendEvent(event) {
			sent++
		} else {
			dropped++
		}
	}
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName, "eventType": eventTypeString, "sent": sent, "dropped": dropped,
	}).Info(message)
}

func metricsDegradationEvent(degraded bool) (pbv1.ResourceUpdate_EventType, string) {
	if degraded {
		return pbv1.ResourceUpdate_METRICS_DEGRADED, "METRICS_DEGRADED"
	}
	return pbv1.ResourceUpdate_METRICS_RESTORED, "METRICS_RESTORED"
}
