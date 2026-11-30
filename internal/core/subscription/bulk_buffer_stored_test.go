// bulk_buffer_stored_test.go — during the initial send the
// subscription's handler takes compact cached objects undecoded. The bulk
// buffer holds the cache's own objects, a snapshot duplicate is dropped when
// it arrives, and an object is decoded only when it is sent.
package subscription

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ktypes "k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	toolscache "k8s.io/client-go/tools/cache"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
)

// storedPod is a pod as the compact cache stores it.
func storedPod(t *testing.T, uid, rv, name string, labels map[string]string) interface{} {
	t.Helper()
	mi := informer.NewTestManagedInformer([]interface{}{makePodWithRV(uid, rv, name, "default", labels)})
	obj, ok := mi.StoredObjectForTest("default/" + name)
	require.True(t, ok)
	require.True(t, informer.IsStored(obj))
	return obj
}

// bulkPhaseHandler is a subscription in the middle of its initial send, with
// its event handler.
func bulkPhaseHandler(t *testing.T, filters *ResourceFilters) (*SubscriptionManager, *Subscription, *subscriptionEventHandler, *MockServerStream) {
	t.Helper()
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	t.Cleanup(sub.cancel)
	sub.filters = filters
	sub.bulkSyncPhase.Store(true)
	sub.acceptingEvents.Store(true)
	return sm, sub, &subscriptionEventHandler{subscription: sub, manager: sm}, stream
}

func recordSent(sub *Subscription, uid, rv string) {
	sub.sentObjects[uid] = sentRecord{resourceVersion: rv, namespace: "default", name: uid}
}

func streamedUpdates(stream *MockServerStream) []*pbv1.ResourceUpdate {
	var updates []*pbv1.ResourceUpdate
	for _, msg := range stream.sentMessages {
		if update, ok := msg.(*pbv1.ResourceUpdate); ok {
			updates = append(updates, update)
		}
	}
	return updates
}

func TestHybridBuffer_TryPushIsRefusedFromDrainToClear(t *testing.T) {
	buf := NewHybridBuffer(10)
	_, taken := buf.TryPush("uid-1", ResourceEvent{Type: "ADDED"})
	require.True(t, taken)
	require.Len(t, buf.Drain(), 1)

	_, taken = buf.TryPush("uid-2", ResourceEvent{Type: "ADDED"})
	assert.False(t, taken, "a drained buffer takes nothing")
	assert.Zero(t, buf.Len())

	buf.Clear()
	_, taken = buf.TryPush("uid-3", ResourceEvent{Type: "ADDED"})
	assert.True(t, taken, "Clear reopens the buffer")
}

func TestBulkBuffer_HoldsStoredObjectsUndecoded(t *testing.T) {
	_, sub, handler, _ := bulkPhaseHandler(t, nil)
	pod := storedPod(t, "uid-1", "10", "pod-1", nil)

	before := informer.DecodesForTest()
	handler.OnAdd(pod)
	assert.Equal(t, before, informer.DecodesForTest(), "buffering decoded the object")

	events := sub.hybridBuffer.Drain()
	require.Len(t, events, 1)
	assert.Same(t, pod, events[0].Object, "the buffer holds the cache's own object")
}

func TestBulkBuffer_DropsSnapshotDuplicatesWhenTheyArrive(t *testing.T) {
	_, sub, handler, _ := bulkPhaseHandler(t, nil)
	recordSent(sub, "uid-same", "10")
	recordSent(sub, "uid-newer", "10")
	recordSent(sub, "uid-deleted", "10")

	before := informer.DecodesForTest()
	handler.OnAdd(storedPod(t, "uid-same", "10", "same", nil))
	handler.OnUpdate(nil, storedPod(t, "uid-newer", "11", "newer", nil))
	handler.OnDelete(storedPod(t, "uid-deleted", "10", "deleted", nil))
	assert.Equal(t, before, informer.DecodesForTest())

	var types []string
	for _, event := range sub.hybridBuffer.Drain() {
		uid, _ := handler.manager.extractUIDAndRV(event.Object)
		types = append(types, uid+":"+event.Type)
	}
	assert.ElementsMatch(t, []string{"uid-newer:MODIFIED", "uid-deleted:DELETED"}, types,
		"the duplicate is dropped, a newer version and a DELETED at the sent version are kept")
}

func TestBulkBuffer_AfterTheDrainEventsGoLiveDecoded(t *testing.T) {
	_, sub, handler, _ := bulkPhaseHandler(t, nil)
	sub.hybridBuffer.Drain() // the drain has taken the buffer; acceptingEvents not yet cleared

	handler.OnAdd(storedPod(t, "uid-1", "10", "pod-1", nil))
	assert.Zero(t, sub.hybridBuffer.Len(), "a closed buffer takes nothing")
	select {
	case event := <-sub.eventChannel:
		_, decoded := event.Object.(*unstructured.Unstructured)
		assert.True(t, decoded, "a stored object went live undecoded")
	default:
		t.Fatal("the event was neither buffered nor sent live")
	}
}

