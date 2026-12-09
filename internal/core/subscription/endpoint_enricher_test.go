// Package subscription - unit tests for EndpointEnricher reactive updates.
//
// Tests cover:
//   - endpointsEqual: order-independent comparison, edge cases
//   - Change detection: updateCache/mergeSliceCache bool return
//   - Debounce: coalescing, per-service independence, Release cleanup
//   - extractObjectMap: tombstone handling
//   - Callback mechanism: onChange invocation semantics
//   - Release: entries and timers stay while another listed watch
//     covers them; a released watch writes nothing; slices merge in name order;
//     the handlers keep the resync
package subscription

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// =============================================================================
// endpointsEqual tests
// =============================================================================

func TestEndpointsEqual_IdenticalSlices(t *testing.T) {
	a := []EndpointAddress{
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-1"},
		{IP: "10.0.0.2", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-2"},
	}
	b := []EndpointAddress{
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-1"},
		{IP: "10.0.0.2", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-2"},
	}
	if !endpointsEqual(a, b) {
		t.Error("identical slices should be equal")
	}
}

func TestEndpointsEqual_DifferentOrder(t *testing.T) {
	a := []EndpointAddress{
		{IP: "10.0.0.2", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-2"},
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-1"},
	}
	b := []EndpointAddress{
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-1"},
		{IP: "10.0.0.2", Port: 80, Protocol: "TCP", Ready: true, PodName: "pod-2"},
	}
	if !endpointsEqual(a, b) {
		t.Error("same data in different order should be equal")
	}
}

func TestEndpointsEqual_DifferentIP(t *testing.T) {
	a := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP", Ready: true}}
	b := []EndpointAddress{{IP: "10.0.0.2", Port: 80, Protocol: "TCP", Ready: true}}
	if endpointsEqual(a, b) {
		t.Error("different IP should not be equal")
	}
}

func TestEndpointsEqual_DifferentReady(t *testing.T) {
	a := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP", Ready: true}}
	b := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP", Ready: false}}
	if endpointsEqual(a, b) {
		t.Error("different Ready should not be equal")
	}
}

func TestEndpointsEqual_DifferentPodName(t *testing.T) {
	a := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP", PodName: "pod-a"}}
	b := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP", PodName: "pod-b"}}
	if endpointsEqual(a, b) {
		t.Error("different PodName should not be equal")
	}
}

func TestEndpointsEqual_EmptyVsNonEmpty(t *testing.T) {
	a := []EndpointAddress{}
	b := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}}
	if endpointsEqual(a, b) {
		t.Error("empty vs non-empty should not be equal")
	}
}

func TestEndpointsEqual_BothEmpty(t *testing.T) {
	if !endpointsEqual([]EndpointAddress{}, []EndpointAddress{}) {
		t.Error("both empty should be equal")
	}
}

func TestEndpointsEqual_BothNil(t *testing.T) {
	if !endpointsEqual(nil, nil) {
		t.Error("both nil should be equal")
	}
}

func TestEndpointsEqual_NilVsEmpty(t *testing.T) {
	if !endpointsEqual(nil, []EndpointAddress{}) {
		t.Error("nil vs empty should be equal")
	}
}

func TestEndpointsEqual_DifferentLength(t *testing.T) {
	a := []EndpointAddress{
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP"},
		{IP: "10.0.0.2", Port: 80, Protocol: "TCP"},
	}
	b := []EndpointAddress{
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP"},
	}
	if endpointsEqual(a, b) {
		t.Error("different length should not be equal")
	}
}

func TestEndpointsEqual_SameIPPortProtocol_DifferentPodName(t *testing.T) {
	// Ensures sorting is stable across all 5 fields
	a := []EndpointAddress{
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", PodName: "pod-a"},
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", PodName: "pod-b"},
	}
	b := []EndpointAddress{
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", PodName: "pod-b"},
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP", PodName: "pod-a"},
	}
	if !endpointsEqual(a, b) {
		t.Error("same data with different order (stable sort on PodName) should be equal")
	}
}

func TestEndpointsEqual_DoesNotMutateCacheSlice(t *testing.T) {
	a := []EndpointAddress{
		{IP: "10.0.0.2", Port: 80, Protocol: "TCP"},
		{IP: "10.0.0.1", Port: 80, Protocol: "TCP"},
	}
	// Remember original order
	firstIP := a[0].IP
	endpointsEqual(a, a)
	if a[0].IP != firstIP {
		t.Error("endpointsEqual should not mutate input slices")
	}
}

// =============================================================================
// Change detection tests (updateCache / mergeSliceCache)
// =============================================================================

func TestUpdateCache_NewEndpoint_ReturnsTrue(t *testing.T) {
	e := newTestEnricher()
	addrs := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}}
	if !e.updateCache(nil, "cluster", "ns", "svc", addrs) {
		t.Error("new endpoint should return changed=true")
	}
}

