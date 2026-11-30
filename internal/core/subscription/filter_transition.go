// Package subscription - filter_transition.go
//
// Predicate-leg transition helper for filter-exit/filter-entry synthesis.
//
// All drop-sites that previously called ResourceFilters.MatchesEvent and bailed on
// `false` now route through SubscriptionManager.applyMatchTransition, which:
//   - synthesizes a DELETED event when an object that was previously sent stops
//     matching the selector (filter-exit);
//   - rewrites a MODIFIED event into ADDED when an object that was NOT sent
//     starts matching the selector (filter-entry);
//   - passes through unchanged events on (matched-before=true, matches-now=true);
//   - drops events that never matched (matched-before=false, matches-now=false).
//
// Gated by SubscriptionConfig.SelectorExitSynthesis (default: true). When false,
// the helper falls back to the legacy single-leg predicate (matchesNow only),
// preserving prior behaviour for clients that do not need filter-exit semantics.
//
// Bulk vs live: bulk events always carry Type="ADDED" + IsBulk=true by
// construction (manager_bulk.processChunk and HybridBuffer drain). Therefore:
//   - the filter-entry MODIFIED→ADDED branch is naturally unreachable for
//     bulk events (no special-case needed);
//   - the filter-exit log reason switches between "bulk_filter_exit" and
//     "filter_exit" based on event.IsBulk so log volume per phase remains
//     attributable.
//
// A registration's replay may be buffered unchecked: the
// HybridBuffer drain and sendReplay then apply the transition themselves
// (checkedForSend), on the object decoded to send it.
//
// Helpers in this file:
//   - applyMatchTransition: the core transition method (sole entry point for
//     every drop-site).
//   - extractNamespaceName: shared helper to pull namespace/name off
//     *unstructured.Unstructured / map payloads, or any object's metadata
//     (meta.Accessor: a stored compact object) — used by all
//     sentObjects writes that must populate sentRecord{namespace,name}.
package subscription

import (
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// applyMatchTransition computes the (event, shouldSend) tuple for a single
// inbound event. Used by every drop-site (manager_event_handler,
// manager_streaming, manager_bulk processChunk, and checkedForSend for the
// HybridBuffer drain and sendReplay).
//
// Returns the (possibly transformed) event and a bool indicating whether the
// caller should proceed to send it. Returned event MAY differ from input:
//   - Type rewritten to "DELETED" for filter-exit (matchedBefore && !matchesNow)
//   - Type rewritten to "ADDED" for filter-entry on MODIFIED input
//     (!matchedBefore && matchesNow && event.Type=="MODIFIED")
//
// Reads sentObjects[uid] under subscription.sentMutex.RLock(). Caller is
// responsible for updating sentObjects AFTER successful send (existing
// contract — see subscriptionEventHandler.sendLiveEvent in manager_event_handler.go).
//
// Kill-switch (SelectorExitSynthesis=false): falls back to single-leg
// predicate (matchesNow only) — preserves legacy drop-on-mismatch semantics.
func (sm *SubscriptionManager) applyMatchTransition(
	subscription *Subscription,
	uid string,
	event ResourceEvent,
) (ResourceEvent, bool) {
	filters := subscription.GetResourceFilters()
	if filters == nil {
		return event, true // No filter → pass through (legacy behaviour)
	}

	// "Was it sent before?" — proxy for "did it match before?"
	var wasSent bool
	if uid != "" {
		subscription.sentMutex.RLock()
		_, wasSent = subscription.sentObjects[uid]
		subscription.sentMutex.RUnlock()
	}

	matchedBefore, matchesNow := filters.MatchOldNew(event, wasSent)

	// Kill-switch: fall back to legacy single-leg predicate.
	if !sm.lifecycleConfig.Subscription.SelectorExitSynthesis {
		return event, matchesNow
	}

	switch {
	case matchedBefore && !matchesNow:
		// Filter-exit: synthesize DELETED. Reason tag varies by phase.
		reason := "filter_exit"
		if event.IsBulk {
			reason = "bulk_filter_exit"
		}
		synth := event
		synth.Type = "DELETED"
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID,
			"uid":             uid,
			"synthetic":       true,
			"reason":          reason,
		}).Debug("Synthesized DELETED on filter exit")
		return synth, true

	case !matchedBefore && matchesNow && event.Type == "MODIFIED":
		// Filter-entry: rewrite MODIFIED → ADDED so client sees row appear.
		// Unreachable for bulk (event.Type=="ADDED") — branch guards itself.
		rewritten := event
		rewritten.Type = "ADDED"
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID,
			"uid":             uid,
			"synthetic":       true,
			"reason":          "filter_entry",
		}).Debug("Rewrote MODIFIED → ADDED on filter entry")
		return rewritten, true

	case !matchedBefore && !matchesNow:
		// Never matched → drop.
		return event, false

	default:
		// matchedBefore && matchesNow → pass through unchanged.
		return event, true
	}
}

// extractNamespaceName pulls (namespace, name) off a Kubernetes object payload.
// Handles *unstructured.Unstructured (standard informer cache type),
// map[string]any (rare degraded path) and any object with metadata — a stored
// compact object among them. Returns empty strings for unknown
// types — callers MUST tolerate "" (e.g. cluster-scoped resources have
// namespace="").
//
// Used by sentObjects writes that must populate the new sentRecord
// {namespace, name} fields.
func extractNamespaceName(obj any) (string, string) {
	if obj == nil {
		return "", ""
	}
	if u, ok := obj.(*unstructured.Unstructured); ok {
		return u.GetNamespace(), u.GetName()
	}
	if m, ok := obj.(map[string]any); ok {
		md, _ := m["metadata"].(map[string]any)
		if md == nil {
			return "", ""
		}
		ns, _ := md["namespace"].(string)
		name, _ := md["name"].(string)
		return ns, name
	}
	if accessor, err := meta.Accessor(obj); err == nil {
		return accessor.GetNamespace(), accessor.GetName()
	}
	return "", ""
}
