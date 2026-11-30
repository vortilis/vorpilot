// pod_placement_test.go — a compact pod records its node and phase
// where it is built, PodPlacements and PodSummariesOnNode read them without
// decoding, and both follow every update of the store.
// The compact object's size class does not grow.
package informer

import (
	"context"
	"testing"
	"time"
	"unique"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/cache"
)

// The placement lives in the padding after format (podPhase) and one interned
// handle, the shared-decode memo one pointer, a pod's summary one
// more: 320 bytes on 64-bit, size class 320 with nothing to spare.
// A new field, or ObjectMeta growing with a k8s update, moves every cached
// object of every kind to class 352 (+10%) — it shows here first.
func TestCompactObject_SizeClass(t *testing.T) {
	assert.LessOrEqual(t, unsafe.Sizeof(compactObject{}), uintptr(320))
	assert.Equal(t, uintptr(320), unsafe.Sizeof(compactObject{}), "the layout changed: check the size class")
}

// Pods on one node share one node-name string: decoding copies it per pod,
// the interned handle keeps one.
func TestPlacement_NodeNameIsInterned(t *testing.T) {
	a, err := toCompact(placementPod("a", "node-shared", corev1.PodRunning), corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	b, err := toCompact(placementPod("b", "node-shared", corev1.PodRunning), corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	assert.Equal(t, a.node, b.node)
	assert.Equal(t, unsafe.StringData(a.nodeName()), unsafe.StringData(b.nodeName()), "two copies of the node name")
}

// storeInformer stores objects exactly as given — an Unstructured stays one,
// as with the kill switch (NewTestManagedInformer would compact it).
func storeInformer(objects []interface{}) *ManagedInformer {
	store := cache.NewStore(cache.MetaNamespaceKeyFunc)
	for _, obj := range objects {
		_ = store.Add(obj)
	}
	return &ManagedInformer{
		informer: &fakeSharedIndexInformer{store: store}, status: ACTIVE,
		stopCh: make(chan struct{}), errorState: &errorState{},
	}
}

func placementPod(name, node string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name), ResourceVersion: "1"},
		Spec:       corev1.PodSpec{NodeName: node},
		Status:     corev1.PodStatus{Phase: phase},
	}
}

func placementPhases() []corev1.PodPhase {
	return []corev1.PodPhase{"", corev1.PodPending, corev1.PodRunning, corev1.PodSucceeded,
		corev1.PodFailed, corev1.PodUnknown, "SomethingNew"}
}

// The three stored forms of the same pods: compact from protobuf (as a list
// entry and as an object entry), compact from JSON, and the kill switch's
// Unstructured.
func storedPodForms(t *testing.T, pod *corev1.Pod) map[string]interface{} {
	t.Helper()
	forms := map[string]interface{}{}
	for _, trim := range []bool{true, false} {
		c, err := toCompact(pod.DeepCopy(), corev1.SchemeGroupVersion, trim)
		require.NoError(t, err)
		forms["protobuf"+map[bool]string{true: "-trim", false: ""}[trim]] = c
	}
	u := unstructuredOf(t, pod.DeepCopy(), "v1", "Pod")
	c, err := cachedForm(u.DeepCopy(), nil, true, true)
	require.NoError(t, err)
	forms["json"] = c
	killSwitch, err := cachedForm(u.DeepCopy(), nil, false, true)
	require.NoError(t, err)
	forms["kill-switch"] = killSwitch
	return forms
}