func TestBulkBuffer_FilterExitIsBufferedAsDeleted(t *testing.T) {
	_, sub, handler, _ := bulkPhaseHandler(t, makeFilters(t, "app=foo", ""))
	recordSent(sub, "uid-1", "10")

	handler.OnUpdate(nil, storedPod(t, "uid-1", "11", "pod-1", map[string]string{"app": "bar"}))
	events := sub.hybridBuffer.Drain()
	require.Len(t, events, 1)
	assert.Equal(t, "DELETED", events[0].Type)
	assert.True(t, informer.IsStored(events[0].Object), "the decoded copy for the selector was let go")
}

func TestBulkDrain_DecodesWhatItSendsAndKeepsDeletedAtTheSentVersion(t *testing.T) {
	sm, sub, handler, stream := bulkPhaseHandler(t, nil)
	recordSent(sub, "uid-gone", "10")
	handler.OnAdd(storedPod(t, "uid-new", "12", "new", nil))
	handler.OnDelete(storedPod(t, "uid-gone", "10", "gone", nil))

	require.True(t, sm.drainBulkSyncBuffer(sub, "initial", map[string]struct{}{}))
	updates := streamedUpdates(stream)
	require.Len(t, updates, 2)
	got := map[pbv1.ResourceUpdate_EventType]string{}
	for _, update := range updates {
		require.NotNil(t, update.Object)
		_, failed := update.Object.Fields["error"]
		assert.False(t, failed, "a placeholder reached the stream")
		got[update.EventType] = update.Object.Fields["metadata"].GetStructValue().Fields["name"].GetStringValue()
	}
	assert.Equal(t, map[pbv1.ResourceUpdate_EventType]string{
		pbv1.ResourceUpdate_ADDED: "new", pbv1.ResourceUpdate_DELETED: "gone",
	}, got)
}

// A subscription counts each decode of a stored object — to
// evaluate a label selector during the initial send, and to send it from the
// drained buffer (its own stage: the live path's decodes are shared).
func TestSubscription_DecodesAreCounted(t *testing.T) {
	sm, sub, handler, _ := bulkPhaseHandler(t, makeFilters(t, "app=foo", ""))
	sub.filters.resource = "decode-count-test"
	count := func(stage string) float64 {
		return perf.Value(perf.EventObjectCopies.WithLabelValues("decode-count-test", perf.CopyConsumerSubscription, stage))
	}
	sub.resourceType = "decode-count-test"
	filterBefore, drainBefore := count(perf.CopyStageFilter), count(perf.CopyStageSendDrain)

	handler.OnAdd(storedPod(t, "uid-1", "10", "pod-1", map[string]string{"app": "foo"}))
	assert.Equal(t, float64(1), count(perf.CopyStageFilter)-filterBefore, "one decode for the selector")
	assert.Equal(t, float64(0), count(perf.CopyStageSendDrain)-drainBefore, "buffered undecoded")

	require.True(t, sm.drainBulkSyncBuffer(sub, "initial", map[string]struct{}{}))
	assert.Equal(t, float64(1), count(perf.CopyStageSendDrain)-drainBefore, "one decode to send")
}

func TestDecodedForSend_BrokenObject(t *testing.T) {
	const resource = "broken-decode-test"
	count := func(stage string) float64 {
		return perf.Value(perf.EventObjectCopies.WithLabelValues(resource, perf.CopyConsumerSubscription, stage))
	}
	failedBefore, sharedFailedBefore := count(perf.CopyStageDecodeFailed), count(perf.CopyStageSharedFailed)
	for _, path := range []decodePath{decodeLive, decodeReplay, decodeDrain} {
		broken := informer.BrokenStoredObjectForTest("default", "pod-1", "uid-1", "10")

		_, ok := decodedForSend(ResourceEvent{Type: "MODIFIED", Object: broken}, resource, path)
		assert.False(t, ok, "path %d: an object that fails to decode is not sent", path)

		// The live path remembers the failure: the DELETED takes it as it is.
		event, ok := decodedForSend(ResourceEvent{Type: "DELETED", Object: broken}, resource, path)
		require.True(t, ok, "path %d: a DELETED still removes the row", path)
		identity, isUnstructured := event.Object.(*unstructured.Unstructured)
		require.True(t, isUnstructured)
		assert.Equal(t, "pod-1", identity.GetName())
		assert.EqualValues(t, "uid-1", identity.GetUID())
	}
	// Only the live path shares: its first reader failed, its second took the failure.
	assert.Equal(t, float64(1), count(perf.CopyStageDecodeFailed)-failedBefore)
	assert.Equal(t, float64(1), count(perf.CopyStageSharedFailed)-sharedFailedBefore)
}

