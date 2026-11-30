// Package informer - managed_informer_test.go
//
// Unit tests for ManagedInformer safety guarantees:
//   - ListCachedObjects returns deep copies
//
// Reuses fakeSharedIndexInformer and NewTestManagedInformer from
// test_helpers.go (same package). Does NOT duplicate those stubs.
//
// Run with: go test ./internal/kubernetes/informer/... -race
package informer

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// TestListCachedObjects_ConcurrentReadersAndWriters verifies that
// ListCachedObjects returns deep copies. Readers mutate returned objects;
// writers mutate the underlying store. Without DeepCopy this races
// (concurrent map read/write fatal). With DeepCopy it is race-free.
//
// Repro for the crash "fatal error: concurrent map read and map write"
// in the bulk sync path.
func TestListCachedObjects_ConcurrentReadersAndWriters(t *testing.T) {
	// Build initial seed via existing factory.
	seed := seedPods(50)
	seedAsInterface := make([]interface{}, len(seed))
	for i, p := range seed {
		seedAsInterface[i] = p
	}
	mi := NewTestManagedInformer(seedAsInterface)

	const readers = 4
	const writers = 2
	const duration = 500 * time.Millisecond

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var readOps, writeOps int64

	// Readers: call ListCachedObjects + mutate each returned object.
	// Mutating is the exact pattern that crashed in production
	// (manager_streaming.go:351 — _scout_metrics injection).
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				objs := mi.ListCachedObjects()
				for _, obj := range objs {
					u, ok := obj.(*unstructured.Unstructured)
					if !ok {
						continue
					}
					// Simulate downstream _scout_metrics write.
					u.Object[fmt.Sprintf("_test_reader_%d", id)] = "marker"
					// Simulate concurrent read (filter path).
					_ = u.GetLabels()
				}
				atomic.AddInt64(&readOps, 1)
			}
		}(i)
	}

	// Writers: update objects in the underlying store.
	// Access the fake informer's store via GetStore() directly — the
	// public ManagedInformer API does not expose a mutation path.
	store := mi.informer.GetStore()
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				pod := buildUnstructuredPod(fmt.Sprintf("pod-%d-%d", id, atomic.LoadInt64(&writeOps)%50))
				_ = store.Update(pod)
				atomic.AddInt64(&writeOps, 1)
			}
		}(i)
	}

	time.Sleep(duration)
	close(stop)
	wg.Wait()

	require.Greater(t, atomic.LoadInt64(&readOps), int64(0), "readers must execute")
	require.Greater(t, atomic.LoadInt64(&writeOps), int64(0), "writers must execute")

	// Store objects must not carry reader markers (deep copy isolated reader mutations).
	// The store holds compact objects and the writers' Unstructured:
	// read both through the copy every reader gets.
	for _, obj := range store.List() {
		u, ok := deepCopyObject(obj).(*unstructured.Unstructured)
		require.True(t, ok)
		for k := range u.Object {
			require.NotContains(t, k, "_test_reader_",
				"deep copy must prevent reader mutations from leaking into cache")
		}
	}
}

// TestListCachedObjects_IsolatesScoutMetricsMutation reproduces the exact
// production crash scenario.
//
// Crash chain (pre-fix):
//  1. Subscription A pods bulk sync → ListCachedObjects() → shared ptr P
//  2. A writes obj["_scout_metrics"] = {...} into P.Object (live cache map)
//  3. Subscription B concurrently calls GetLabels() → NestedFieldNoCopy(P.Object, ...)
//  4. Go runtime: fatal error: concurrent map read and map write
//
// Post-fix: ListCachedObjects returns deep copies; A's write lands in its
// private copy. B reads a separate private copy. No shared map, no race.
func TestListCachedObjects_IsolatesScoutMetricsMutation(t *testing.T) {
	pod := buildUnstructuredPod("shared-target")
	mi := NewTestManagedInformer([]interface{}{pod})
	store := mi.informer.GetStore()

	const duration = 300 * time.Millisecond
	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Goroutine A: the mutator path (manager_streaming.go:351 pattern).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, obj := range mi.ListCachedObjects() {
				u, ok := obj.(*unstructured.Unstructured)
				if !ok {
					continue
				}
				// objectToMap() equivalent — each caller gets a private copy.
				u.Object["_scout_metrics"] = map[string]any{
					"cpu":    "100m",
					"memory": "128Mi",
				}
			}
		}
	}()

	// Goroutine B: the reader path (filters.MatchesEvent → GetLabels).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, obj := range mi.ListCachedObjects() {
				u, ok := obj.(*unstructured.Unstructured)
				if !ok {
					continue
				}
				_ = u.GetLabels()
				_ = u.GetAnnotations()
			}
		}
	}()

	time.Sleep(duration)
	close(stop)
	wg.Wait()

	// Cache integrity: the seed pod must not carry _scout_metrics
	// (proves mutations happened on private copies, not shared cache).
	stored, exists, err := store.Get(pod)
	require.NoError(t, err)
	require.True(t, exists)
	u := deepCopyObject(stored).(*unstructured.Unstructured) // compact in the store
	_, leaked := u.Object["_scout_metrics"]
	require.False(t, leaked, "cache object must not be polluted by subscription mutations")
}