func TestPlacement_RecordedWhereTheCompactPodIsBuilt(t *testing.T) {
	for _, phase := range placementPhases() {
		for form, stored := range storedPodForms(t, placementPod("p", "node-1", phase)) {
			c, ok := stored.(*compactObject)
			if !ok {
				continue // the kill switch keeps no compact form
			}
			assert.True(t, c.hasPlacement(), "%s %q", form, phase)
			assert.Equal(t, "node-1", c.nodeName(), "%s %q", form, phase)
			got, known := c.podPhase.phase()
			if phase == "SomethingNew" {
				assert.False(t, known, "%s: an unknown phase is not kept as text", form)
				assert.Equal(t, phaseOther, c.podPhase)
			} else {
				assert.True(t, known, "%s %q", form, phase)
				assert.Equal(t, phase, got, form)
			}
		}
	}

	for _, other := range []runtime.Object{
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "default"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "default"}},
	} {
		c, err := toCompact(other, corev1.SchemeGroupVersion, true)
		require.NoError(t, err)
		assert.False(t, c.hasPlacement(), "only a pod has a placement: %T", other)
	}
	// A custom resource named Pod is not a pod.
	custom := unstructuredOf(t, placementPod("p", "node-1", corev1.PodRunning), "example.com/v1", "Pod")
	stored, err := cachedForm(custom, nil, true, true)
	require.NoError(t, err)
	assert.False(t, stored.(*compactObject).hasPlacement())
}

// Whatever the stored form, PodPlacements says what decoding the pod would.
func TestPodPlacements_SameAsTheDecodedPod(t *testing.T) {
	for _, phase := range placementPhases() {
		pod := placementPod("p", "node-1", phase)
		for form, stored := range storedPodForms(t, pod) {
			got := PodPlacements(storeInformer([]interface{}{stored}))
			assert.Equal(t, map[string]PodPlacement{"default/p": {NodeName: "node-1", Phase: phase}}, got, "%s %q", form, phase)
		}
	}
	unscheduled := placementPod("pending", "", corev1.PodPending)
	for form, stored := range storedPodForms(t, unscheduled) {
		got := PodPlacements(storeInformer([]interface{}{stored}))
		assert.Equal(t, PodPlacement{Phase: corev1.PodPending}, got["default/pending"], form)
	}
}

func TestPodPlacements_DecodesNoCompactPod(t *testing.T) {
	var stored []interface{}
	for i, phase := range placementPhases()[:6] {
		c, err := toCompact(placementPod(string(rune('a'+i)), "node-1", phase), corev1.SchemeGroupVersion, true)
		require.NoError(t, err)
		stored = append(stored, c)
	}
	mi := storeInformer(stored)

	before := TypedPodDecodesForTest()
	assert.Len(t, PodPlacements(mi), 6)
	assert.Equal(t, before, TypedPodDecodesForTest(), "a compact pod was decoded")

	// A pod whose bytes do not decode is still placed from its record; with an
	// unknown phase it needs the decode, which fails, and it drops out.
	broken := BrokenStoredObjectForTest("default", "broken", "uid-b", "1").(*compactObject)
	broken.setPlacement("node-2", corev1.PodRunning)
	unknown := BrokenStoredObjectForTest("default", "unknown", "uid-u", "1").(*compactObject)
	unknown.setPlacement("node-2", "SomethingNew")
	got := PodPlacements(storeInformer([]interface{}{broken, unknown}))
	assert.Equal(t, map[string]PodPlacement{"default/broken": {NodeName: "node-2", Phase: corev1.PodRunning}}, got)
}