// On the live path the subscriptions of one informer share one
// decode of an event; each counts what it cost it.
func TestDecodedForSend_LiveDecodeIsShared(t *testing.T) {
	const resource = "shared-decode-test"
	count := func(stage string) float64 {
		return perf.Value(perf.EventObjectCopies.WithLabelValues(resource, perf.CopyConsumerSubscription, stage))
	}
	sendBefore, sharedBefore := count(perf.CopyStageSend), count(perf.CopyStageShared)
	pod := storedPod(t, "uid-1", "10", "pod-1", nil)

	first, ok := decodedForSend(ResourceEvent{Type: "MODIFIED", Object: pod}, resource, decodeLive)
	require.True(t, ok)
	second, ok := decodedForSend(ResourceEvent{Type: "MODIFIED", Object: pod}, resource, decodeLive)
	require.True(t, ok)
	assert.Same(t, first.Object, second.Object, "the second subscription got the first one's decode")
	assert.Equal(t, float64(1), count(perf.CopyStageSend)-sendBefore)
	assert.Equal(t, float64(1), count(perf.CopyStageShared)-sharedBefore)

	for _, path := range []decodePath{decodeDrain, decodeReplay} {
		own, ok := decodedForSend(ResourceEvent{Type: "MODIFIED", Object: pod}, resource, path)
		require.True(t, ok)
		assert.NotSame(t, first.Object, own.Object, "path %d decodes its own", path)
	}
}

func TestStream_RefusesAStoredObjectInEveryMode(t *testing.T) {
	for _, mode := range []struct{ cells, object bool }{{false, false}, {true, false}, {true, true}} {
		sm := setupBatchTestManager(t)
		stream := &MockServerStream{ctx: context.Background()}
		sub := createCycleTestSubscription(stream)
		sub.includeTableCells, sub.includeObject = mode.cells, mode.object
		err := sm.sendEventToStream(sub, ResourceEvent{Type: "ADDED", Object: storedPod(t, "uid-1", "10", "pod-1", nil)})
		assert.Error(t, err, "cells %v object %v", mode.cells, mode.object)
		assert.Empty(t, stream.sentMessages)
		sub.cancel()
	}
}

// After a completed cycle the drain has closed the buffer; opening it for a
// registration (the first one, or a source swap) reopens it, so a replay is
// buffered, not sent live, and its evictions are not drops.
func TestOpenReplayBuffer_ReopensADrainedBuffer(t *testing.T) {
	sm, sub, handler, _ := bulkPhaseHandler(t, nil)
	sub.hybridBuffer = NewHybridBuffer(1)
	sub.hybridBuffer.Drain()
	sub.bulkSyncPhase.Store(false)
	sub.acceptingEvents.Store(false)

	phaseBefore := sm.openReplayBuffer(sub)
	assert.False(t, phaseBefore)
	handler.OnAdd(storedPod(t, "uid-1", "10", "pod-1", nil))
	handler.OnAdd(storedPod(t, "uid-2", "10", "pod-2", nil)) // evicts uid-1
	assert.Empty(t, sub.eventChannel, "the replay went live")
	assert.Equal(t, 1, sub.hybridBuffer.Len())
	dirty, overflow := sub.takeDirty()
	assert.Empty(t, dirty, "an eviction from the replay was recorded as a drop")
	assert.False(t, overflow)
}

// replayingSource replays its cache synchronously on registration, decoded,
// as a namespace set does.
type replayingSource struct{ informer.Source }

func (s replayingSource) AddEventHandlerWithRegistration(handler informer.EventHandler) (toolscache.ResourceEventHandlerRegistration, error) {
	for _, obj := range s.ListCachedObjects() {
		handler.OnAdd(obj)
	}
	return nil, nil
}

