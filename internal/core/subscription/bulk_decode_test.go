// bulk_decode_test.go — the initial send decodes nothing it does
// not need. Without filters, and with namespace / resourceVersion filters, the
// snapshot's metadata decides; label and field selectors decode an object to
// evaluate it and let it go, and the cycle keeps indices, decoded chunk by chunk.
package subscription

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func prepopulateSubscription(t *testing.T, filters *ResourceFilters) *Subscription {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &Subscription{
		subscriptionID: "decode-" + t.Name(),
		sentObjects:    make(map[string]sentRecord),
		filters:        filters,
		ctx:            ctx,
		cancel:         cancel,
	}
}

func decodeTestPods() []interface{} {
	return []interface{}{
		makePodWithRV("uid-1", "10", "pod-1", "default", map[string]string{"app": "foo"}),
		makePodWithRV("uid-2", "11", "pod-2", "other", map[string]string{"app": "foo"}),
		makePodWithRV("uid-3", "12", "pod-3", "default", map[string]string{"app": "bar"}),
		makePodWithRV("uid-4", "13", "pod-4", "other", nil),
	}
}

func chunkNames(objects []any) []string {
	names := make([]string, 0, len(objects))
	for _, obj := range objects {
		names = append(names, obj.(*unstructured.Unstructured).GetName())
	}
	return names
}

func TestPrepopulate_FromMetadataDecodesNothing(t *testing.T) {
	namespaced, err := NewResourceFilters("", "", "default", "")
	require.NoError(t, err)
	detailPage, err := NewResourceFilters("", "metadata.name=pod-2", "", "")
	require.NoError(t, err)
	cases := []struct {
		name    string
		filters *ResourceFilters
		want    []string
	}{
		{"no filters", nil, []string{"uid-1", "uid-2", "uid-3", "uid-4"}},
		{"namespace only", namespaced, []string{"uid-1", "uid-3"}},
		{"field selector on the name", detailPage, []string{"uid-2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sm := setupBatchTestManager(t)
			sub := prepopulateSubscription(t, tc.filters)
			snapshot := informer.TakeSnapshot(informer.NewTestManagedInformer(decodeTestPods()))

			before := informer.DecodesForTest()
			objects := sm.prepopulateSentObjectsBatch(sub, snapshot)
			assert.Equal(t, before, informer.DecodesForTest(), "prepopulate decoded an object")

			got := make([]string, 0, len(sub.sentObjects))
			for uid := range sub.sentObjects {
				got = append(got, uid)
			}
			assert.ElementsMatch(t, tc.want, got)
			assert.Equal(t, len(tc.want), objects.count())
		})
	}
}

func TestPrepopulate_SelectorKeepsIndicesAndDecodesByChunk(t *testing.T) {
	sm := setupBatchTestManager(t)
	sub := prepopulateSubscription(t, makeFilters(t, "app=foo", ""))
	snapshot := informer.TakeSnapshot(informer.NewTestManagedInformer(decodeTestPods()))

	before := informer.DecodesForTest()
	objects := sm.prepopulateSentObjectsBatch(sub, snapshot)
	assert.Equal(t, int64(snapshot.Len()), informer.DecodesForTest()-before,
		"each object is decoded once to evaluate the selector")
	require.Len(t, objects.matched, 2, "the cycle keeps the matching indices")

	before = informer.DecodesForTest()
	sent := objects.chunk(0, objects.count())
	assert.Equal(t, int64(2), informer.DecodesForTest()-before, "the chunk decodes only the matching objects")
	assert.ElementsMatch(t, []string{"pod-1", "pod-2"}, chunkNames(sent))
}

// An object without an identity is still sent: only dedup needs one.
func TestPrepopulate_SelectorSendsObjectsWithoutIdentity(t *testing.T) {
	sm := setupBatchTestManager(t)
	sub := prepopulateSubscription(t, makeFilters(t, "app=foo", ""))
	snapshot := informer.TakeSnapshot(informer.NewTestManagedInformer([]interface{}{
		makePodWithRV("", "10", "no-uid", "default", map[string]string{"app": "foo"}),
	}))

	objects := sm.prepopulateSentObjectsBatch(sub, snapshot)
	assert.Empty(t, sub.sentObjects)
	assert.Equal(t, []string{"no-uid"}, chunkNames(objects.chunk(0, objects.count())))
}

func TestFilters_MetaDecisionsMatchTheObjectOnes(t *testing.T) {
	for _, selector := range []string{"", "metadata.name=pod", "metadata.name!=pod,metadata.namespace=default", "metadata.name in (pod,other)"} {
		filters, err := NewResourceFilters("", selector, "default", "20")
		require.NoError(t, err)
		require.False(t, filters.NeedsObject(), selector)
		for _, tc := range []struct {
			namespace, name, rv string
		}{
			{"default", "pod", "30"}, {"default", "pod", "10"}, {"other", "pod", "30"}, {"", "pod", "30"},
			{"default", "pod", ""}, {"default", "x", "30"},
		} {
			obj := makePodWithRV("uid", tc.rv, tc.name, tc.namespace, nil)
			assert.Equal(t, filters.MatchesEvent(ResourceEvent{Type: "ADDED", Object: obj}), filters.MatchesMeta(tc.namespace, tc.name, tc.rv),
				"selector %q: %+v", selector, tc)
		}
	}
}

func TestFilters_NeedsObject(t *testing.T) {
	for selector, want := range map[[2]string]bool{
		{"", ""}:                         false,
		{"", "metadata.name=x"}:          false,
		{"app=foo", ""}:                  true,
		{"", "status.phase=Running"}:     true,
		{"", "metadata.name=x,spec.a=b"}: true,
	} {
		filters, err := NewResourceFilters(selector[0], selector[1], "", "")
		require.NoError(t, err)
		assert.Equal(t, want, filters.NeedsObject(), "%v", selector)
	}
}

// A field rule off the metadata is evaluated on the object, never on the
// metadata alone (where every such field reads empty).
func TestPrepopulate_FieldSelectorOffMetadataReadsTheObject(t *testing.T) {
	sm := setupBatchTestManager(t)
	sub := prepopulateSubscription(t, makeFilters(t, "", "metadata.labels.app=foo"))
	snapshot := informer.TakeSnapshot(informer.NewTestManagedInformer(decodeTestPods()))
	objects := sm.prepopulateSentObjectsBatch(sub, snapshot)
	assert.ElementsMatch(t, []string{"pod-1", "pod-2"}, chunkNames(objects.chunk(0, objects.count())))
}

func TestSubscribe_FiltersThatMatchEverythingAreNil(t *testing.T) {
	cases := []struct {
		name    string
		request SubscribeRequest
		wantNil bool
	}{
		{"all namespaces, no selectors", SubscribeRequest{ClusterName: "c1", ResourceType: "pods"}, true},
		{"label selector", SubscribeRequest{ClusterName: "c1", ResourceType: "pods", LabelSelector: "app=foo"}, false},
		{"namespace", SubscribeRequest{ClusterName: "c1", ResourceType: "pods", Namespace: "default"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _ := newIdentityManager(t, false)
			sub, err := manager.Subscribe(tc.request, &MockServerStream{ctx: context.Background()})
			require.NoError(t, err)
			require.Eventually(t, func() bool { return sub.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
			t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
			assert.Equal(t, tc.wantNil, sub.GetResourceFilters() == nil)
		})
	}
}