func TestUpdateCache_SameEndpoint_ReturnsFalse(t *testing.T) {
	e := newTestEnricher()
	addrs := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}}
	e.updateCache(nil, "cluster", "ns", "svc", addrs)

	if e.updateCache(nil, "cluster", "ns", "svc", addrs) {
		t.Error("same endpoint should return changed=false")
	}
}

func TestUpdateCache_IPChanged_ReturnsTrue(t *testing.T) {
	e := newTestEnricher()
	e.updateCache(nil, "cluster", "ns", "svc", []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}})

	if !e.updateCache(nil, "cluster", "ns", "svc", []EndpointAddress{{IP: "10.0.0.2", Port: 80, Protocol: "TCP"}}) {
		t.Error("IP change should return changed=true")
	}
}

func TestUpdateCache_Delete_ReturnsTrue(t *testing.T) {
	e := newTestEnricher()
	e.updateCache(nil, "cluster", "ns", "svc", []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}})

	if !e.updateCache(nil, "cluster", "ns", "svc", nil) {
		t.Error("delete should return changed=true")
	}
}

func TestUpdateCache_DeleteNonExistent_ReturnsFalse(t *testing.T) {
	e := newTestEnricher()
	if e.updateCache(nil, "cluster", "ns", "svc", nil) {
		t.Error("delete non-existent should return changed=false")
	}
}

func TestMergeSliceCache_NewSlice_ReturnsTrue(t *testing.T) {
	e := newTestEnricher()
	addrs := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}}
	if !e.mergeSliceCache(nil, "cluster", "ns", "svc", "slice-1", addrs) {
		t.Error("new slice should return changed=true")
	}
}

func TestMergeSliceCache_SameSlice_ReturnsFalse(t *testing.T) {
	e := newTestEnricher()
	addrs := []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}}
	e.mergeSliceCache(nil, "cluster", "ns", "svc", "slice-1", addrs)

	if e.mergeSliceCache(nil, "cluster", "ns", "svc", "slice-1", addrs) {
		t.Error("same slice should return changed=false")
	}
}

// =============================================================================
// Debounce tests
// =============================================================================

func TestDebounce_SingleChange_OneCallback(t *testing.T) {
	e := newTestEnricher()
	var callCount atomic.Int32
	e.SetOnChange(func(clusterID, namespace, serviceName string) {
		callCount.Add(1)
	})
	e.SetDebounceDelay(1 * time.Millisecond)

	e.triggerOnChange("cluster", "ns", "svc")

	// Wait for debounce to fire
	time.Sleep(50 * time.Millisecond)

	if c := callCount.Load(); c != 1 {
		t.Errorf("expected 1 callback, got %d", c)
	}
}

func TestDebounce_RapidChanges_OneCallback(t *testing.T) {
	e := newTestEnricher()
	var callCount atomic.Int32
	e.SetOnChange(func(clusterID, namespace, serviceName string) {
		callCount.Add(1)
	})
	e.SetDebounceDelay(5 * time.Millisecond)

	// 10 rapid changes
	for i := 0; i < 10; i++ {
		e.triggerOnChange("cluster", "ns", "svc")
	}

	// Wait for debounce to fire
	time.Sleep(50 * time.Millisecond)

	c := callCount.Load()
	if c < 1 || c > 2 {
		t.Errorf("expected 1-2 callbacks for rapid changes, got %d", c)
	}
}