// TestGetCachedFieldByKey_HappyPath verifies that a nested scalar field is
// extracted correctly.
func TestGetCachedFieldByKey_HappyPath(t *testing.T) {
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]interface{}{"name": "p1", "namespace": "ns1"},
		"spec":       map[string]interface{}{"nodeName": "node-a"},
	}}
	mi := NewTestManagedInformer([]interface{}{pod})

	val, found, err := mi.GetCachedFieldByKey("ns1/p1", "spec", "nodeName")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "node-a", val)
}

// TestGetCachedFieldByKey_NotFound verifies behavior for missing keys and
// missing nested paths (both return (nil, false, nil)).
func TestGetCachedFieldByKey_NotFound(t *testing.T) {
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]interface{}{"name": "p1", "namespace": "ns1"},
		"spec":       map[string]interface{}{},
	}}
	mi := NewTestManagedInformer([]interface{}{pod})

	// Key not in store
	val, found, err := mi.GetCachedFieldByKey("ns1/missing", "spec", "nodeName")
	require.NoError(t, err)
	require.False(t, found)
	require.Nil(t, val)

	// Key present, nested path missing (spec is an empty map)
	val, found, err = mi.GetCachedFieldByKey("ns1/p1", "spec", "nodeName")
	require.NoError(t, err)
	require.False(t, found)
	require.Nil(t, val)
}

// TestGetCachedFieldByKey_ExtractedLeafIsIndependent verifies that a
// map-typed leaf is deep-copied — mutating the extracted map MUST NOT
// affect the cached object (this is the safety contract).
func TestGetCachedFieldByKey_ExtractedLeafIsIndependent(t *testing.T) {
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]interface{}{
			"name":      "p1",
			"namespace": "ns1",
			"labels":    map[string]interface{}{"app": "scout"},
		},
	}}
	mi := NewTestManagedInformer([]interface{}{pod})

	val, found, err := mi.GetCachedFieldByKey("ns1/p1", "metadata", "labels")
	require.NoError(t, err)
	require.True(t, found)

	labels, ok := val.(map[string]interface{})
	require.True(t, ok)
	// Mutate the extracted copy.
	labels["injected"] = "mutation"

	// Re-read: the cache MUST NOT reflect the mutation.
	val2, _, _ := mi.GetCachedFieldByKey("ns1/p1", "metadata", "labels")
	labels2, _ := val2.(map[string]interface{})
	_, injected := labels2["injected"]
	require.False(t, injected, "extracted map leaf must be a deep copy")
}

// TestGetCachedFieldByKey_NilInformer verifies nil-safety (the method may be
// called during informer lifecycle transitions in production).
func TestGetCachedFieldByKey_NilInformer(t *testing.T) {
	mi := &ManagedInformer{}
	val, found, err := mi.GetCachedFieldByKey("x", "a", "b")
	require.NoError(t, err)
	require.False(t, found)
	require.Nil(t, val)
}

// TestGetCachedFieldByKey_NonUnstructuredObject verifies that typed objects
// (e.g., *corev1.Pod) do NOT trip the method — it returns (nil, false, nil)
// because NestedFieldCopy is unstructured-only.
func TestGetCachedFieldByKey_NonUnstructuredObject(t *testing.T) {
	typedPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "ns1"},
	}
	mi := NewTestManagedInformer([]interface{}{typedPod})

	val, found, err := mi.GetCachedFieldByKey("ns1/p1", "spec", "nodeName")
	require.NoError(t, err)
	require.False(t, found)
	require.Nil(t, val)
}

// TestListCachedKeys_HappyPath verifies that keys are returned in the
// expected MetaNamespaceKeyFunc format.
func TestListCachedKeys_HappyPath(t *testing.T) {
	pods := []interface{}{
		&unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]interface{}{"name": "p1", "namespace": "ns1"},
		}},
		&unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]interface{}{"name": "p2", "namespace": "ns2"},
		}},
	}
	mi := NewTestManagedInformer(pods)

	keys := mi.ListCachedKeys()
	require.Len(t, keys, 2)
	require.Contains(t, keys, "ns1/p1")
	require.Contains(t, keys, "ns2/p2")
}

// TestListCachedKeys_ClusterScoped verifies that cluster-scoped resources
// (empty namespace) produce bare-name keys — important for the
// the getAllNodeNames migration.
func TestListCachedKeys_ClusterScoped(t *testing.T) {
	nodes := []interface{}{
		&unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Node",
			"metadata": map[string]interface{}{"name": "node-a"},
		}},
		&unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Node",
			"metadata": map[string]interface{}{"name": "node-b"},
		}},
	}
	mi := NewTestManagedInformer(nodes)

	keys := mi.ListCachedKeys()
	require.Len(t, keys, 2)
	require.Contains(t, keys, "node-a")
	require.Contains(t, keys, "node-b")
}

