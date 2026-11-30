// replay_filter_test.go — a registration's replay is buffered
// without the filter check when that check would decode the object, so a
// selector that needs the object no longer decodes the whole cache for a
// buffer the bulk sync clears; a subscription with such a selector waits for
// client-go's asynchronous replay before its bulk sync. What of the replay is
// sent is checked where it is sent: by sendReplay on a source in error (the
// cache itself when the replay overflowed the buffer), by the drain for an
// event that slipped in after the bulk sync's clear.
package subscription

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	ktypes "k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	toolscache "k8s.io/client-go/tools/cache"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
)

// storedReplaySource replays its cache synchronously on registration in the
// stored compact form, as a synced informer and a namespace set do.
type storedReplaySource struct {
	informer.Source
	mi   *informer.ManagedInformer
	keys []string
}

func (s storedReplaySource) AddEventHandlerWithRegistration(handler informer.EventHandler) (toolscache.ResourceEventHandlerRegistration, error) {
	for _, key := range s.keys {
		if obj, ok := s.mi.StoredObjectForTest(key); ok {
			handler.OnAdd(obj)
		}
	}
	return nil, nil
}

type storedReplaySourceInError struct{ storedReplaySource }

func (storedReplaySourceInError) IsInError() bool { return true }

// labelledPods: pods in-0..in-(n-1) labelled app=foo, out-0..out-(n-1) app=bar.
func labelledPods(n int) storedReplaySource {
	var objects []interface{}
	var keys []string
	for i := 0; i < n; i++ {
		for _, app := range []string{"foo", "bar"} {
			name := fmt.Sprintf("%s-%d", map[string]string{"foo": "in", "bar": "out"}[app], i)
			objects = append(objects, makePodWithRV("uid-"+name, "1", name, "default", map[string]string{"app": app}))
			keys = append(keys, "default/"+name)
		}
	}
	mi := informer.NewTestManagedInformer(objects)
	return storedReplaySource{Source: mi, mi: mi, keys: keys}
}

func sentNames(stream *MockServerStream, eventType pbv1.ResourceUpdate_EventType) []string {
	var names []string
	for _, update := range streamedUpdates(stream) {
		if update.EventType == eventType && update.Object != nil {
			names = append(names, update.Object.Fields["metadata"].GetStructValue().Fields["name"].GetStringValue())
		}
	}
	return names
}

func TestPrepare_ALabelledReplayIsNotDecodedForTheFilter(t *testing.T) {
	const n = 3
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	t.Cleanup(sub.cancel)
	sub.filters = makeFilters(t, "app=foo", "")

	before := informer.DecodesForTest()
	require.True(t, sm.prepareSubscriptionEventLoop(sub, labelledPods(n)))

	assert.Equal(t, int64(2*n), informer.DecodesForTest()-before,
		"each pod is decoded once, by the bulk sync; the replay is not decoded for the selector")
	assert.ElementsMatch(t, []string{"in-0", "in-1", "in-2"}, sentNames(stream, pbv1.ResourceUpdate_ADDED))
}

// On a source in error no bulk sync follows: sendReplay checks the filters on
// the object it decodes to send — matching pods go out, a sent pod that left
// the selector goes out as DELETED, the others not at all.
func TestPrepare_AReplayOfASourceInErrorIsFiltered(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	t.Cleanup(sub.cancel)
	sub.filters = makeFilters(t, "app=foo", "")
	recordSent(sub, "uid-out-0", "0") // sent while it matched

	require.True(t, sm.prepareSubscriptionEventLoop(sub, storedReplaySourceInError{labelledPods(2)}))

	assert.ElementsMatch(t, []string{"in-0", "in-1"}, sentNames(stream, pbv1.ResourceUpdate_ADDED))
	assert.Equal(t, []string{"out-0"}, sentNames(stream, pbv1.ResourceUpdate_DELETED))
	_, kept := sub.sentObjects["uid-out-0"]
	assert.False(t, kept, "the pod that left the selector is still recorded as sent")
}

// A synchronous replay that overflows the buffer loses objects no bulk sync
// would send on a source in error: sendReplay sends the cache instead (audit
// P1-1).
func TestPrepare_AnOverflowedReplayOfASourceInErrorSendsTheCache(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	t.Cleanup(sub.cancel)
	sub.filters = makeFilters(t, "app=foo", "")
	sub.hybridBuffer = NewHybridBuffer(2) // the replay of 4 pods evicts in-0 and out-0

	require.True(t, sm.prepareSubscriptionEventLoop(sub, storedReplaySourceInError{labelledPods(2)}))

	assert.ElementsMatch(t, []string{"in-0", "in-1"}, sentNames(stream, pbv1.ResourceUpdate_ADDED))
	assert.Empty(t, sentNames(stream, pbv1.ResourceUpdate_DELETED))
	assert.False(t, sub.replayEvicted.Load())
}

