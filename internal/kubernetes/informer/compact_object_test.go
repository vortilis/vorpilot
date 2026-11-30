// compact_object_test.go — a compact object decodes back to
// the Unstructured the protobuf path gave (protobuf) or the reflector decoded (JSON),
// without managedFields; the transform keeps projections and the kill switch;
// the protobuf client's compact mode stores compact items and keeps BOOKMARK
// annotations; handlers get typed pods when they ask, and a resync decodes once.
package informer

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/observability/perf"
)

func TestCompactProtobuf_DecodesToTheStage1Unstructured(t *testing.T) {
	pod := testPod("a")
	want, err := toUnstructured(testPod("a"), corev1.SchemeGroupVersion)
	if err != nil {
		t.Fatalf("toUnstructured: %v", err)
	}
	c, err := toCompact(pod, corev1.SchemeGroupVersion, false)
	if err != nil {
		t.Fatalf("toCompact: %v", err)
	}
	if c.format != compactProtobuf || c.Name != "a" || c.Namespace != "default" || c.ResourceVersion != "7" || c.Kind != "Pod" {
		t.Fatalf("compact meta: %+v", c.ObjectMeta)
	}
	got, err := c.unstructured()
	if err != nil {
		t.Fatalf("unstructured: %v", err)
	}
	if !reflect.DeepEqual(got.Object, want.Object) {
		t.Fatalf("decoded\n%v\nwant\n%v", got.Object, want.Object)
	}
	typed := podFrom(c)
	if typed == nil || typed.Spec.NodeName != "node-1" || len(typed.ManagedFields) != 0 {
		t.Fatalf("typed pod: %+v", typed)
	}
}

func TestCompactJSON_KeepsIntegersAndDropsManagedFields(t *testing.T) {
	u := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "example.com/v1", "kind": "Widget",
		"metadata": map[string]interface{}{
			"name": "w", "namespace": "ns", "resourceVersion": "3",
			"managedFields": []interface{}{map[string]interface{}{"manager": "m"}},
		},
		"spec": map[string]interface{}{"replicas": int64(3), "ratio": 0.5},
	}}
	stored, err := cachedForm(u, nil, true, false)
	if err != nil {
		t.Fatalf("cachedForm: %v", err)
	}
	c, ok := stored.(*compactObject)
	if !ok || c.format != compactJSON {
		t.Fatalf("stored %T", stored)
	}
	got, err := c.unstructured()
	if err != nil {
		t.Fatalf("unstructured: %v", err)
	}
	if replicas, _, _ := unstructured.NestedInt64(got.Object, "spec", "replicas"); replicas != 3 {
		t.Fatalf("spec.replicas %v (%T)", got.Object["spec"].(map[string]interface{})["replicas"], got.Object["spec"].(map[string]interface{})["replicas"])
	}
	if got.GetManagedFields() != nil || got.GetKind() != "Widget" {
		t.Fatalf("decoded %v", got.Object)
	}
}

func TestCachedForm_ProjectionAndKillSwitch(t *testing.T) {
	project := func(u *unstructured.Unstructured) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{"projected": u.GetName()}}
	}
	c, err := toCompact(testPod("p"), corev1.SchemeGroupVersion, false)
	if err != nil {
		t.Fatalf("toCompact: %v", err)
	}
	// A projection entry fed compact objects (protobuf path, also after a
	// credential swap) still stores its projected Unstructured.
	projected, err := cachedForm(c, project, true, false)
	if err != nil || projected.(*unstructured.Unstructured).Object["projected"] != "p" {
		t.Fatalf("projection of a compact object: %v %v", projected, err)
	}
	// Kill switch: Unstructured stays, without managedFields.
	u := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": "u", "managedFields": []interface{}{map[string]interface{}{}}},
	}}
	kept, err := cachedForm(u, nil, false, false)
	if err != nil || kept != u || u.GetManagedFields() != nil {
		t.Fatalf("kill switch: %T %v", kept, err)
	}
	tombstone := cache.DeletedFinalStateUnknown{Key: "k", Obj: c}
	if passed, _ := cachedForm(tombstone, nil, true, true); passed != tombstone {
		t.Fatal("a tombstone passes the transform untouched")
	}
}

// Every stored form keeps metadata.resourceVersion — client-go
// takes an update without a changed one for a resync and withholds it from a
// handler that declines resyncs (handler_options.go).
func TestCachedForm_EveryStoredFormKeepsTheResourceVersion(t *testing.T) {
	resourceVersion := func(obj interface{}) string {
		accessor, err := meta.Accessor(obj)
		if err != nil {
			t.Fatalf("accessor of %T: %v", obj, err)
		}
		return accessor.GetResourceVersion()
	}
	unstructuredPod := func() *unstructured.Unstructured {
		u, err := toUnstructured(testPod("p"), corev1.SchemeGroupVersion)
		if err != nil {
			t.Fatalf("toUnstructured: %v", err)
		}
		return u
	}
	for _, trim := range []bool{false, true} {
		for _, compact := range []bool{false, true} {
			stored, err := cachedForm(unstructuredPod(), nil, compact, trim)
			if err != nil || resourceVersion(stored) != "7" {
				t.Fatalf("compact=%v trim=%v: resourceVersion %q, %v", compact, trim, resourceVersion(stored), err)
			}
		}
		c, err := toCompact(testPod("p"), corev1.SchemeGroupVersion, trim)
		if err != nil || resourceVersion(c) != "7" {
			t.Fatalf("protobuf trim=%v: %v", trim, err)
		}
		decoded, err := c.unstructured()
		if err != nil || decoded.GetResourceVersion() != "7" {
			t.Fatalf("decoded protobuf trim=%v: %v", trim, err)
		}
	}
}