func TestPodSummariesOnNode_DecodesOnlyForSummaries(t *testing.T) {
	var stored []interface{}
	for i, node := range []string{"node-1", "node-2", "node-1", "node-3"} {
		c, err := toCompact(placementPod(string(rune('a'+i)), node, corev1.PodRunning), corev1.SchemeGroupVersion, true)
		require.NoError(t, err)
		stored = append(stored, c)
	}
	unknownPhase, err := toCompact(placementPod("u", "node-1", "SomethingNew"), corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	noPlacement, err := toCompact(placementPod("n", "node-1", corev1.PodRunning), corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	noPlacement.podPhase, noPlacement.node = phaseNone, unique.Handle[string]{}
	killSwitch, err := cachedForm(unstructuredOf(t, placementPod("k", "node-1", corev1.PodRunning), "v1", "Pod"), nil, false, true)
	require.NoError(t, err)
	stored = append(stored, unknownPhase, noPlacement, killSwitch,
		placementPod("t", "node-1", corev1.PodRunning), placementPod("t2", "node-2", corev1.PodRunning))
	mi := storeInformer(stored)

	before := TypedPodDecodesForTest()
	records := PodSummariesOnNode(mi, "node-1")
	var names []string
	for _, record := range records {
		assert.Equal(t, "node-1", record.NodeName)
		names = append(names, record.Name)
	}
	assert.ElementsMatch(t, []string{"a", "c", "u", "n", "k", "t"}, names)
	assert.Equal(t, int64(1), TypedPodDecodesForTest()-before,
		"decoded for the records: only the compact pod without a placement")

	for i := range records {
		_, ok := records[i].Summary()
		assert.True(t, ok, records[i].Name)
	}
	assert.Equal(t, int64(5), TypedPodDecodesForTest()-before,
		"decoded for the summaries: the four compact pods of the node, once each")
	for i, record := range PodSummariesOnNode(mi, "node-1") {
		_, _ = record.Summary()
		_ = i
	}
	assert.Equal(t, int64(6), TypedPodDecodesForTest()-before,
		"a second pass decodes only the record of the pod without a placement")

	assert.Nil(t, PodSummariesOnNode(mi, ""))
	var nilInformer *ManagedInformer
	assert.Nil(t, PodSummariesOnNode(nilInformer, "node-1"))
}

func createPodOnNode(t *testing.T, dyn interface {
	Resource(schema.GroupVersionResource) dynamic.NamespaceableResourceInterface
}, namespace, name, node string) {
	t.Helper()
	pod := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": name, "namespace": namespace},
		"spec":     map[string]interface{}{"nodeName": node}}}
	_, err := dyn.Resource(podsGVR).Namespace(namespace).Create(context.Background(), pod, metav1.CreateOptions{})
	require.NoError(t, err)
}

// The store replaces a pod on every update; its placement follows.
func TestPlacement_FollowsUpdates(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	pod := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": "moving", "namespace": "default"},
		"status":   map[string]interface{}{"phase": "Pending"}}}
	_, err := dyn.Resource(podsGVR).Namespace("default").Create(context.Background(), pod, metav1.CreateOptions{})
	require.NoError(t, err)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	require.NoError(t, err)

	expect := func(node string, phase corev1.PodPhase) {
		t.Helper()
		require.Eventually(t, func() bool {
			return PodPlacements(mi)["default/moving"] == PodPlacement{NodeName: node, Phase: phase}
		}, 5*time.Second, 10*time.Millisecond, "placement %s/%s", node, phase)
		onNode := PodSummariesOnNode(mi, "node-a")
		assert.Equal(t, node == "node-a", len(onNode) == 1, "PodSummariesOnNode(node-a) at %s/%s", node, phase)
	}
	expect("", corev1.PodPending)
	// The store was filled by the real transform: placements decode nothing.
	before := TypedPodDecodesForTest()
	_ = PodPlacements(mi)
	assert.Equal(t, before, TypedPodDecodesForTest(), "a compact pod built by the transform was decoded")

	update := func(node, phase string) {
		t.Helper()
		current, err := dyn.Resource(podsGVR).Namespace("default").Get(context.Background(), "moving", metav1.GetOptions{})
		require.NoError(t, err)
		require.NoError(t, unstructured.SetNestedField(current.Object, node, "spec", "nodeName"))
		require.NoError(t, unstructured.SetNestedField(current.Object, phase, "status", "phase"))
		_, err = dyn.Resource(podsGVR).Namespace("default").Update(context.Background(), current, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	update("node-a", "Running")
	expect("node-a", corev1.PodRunning)
	update("node-b", "Running")
	expect("node-b", corev1.PodRunning)
	update("node-b", "Succeeded")
	expect("node-b", corev1.PodSucceeded)
}