// With the filter-exit synthesis off a sent pod that left the selector is
// dropped, not sent as DELETED — as the event loop does.
func TestPrepare_AReplayOfASourceInErrorWithoutExitSynthesis(t *testing.T) {
	sm := setupBatchTestManager(t)
	sm.lifecycleConfig.Subscription.SelectorExitSynthesis = false
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	t.Cleanup(sub.cancel)
	sub.filters = makeFilters(t, "app=foo", "")
	recordSent(sub, "uid-out-0", "0")

	require.True(t, sm.prepareSubscriptionEventLoop(sub, storedReplaySourceInError{labelledPods(1)}))

	assert.Equal(t, []string{"in-0"}, sentNames(stream, pbv1.ResourceUpdate_ADDED))
	assert.Empty(t, sentNames(stream, pbv1.ResourceUpdate_DELETED))
}

// A check on metadata costs no decode: it runs at once, and the replay buffer
// keeps only what may match.
func TestReplayEvent_AMetadataFilterIsCheckedAtOnce(t *testing.T) {
	_, sub, handler, _ := bulkPhaseHandler(t, makeFilters(t, "", "metadata.name=in"))
	sub.replayOnly.Store(true)

	handler.OnAdd(storedPod(t, "uid-in", "1", "in", nil))
	handler.OnAdd(storedPod(t, "uid-out", "1", "out", nil))
	events := sub.hybridBuffer.Drain()
	require.Len(t, events, 1)
	assert.True(t, events[0].TransitionApplied)
}

// An event checked when it was buffered is not checked again: a second check
// would read sentObjects as the send left it.
func TestCheckedForSend_PassesACheckedEventAsItIs(t *testing.T) {
	sm, sub, _, _ := bulkPhaseHandler(t, makeFilters(t, "app=foo", ""))
	event := ResourceEvent{Type: "DELETED", Object: makePodWithRV("uid-out", "2", "out", "default", map[string]string{"app": "bar"}),
		TransitionApplied: true}

	got, send := sm.checkedForSend(sub, "uid-out", event)
	assert.True(t, send, "a checked DELETED for a pod not recorded as sent was dropped")
	assert.Equal(t, "DELETED", got.Type)
}

// The whole path on a real informer: client-go delivers the replay on its own
// goroutine, and the subscription waits for it before the bulk sync, so no
// replayed pod is decoded for the selector.
func TestSubscribe_ALabelledSubscriptionDecodesNoReplayForTheSelector(t *testing.T) {
	const pods = 1000
	objects := make([]runtime.Object, 0, pods)
	for i := 0; i < pods; i++ {
		pod := identityObject("v1", "Pod", "default", fmt.Sprintf("p%04d", i))
		pod.SetUID(ktypes.UID(fmt.Sprintf("uid-%04d", i)))
		pod.SetResourceVersion("1")
		app := "bar"
		if i%10 == 0 {
			app = "foo"
		}
		pod.SetLabels(map[string]string{"app": app})
		objects = append(objects, pod)
	}
	manager, pool := newIdentityManager(t, false)
	// The wait, not its bound, is under test: on a loaded runner the default
	// bound (1s) can pass before the replay ends, and the rest is decoded.
	manager.lifecycleConfig.Subscription.ReplayDeliveryTimeout = 30 * time.Second
	pool.SetDynamicClientForTesting("c1", dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(), identityListKinds, objects...))
	syncedInformer(t, pool, "c1", "pods", "", "")
	filterDecodes := perf.EventObjectCopies.WithLabelValues("pods", perf.CopyConsumerSubscription, perf.CopyStageFilter)
	before := perf.Value(filterDecodes)

	stream := &collectingStream{MockServerStream: MockServerStream{ctx: context.Background()}}
	sub, err := manager.Subscribe(SubscribeRequest{ClusterName: "c1", ResourceType: "pods", LabelSelector: "app=foo"}, stream)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
	require.Eventually(t, func() bool { return sub.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond) // a replay outlasting the cycle would show here

	assert.Zero(t, perf.Value(filterDecodes)-before, "replayed pods were decoded for the selector")
	assert.Len(t, stream.addedNames(), pods/10)
}