func TestDebounce_TwoServices_TwoCallbacks(t *testing.T) {
	e := newTestEnricher()
	var callCount atomic.Int32
	e.SetOnChange(func(clusterID, namespace, serviceName string) {
		callCount.Add(1)
	})
	e.SetDebounceDelay(1 * time.Millisecond)

	e.triggerOnChange("cluster", "ns", "svc-1")
	e.triggerOnChange("cluster", "ns", "svc-2")

	time.Sleep(50 * time.Millisecond)

	if c := callCount.Load(); c != 2 {
		t.Errorf("expected 2 callbacks (independent timers), got %d", c)
	}
}

func TestDebounce_NilOnChange_NoPanic(t *testing.T) {
	e := newTestEnricher()
	// onChange is nil by default
	e.triggerOnChange("cluster", "ns", "svc") // should not panic
}

func TestDebounce_ReleaseCancelsTimers(t *testing.T) {
	e := newTestEnricher()
	var callCount atomic.Int32
	e.SetOnChange(func(clusterID, namespace, serviceName string) {
		callCount.Add(1)
	})
	e.SetDebounceDelay(50 * time.Millisecond) // long enough to cancel

	e.triggerOnChange("cluster", "ns", "svc")

	// The namespace's last watch goes before debounce fires
	e.namespaceRefs["cluster/ns"] = 1
	e.Release("cluster", "ns")

	time.Sleep(100 * time.Millisecond)

	if c := callCount.Load(); c != 0 {
		t.Errorf("expected 0 callbacks after cancel, got %d", c)
	}
}

func TestDebounce_CallbackReceivesCorrectArgs(t *testing.T) {
	e := newTestEnricher()
	type result struct{ cluster, ns, svc string }
	ch := make(chan result, 1)
	e.SetOnChange(func(clusterID, namespace, serviceName string) {
		ch <- result{clusterID, namespace, serviceName}
	})
	e.SetDebounceDelay(1 * time.Millisecond)

	e.triggerOnChange("my-cluster", "my-ns", "my-svc")

	select {
	case r := <-ch:
		if r.cluster != "my-cluster" || r.ns != "my-ns" || r.svc != "my-svc" {
			t.Errorf("callback got wrong args: %s/%s/%s", r.cluster, r.ns, r.svc)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("callback not called within timeout")
	}
}

// =============================================================================
// extractObjectMap tombstone tests
// =============================================================================

func TestExtractObjectMap_Unstructured(t *testing.T) {
	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{"name": "test"},
		},
	}
	result := extractObjectMap(obj)
	if result == nil {
		t.Fatal("expected non-nil result for Unstructured")
	}
	meta, _ := result["metadata"].(map[string]any)
	if meta["name"] != "test" {
		t.Error("expected name=test")
	}
}

func TestExtractObjectMap_Tombstone_ValidInner(t *testing.T) {
	inner := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{"name": "deleted-obj"},
		},
	}
	tombstone := cache.DeletedFinalStateUnknown{
		Key: "ns/deleted-obj",
		Obj: inner,
	}
	result := extractObjectMap(tombstone)
	if result == nil {
		t.Fatal("expected non-nil result for tombstone with valid inner")
	}
	meta, _ := result["metadata"].(map[string]any)
	if meta["name"] != "deleted-obj" {
		t.Error("expected name=deleted-obj")
	}
}

func TestExtractObjectMap_Tombstone_NilInner(t *testing.T) {
	tombstone := cache.DeletedFinalStateUnknown{
		Key: "ns/deleted-obj",
		Obj: nil,
	}
	result := extractObjectMap(tombstone)
	if result != nil {
		t.Error("expected nil for tombstone with nil inner")
	}
}

func TestExtractObjectMap_DirectMap(t *testing.T) {
	m := map[string]any{"key": "value"}
	result := extractObjectMap(m)
	if result == nil || result["key"] != "value" {
		t.Error("expected direct map to work")
	}
}

func TestExtractObjectMap_UnknownType(t *testing.T) {
	result := extractObjectMap("not-a-valid-type")
	if result != nil {
		t.Error("expected nil for unknown type")
	}
}

