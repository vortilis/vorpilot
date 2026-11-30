// Package subscription - unit tests for pendingAdded: an ADDED the
// live handler queued is not dropped as superseded by the MODIFIED queued
// behind it, while a version a bulk sync or repair actually sent still
// supersedes it.
package subscription

import (
	"context"
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func pendingAddedTestSetup(t *testing.T) (*SubscriptionManager, *Subscription, *subscriptionEventHandler, *MockServerStream) {
	t.Helper()
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := newRepairTestSubscription(stream)
	t.Cleanup(sub.cancel)
	return sm, sub, &subscriptionEventHandler{subscription: sub, manager: sm}, stream
}

func hasPendingAdded(sub *Subscription, uid string) bool {
	sub.sentMutex.RLock()
	defer sub.sentMutex.RUnlock()
	_, ok := sub.pendingAdded[uid]
	return ok
}

// The defect itself: ADDED and MODIFIED of a new object queued together (the
// handler records sentObjects at queue time) — the client must get the ADDED.
func TestPendingAdded_QueuedModifiedDoesNotSupersedeAdded(t *testing.T) {
	sm, sub, handler, stream := pendingAddedTestSetup(t)

	handler.sendLiveEvent(queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	handler.sendLiveEvent(queuedLive("MODIFIED", createTestUnstructured("uid-1", "200", "pod-1")))
	if !hasPendingAdded(sub, "uid-1") {
		t.Fatal("queued ADDED should be marked pending")
	}

	sm.drainQueuedEvents(sub)

	expectEvents(t, extractEventTypes(stream.sentMessages), pbv1.ResourceUpdate_ADDED, pbv1.ResourceUpdate_MODIFIED)
	if got := sentRVs(stream.sentMessages); len(got) != 2 || got[0] != "100" || got[1] != "200" {
		t.Fatalf("sent versions = %v, want [100 200]", got)
	}
	if hasPendingAdded(sub, "uid-1") {
		t.Error("the mark should be taken with the ADDED")
	}
}

// The bulk sync sent a newer version: the queued ADDED would roll the client
// back and is still skipped.
func TestPendingAdded_BulkSentNewerSupersedesAdded(t *testing.T) {
	sm, sub, handler, stream := pendingAddedTestSetup(t)

	handler.sendLiveEvent(queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	newer := createTestUnstructured("uid-1", "300", "pod-1")
	sm.updateBulkSentRecord(sub, "uid-1", "300", ResourceEvent{Type: "ADDED", Object: newer})
	if hasPendingAdded(sub, "uid-1") {
		t.Fatal("the bulk sync's record should clear the mark")
	}

	sm.drainQueuedEvents(sub)
	if len(stream.sentMessages) != 0 {
		t.Fatalf("superseded ADDED sent: %v", sentRVs(stream.sentMessages))
	}
}

// The same for a version the buffer drain, the replay or the repair sent.
func TestPendingAdded_RepairSentNewerSupersedesAdded(t *testing.T) {
	sm, sub, handler, stream := pendingAddedTestSetup(t)

	handler.sendLiveEvent(queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	newer := createTestUnstructured("uid-1", "300", "pod-1")
	updateBufferedSentRecord(sub, "uid-1", "300", ResourceEvent{Type: "MODIFIED", Object: newer})

	sm.drainQueuedEvents(sub)
	if len(stream.sentMessages) != 0 {
		t.Fatalf("superseded ADDED sent: %v", sentRVs(stream.sentMessages))
	}
}

// A new bulk sync cycle sends everything again: no mark survives it.
func TestPendingAdded_BulkCycleClearsMarks(t *testing.T) {
	sm, sub, handler, _ := pendingAddedTestSetup(t)

	handler.sendLiveEvent(queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	sm.initializeBulkSyncCycle(sub, "test")

	sub.sentMutex.RLock()
	defer sub.sentMutex.RUnlock()
	if len(sub.pendingAdded) != 0 {
		t.Errorf("pendingAdded = %v after a new cycle, want empty", sub.pendingAdded)
	}
}

// A DELETED queued behind the ADDED drops the mark; both events still go out.
func TestPendingAdded_DeletedClearsMark(t *testing.T) {
	sm, sub, handler, stream := pendingAddedTestSetup(t)

	handler.sendLiveEvent(queuedLive("ADDED", createTestUnstructured("uid-1", "100", "pod-1")))
	handler.sendLiveEvent(queuedLive("DELETED", createTestUnstructured("uid-1", "100", "pod-1")))
	if hasPendingAdded(sub, "uid-1") {
		t.Fatal("DELETED should clear the mark")
	}

	sm.drainQueuedEvents(sub)
	expectEvents(t, extractEventTypes(stream.sentMessages), pbv1.ResourceUpdate_ADDED, pbv1.ResourceUpdate_DELETED)
}

// A MODIFIED behind a MODIFIED is still skipped: only the ADDED is protected.
func TestPendingAdded_IntermediateModifiedStillSkipped(t *testing.T) {
	sm, sub, handler, stream := pendingAddedTestSetup(t)
	setSent(sub, "uid-1", "100", "pod-1") // the client already has the object

	handler.sendLiveEvent(queuedLive("MODIFIED", createTestUnstructured("uid-1", "200", "pod-1")))
	handler.sendLiveEvent(queuedLive("MODIFIED", createTestUnstructured("uid-1", "300", "pod-1")))
	sm.drainQueuedEvents(sub)

	if got := sentRVs(stream.sentMessages); len(got) != 1 || got[0] != "300" {
		t.Fatalf("sent versions = %v, want [300]", got)
	}
}

// The mark is for one version: an older ADDED of the same object (a filter
// re-entry queued behind it) does not take the newer ADDED's mark.
func TestPendingAdded_OlderAddedLeavesTheMark(t *testing.T) {
	_, sub, _, _ := pendingAddedTestSetup(t)
	sub.sentMutex.Lock()
	sub.markPendingAddedLocked("uid-1", "300")
	sub.sentMutex.Unlock()

	if sub.takePendingAdded("uid-1", "100") {
		t.Fatal("an ADDED at 100 took the mark set for 300")
	}
	if !sub.takePendingAdded("uid-1", "300") {
		t.Fatal("the ADDED at 300 should take its mark")
	}
	sub.sentMutex.RLock()
	defer sub.sentMutex.RUnlock()
	if sub.pendingAdded != nil {
		t.Errorf("pendingAdded = %v once empty, want nil", sub.pendingAdded)
	}
}