// A source swap registers on the new informer and replays its
// cache too: with a selector that needs the object the subscription waits for
// that replay as well, and decodes none of it for the selector.
func TestSwap_ALabelledSubscriptionDecodesNoReplayForTheSelector(t *testing.T) {
	manager, bindings, pool := newRekeyManager(t)
	manager.lifecycleConfig.Subscription.ReplayDeliveryTimeout = 30 * time.Second // as above: the wait, not its bound
	objects := make([]runtime.Object, 0, 200)
	for i := 0; i < 200; i++ {
		pod := identityObject("v1", "Pod", "default", fmt.Sprintf("p%03d", i))
		pod.SetUID(ktypes.UID(fmt.Sprintf("uid-%03d", i)))
		pod.SetResourceVersion("1")
		app := "bar"
		if i%10 == 0 {
			app = "foo"
		}
		pod.SetLabels(map[string]string{"app": app})
		objects = append(objects, pod)
	}
	pool.SetDynamicClientForTesting("c1", dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(), identityListKinds, objects...))
	bindings.Set("default", "vorpilot:dev")
	stream := newRekeyStream(identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"dev", "qa"}))
	sub, err := manager.Subscribe(SubscribeRequest{
		ClusterName: "c1", ResourceType: "pods", Namespace: "default", LabelSelector: "app=foo",
	}, stream)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
	require.Eventually(t, func() bool { return sub.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
	first := boundInformer(sub)
	filterDecodes := perf.EventObjectCopies.WithLabelValues("pods", perf.CopyConsumerSubscription, perf.CopyStageFilter)
	before, starts := perf.Value(filterDecodes), stream.bulkStarts.Load()

	bindings.Set("default", "vorpilot:dev", "vorpilot:qa") // the identity widens: a swap

	require.Eventually(t, func() bool {
		return boundInformer(sub) != first && stream.bulkStarts.Load() > starts && sub.GetStatus() == LIVE
	}, 5*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Zero(t, perf.Value(filterDecodes)-before, "the new informer's replay was decoded for the selector")
}

// replayOnly is cleared and the buffer emptied one after the other: a replay
// event read replayOnly before and was buffered after the clear, unchecked.
// The drain checks it.
func TestBulkDrain_ChecksAReplayEventBufferedUnchecked(t *testing.T) {
	sm, sub, handler, stream := bulkPhaseHandler(t, makeFilters(t, "app=foo", ""))
	sub.replayOnly.Store(true)

	before := informer.DecodesForTest()
	handler.OnAdd(storedPod(t, "uid-in", "1", "in", map[string]string{"app": "foo"}))
	handler.OnAdd(storedPod(t, "uid-out", "1", "out", map[string]string{"app": "bar"}))
	assert.Equal(t, before, informer.DecodesForTest(), "the replay was decoded for the selector")
	require.Equal(t, 2, sub.hybridBuffer.Len())
	sub.replayOnly.Store(false)

	require.True(t, sm.drainBulkSyncBuffer(sub, "test", map[string]struct{}{}))
	assert.Equal(t, []string{"in"}, sentNames(stream, pbv1.ResourceUpdate_ADDED))
	_, sentOut := sub.sentObjects["uid-out"]
	assert.False(t, sentOut)
}

// BenchmarkReplayDelivery is what a registration's replay of 5000 pods costs
// a subscription with a label selector — the time a namespace set holds its
// fwdMu while it delivers the replay.
//
//	go test ./internal/core/subscription/ -bench=ReplayDelivery -benchmem -run='^$' -count=5
func BenchmarkReplayDelivery(b *testing.B) {
	const pods = 5000
	objects := make([]interface{}, 0, pods)
	keys := make([]string, 0, pods)
	for i := 0; i < pods; i++ {
		name := fmt.Sprintf("p%04d", i)
		objects = append(objects, makePodWithRV("uid-"+name, "1", name, "default", map[string]string{"app": "bar"}))
		keys = append(keys, "default/"+name)
	}
	mi := informer.NewTestManagedInformer(objects)
	stored := make([]interface{}, 0, pods)
	for _, key := range keys {
		obj, _ := mi.StoredObjectForTest(key)
		stored = append(stored, obj)
	}
	filters, err := NewResourceFilters("app=foo", "", "", "")
	require.NoError(b, err)
	sm := setupBatchTestManager(b)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sub := createCycleTestSubscription(&MockServerStream{ctx: context.Background()})
		sub.hybridBuffer = NewHybridBuffer(pods)
		sub.filters = filters
		sm.openReplayBuffer(sub)
		handler := &subscriptionEventHandler{subscription: sub, manager: sm}
		for _, obj := range stored {
			handler.OnAdd(obj)
		}
		sub.cancel()
	}
}

// A replay event the buffer refuses (the drain has taken it) goes live, and
// is checked first, as any live event.
func TestReplayEvent_RefusedByTheBufferIsCheckedBeforeGoingLive(t *testing.T) {
	_, sub, handler, _ := bulkPhaseHandler(t, makeFilters(t, "app=foo", ""))
	sub.replayOnly.Store(true)
	sub.hybridBuffer.Drain()

	handler.OnAdd(storedPod(t, "uid-out", "1", "out", map[string]string{"app": "bar"}))
	handler.OnAdd(storedPod(t, "uid-in", "1", "in", map[string]string{"app": "foo"}))
	require.Len(t, sub.eventChannel, 1)
	event := <-sub.eventChannel
	uid, _ := handler.manager.extractUIDAndRV(event.Object)
	assert.Equal(t, "uid-in", uid)
	assert.True(t, event.TransitionApplied)
}