// =============================================================================
// onEndpointsUpdate / onEndpointSliceUpdate bool return tests
// =============================================================================

func TestOnEndpointsUpdate_ReturnsChanged(t *testing.T) {
	e := newTestEnricher()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":      "my-svc",
			"namespace": "default",
		},
		"subsets": []any{
			map[string]any{
				"addresses": []any{
					map[string]any{"ip": "10.0.0.1"},
				},
				"ports": []any{
					map[string]any{"port": float64(80), "protocol": "TCP"},
				},
			},
		},
	}

	// First call — new data
	if !e.onEndpointsUpdate(nil, "cluster", obj) {
		t.Error("first update should return true")
	}

	// Same data
	if e.onEndpointsUpdate(nil, "cluster", obj) {
		t.Error("same data should return false")
	}
}

func TestOnEndpointSliceUpdate_ReturnsChanged(t *testing.T) {
	e := newTestEnricher()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":      "my-svc-abc",
			"namespace": "default",
			"labels":    map[string]any{"kubernetes.io/service-name": "my-svc"},
		},
		"endpoints": []any{
			map[string]any{
				"addresses":  []any{"10.0.0.1"},
				"conditions": map[string]any{"ready": true},
			},
		},
		"ports": []any{
			map[string]any{"port": float64(80), "protocol": "TCP"},
		},
	}

	if !e.onEndpointSliceUpdate(nil, "cluster", obj) {
		t.Error("first update should return true")
	}

	if e.onEndpointSliceUpdate(nil, "cluster", obj) {
		t.Error("same data should return false")
	}
}

// EndpointSlices come from the informer with int64 ports; the
// enricher read them as float64 and every endpoint port was 0.
func TestEndpointPorts_ReadsInformerInt64(t *testing.T) {
	ports := endpointPorts([]any{
		map[string]any{"port": int64(8443), "protocol": "TCP"},
		map[string]any{"port": float64(53), "protocol": "UDP"},
	})
	if len(ports) != 2 || ports[0].number != 8443 || ports[1].number != 53 {
		t.Fatalf("ports = %+v, want 8443/TCP and 53/UDP", ports)
	}
}

func TestOnEndpointSliceUpdate_EmptyServiceName_ReturnsFalse(t *testing.T) {
	e := newTestEnricher()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":      "orphan-slice",
			"namespace": "default",
			"labels":    map[string]any{}, // no service-name label
		},
	}

	if e.onEndpointSliceUpdate(nil, "cluster", obj) {
		t.Error("empty serviceName should return false")
	}
}

// =============================================================================
// EndpointSlice OnDelete with empty serviceName (pre-existing bug fix)
// =============================================================================

func TestEndpointSliceOnDelete_EmptyServiceName_Skips(t *testing.T) {
	e := newTestEnricher()
	var called atomic.Bool
	e.SetOnChange(func(clusterID, namespace, serviceName string) {
		called.Store(true)
	})
	e.SetDebounceDelay(1 * time.Millisecond)

	handler := e.endpointSlicesHandler("cluster", nil)

	// Object without service-name label
	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      "orphan-slice",
				"namespace": "default",
				"labels":    map[string]any{},
			},
		},
	}

	handler.OnDelete(obj)
	time.Sleep(20 * time.Millisecond)

	if called.Load() {
		t.Error("OnDelete with empty serviceName should not trigger onChange")
	}
}

// =============================================================================
// Release keeps what another watch covers
// =============================================================================

// watched stands in for Acquire of listed watches: the refcount and a watch
// without informers (Release stops it as a nil-informer watch).
func watched(e *EndpointEnricher, cluster string, namespaces ...string) {
	for _, ns := range namespaces {
		watchWith(e, cluster, ns, func() bool { return true })
	}
}

// listing stands in for Acquire of a watch whose informers have not listed
// (or were refused the list).
func listing(e *EndpointEnricher, cluster, ns string) *endpointWatch {
	return watchWith(e, cluster, ns, func() bool { return false })
}

