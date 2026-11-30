// filter_transition_audit_test.go: regression tests for the audit fixes
// of the filter-transition helper.
//
// Why a separate file: the two audit fixes were merged with NO regression
// tests — the original filter_transition_test.go and manager_bulk_test.go
// exercise pre-existing paths that pass identically with or without the audit
// fix. The tests below would FAIL if either fix is reverted:
//
//  1. TestProcessSubscriptionEvent_TransitionAppliedSkipsHelper — verifies
//     that processSubscriptionEvent honours the TransitionApplied=true flag
//     and does NOT re-run applyMatchTransition at dequeue. Without the fix
//     (manager_streaming.go gating on event.TransitionApplied), the second
//     call would compute matchedBefore=false (sentObjects mutated by the
//     enqueue site) and DROP synthetic DELETED events.
//
//  2. TestPrepopulateSentObjectsBatch_SelectorFiltering — verifies that
//     cached objects NOT matching the subscription's selector are excluded
//     from sentObjects. Without the fix (manager_bulk.go applying
//     filters.MatchesEvent), every non-matching object would land in
//     sentObjects and processChunk's applyMatchTransition would synthesize
//     spurious DELETED for each (matchedBefore=true, matchesNow=false).
//
// Both behaviours are silent in production until the synthesis path is
// exercised — that's why the original audit caught them only by code review.
// These tests close the test-gap so future refactors can't silently
// reintroduce the bugs.
package subscription

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// makePodWithRV returns a Pod with labels and resourceVersion set, suitable
// for prepopulate / processSubscriptionEvent tests (extractUIDAndRV needs RV).
func makePodWithRV(uid, rv, name, namespace string, labels map[string]string) *unstructured.Unstructured {
	pod := makePod(uid, name, namespace, labels, nil)
	md := pod.Object["metadata"].(map[string]interface{})
	md["resourceVersion"] = rv
	return pod
}