// TestListCachedKeys_NilInformer verifies nil-safety.
func TestListCachedKeys_NilInformer(t *testing.T) {
	mi := &ManagedInformer{}
	require.Nil(t, mi.ListCachedKeys())
}

// TestGetCachedFieldByKey_ConcurrentReadsAndStoreWrites verifies race
// freedom: multiple goroutines call GetCachedFieldByKey while a writer
// goroutine Update's objects in the underlying store. MUST pass
// under `go test -race`.
//
// Uses mi.informer.GetStore() (public interface) — matches the pattern
// established by TestListCachedObjects_ConcurrentReadersAndWriters.
func TestGetCachedFieldByKey_ConcurrentReadsAndStoreWrites(t *testing.T) {
	seed := make([]interface{}, 0, 50)
	for i := 0; i < 50; i++ {
		seed = append(seed, &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]interface{}{
				"name":      fmt.Sprintf("p-%d", i),
				"namespace": "ns",
			},
			"spec": map[string]interface{}{"nodeName": fmt.Sprintf("node-%d", i%5)},
		}})
	}
	mi := NewTestManagedInformer(seed)
	store := mi.informer.GetStore() // public interface, same pattern as existing test

	const duration = 300 * time.Millisecond
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var reads, writes int64

	// 4 readers: hammer GetCachedFieldByKey for random keys.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for i := 0; i < 50; i++ {
					key := fmt.Sprintf("ns/p-%d", i)
					_, _, _ = mi.GetCachedFieldByKey(key, "spec", "nodeName")
				}
				atomic.AddInt64(&reads, 1)
			}
		}()
	}

	// 2 writers: Update store entries to simulate relist churn.
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for i := 0; i < 50; i++ {
					_ = store.Update(&unstructured.Unstructured{Object: map[string]interface{}{
						"apiVersion": "v1", "kind": "Pod",
						"metadata": map[string]interface{}{
							"name":      fmt.Sprintf("p-%d", i),
							"namespace": "ns",
						},
						"spec": map[string]interface{}{"nodeName": fmt.Sprintf("node-%d-w%d", i%5, id)},
					}})
				}
				atomic.AddInt64(&writes, 1)
			}
		}(w)
	}

	time.Sleep(duration)
	close(stop)
	wg.Wait()

	require.Greater(t, atomic.LoadInt64(&reads), int64(0))
	require.Greater(t, atomic.LoadInt64(&writes), int64(0))
}

// --- helpers (local to test; NOT duplicated from test_helpers.go) ---

func seedPods(n int) []*unstructured.Unstructured {
	out := make([]*unstructured.Unstructured, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, buildUnstructuredPod(fmt.Sprintf("pod-seed-%d", i)))
	}
	return out
}

func buildUnstructuredPod(name string) *unstructured.Unstructured {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
			Labels:    map[string]string{"app": "test", "name": name},
		},
	}
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	if err != nil {
		panic(err) // test-only helper
	}
	return &unstructured.Unstructured{Object: raw}
}

// ============================================================================
// WithRegistration CATCH-UP SYMMETRY TESTS
// ============================================================================

// TestAddEventHandlerWithRegistration_CatchUpOnError verifies that
// registering an ErrorAware handler via AddEventHandlerWithRegistration while the
// informer is in error state fires a catch-up OnError immediately.
func TestAddEventHandlerWithRegistration_CatchUpOnError(t *testing.T) {
	mi := newBroadcastTestInformer(t) // real informer (inner present) from the revive harness
	mi.handleError(fmt.Errorf("cluster unreachable"))

	h := newMockErrorAwareHandler()
	if _, err := mi.AddEventHandlerWithRegistration(h); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	if got := h.getErrorCount(); got != 1 {
		t.Fatalf("catch-up OnError count = %d, want 1", got)
	}
}

// TestAddEventHandlerWithRegistration_CatchUpNoOpForNonErrorAware verifies that
// a plain (non-ErrorAware) handler registered via WithRegistration into an
// inError informer receives NO catch-up (type-assert fails) — confirms the shared-method
// change does not affect metrics/endpoint/namespace co-feeders.
func TestAddEventHandlerWithRegistration_CatchUpNoOpForNonErrorAware(t *testing.T) {
	mi := newBroadcastTestInformer(t)
	mi.handleError(fmt.Errorf("cluster unreachable"))

	h := newMockRegularHandler() // does NOT implement ErrorAwareEventHandler
	if _, err := mi.AddEventHandlerWithRegistration(h); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	// No OnError method exists; the catch-up must be a no-op (no panic, no spurious OnAdd).
	if got := h.getAddCount(); got != 0 {
		t.Fatalf("non-ErrorAware handler add count after catch-up = %d, want 0 (no-op)", got)
	}
}