func watchWith(e *EndpointEnricher, cluster, ns string, synced func() bool) *endpointWatch {
	key := cluster + "/" + ns
	e.namespaceRefs[key]++
	if e.managedInformers[key] == nil {
		e.managedInformers[key] = &endpointWatch{synced: synced}
	}
	return e.managedInformers[key]
}

func cachedEndpoints(e *EndpointEnricher, cluster, ns, svc string) {
	e.updateCache(nil, cluster, ns, svc, []EndpointAddress{{IP: "10.0.0.1", Port: 80, Protocol: "TCP"}})
	e.mergeSliceCache(nil, cluster, ns, svc, svc+"-a", []EndpointAddress{{IP: "10.0.0.2", Port: 80, Protocol: "TCP"}})
}

func TestRelease_NamespaceKeepsWhatTheClusterWatchCovers(t *testing.T) {
	e := newTestEnricher()
	watched(e, "c", "", "data")
	cachedEndpoints(e, "c", "data", "svc")

	e.Release("c", "data")

	if got := e.GetEndpoints("c", "data", "svc"); len(got) != 1 || got[0].IP != "10.0.0.2" {
		t.Fatalf("the cluster watch's entry went with the namespace watch: %+v", got)
	}
	if len(e.cache) != 1 {
		t.Fatalf("legacy entry dropped: %+v", e.cache)
	}
}

func TestRelease_NamespaceAloneClearsItsEntries(t *testing.T) {
	e := newTestEnricher()
	watched(e, "c", "data", "web")
	cachedEndpoints(e, "c", "data", "svc")
	cachedEndpoints(e, "c", "web", "svc")

	e.Release("c", "data")

	if got := e.GetEndpoints("c", "data", "svc"); got != nil {
		t.Fatalf("an unwatched namespace kept its entries: %+v", got)
	}
	if got := e.GetEndpoints("c", "web", "svc"); len(got) == 0 {
		t.Fatal("another namespace's entries went too")
	}
}

func TestRelease_ClusterClearsAllButNamespacesWithTheirOwnWatch(t *testing.T) {
	e := newTestEnricher()
	watched(e, "c", "", "data")
	cachedEndpoints(e, "c", "data", "svc")
	cachedEndpoints(e, "c", "web", "svc")
	cachedEndpoints(e, "c/b", "web", "svc") // a cluster whose name extends "c/"
	watched(e, "c/b", "")

	e.Release("c", "")

	if got := e.GetEndpoints("c", "web", "svc"); got != nil {
		t.Fatalf("the released cluster watch left its entries: %+v", got)
	}
	if got := e.GetEndpoints("c", "data", "svc"); len(got) == 0 {
		t.Fatal("a namespace with its own watch lost its entries")
	}
	if got := e.GetEndpoints("c/b", "web", "svc"); len(got) == 0 {
		t.Fatal("another cluster's entries went too")
	}

	e.Release("c", "data")
	if len(e.cache) != 1 || len(e.sliceCache) != 1 {
		t.Fatalf("only cluster c/b may remain: cache=%v slices=%v", e.cache, e.sliceCache)
	}
}

func TestRelease_KeepsTheTimersOfCoveredServices(t *testing.T) {
	e := newTestEnricher()
	var calls atomic.Int32
	e.SetOnChange(func(string, string, string) { calls.Add(1) })
	e.SetDebounceDelay(20 * time.Millisecond)
	watched(e, "c", "", "data")

	e.triggerOnChange("c", "data", "svc")
	e.Release("c", "data")

	time.Sleep(80 * time.Millisecond)
	if c := calls.Load(); c != 1 {
		t.Fatalf("a covered service's pending row update was dropped: %d calls", c)
	}
}

func TestRelease_ClusterCancelsOnlyUncoveredTimers(t *testing.T) {
	e := newTestEnricher()
	var calls sync.Map
	e.SetOnChange(func(_, ns, _ string) { calls.Store(ns, true) })
	e.SetDebounceDelay(20 * time.Millisecond)
	watched(e, "c", "", "data")

	e.triggerOnChange("c", "data", "svc")
	e.triggerOnChange("c", "web", "svc")
	e.Release("c", "")

	time.Sleep(80 * time.Millisecond)
	if _, ok := calls.Load("data"); !ok {
		t.Fatal("a namespace with its own watch lost its pending row update")
	}
	if _, ok := calls.Load("web"); ok {
		t.Fatal("an uncovered namespace's pending row update still fired")
	}
}

