// cache_lists_test.go — PodSummaries hands out pod records read
// from the compact cache, whose summary is computed once and shared, also
// across a namespace set and filtered by namespace, falls back to the copying
// listing for other sources, and is race-free against watch updates replacing
// the objects it read. ListCachedObjectsIn filters before decoding.
package informer

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestPodSummaries_RecordsWithASharedSummary(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "default", "fresh")
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == 1 }) {
		t.Fatal("pod never reached the cache")
	}
	a, b := PodSummaries(mi, ""), PodSummaries(mi, "")
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("PodSummaries: %d and %d records, want one each", len(a), len(b))
	}
	if a[0].Name != "fresh" || a[0].Namespace != "default" {
		t.Fatalf("record %s/%s", a[0].Namespace, a[0].Name)
	}
	first, okA := a[0].Summary()
	second, okB := b[0].Summary()
	if !okA || !okB || first != second {
		t.Fatalf("the summary must be computed once and shared: %p %p", first, second)
	}
	if got := PodSummaries(mi, "other"); len(got) != 0 {
		t.Fatalf("namespace filter: got %d records", len(got))
	}
	if got := PodSummaries(&deniedSource{}, ""); len(got) != 0 {
		t.Fatalf("a source without a store falls back to ListCachedObjects, got %v", got)
	}
	var nilInformer *ManagedInformer
	if got := PodSummaries(nilInformer, ""); got != nil {
		t.Fatalf("a nil informer lists nothing, got %v", got)
	}
}

func TestPodSummaries_NamespaceSetListsEveryMember(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a")
	createPod(t, dyn, "team-b", "b")
	createPod(t, dyn, "team-c", "c") // outside the set
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-a", "team-b")
	waitSynced(t, set)
	if !waitFor(t, 5*time.Second, func() bool { return len(PodSummaries(set, "")) == 2 }) {
		t.Fatalf("set lists %d pods, want 2", len(PodSummaries(set, "")))
	}
	names := map[string]bool{}
	for _, record := range PodSummaries(set, "") {
		names[record.Name] = true
	}
	if !names["a"] || !names["b"] {
		t.Fatalf("set lists %v, want a and b", names)
	}
	if got := PodSummaries(set, "team-b"); len(got) != 1 || got[0].Name != "b" {
		t.Fatalf("namespace team-b: %v", got)
	}
	if got := PodSummaries(set, "team-c"); len(got) != 0 {
		t.Fatalf("namespace outside the set: %v", got)
	}
	if got := ListCachedObjectsIn(set, "team-a"); len(got) != 1 || got[0].(*unstructured.Unstructured).GetName() != "a" {
		t.Fatalf("ListCachedObjectsIn team-a: %v", got)
	}
}

// Readers read the cache the way the aggregators do while every pod is updated
// through the watch. Run under -race: the store replaces pointers, a summary
// is set once and only read, and every reader adds it into its own lists, so
// readers and updates never share mutable memory.
func TestPodSummaries_ReadersRaceFreeAgainstUpdates(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	const pods = 20
	for i := 0; i < pods; i++ {
		if i%2 == 0 { // half on node-1: the per-node records race nothing
			createPodOnNode(t, dyn, "default", fmt.Sprintf("p%d", i), "node-1")
			continue
		}
		createPod(t, dyn, "default", fmt.Sprintf("p%d", i))
	}
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	h := newMockRegularHandler()
	reg, err := mi.AddEventHandlerWithRegistration(h)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() { _ = mi.RemoveEventHandler(reg) })
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == pods }) {
		t.Fatal("cache never filled")
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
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
				requests, limits := corev1.ResourceList{}, corev1.ResourceList{}
				records := append(PodSummaries(mi, ""), PodSummariesOnNode(mi, "node-1")...)
				for i := range records {
					if summary, ok := records[i].Summary(); ok {
						summary.AddRequestsInto(requests)
						summary.AddLimitsInto(limits)
						_ = summary.WorkloadOwner()
					}
				}
				_ = requests.Cpu().String() // a String that caches writes only the reader's own copy
				_ = mi.ListCachedObjects()
				_ = PodPlacements(mi) // placement reads race nothing
			}
		}()
	}
	roundSeen := func(round int) bool {
		for _, obj := range mi.ListCachedObjects() {
			if obj.(*unstructured.Unstructured).GetLabels()["round"] != fmt.Sprint(round) {
				return false
			}
		}
		return true
	}
	ctx := context.Background()
	caughtUp := true
	for round := 0; round < 30 && caughtUp; round++ {
		for i := 0; i < pods; i++ {
			pod, err := dyn.Resource(podsGVR).Namespace("default").Get(ctx, fmt.Sprintf("p%d", i), metav1.GetOptions{})
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			pod.SetLabels(map[string]string{"round": fmt.Sprint(round)})
			pod.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "m", Operation: metav1.ManagedFieldsOperationUpdate}})
			if _, err := dyn.Resource(podsGVR).Namespace("default").Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
				t.Fatalf("update: %v", err)
			}
		}
		// One round (pods events) at a time: the fake watcher buffers 100 events and
		// panics when full, which a reflector slowed by the readers could let happen
		// with all 30 rounds in flight. The readers still race every update.
		caughtUp = waitFor(t, 5*time.Second, func() bool { return roundSeen(round) })
	}
	close(stop)
	wg.Wait()
	if !caughtUp {
		t.Fatal("the cache never caught up with a round")
	}
	for _, obj := range mi.ListCachedObjects() {
		if fields := obj.(*unstructured.Unstructured).GetManagedFields(); len(fields) != 0 {
			t.Fatalf("a watch-delivered update kept managedFields: %v", fields)
		}
	}
}
