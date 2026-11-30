// pool_informer_transform_test.go — the informer stores pods without
// managedFields, and keeps the rest of the object.
package informer

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestPodCacheHoldsNoManagedFields(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]interface{}{
			"name": "with-managed-fields", "namespace": "default",
			"labels":        map[string]interface{}{"app": "web"},
			"managedFields": []interface{}{map[string]interface{}{"manager": "kubectl", "operation": "Apply"}},
		},
	}}
	if _, err := dyn.Resource(podsGVR).Namespace("default").Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create pod: %v", err)
	}
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == 1 }) {
		t.Fatal("pod never reached the cache")
	}
	// The store holds the compact form (JSON: the fake client has no
	// protobuf); readers get it decoded.
	if stored, ok := mi.storeList()[0].(*compactObject); !ok || stored.format != compactJSON {
		t.Fatalf("store holds %T, want a compact JSON object", mi.storeList()[0])
	}
	obj, ok := mi.GetCachedObject("default/with-managed-fields")
	if !ok {
		t.Fatal("GetCachedObject: not found")
	}
	cached := obj.(*unstructured.Unstructured)
	if fields := cached.GetManagedFields(); len(fields) != 0 {
		t.Fatalf("cached pod keeps managedFields: %v", fields)
	}
	if cached.GetName() != "with-managed-fields" || cached.GetLabels()["app"] != "web" {
		t.Fatalf("cached pod lost other metadata: %v", cached.Object["metadata"])
	}
}

// SCOUT_INFORMER_COMPACT_CACHE=false: the cache keeps the decoded Unstructured
// (minus managedFields), and every reader still gets its own copy.
func TestCompactCacheOff_StoresUnstructured(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	pool.compact = false
	createPod(t, dyn, "default", "kept")
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == 1 }) {
		t.Fatal("pod never reached the cache")
	}
	stored, ok := mi.storeList()[0].(*unstructured.Unstructured)
	if !ok {
		t.Fatalf("store holds %T, want Unstructured with the cache off", mi.storeList()[0])
	}
	obj, _ := mi.GetCachedObject("default/kept")
	if obj == stored {
		t.Fatal("GetCachedObject must return a copy")
	}
	records := PodSummaries(mi, "")
	if len(records) != 1 || records[0].Name != "kept" {
		t.Fatalf("PodSummaries over Unstructured: %v", records)
	}
	if _, ok := records[0].Summary(); !ok {
		t.Fatal("an Unstructured pod's summary is computed from its decode")
	}
	if !mi.Exists("default/kept") {
		t.Fatal("Exists")
	}
}