// A watch that has not listed — or never will, its list
// refused — keeps no entry alive: the closed tab's namespace is cleared, and
// the covering watch's first list fills it again.
func TestRelease_AnUnlistedWatchCoversNothing(t *testing.T) {
	e := newTestEnricher()
	listing(e, "c", "")
	watched(e, "c", "data")
	cachedEndpoints(e, "c", "data", "svc")

	e.Release("c", "data")

	if got := e.GetEndpoints("c", "data", "svc"); got != nil {
		t.Fatalf("an entry stayed behind an unlisted cluster watch: %+v", got)
	}

	e = newTestEnricher()
	cachedEndpoints(e, "c", "web", "svc")
	listing(e, "c", "web")
	watched(e, "c", "")
	e.Release("c", "")
	if got := e.GetEndpoints("c", "web", "svc"); got != nil {
		t.Fatalf("an entry stayed behind an unlisted namespace watch: %+v", got)
	}
}

// A handler call under way when its watch was released (or
// its start failed) writes nothing and schedules no row update.
func TestReleasedWatch_WritesNothing(t *testing.T) {
	e := newTestEnricher()
	var calls atomic.Int32
	e.SetOnChange(func(string, string, string) { calls.Add(1) })
	e.SetDebounceDelay(time.Millisecond)
	watch := &endpointWatch{released: true}

	e.endpointsHandler("c", watch).OnAdd(endpointsObject("svc", "10.0.0.1"))
	e.endpointSlicesHandler("c", watch).OnAdd(endpointSliceObject("svc", "svc-a", "10.0.0.2"))

	time.Sleep(20 * time.Millisecond)
	if got := e.GetEndpoints("c", "default", "svc"); got != nil {
		t.Fatalf("a released watch wrote %+v", got)
	}
	if c := calls.Load(); c != 0 {
		t.Fatalf("a released watch scheduled %d row updates", c)
	}
}

// The resync's OnUpdate(x, x) through the handlers changes nothing and
// schedules no row update.
func TestHandlers_UpdateWithTheSameObjectIsANoOp(t *testing.T) {
	e := newTestEnricher()
	var calls atomic.Int32
	e.SetOnChange(func(string, string, string) { calls.Add(1) })
	e.SetDebounceDelay(time.Millisecond)
	watch := &endpointWatch{}
	endpoints, slice := endpointsObject("svc", "10.0.0.1"), endpointSliceObject("svc", "svc-a", "10.0.0.2")
	e.endpointsHandler("c", watch).OnAdd(endpoints)
	e.endpointSlicesHandler("c", watch).OnAdd(slice)
	time.Sleep(20 * time.Millisecond)
	calls.Store(0)

	e.endpointsHandler("c", watch).OnUpdate(endpoints, endpoints)
	e.endpointSlicesHandler("c", watch).OnUpdate(slice, slice)

	time.Sleep(20 * time.Millisecond)
	if c := calls.Load(); c != 0 {
		t.Fatalf("OnUpdate(x, x) scheduled %d row updates", c)
	}
}

