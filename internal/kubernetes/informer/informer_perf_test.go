// informer_perf_test.go — the level A counters of the informer pool
// move with LISTs, cache reads and handler deliveries, and the cache object
// count is live. The counters are process-wide, so the tests compare deltas.
package informer

import (
	"context"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/observability/perf"
)

func TestPerf_ListAndCacheReadsAreCounted(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "default", "a")
	createPod(t, dyn, "default", "b")

	lists := perf.InformerLists.WithLabelValues("pods", perf.FormatJSON)
	listed := perf.InformerListObjects.WithLabelValues("pods", perf.FormatJSON)
	shared := perf.CacheReads.WithLabelValues("pods", perf.ReadPodSummaries)
	sharedObjects := perf.CacheReadObjects.WithLabelValues("pods", perf.ReadPodSummaries)
	exists := perf.CacheReads.WithLabelValues("pods", perf.ReadExists)
	existsBefore := perf.Value(exists)
	copies := perf.CacheReads.WithLabelValues("pods", perf.ReadListCopies)
	gets := perf.CacheReads.WithLabelValues("pods", perf.ReadGetObject)
	listsBefore, listedBefore := perf.Value(lists), perf.Value(listed)
	sharedBefore, sharedObjectsBefore := perf.Value(shared), perf.Value(sharedObjects)
	copiesBefore, getsBefore := perf.Value(copies), perf.Value(gets)

	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == 2 }) {
		t.Fatal("pods never reached the cache")
	}
	if got := perf.Value(lists) - listsBefore; got < 1 {
		t.Fatalf("LIST calls counted %v, want at least 1", got)
	}
	if got := perf.Value(listed) - listedBefore; got < 2 {
		t.Fatalf("LIST objects counted %v, want at least 2", got)
	}

	_ = PodSummaries(mi, "")
	_ = mi.ListCachedObjects()
	_, _ = mi.GetCachedObject("default/a")
	if !mi.Exists("default/a") || mi.Exists("default/none") {
		t.Fatal("Exists answers by key")
	}
	if got := perf.Value(shared) - sharedBefore; got != 1 {
		t.Fatalf("PodSummaries reads = %v, want 1", got)
	}
	if got := perf.Value(sharedObjects) - sharedObjectsBefore; got != 2 {
		t.Fatalf("PodSummaries objects = %v, want 2", got)
	}
	if got := perf.Value(exists) - existsBefore; got != 2 {
		t.Fatalf("Exists reads = %v, want 2", got)
	}
	if got := perf.Value(copies) - copiesBefore; got != 1 {
		t.Fatalf("ListCachedObjects reads = %v, want 1", got)
	}
	if got := perf.Value(gets) - getsBefore; got != 1 {
		t.Fatalf("GetCachedObject reads = %v, want 1", got)
	}

	// A placements pass counts as pod_placements (nothing decoded),
	// PodSummariesOnNode as pod_summaries with the records it hands out — none
	// here.
	placements := perf.CacheReads.WithLabelValues("pods", perf.ReadPodPlacements)
	placementObjects := perf.CacheReadObjects.WithLabelValues("pods", perf.ReadPodPlacements)
	placementsBefore, placementObjectsBefore := perf.Value(placements), perf.Value(placementObjects)
	sharedBefore, sharedObjectsBefore = perf.Value(shared), perf.Value(sharedObjects)
	_ = PodPlacements(mi)
	_ = PodSummariesOnNode(mi, "node-that-hosts-nothing")
	if got := perf.Value(placements) - placementsBefore; got != 1 {
		t.Fatalf("PodPlacements reads = %v, want 1", got)
	}
	if got := perf.Value(placementObjects) - placementObjectsBefore; got != 2 {
		t.Fatalf("PodPlacements objects = %v, want 2", got)
	}
	if got := perf.Value(shared) - sharedBefore; got != 1 {
		t.Fatalf("PodSummariesOnNode reads = %v, want 1", got)
	}
	if got := perf.Value(sharedObjects) - sharedObjectsBefore; got != 0 {
		t.Fatalf("PodSummariesOnNode objects = %v, want 0 (none on that node)", got)
	}

	if got := pool.CacheObjectsByResource()["pods"]; got != 2 {
		t.Fatalf("cache objects for pods = %d, want 2", got)
	}
	// The fake client has no protobuf: the compact cache holds JSON.
	if got := pool.CacheBytesByResource()[CacheBytesKey{Resource: "pods", Format: "json"}]; got <= 0 {
		t.Fatalf("cache bytes for pods = %d, want > 0", got)
	}
}

