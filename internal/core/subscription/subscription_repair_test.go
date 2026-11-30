// Package subscription - unit tests for the subscription repair:
// what planRepair/repairSubscription send for each kind of divergence between
// the informer cache and sentObjects, and how markDirty bounds its set.
package subscription

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func newRepairTestSubscription(stream *MockServerStream) *Subscription {
	sub := createCycleTestSubscription(stream)
	sub.repairSignal = make(chan struct{}, 1)
	sub.maxDirty = 10
	return sub
}

func labeledPod(uid, rv, name, app string) *unstructured.Unstructured {
	obj := createTestUnstructured(uid, rv, name)
	obj.SetLabels(map[string]string{"app": app})
	return obj
}

func setSent(sub *Subscription, uid, rv, name string) {
	sub.sentMutex.Lock()
	sub.sentObjects[uid] = sentRecord{resourceVersion: rv, namespace: "default", name: name}
	sub.sentMutex.Unlock()
}

func sentRV(sub *Subscription, uid string) (string, bool) {
	sub.sentMutex.RLock()
	defer sub.sentMutex.RUnlock()
	record, ok := sub.sentObjects[uid]
	return record.resourceVersion, ok
}

func runRepair(t *testing.T, sub *Subscription, objects []interface{}) []pbv1.ResourceUpdate_EventType {
	t.Helper()
	sm := setupBatchTestManager(t)
	stream := sub.stream.(*MockServerStream)
	sm.repairSubscription(sub, informer.NewTestManagedInformer(objects), repairTriggerPeriodic)
	return extractEventTypes(stream.sentMessages)
}

func expectEvents(t *testing.T, got []pbv1.ResourceUpdate_EventType, want ...pbv1.ResourceUpdate_EventType) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}
}

func TestRepair_InSyncSendsNothing(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	setSent(sub, "uid-1", "100", "pod-1")

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "100", "pod-1")})
	expectEvents(t, got)
}

func TestRepair_NewerVersionSendsModified(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	setSent(sub, "uid-1", "100", "pod-1")

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "200", "pod-1")})
	expectEvents(t, got, pbv1.ResourceUpdate_MODIFIED)
	if rv, _ := sentRV(sub, "uid-1"); rv != "200" {
		t.Errorf("sentObjects rv = %q, want 200", rv)
	}
}

// A newer record than the snapshot means the live event is still queued in
// eventChannel: the repair must not send the older cached version.
func TestRepair_RecordNewerThanSnapshotSendsNothing(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	setSent(sub, "uid-1", "300", "pod-1")

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "200", "pod-1")})
	expectEvents(t, got)
}

// A dropped enrichment event keeps the object's version: the dirty mark alone
// makes the repair resend it.
func TestRepair_DirtySameVersionResends(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	setSent(sub, "uid-1", "100", "pod-1")
	sub.markDirty("uid-1")

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "100", "pod-1")})
	expectEvents(t, got, pbv1.ResourceUpdate_MODIFIED)
}

func TestRepair_VanishedSendsDeleted(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	setSent(sub, "uid-1", "100", "pod-1")
	setSent(sub, "uid-2", "100", "pod-2")

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "100", "pod-1")})
	expectEvents(t, got, pbv1.ResourceUpdate_DELETED)
	if _, ok := sentRV(sub, "uid-2"); ok {
		t.Error("uid-2 should be removed from sentObjects")
	}
	stream := sub.stream.(*MockServerStream)
	tombstones := extractTombstoneTriples(stream.sentMessages)
	if len(tombstones) != 1 || tombstones[0].name != "pod-2" {
		t.Errorf("tombstones = %+v, want one for pod-2", tombstones)
	}
}

func TestRepair_UnfilteredUnsentSendsAdded(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "100", "pod-1")})
	expectEvents(t, got, pbv1.ResourceUpdate_ADDED)
	if rv, _ := sentRV(sub, "uid-1"); rv != "100" {
		t.Errorf("sentObjects rv = %q, want 100", rv)
	}
}