// F4 of the plan review: a replay during registration lands in the bulk
// buffer, which the bulk sync clears — nothing reaches the client before
// BULK_SYNC_START, and every object goes out once.
func TestPrepare_ASynchronousReplayIsNotSentBeforeTheBulkSync(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	t.Cleanup(sub.cancel)
	source := replayingSource{informer.NewTestManagedInformer([]interface{}{
		makePodWithRV("uid-1", "1", "pod-1", "default", nil),
		makePodWithRV("uid-2", "1", "pod-2", "default", nil),
	})}

	require.True(t, sm.prepareSubscriptionEventLoop(sub, source))
	assert.Empty(t, sub.eventChannel, "the replay was queued as live events")

	var order []string
	for _, update := range streamedUpdates(stream) {
		switch update.EventType {
		case pbv1.ResourceUpdate_BULK_SYNC_START:
			order = append(order, "START")
		case pbv1.ResourceUpdate_ADDED:
			if update.Object != nil {
				order = append(order, update.Object.Fields["metadata"].GetStructValue().Fields["name"].GetStringValue())
			}
		}
	}
	require.NotEmpty(t, order)
	assert.Equal(t, "START", order[0], "an object was sent before BULK_SYNC_START: %v", order)
	assert.ElementsMatch(t, []string{"START", "pod-1", "pod-2"}, order)
}

type replayingSourceInError struct{ replayingSource }

func (replayingSourceInError) IsInError() bool { return true }

// No bulk sync follows a registration on a source in error: the replay is
// all the client gets until the recovery, so it is sent — straight to the
// stream, ahead of anything queued meanwhile — and bulkSyncPhase is
// back to what it was (set by the pod metrics, it holds them back
// until the recovery).
func TestPrepare_AReplayOfASourceInErrorIsSent(t *testing.T) {
	for _, phaseBefore := range []bool{false, true} {
		sm := setupBatchTestManager(t)
		stream := &MockServerStream{ctx: context.Background()}
		sub := createCycleTestSubscription(stream)
		sub.bulkSyncPhase.Store(phaseBefore)
		source := replayingSourceInError{replayingSource{informer.NewTestManagedInformer([]interface{}{
			makePodWithRV("uid-1", "1", "pod-1", "default", nil),
		})}}

		require.True(t, sm.prepareSubscriptionEventLoop(sub, source))
		assert.Equal(t, phaseBefore, sub.bulkSyncPhase.Load())
		assert.False(t, sub.acceptingEvents.Load())
		assert.Empty(t, sub.eventChannel)
		updates := streamedUpdates(stream)
		require.Len(t, updates, 1)
		assert.Equal(t, pbv1.ResourceUpdate_ADDED, updates[0].EventType)
		_, recorded := sub.sentObjects["uid-1"]
		assert.True(t, recorded)
		sub.cancel()
	}
}

// collectingStream records what a subscription sends, safe to read while the
// subscription runs.
type collectingStream struct {
	MockServerStream
	mu      sync.Mutex
	updates []*pbv1.ResourceUpdate
}

func (s *collectingStream) SendMsg(msg interface{}) error {
	if update, ok := msg.(*pbv1.ResourceUpdate); ok {
		s.mu.Lock()
		s.updates = append(s.updates, update)
		s.mu.Unlock()
	}
	return nil
}

func (s *collectingStream) addedNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for _, update := range s.updates {
		if update.EventType == pbv1.ResourceUpdate_ADDED && update.Object != nil {
			names = append(names, update.Object.Fields["metadata"].GetStructValue().Fields["name"].GetStringValue())
		}
	}
	return names
}

// The whole path on a real informer: the cache the new handler is replayed is
// sent once, and each object is decoded once — by the chunk that sends it.
func TestSubscribe_TheReplayIsNeitherSentNorDecodedAgain(t *testing.T) {
	const pods = 40
	objects := make([]runtime.Object, 0, pods)
	for i := 0; i < pods; i++ {
		pod := identityObject("v1", "Pod", "default", fmt.Sprintf("p%02d", i))
		pod.SetUID(ktypes.UID(fmt.Sprintf("uid-%02d", i)))
		pod.SetResourceVersion("1")
		objects = append(objects, pod)
	}
	manager, pool := newIdentityManager(t, false)
	pool.SetDynamicClientForTesting("c1", dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(), identityListKinds, objects...))
	// The informer is synced before the subscription: client-go replays its
	// store to the new handler.
	syncedInformer(t, pool, "c1", "pods", "", "")

	stream := &collectingStream{MockServerStream: MockServerStream{ctx: context.Background()}}
	before := informer.DecodesForTest()
	sub, err := manager.Subscribe(SubscribeRequest{ClusterName: "c1", ResourceType: "pods"}, stream)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
	require.Eventually(t, func() bool { return sub.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
	// Let the replay, which may outlast the cycle, arrive.
	time.Sleep(200 * time.Millisecond)

	names := stream.addedNames()
	assert.Len(t, names, pods, "every pod is sent once: %v", names)
	unique := map[string]struct{}{}
	for _, name := range names {
		unique[name] = struct{}{}
	}
	assert.Len(t, unique, pods)
	assert.Equal(t, int64(pods), informer.DecodesForTest()-before, "each pod is decoded once, to be sent")
}