// TestProcessSubscriptionEvent_TransitionAppliedSkipsHelper proves the audit
// fix in manager_streaming.go:216-223 actually skips applyMatchTransition
// when event.TransitionApplied=true.
//
// Setup: subscription has a label selector "app=foo". sentObjects is empty
// (simulates state immediately after the enqueue site deleted the UID
// post-TrySendEvent — the exact race the audit fix targets). Construct a
// synthetic DELETED carrying a NON-matching object (its labels were stripped,
// which is what triggered the filter-exit synthesis upstream) and mark it
// TransitionApplied=true.
//
// WITHOUT the fix, processSubscriptionEvent would call applyMatchTransition
// again: wasSent=false (sentObjects empty), matchesNow=false (object doesn't
// match selector) → !matchedBefore && !matchesNow → DROP. With the fix, the
// dequeue site short-circuits and the DELETED reaches the stream.
func TestProcessSubscriptionEvent_TransitionAppliedSkipsHelper(t *testing.T) {
	sm, cleanup := setupTestManager(t)
	defer cleanup()

	stream := &MockServerStream{ctx: context.Background()}
	sub := &Subscription{
		subscriptionID: "audit-trans-1",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         stream,
		eventChannel:   make(chan ResourceEvent, 4),
		status:         LIVE,
		sentObjects:    make(map[string]sentRecord),
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	// Label-selector filter — the synthetic DELETED's object does NOT match it.
	filters := makeFilters(t, "app=foo", "")
	sub.mutex.Lock()
	sub.filters = filters
	sub.mutex.Unlock()

	// sentObjects is empty (simulates state immediately after the enqueue site
	// deleted the UID post-TrySendEvent — the exact race the audit fix targets).

	// Synthetic DELETED carrying the original (non-matching) object, marked as
	// already-transitioned by the upstream enqueue site.
	pod := makePodWithRV("uid-trans-1", "100", "pod-trans-1", "default",
		map[string]string{"app": "bar"}) // does NOT match "app=foo"
	syntheticDelete := ResourceEvent{
		Type:              "DELETED",
		Object:            pod,
		TransitionApplied: true, // ← the flag under test
	}

	// Drive processSubscriptionEvent directly.
	sm.processSubscriptionEvent(sub, syntheticDelete)

	// Assertion: the DELETED MUST have been sent to the stream. If the audit
	// fix is reverted (re-running applyMatchTransition), the event would be
	// dropped because (wasSent=false, matchesNow=false) → never-matched branch.
	if len(stream.sentMessages) != 1 {
		t.Fatalf("expected 1 sent message (DELETED), got %d (audit fix likely reverted)",
			len(stream.sentMessages))
	}
	update, ok := stream.sentMessages[0].(*pbv1.ResourceUpdate)
	if !ok {
		t.Fatalf("sent message is not *ResourceUpdate, got %T", stream.sentMessages[0])
	}
	if update.EventType != pbv1.ResourceUpdate_DELETED {
		t.Fatalf("event type: got %v, want DELETED", update.EventType)
	}
	if update.ResourceUid != "uid-trans-1" {
		t.Errorf("ResourceUid: got %q, want %q", update.ResourceUid, "uid-trans-1")
	}
}

// TestProcessSubscriptionEvent_NoFlagAppliesHelper is the symmetric assertion:
// events arriving via BroadcastEvent / enricher updates leave TransitionApplied
// unset (zero value=false), so processSubscriptionEvent MUST still apply the
// transition helper. We verify by sending a NON-matching event with
// TransitionApplied=false and confirming it is dropped by the helper
// (never-matched: wasSent=false, matchesNow=false → drop).
//
// Without the dequeue-site helper call, this test would still pass — but it
// documents the intended dual-path correctness: legacy callers that don't set
// the flag must still get filter evaluation.
func TestProcessSubscriptionEvent_NoFlagAppliesHelper(t *testing.T) {
	sm, cleanup := setupTestManager(t)
	defer cleanup()

	stream := &MockServerStream{ctx: context.Background()}
	sub := &Subscription{
		subscriptionID: "audit-trans-2",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         stream,
		eventChannel:   make(chan ResourceEvent, 4),
		status:         LIVE,
		sentObjects:    make(map[string]sentRecord),
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	filters := makeFilters(t, "app=foo", "")
	sub.mutex.Lock()
	sub.filters = filters
	sub.mutex.Unlock()

	// MODIFIED event for an object that does NOT match the selector and was
	// NEVER sent (wasSent=false). TransitionApplied=false (zero value) →
	// dequeue helper MUST drop via never-matched branch.
	pod := makePodWithRV("uid-trans-2", "100", "pod-trans-2", "default",
		map[string]string{"app": "bar"})
	event := ResourceEvent{
		Type:              "MODIFIED",
		Object:            pod,
		TransitionApplied: false, // explicit for clarity
	}

	sm.processSubscriptionEvent(sub, event)

	if len(stream.sentMessages) != 0 {
		t.Fatalf("expected 0 sent messages (dropped by dequeue helper), got %d",
			len(stream.sentMessages))
	}
}

// TestPrepopulateSentObjectsBatch_SelectorFiltering proves the audit fix in
// manager_bulk.go:286-340: cached objects that do NOT match the subscription's
// selector MUST be skipped during prepopulate. Without the fix, every cached
// object would be inserted, and processChunk's applyMatchTransition would
// synthesize a spurious DELETED for each non-matching object.
//
// Setup: 5 cached pods, 2 with app=foo, 3 with app=bar. Subscription selector
// = "app=foo". Run prepopulate. Assert sentObjects contains exactly the 2
// matching pods. Also verify PrepopulateObjectsCount reports 2 (the inserted
// count) not 5 (the cache size).
func TestPrepopulateSentObjectsBatch_SelectorFiltering(t *testing.T) {
	sm := setupBatchTestManager(t)

	// Subscription with label selector. createTestSubscription helper has no
	// filters; we replicate its fields plus filters.
	filters := makeFilters(t, "app=foo", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := &Subscription{
		subscriptionID: "audit-prep-1",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		sentObjects:    make(map[string]sentRecord),
		filters:        filters,
		ctx:            ctx,
		cancel:         cancel,
	}

	// 5 cached pods: 2 match, 3 do not. Cache returned by ListCachedObjects
	// is UNFILTERED — this is what the InformerPool shares across subscriptions.
	objects := []interface{}{
		makePodWithRV("uid-match-1", "10", "pod-m1", "default", map[string]string{"app": "foo"}),
		makePodWithRV("uid-nomatch-1", "11", "pod-n1", "default", map[string]string{"app": "bar"}),
		makePodWithRV("uid-match-2", "12", "pod-m2", "default", map[string]string{"app": "foo"}),
		makePodWithRV("uid-nomatch-2", "13", "pod-n2", "default", map[string]string{"app": "baz"}),
		makePodWithRV("uid-nomatch-3", "14", "pod-n3", "default", nil), // no labels
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))

	// Assert: exactly the 2 matching UIDs are present.
	sub.sentMutex.RLock()
	defer sub.sentMutex.RUnlock()
	if got := len(sub.sentObjects); got != 2 {
		t.Fatalf("sentObjects: got %d entries, want 2 (selector should exclude non-matching)", got)
	}
	for _, uid := range []string{"uid-match-1", "uid-match-2"} {
		if _, ok := sub.sentObjects[uid]; !ok {
			t.Errorf("expected matching uid %q in sentObjects, missing", uid)
		}
	}
	for _, uid := range []string{"uid-nomatch-1", "uid-nomatch-2", "uid-nomatch-3"} {
		if _, ok := sub.sentObjects[uid]; ok {
			t.Errorf("unexpected non-matching uid %q in sentObjects (audit fix likely reverted)", uid)
		}
	}

	// PrepopulateObjectsCount tracks INSERTED count, not cache size, per the
	// audit-fix metric semantics.
	sub.metricsMutex.RLock()
	count := sub.bulkSyncMetrics.PrepopulateObjectsCount
	sub.metricsMutex.RUnlock()
	if count != 2 {
		t.Errorf("PrepopulateObjectsCount: got %d, want 2 (post-fix: inserted count, not cache size)",
			count)
	}
}

// TestPrepopulateSentObjectsBatch_NilFiltersInsertsAll covers the legacy/
// nil-filters path: when subscription.filters is nil, every cached object is
// inserted (no selector → no filtering). This preserves backward compatibility
// for subscriptions without selectors.
func TestPrepopulateSentObjectsBatch_NilFiltersInsertsAll(t *testing.T) {
	sm := setupBatchTestManager(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := &Subscription{
		subscriptionID: "audit-prep-2",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		sentObjects:    make(map[string]sentRecord),
		// filters: nil → no selector
		ctx:    ctx,
		cancel: cancel,
	}

	objects := []interface{}{
		makePodWithRV("uid-a", "1", "pod-a", "default", map[string]string{"app": "foo"}),
		makePodWithRV("uid-b", "2", "pod-b", "default", map[string]string{"app": "bar"}),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))

	sub.sentMutex.RLock()
	defer sub.sentMutex.RUnlock()
	if got := len(sub.sentObjects); got != 2 {
		t.Fatalf("sentObjects (nil filters): got %d, want 2 (all should pass)", got)
	}
}