func TestProtobufClientCompact_ListAndWatch(t *testing.T) {
	list := &corev1.PodList{ListMeta: metav1.ListMeta{ResourceVersion: "42", Continue: "next"}, Items: []corev1.Pod{*testPod("a")}}
	client, _, _ := testProtobufClient(func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, protobufContentType, protobufBody(t, list)), nil
	})
	client.compact = true
	obj, err := client.List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	page, ok := obj.(*compactList)
	if !ok || page.ResourceVersion != "42" || page.Continue != "next" || meta.LenList(page) != 1 {
		t.Fatalf("page %T %+v", obj, obj)
	}
	if item, ok := page.Items[0].(*compactObject); !ok || item.Name != "a" || item.format != compactProtobuf {
		t.Fatalf("item %T", page.Items[0])
	}

	bookmark := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		ResourceVersion: "50", Annotations: map[string]string{metav1.InitialEventsAnnotationKey: "true"},
	}}
	body := protobufWatchBody(t,
		watch.Event{Type: watch.Added, Object: testPod("b")},
		watch.Event{Type: watch.Bookmark, Object: bookmark},
	)
	client, _, _ = testProtobufClient(func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, protobufContentType+";stream=watch", body), nil
	})
	client.compact = true
	w, err := client.Watch(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	defer w.Stop()
	if added := nextEvent(t, w); added.Type != watch.Added {
		t.Fatalf("first event %s", added.Type)
	} else if _, ok := added.Object.(*compactObject); !ok {
		t.Fatalf("ADDED carries %T, want a compact object", added.Object)
	}
	marked := nextEvent(t, w)
	u, ok := marked.Object.(*unstructured.Unstructured)
	if marked.Type != watch.Bookmark || !ok || u.GetAnnotations()[metav1.InitialEventsAnnotationKey] != "true" {
		t.Fatalf("BOOKMARK must stay Unstructured with its annotations: %T", marked.Object)
	}
}

// plainRecorder records deliveries; typedRecorder also asks for typed pods.
type plainRecorder struct{ got []interface{} }

func (r *plainRecorder) OnAdd(obj interface{})               { r.got = append(r.got, obj) }
func (r *plainRecorder) OnUpdate(oldObj, newObj interface{}) { r.got = append(r.got, oldObj, newObj) }
func (r *plainRecorder) OnDelete(obj interface{})            { r.got = append(r.got, obj) }

type typedRecorder struct{ plainRecorder }

func (r *typedRecorder) WantsTypedPods() {}

func TestBridge_TypedPodsAndOneDecodePerResync(t *testing.T) {
	c, err := toCompact(testPod("t"), corev1.SchemeGroupVersion, false)
	if err != nil {
		t.Fatalf("toCompact: %v", err)
	}
	updated, err := toCompact(testPod("t"), corev1.SchemeGroupVersion, false)
	if err != nil {
		t.Fatalf("toCompact: %v", err)
	}
	typed := &typedRecorder{}
	// Typed-pod series exist on a pods informer only.
	counters := newInformerPerf("pods")
	copies := func(consumer, stage string) float64 {
		return perf.Value(perf.EventObjectCopies.WithLabelValues("pods", consumer, stage))
	}
	before := map[string]float64{}
	for _, stage := range bridgeCopyStages {
		before[stage] = copies(perf.CopyConsumerTypedPod, stage)
	}
	bridge := bridgeForGeneration(typed, newDispatchGeneration(), counters)
	bridge.OnAdd(c, false)
	bridge.OnUpdate(c, c) // resync: the same stored object
	bridge.OnDelete(cache.DeletedFinalStateUnknown{Key: "default/t", Obj: c})
	bridge.OnUpdate(c, updated)
	if _, ok := typed.got[0].(*corev1.Pod); !ok {
		t.Fatalf("a TypedPodHandler gets *corev1.Pod, got %T", typed.got[0])
	}
	if typed.got[1] == typed.got[2] {
		t.Fatal("resync old and new must be distinct copies")
	}
	if tomb, ok := typed.got[3].(cache.DeletedFinalStateUnknown); !ok {
		t.Fatalf("tombstone %T", typed.got[3])
	} else if _, ok := tomb.Obj.(*corev1.Pod); !ok {
		t.Fatalf("tombstone carries %T", tomb.Obj)
	}
	// Every object built is counted — a resync's decode and its copy.
	for stage, want := range map[string]float64{
		perf.CopyStageAdd: 1, perf.CopyStageResync: 2, perf.CopyStageDelete: 1,
		perf.CopyStageUpdateOld: 1, perf.CopyStageUpdateNew: 1,
	} {
		if got := copies(perf.CopyConsumerTypedPod, stage) - before[stage]; got != want {
			t.Fatalf("typed_pod %s copies = %v, want %v", stage, got, want)
		}
	}

	plain := &plainRecorder{}
	plainBefore := copies(perf.CopyConsumerHandler, perf.CopyStageAdd)
	bridgeForGeneration(plain, newDispatchGeneration(), counters).OnAdd(c, false)
	if _, ok := plain.got[0].(*unstructured.Unstructured); !ok {
		t.Fatalf("an ordinary handler gets Unstructured, got %T", plain.got[0])
	}
	if got := copies(perf.CopyConsumerHandler, perf.CopyStageAdd) - plainBefore; got != 1 {
		t.Fatalf("handler add copies = %v, want 1", got)
	}
}