// With filters an unsent object is checked only when marked: an unmarked one
// would cost decoding the whole cache.
func TestRepair_FilteredUnsentOnlyWhenDirty(t *testing.T) {
	filters, err := NewResourceFilters("app=web", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	objects := []interface{}{
		labeledPod("uid-1", "100", "web-1", "web"),
		labeledPod("uid-2", "100", "db-1", "db"),
	}

	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	sub.filters = filters
	expectEvents(t, runRepair(t, sub, objects))

	sub2 := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub2.cancel()
	sub2.filters = filters
	sub2.markDirty("uid-1")
	sub2.markDirty("uid-2") // not matching: dropped by applyMatchTransition
	expectEvents(t, runRepair(t, sub2, objects), pbv1.ResourceUpdate_ADDED)
}

func TestRepair_FilterExitSendsDeleted(t *testing.T) {
	filters, err := NewResourceFilters("app=web", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	sub.filters = filters
	setSent(sub, "uid-1", "100", "web-1")

	got := runRepair(t, sub, []interface{}{labeledPod("uid-1", "200", "web-1", "db")})
	expectEvents(t, got, pbv1.ResourceUpdate_DELETED)
	if _, ok := sentRV(sub, "uid-1"); ok {
		t.Error("uid-1 should be removed from sentObjects after filter exit")
	}
}

func TestRepair_OverflowRequestsRecovery(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	sub.maxDirty = 1
	sub.markDirty("uid-1")
	sub.markDirty("uid-2")

	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "100", "pod-1")})
	expectEvents(t, got)
	select {
	case <-sub.resyncSignal:
	default:
		t.Fatal("overflow should request a recovery bulk sync")
	}
	if dirty, overflow := sub.takeDirty(); len(dirty) != 0 || overflow {
		t.Error("repair should consume the dirty set")
	}
}

func TestMarkDirty(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()

	sub.markDirty("uid-1")
	sub.markDirty("uid-1")
	select {
	case <-sub.repairSignal:
	default:
		t.Fatal("markDirty should signal the event loop")
	}
	dirty, overflow := sub.takeDirty()
	if len(dirty) != 1 || overflow {
		t.Fatalf("dirty = %v overflow = %v, want one uid", dirty, overflow)
	}

	sub.markDirty("") // a loss without a UID cannot be repaired by UID
	if _, overflow := sub.takeDirty(); !overflow {
		t.Error("empty uid should mark overflow")
	}
}

func sentRVs(messages []interface{}) []string {
	var out []string
	for _, msg := range messages {
		update, ok := msg.(*pbv1.ResourceUpdate)
		if !ok || update.Object == nil {
			continue
		}
		meta := update.Object.Fields["metadata"].GetStructValue()
		out = append(out, meta.Fields["resourceVersion"].GetStringValue())
	}
	return out
}

func queuedLive(eventType string, obj *unstructured.Unstructured) ResourceEvent {
	return ResourceEvent{Type: eventType, Object: obj, TransitionApplied: true}
}

// Audit P1-1: a queued older event must not reach the client after the repair
// sent the newer version — the repair drains the queue before its snapshot.
func TestRepair_DrainsQueueBeforeSnapshot(t *testing.T) {
	stream := &MockServerStream{ctx: context.Background()}
	sub := newRepairTestSubscription(stream)
	defer sub.cancel()
	setSent(sub, "uid-1", "200", "pod-1")
	sub.eventChannel <- queuedLive("MODIFIED", createTestUnstructured("uid-1", "200", "pod-1"))
	sub.markDirty("uid-1") // rv 300 was dropped on a full channel

	runRepair(t, sub, []interface{}{createTestUnstructured("uid-1", "300", "pod-1")})
	got := sentRVs(stream.sentMessages)
	if len(got) != 2 || got[0] != "200" || got[1] != "300" {
		t.Fatalf("sent versions = %v, want [200 300]", got)
	}
}

// Audit P1-1: an event the informer delivered after the snapshot is older than
// what the repair recorded; sending it from the queue would roll the client back.
func TestProcessSubscriptionEvent_SkipsSupersededQueuedEvent(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := newRepairTestSubscription(stream)
	defer sub.cancel()
	setSent(sub, "uid-1", "300", "pod-1")

	sm.processSubscriptionEvent(sub, queuedLive("MODIFIED", createTestUnstructured("uid-1", "200", "pod-1")))
	if len(stream.sentMessages) != 0 {
		t.Fatalf("superseded live event sent: %v", sentRVs(stream.sentMessages))
	}
	// Enrichment injections carry the cached version and are not live events.
	sm.processSubscriptionEvent(sub, ResourceEvent{Type: "MODIFIED", Object: createTestUnstructured("uid-1", "200", "pod-1")})
	if len(stream.sentMessages) != 1 {
		t.Fatalf("enrichment event should be sent, got %d messages", len(stream.sentMessages))
	}
}

