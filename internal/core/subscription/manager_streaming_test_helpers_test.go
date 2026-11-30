// manager_streaming_test_helpers_test.go contains predicates retained for legacy unit coverage.
package subscription

func (sm *SubscriptionManager) applySubscriptionFilters(subscription *Subscription, event ResourceEvent) bool {
	filters := subscription.GetResourceFilters()
	return filters == nil || filters.MatchesEvent(event)
}