func TestPerf_HandlerDeliveriesAndWatchEventsAreCounted(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	probe := installReviveWatchRegistrationProbe(t, dyn)
	delivered := perf.CacheReads.WithLabelValues("pods", perf.ReadHandlerCall)
	added := perf.InformerWatchEvents.WithLabelValues("pods", "ADDED")
	deliveredBefore, addedBefore := perf.Value(delivered), perf.Value(added)

	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	h := newMockRegularHandler()
	mustRegister(t, mi, h)
	probe.awaitNext(t)
	createPod(t, dyn, "default", "watched")

	if !waitFor(t, 5*time.Second, func() bool { return perf.Value(delivered)-deliveredBefore >= 1 }) {
		t.Fatal("handler delivery was not counted")
	}
	if got := perf.Value(added) - addedBefore; got < 1 {
		t.Fatalf("ADDED watch events counted %v, want at least 1", got)
	}
}

// The handler count follows registration and removal; removing the
// same holder twice, or a revive, changes nothing.
func TestPerf_HandlersByResource(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	ctx := context.Background()
	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	first, err := mi.AddEventHandlerWithRegistration(newMockRegularHandler())
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	mustRegister(t, mi, newMockRegularHandler())
	if got := pool.HandlersByResource()["pods"]; got != 2 {
		t.Fatalf("handlers = %d, want 2", got)
	}

	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	if got := pool.HandlersByResource()["pods"]; got != 2 {
		t.Fatalf("handlers after revive = %d, want 2", got)
	}

	for i := 0; i < 2; i++ {
		if err := mi.RemoveEventHandler(first); err != nil {
			t.Fatalf("remove: %v", err)
		}
	}
	if got := pool.HandlersByResource()["pods"]; got != 1 {
		t.Fatalf("handlers after removing one twice = %d, want 1", got)
	}
}

// One reflector rebuild counts once, under one reason.
func TestPerf_ReviveCountsOneRebuild(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	ctx := context.Background()
	revives := perf.InformerRebuilds.WithLabelValues("pods", perf.RebuildRevive)
	refreshes := perf.InformerRebuilds.WithLabelValues("pods", perf.RebuildRefresh)

	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("initial GetOrCreate: %v", err)
	}
	suspendAndResume(t, pool, reviveTestCluster)
	revivesBefore, refreshesBefore := perf.Value(revives), perf.Value(refreshes)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	if got := perf.Value(revives) - revivesBefore; got != 1 {
		t.Fatalf("revives counted %v, want 1", got)
	}
	if got := perf.Value(refreshes) - refreshesBefore; got != 0 {
		t.Fatalf("refreshes counted %v on a revive, want 0", got)
	}
}

// A failed LIST counts as an error, not as a LIST.
func TestPerf_FailedListCounted(t *testing.T) {
	mi := &ManagedInformer{resourceType: "perf-failed-list", clusterName: "c"}
	errs := perf.InformerListErrors.WithLabelValues("perf-failed-list", perf.FormatJSON)
	lists := perf.InformerLists.WithLabelValues("perf-failed-list", perf.FormatJSON)
	countListError(mi, perf.FormatJSON, perf.Start())
	if perf.Value(errs) != 1 || perf.Value(lists) != 0 {
		t.Fatalf("errors %v lists %v, want 1 and 0", perf.Value(errs), perf.Value(lists))
	}
}