// Audit P3-1: a pod recreated under the same name (StatefulSet) — the old UID
// is forgotten without a DELETED, which would remove the new pod's row.
func TestRepair_VanishedReplacedUnderSameName(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	setSent(sub, "uid-old", "100", "pod-1")
	setSent(sub, "uid-new", "200", "pod-1")

	// The snapshot (planRepair) misses uid-old; the cache holds uid-new.
	got := runRepair(t, sub, []interface{}{createTestUnstructured("uid-new", "200", "pod-1")})
	expectEvents(t, got)
	if _, ok := sentRV(sub, "uid-old"); ok {
		t.Error("uid-old should be dropped from sentObjects")
	}
}

// Audit P2-1: recoveries caused by overflow are spaced by ResyncGap.
func TestRepair_OverflowWaitsForResyncGap(t *testing.T) {
	sm := setupBatchTestManager(t)
	sm.lifecycleConfig.SubscriptionRepair.ResyncGap = time.Minute
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	sub.bulkSyncMetrics.BulkSyncStartTime = time.Now()
	sub.markDirty("")

	retry := sm.repairSubscription(sub, informer.NewTestManagedInformer(nil), repairTriggerDropped)
	if retry <= 0 || retry > time.Minute {
		t.Fatalf("retry = %v, want (0, 1m]", retry)
	}
	select {
	case <-sub.resyncSignal:
		t.Fatal("recovery requested inside the gap")
	default:
	}
	if _, overflow := sub.takeDirty(); !overflow {
		t.Error("overflow should be kept for the retry")
	}
}

// Audit P2-2: marks taken by a repair that could not run are put back.
func TestRestoreDirty(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	sub.maxDirty = 2
	sub.markDirty("uid-3")
	sub.restoreDirty(map[string]struct{}{"uid-1": {}}, false)
	if dirty, overflow := sub.takeDirty(); len(dirty) != 2 || overflow {
		t.Fatalf("dirty = %v overflow = %v, want two uids", dirty, overflow)
	}
	sub.restoreDirty(map[string]struct{}{"a": {}, "b": {}, "c": {}}, false)
	if _, overflow := sub.takeDirty(); !overflow {
		t.Error("restoring beyond maxDirty should mark overflow")
	}
}

func TestRecordDrop_ClosedSubscriptionIgnored(t *testing.T) {
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	sub.cancel()
	recordDrop(sub, dropPathLive, "uid-1")
	if dirty, overflow := sub.takeDirty(); len(dirty) != 0 || overflow {
		t.Error("a closed subscription should not mark drops")
	}
}

func TestSendLiveEvent_FullChannelMarksDirty(t *testing.T) {
	sm := setupBatchTestManager(t)
	sub := newRepairTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	sub.eventChannel = make(chan ResourceEvent) // unbuffered: TrySendEvent fails
	handler := &subscriptionEventHandler{subscription: sub, manager: sm}

	handler.sendLiveEvent(ResourceEvent{Type: "MODIFIED", Object: createTestUnstructured("uid-1", "200", "pod-1")})
	if dirty, _ := sub.takeDirty(); len(dirty) != 1 {
		t.Fatalf("dirty = %v, want uid-1", dirty)
	}
}

func TestRepairState_ScheduleDoesNotShift(t *testing.T) {
	state := &repairState{delay: time.Hour}
	defer state.stop()
	state.schedule()
	first := state.delayed
	state.scheduleAfter(time.Millisecond)
	if state.delayed != first {
		t.Fatal("a scheduled repair must not be rescheduled")
	}
	state.fired()
	state.scheduleAfter(time.Millisecond)
	select {
	case <-state.delayed:
	case <-time.After(time.Second):
		t.Fatal("rescheduled repair did not fire")
	}
}

// A bulk sync resends everything: marks taken before it are cleared.
func TestBulkSyncCycle_ClearsDirty(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := newRepairTestSubscription(stream)
	defer sub.cancel()
	sub.markDirty("uid-1")

	sm.performBulkSyncCycle(sub, informer.NewTestManagedInformer(nil), "recovery")
	if dirty, overflow := sub.takeDirty(); len(dirty) != 0 || overflow {
		t.Errorf("dirty = %v overflow = %v after bulk sync, want empty", dirty, overflow)
	}
}