// A slice relabelled to another service, or unlabelled, leaves the old
// service's row; the old row gets an update so its subscribers see it.
func TestEndpointSliceOnUpdate_RelabelLeavesTheOldService(t *testing.T) {
	e := newTestEnricher()
	var mu sync.Mutex
	changed := map[string]int{}
	e.SetOnChange(func(_, _, name string) { mu.Lock(); changed[name]++; mu.Unlock() })
	e.SetDebounceDelay(time.Millisecond)
	watch := &endpointWatch{}
	h := e.endpointSlicesHandler("c", watch)
	before := endpointSliceObject("old", "slice-1", "10.0.0.1")
	h.OnAdd(before)

	moved := endpointSliceObject("new", "slice-1", "10.0.0.1")
	h.OnUpdate(before, moved)
	time.Sleep(20 * time.Millisecond)

	if got := e.GetEndpoints("c", "default", "old"); got != nil {
		t.Fatalf("the old service kept the relabelled slice: %+v", got)
	}
	if got := e.GetEndpoints("c", "default", "new"); len(got) != 1 || got[0].IP != "10.0.0.1" {
		t.Fatalf("the new service = %+v, want the slice's address", got)
	}
	mu.Lock()
	if changed["old"] == 0 || changed["new"] == 0 {
		t.Fatalf("row updates = %v, want both services", changed)
	}
	mu.Unlock()

	unlabelled := endpointSliceObject("", "slice-1", "10.0.0.1")
	delete(unlabelled.Object["metadata"].(map[string]any), "labels")
	h.OnUpdate(moved, unlabelled)
	if got := e.GetEndpoints("c", "default", "new"); got != nil {
		t.Fatalf("an unlabelled slice stayed in its former service: %+v", got)
	}
}

func endpointsObject(svc, ip string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": svc, "namespace": "default"},
		"subsets": []any{map[string]any{
			"addresses": []any{map[string]any{"ip": ip}},
			"ports":     []any{map[string]any{"port": int64(80), "protocol": "TCP"}},
		}},
	}}
}

func endpointSliceObject(svc, name, ip string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name": name, "namespace": "default",
			"labels": map[string]any{"kubernetes.io/service-name": svc},
		},
		"endpoints": []any{map[string]any{"addresses": []any{ip}, "conditions": map[string]any{"ready": true}}},
		"ports":     []any{map[string]any{"port": int64(80), "protocol": "TCP"}},
	}}
}

func TestGetEndpoints_MergesTheServicesSlicesInNameOrder(t *testing.T) {
	e := newTestEnricher()
	e.mergeSliceCache(nil, "c", "ns", "svc", "svc-b", []EndpointAddress{{IP: "10.0.0.2"}})
	e.mergeSliceCache(nil, "c", "ns", "svc", "svc-a", []EndpointAddress{{IP: "10.0.0.1"}})
	e.mergeSliceCache(nil, "c", "ns", "other", "other-a", []EndpointAddress{{IP: "10.0.0.9"}})

	got := e.GetEndpoints("c", "ns", "svc")
	if len(got) != 2 || got[0].IP != "10.0.0.1" || got[1].IP != "10.0.0.2" {
		t.Fatalf("GetEndpoints = %+v, want svc-a then svc-b", got)
	}

	if !e.mergeSliceCache(nil, "c", "ns", "svc", "svc-a", nil) {
		t.Fatal("a deleted slice reports no change")
	}
	if got := e.GetEndpoints("c", "ns", "svc"); len(got) != 1 || got[0].IP != "10.0.0.2" {
		t.Fatalf("after deleting svc-a: %+v", got)
	}
	e.mergeSliceCache(nil, "c", "ns", "svc", "svc-b", nil)
	if _, ok := e.sliceCache[endpointKey{"c", "ns", "svc"}]; ok {
		t.Fatal("a service without slices keeps an empty entry")
	}
}

// The handlers keep the resync: it repairs what a handover between two
// watches of the same entries leaves behind.
func TestEndpointHandlers_KeepTheResync(t *testing.T) {
	e := newTestEnricher()
	for _, handler := range []informer.EventHandler{e.endpointsHandler("c", nil), e.endpointSlicesHandler("c", nil)} {
		if decliner, ok := handler.(informer.ResyncDecliner); ok && decliner.DeclinesResync() {
			t.Fatalf("%T declines the resync", handler)
		}
	}
}

// =============================================================================
// helpers
// =============================================================================

func newTestEnricher() *EndpointEnricher {
	return &EndpointEnricher{
		logger:           testLogger(),
		cache:            make(map[endpointKey][]EndpointAddress),
		sliceCache:       make(map[endpointKey][]namedSlice),
		namespaceRefs:    make(map[string]int),
		managedInformers: make(map[string]*endpointWatch),
		debounceDelay:    300 * time.Millisecond,
		debounceTimers:   make(map[endpointKey]*time.Timer),
	}
}
