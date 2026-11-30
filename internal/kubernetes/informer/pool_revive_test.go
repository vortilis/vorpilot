// pool_revive_test.go — unit suite for revive-in-place. Eight cases:
// (1) identity-preserving revive, (2) co-holder recovery (both tracked + WithRegistration
// handlers fire post-revive), (3) no-regression on a live informer, (4) concurrent
// single-rebuild under -race, (5) errorState cleared with no OnError catch-up replay,
// (6) stable-key WithRegistration set bounded + pruned across REVIVE-WHILE-LIVE,
// (7) monitorErrors stopCh reader race-clean across revive, and (8) reader-
// completeness enumeration of every mi.stopCh/mi.informer access (treats a
// handlersMutex/errorStateMu-only read as UNsynchronized).
//
// Reuses suspendTestPool / stopChClosed from pool_suspend_test.go and the package mock
// handlers (mockRegularHandler / mockErrorAwareHandler). GetOrCreate builds a real
// SharedIndexInformer against a fake dynamic client (pods resolve via ParseGVR Tier-2
// static fallback), so the revive path runs end-to-end at the unit layer.
package informer

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

const reviveTestCluster = "test-cluster"

var podsGVR = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

// newReviveTestPool builds a suspendTestPool wired with a fake dynamic client for
// reviveTestCluster so GetOrCreate(ctx, cluster, "pods", ...) constructs a real informer.
func newReviveTestPool(t testing.TB) (*InformerPool, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1 to scheme: %v", err)
	}
	dyn := dynamicfake.NewSimpleDynamicClient(scheme)
	pool := suspendTestPool(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, dyn)
	// Stop all reflectors at test end so revive/create Run goroutines exit promptly —
	// otherwise they accumulate across the suite and starve the -race scheduler, making
	// event-driven assertions flaky under contention.
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	return pool, dyn
}

// reviveWatchRegistrationProbe exposes the point after the fake object tracker has
// installed a watch. Fake clients do not replay objects created between LIST completion
// (when HasSynced becomes true) and watch registration, unlike a real API server's
// resource-version-aware watch.
type reviveWatchRegistrationProbe struct {
	registered chan struct{}
}

func installReviveWatchRegistrationProbe(
	t *testing.T,
	dyn *dynamicfake.FakeDynamicClient,
) *reviveWatchRegistrationProbe {
	t.Helper()
	probe := &reviveWatchRegistrationProbe{registered: make(chan struct{}, 16)}
	dyn.PrependWatchReactor("pods", func(action clienttesting.Action) (bool, watch.Interface, error) {
		w, err := dyn.Tracker().Watch(action.GetResource(), action.GetNamespace())
		if err != nil {
			return false, nil, err
		}
		probe.registered <- struct{}{}
		return true, w, nil
	})
	return probe
}

func (p *reviveWatchRegistrationProbe) awaitNext(t *testing.T) {
	t.Helper()
	select {
	case <-p.registered:
	case <-time.After(5 * time.Second):
		t.Fatal("fake client pod watch was not registered")
	}
}

// createPod inserts a pod into the fake dynamic client so the reflector dispatches OnAdd.
func createPod(t *testing.T, dyn *dynamicfake.FakeDynamicClient, namespace, name string) {
	t.Helper()
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]interface{}{"name": name, "namespace": namespace},
	}}
	if _, err := dyn.Resource(podsGVR).Namespace(namespace).Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create pod %s/%s: %v", namespace, name, err)
	}
}

// waitFor polls cond until true or timeout.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.After(timeout)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if cond() {
			return true
		}
		select {
		case <-deadline:
			return cond()
		case <-tick.C:
		}
	}
}

// suspendAndResume closes the informer's stopCh via SuspendCluster and clears the flag,
// modelling the soft-hold → ProbeCluster-success transition the issue describes.
func suspendAndResume(t *testing.T, pool *InformerPool, cluster string) {
	t.Helper()
	if err := pool.SuspendCluster(cluster); err != nil {
		t.Fatalf("SuspendCluster: %v", err)
	}
	pool.ResumeCluster(cluster)
}

// Case 1 — dead-entry GetOrCreate revives the SAME *ManagedInformer in place.
func TestRevive_SamePointerInPlace(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	ctx := context.Background()

	mi1, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("initial GetOrCreate: %v", err)
	}
	priorRef := mi1.GetRefCount()

	suspendAndResume(t, pool, reviveTestCluster)
	if !stopChClosed(mi1) {
		t.Fatalf("suspend must close stopCh")
	}

	mi2, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}

	if mi1 != mi2 {
		t.Fatalf("revive MUST preserve identity: got a different *ManagedInformer")
	}
	if stopChClosed(mi2) {
		t.Fatalf("revive MUST open a fresh stopCh (still closed)")
	}
	if mi2.IsInError() {
		t.Fatalf("revive MUST clear errorState (IsInError==true)")
	}
	if got := mi2.GetRefCount(); got != priorRef+1 {
		t.Fatalf("revive refCount = %d, want %d (prior+1)", got, priorRef+1)
	}
	key := pool.generateKey(reviveTestCluster, "pods", "", "")
	stored, ok := pool.informers.Load(key)
	if !ok || stored.(*ManagedInformer) != mi1 {
		t.Fatalf("map entry MUST be the same object after revive (no swap)")
	}
}

// Case 2 — co-holder recovery: every registered handler fires post-revive.
func TestRevive_CoHolderRecovery(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	watchProbe := installReviveWatchRegistrationProbe(t, dyn)
	ctx := context.Background()

	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	tracked := newMockRegularHandler()
	withReg := newMockRegularHandler()
	mustRegister(t, mi, tracked)
	mustRegister(t, mi, withReg)
	watchProbe.awaitNext(t)

	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}

	// Wait for cache sync and the fake tracker's revived watch before producing the event.
	if !waitFor(t, 5*time.Second, func() bool { return mi.HasSynced() }) {
		t.Fatalf("revived informer never synced")
	}
	watchProbe.awaitNext(t)
	createPod(t, dyn, "default", "revived-pod")

	ok := waitFor(t, 5*time.Second, func() bool {
		tracked.mu.Lock()
		withReg.mu.Lock()
		defer tracked.mu.Unlock()
		defer withReg.mu.Unlock()
		return len(tracked.addedEvents) > 0 && len(withReg.addedEvents) > 0
	})
	if !ok {
		tracked.mu.Lock()
		withReg.mu.Lock()
		t.Fatalf("both handlers must fire after revive: tracked=%d withReg=%d",
			len(tracked.addedEvents), len(withReg.addedEvents))
	}
}

// Case 3 — no-regression: a LIVE (open stopCh) informer is reused without rebuild.
func TestRevive_LiveInformerReusedNoRebuild(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	watchProbe := installReviveWatchRegistrationProbe(t, dyn)
	ctx := context.Background()

	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	h := newMockRegularHandler()
	mustRegister(t, mi, h)
	watchProbe.awaitNext(t)

	mi.mutex.RLock()
	innerBefore := mi.informer
	mi.mutex.RUnlock()

	// Live reuse: no suspend → stopCh open → must NOT rebuild.
	mi2, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("reuse GetOrCreate: %v", err)
	}
	if mi2 != mi {
		t.Fatalf("reuse must return same object")
	}
	mi.mutex.RLock()
	innerAfter := mi.informer
	mi.mutex.RUnlock()
	if innerBefore != innerAfter {
		t.Fatalf("live reuse MUST NOT rebuild the inner informer (pointer changed)")
	}

	// The watch probe above establishes the fake tracker watch; wait for cache sync too.
	if !waitFor(t, 5*time.Second, func() bool { return mi.HasSynced() }) {
		t.Fatalf("informer never synced")
	}
	createPod(t, dyn, "default", "live-pod")
	if !waitFor(t, 5*time.Second, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.addedEvents) >= 1
	}) {
		t.Fatalf("handler must fire after live reuse, got 0")
	}
	// Settle, then assert EXACTLY one delivery (live reuse must NOT double-register).
	time.Sleep(200 * time.Millisecond)
	h.mu.Lock()
	got := len(h.addedEvents)
	h.mu.Unlock()
	if got != 1 {
		t.Fatalf("handler must fire exactly once (no double-registration), got %d", got)
	}
}

// Case 4 — concurrent GetOrCreate on a dead key → exactly one revive. RUN UNDER -race.
func TestRevive_ConcurrentSingleRebuild(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	ctx := context.Background()

	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	// Pre-seed K-1 extra holders (the initial GetOrCreate is 1), total K.
	const extra = 3
	for i := 0; i < extra; i++ {
		if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
			t.Fatalf("seed GetOrCreate: %v", err)
		}
	}
	k := mi.GetRefCount()

	suspendAndResume(t, pool, reviveTestCluster)

	const n = 8
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
				t.Errorf("concurrent GetOrCreate: %v", err)
			}
		}()
	}
	wg.Wait()

	if stopChClosed(mi) {
		t.Fatalf("after concurrent revive stopCh must be OPEN (exactly one rebuild)")
	}
	if got := mi.GetRefCount(); got != k+n {
		t.Fatalf("refCount = %d, want %d (K=%d + N=%d)", got, k+int32(n), k, n)
	}
}

// Case 5 — revive clears errorState; catch-up does not replay OnError.
func TestRevive_ClearsErrorStateNoCatchupReplay(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	ctx := context.Background()

	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	// Force error state on the (about-to-be-dead) informer.
	mi.errorStateMu.Lock()
	if mi.errorState == nil {
		mi.errorState = &errorState{}
	}
	mi.errorState.isInError = true
	mi.errorState.lastError = context.DeadlineExceeded
	mi.errorStateMu.Unlock()

	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}

	if mi.IsInError() {
		t.Fatalf("revive MUST clear errorState")
	}

	// A handler registered AFTER revive must NOT receive an OnError catch-up replay.
	errAware := newMockErrorAwareHandler()
	mustRegister(t, mi, errAware)
	time.Sleep(100 * time.Millisecond)
	errAware.mu.Lock()
	gotErrors := len(errAware.errors)
	errAware.mu.Unlock()
	if gotErrors != 0 {
		t.Fatalf("no OnError catch-up replay expected after revive, got %d", gotErrors)
	}
}

// Case 6 — WithRegistration stable-key set is BOUNDED + PRUNES across REVIVE-WHILE-LIVE.
func TestRevive_WithRegistrationSetBoundedAcrossRevive(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	watchProbe := installReviveWatchRegistrationProbe(t, dyn)
	ctx := context.Background()

	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	watchProbe.awaitNext(t)

	setLen := func() int {
		mi.handlersMutex.RLock()
		defer mi.handlersMutex.RUnlock()
		return len(mi.withRegistrationHandlers)
	}

	// (a) register a WithRegistration handler → originalHolderReg.
	h := newMockRegularHandler()
	originalHolderReg, err := mi.AddEventHandlerWithRegistration(h)
	if err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	if setLen() != 1 {
		t.Fatalf("set len after register = %d, want 1", setLen())
	}

	// (b) REVIVE (suspend → resume → GetOrCreate): the holder's inner registration swaps, the holder stays.
	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	watchProbe.awaitNext(t)
	if setLen() != 1 {
		t.Fatalf("set len after revive = %d, want 1 (no duplicate tracking)", setLen())
	}

	// (c) RemoveEventHandler(ORIGINAL holder) — the value the aggregator stored — must prune to 0.
	if err := mi.RemoveEventHandler(originalHolderReg); err != nil {
		t.Fatalf("RemoveEventHandler(originalHolderReg): %v", err)
	}
	if setLen() != 0 {
		t.Fatalf("set len after remove(originalHolderReg) = %d, want 0 (the v2 reg-keyed set would MISS here)", setLen())
	}

	// (d) N balanced register/REVIVE/remove cycles end at 0 (never monotonic-growing).
	for i := 0; i < 3; i++ {
		reg, err := mi.AddEventHandlerWithRegistration(newMockRegularHandler())
		if err != nil {
			t.Fatalf("cycle %d register: %v", i, err)
		}
		suspendAndResume(t, pool, reviveTestCluster)
		if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
			t.Fatalf("cycle %d revive: %v", i, err)
		}
		watchProbe.awaitNext(t)
		if err := mi.RemoveEventHandler(reg); err != nil {
			t.Fatalf("cycle %d remove: %v", i, err)
		}
		if setLen() != 0 {
			t.Fatalf("cycle %d set len = %d, want 0", i, setLen())
		}
	}

	// (e) leave M live registrations, REVIVE: exactly M re-attach (each fires once; pruned 0).
	live := newMockRegularHandler()
	pruned := newMockRegularHandler()
	if _, err := mi.AddEventHandlerWithRegistration(live); err != nil {
		t.Fatalf("register live: %v", err)
	}
	prunedReg, err := mi.AddEventHandlerWithRegistration(pruned)
	if err != nil {
		t.Fatalf("register pruned: %v", err)
	}
	if err := mi.RemoveEventHandler(prunedReg); err != nil {
		t.Fatalf("remove pruned: %v", err)
	}
	if setLen() != 1 {
		t.Fatalf("set len before revive(e) = %d, want 1", setLen())
	}
	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive(e) GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return mi.HasSynced() }) {
		t.Fatalf("revive(e) informer never synced")
	}
	watchProbe.awaitNext(t)
	createPod(t, dyn, "default", "case6-pod")
	if !waitFor(t, 5*time.Second, func() bool {
		live.mu.Lock()
		defer live.mu.Unlock()
		return len(live.addedEvents) >= 1
	}) {
		t.Fatalf("live handler must fire after revive")
	}
	// allow any stray dispatch to land, then assert the pruned handler never fired.
	time.Sleep(150 * time.Millisecond)
	live.mu.Lock()
	liveCount := len(live.addedEvents)
	live.mu.Unlock()
	pruned.mu.Lock()
	prunedCount := len(pruned.addedEvents)
	pruned.mu.Unlock()
	if liveCount != 1 {
		t.Fatalf("live handler fired %d times, want exactly 1 (no duplicate OnAdd across revive)", liveCount)
	}
	if prunedCount != 0 {
		t.Fatalf("pruned handler fired %d times, want 0 (orphan/leak)", prunedCount)
	}
}

// Case 7 — monitorErrors reader is race-clean across revive. RUN UNDER -race.
func TestRevive_MonitorErrorsReaderRaceClean(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	ctx := context.Background()

	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}

	// Simulate a monitorErrors-style select reading its captured stopCh local concurrently
	// with the revive rebinding mi.stopCh under mi.mutex. The -race detector is the gate:
	// monitorErrors captures stopCh under mi.mutex.RLock before its loop, so the
	// rebind cannot race the read.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		mi.mutex.RLock()
		stopCh := mi.stopCh // capture once, exactly as monitorErrors does
		mi.mutex.RUnlock()
		select {
		case <-stopCh:
		case <-time.After(2 * time.Second):
		}
	}()

	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	wg.Wait()

	if stopChClosed(mi) {
		t.Fatalf("after revive stopCh must be open")
	}
}

// Case 8 — completeness gate: every reader of mi.stopCh/mi.informer is synchronized.
// Enumerates all field reads in the informer package's non-test sources and asserts each is
// in a function that accesses the field under mi.mutex (or is a documented exception). A
// handlersMutex/errorStateMu-only read counts as a GAP.
func TestRevive_ReaderCompletenessSweep(t *testing.T) {
	// Functions that read the rebindable fields under mi.mutex (or a local captured under it).
	miMutexSynchronized := map[string]bool{
		"GetStatus": true, "ListCachedObjects": true, "GetIndexer": true,
		"GetCachedFieldByKey": true, "GetCachedObject": true, "ListCachedKeys": true, "HasSynced": true,
		"GetTTLRemaining": true, "GetCreatedAt": true, "GetKey": true,
		"updateCacheSize": true, "RemoveEventHandler": true,
		"AddEventHandlerWithRegistration": true,
		"monitorErrors":                   true,
		// GetInformerInfo reads under mi.mutex.RLock (pool_informer.go).
		"GetInformerInfo": true,
		// EntryState captures stopCh under mi.mutex.RLock.
		"EntryState": true,
		// listCachedObjectsShared reads under mi.mutex.RLock (shared_list.go).
		"listCachedObjectsShared": true,
		// swapManagedInformerClient and runningEntry read under mi.mutex (pool_credential_swap.go).
		"swapManagedInformerClient": true,
		"runningEntry":              true,
		// CacheObjectsByResource reads under mi.mutex.RLock (informer_perf.go).
		"CacheObjectsByResource": true,
		// storeList and storeGet read under mi.mutex.RLock and release it before
		// decoding (managed_informer.go).
		"storeList": true, "storeGet": true,
	}
	// Documented exceptions (allow-listed with reasoning, NOT a gap).
	documentedExceptions := map[string]bool{
		// reviveLocked: the WRITE + post-rebind reads, under mi.mutex / reviveMu serialization.
		"reviveLocked": true,
		// reregisterHandlersUnderLock runs inside reviveLocked with handlersMutex held.
		"reregisterHandlersUnderLock": true,
		// buildSharedInformer: constructs a fresh informer; mi.informer not yet published.
		"buildSharedInformer": true,
		// createNewInformer: pre-publish construction (informer is a local, mi unpublished).
		"createNewInformer": true,
		// getOrCreate (behind GetOrCreate and AcquireProjection): the liveness-gate
		// select reads stopCh under reviveMu by design.
		"getOrCreate": true,
		// SuspendCluster / executeTTL / InvalidateCluster / Stop: close stopCh and read
		// mi.informer UNDER mi.mutex.Lock (writers/shutdown, not racy readers).
		"SuspendCluster": true,
		// refreshManagedInformer closes stopCh under mi.mutex and serializes
		// the subsequent in-place rebind with mi.reviveMu.
		"refreshManagedInformer": true,
		"executeTTL":             true,
		"InvalidateCluster":      true,
		"Stop":                   true,
		// stopManagedInformer is the extracted per-entry shutdown path; it holds
		// mi.mutex.Lock across both rebindable field reads, like Stop did before.
		"stopManagedInformer": true,
		// WaitForCacheSync/IsInError do not read the rebindable fields directly.
	}

	out, err := exec.Command("grep", "-rn", "-E", `mi\.(stopCh|informer)|managedInformer\.(stopCh|informer)`,
		".").Output()
	if err != nil {
		// grep exit 1 = no matches → that itself is suspicious; fail loud.
		t.Fatalf("reader-sweep grep failed: %v", err)
	}

	funcStartRe := regexp.MustCompile(`^func (\([^)]*\) )?(\w+)\(`)
	// Build a per-file line→enclosing-func index by scanning sources.
	type loc struct{ file, fn string }
	var unsynchronized []loc

	// Walk each matched line; determine enclosing function by re-reading the file.
	fileFuncs := map[string][]struct {
		line int
		name string
	}{}
	loadFuncs := func(file string) {
		if _, ok := fileFuncs[file]; ok {
			return
		}
		src, rerr := exec.Command("grep", "-nE", `^func `, file).Output()
		if rerr != nil {
			return
		}
		for _, ln := range strings.Split(strings.TrimRight(string(src), "\n"), "\n") {
			if ln == "" {
				continue
			}
			colon := strings.IndexByte(ln, ':')
			if colon < 0 {
				continue
			}
			var lineNo int
			for i := 0; i < colon; i++ {
				lineNo = lineNo*10 + int(ln[i]-'0')
			}
			m := funcStartRe.FindStringSubmatch(ln[colon+1:])
			if m == nil {
				continue
			}
			fileFuncs[file] = append(fileFuncs[file], struct {
				line int
				name string
			}{lineNo, m[2]})
		}
	}
	enclosing := func(file string, line int) string {
		loadFuncs(file)
		name := ""
		for _, f := range fileFuncs[file] {
			if f.line <= line {
				name = f.name
			} else {
				break
			}
		}
		return name
	}

	for _, raw := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if raw == "" {
			continue
		}
		// format: ./file.go:line:content  (skip *_test.go and field declarations/comments)
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) < 3 {
			continue
		}
		file, content := parts[0], parts[2]
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		trimmed := strings.TrimSpace(content)
		// Skip comment lines and struct field declarations / assignments-to-field-on-self.
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		var lineNo int
		for i := 0; i < len(parts[1]); i++ {
			lineNo = lineNo*10 + int(parts[1][i]-'0')
		}
		fn := enclosing(file, lineNo)
		if fn == "" {
			continue
		}
		if miMutexSynchronized[fn] || documentedExceptions[fn] {
			continue
		}
		unsynchronized = append(unsynchronized, loc{file, fn})
	}

	if len(unsynchronized) > 0 {
		seen := map[string]bool{}
		var msg []string
		for _, u := range unsynchronized {
			k := u.fn + " (" + u.file + ")"
			if !seen[k] {
				seen[k] = true
				msg = append(msg, k)
			}
		}
		t.Fatalf("UNSYNCHRONIZED reader(s) of rebindable mi.stopCh/mi.informer (not under mi.mutex, not a documented exception): %s", strings.Join(msg, ", "))
	}

	// Stronger gate: a reader-class function in managed_informer.go is
	// counted as synchronized ONLY if its body actually acquires mi.mutex. This is what
	// fails on the PRE-FIX AddEventHandler*/handlersMutex-only shape — those methods read
	// mi.informer without any mi.mutex acquisition, so a name-only allow-list is insufficient.
	readerClassMustHoldMiMutex := []string{
		"AddEventHandlerWithRegistration", "RemoveEventHandler", "updateCacheSize",
	}
	src, rerr := exec.Command("grep", "-nE", `^func |mi\.mutex\.(R?Lock)`, "managed_informer.go").Output()
	if rerr != nil {
		t.Fatalf("read managed_informer.go func/mutex index: %v", rerr)
	}
	// Map each func to whether a mi.mutex.(R)Lock appears before the next func.
	type fent struct {
		name      string
		holdsLock bool
	}
	var fents []fent
	for _, ln := range strings.Split(strings.TrimRight(string(src), "\n"), "\n") {
		colon := strings.IndexByte(ln, ':')
		if colon < 0 {
			continue
		}
		body := ln[colon+1:]
		if m := funcStartRe.FindStringSubmatch(body); m != nil {
			fents = append(fents, fent{name: m[2]})
			continue
		}
		if strings.Contains(body, "mi.mutex.RLock") || strings.Contains(body, "mi.mutex.Lock") {
			if len(fents) > 0 {
				fents[len(fents)-1].holdsLock = true
			}
		}
	}
	holds := map[string]bool{}
	for _, f := range fents {
		if f.holdsLock {
			holds[f.name] = true
		}
	}
	for _, fn := range readerClassMustHoldMiMutex {
		if !holds[fn] {
			t.Fatalf("reader %s reads rebindable mi.informer but its body does NOT acquire mi.mutex (handlersMutex/errorStateMu-only is a GAP)", fn)
		}
	}
}

// Case 9 (augmented coverage) — stable-key set methods are nil-informer safe.
// Exercises the defensive branches the revive change introduced:
// AddEventHandlerWithRegistration on a ManagedInformer whose inner informer was never
// published returns the "registration unavailable" error (no panic, set untouched), and
// RemoveEventHandler short-circuits a nil registration and reports "informer not available"
// for an untracked reg when no inner informer exists. These mi.informer==nil guards are the
// pre-publish edge of the rebindable-field reader sweep and are otherwise unhit by
// the live-informer cases above.
func TestRevive_StableKeySetNilInformerSafe(t *testing.T) {
	mi := &ManagedInformer{key: "nil-informer", resourceType: "pods"}

	// (a) AddEventHandlerWithRegistration with no inner informer → error, no tracking.
	reg, err := mi.AddEventHandlerWithRegistration(newMockRegularHandler())
	if err == nil {
		t.Fatalf("AddEventHandlerWithRegistration on nil informer must error")
	}
	if reg != nil {
		t.Fatalf("nil-informer registration must be nil, got %v", reg)
	}
	mi.handlersMutex.RLock()
	n := len(mi.withRegistrationHandlers)
	mi.handlersMutex.RUnlock()
	if n != 0 {
		t.Fatalf("failed registration must not be tracked, set len = %d", n)
	}

	// (b) RemoveEventHandler(nil) is a no-op (defensive guard).
	if err := mi.RemoveEventHandler(nil); err != nil {
		t.Fatalf("RemoveEventHandler(nil) must be a no-op, got %v", err)
	}

	// (c) RemoveEventHandler of an untracked reg with no inner informer → "informer not available".
	if err := mi.RemoveEventHandler(stubRegistration{}); err == nil {
		t.Fatalf("RemoveEventHandler with nil inner informer must error")
	}
}

// Case 9 — no DUPLICATE OnAdd after revive for a WithRegistration handler.
// The handler lives in EXACTLY ONE set (withRegistrationHandlers); reregisterHandlersLocked
// re-attaches it once on revive. A single pod create must yield exactly one OnAdd, not two —
// the double-attach revive guards against.
func TestRevive_NoDuplicateOnAddForWithRegistrationHandler(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	watchProbe := installReviveWatchRegistrationProbe(t, dyn)
	ctx := context.Background()

	mi, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	h := newMockRegularHandler()
	if _, err := mi.AddEventHandlerWithRegistration(h); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	watchProbe.awaitNext(t)

	// Revive: reregisterHandlersLocked re-attaches the WithRegistration set onto the
	// rebuilt inner SharedIndexInformer.
	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return mi.HasSynced() }) {
		t.Fatalf("revived informer never synced")
	}
	watchProbe.awaitNext(t)

	createPod(t, dyn, "default", "case9-pod")

	// Wait until the single OnAdd lands, then assert it stays at exactly one (no double-attach).
	if !waitFor(t, 5*time.Second, func() bool { return h.getAddCount() >= 1 }) {
		t.Fatalf("handler never saw OnAdd after revive")
	}
	// Give any erroneous second dispatch a chance to surface before asserting exactly-one.
	if !waitFor(t, 500*time.Millisecond, func() bool { return h.getAddCount() > 1 }) {
		// expected: never exceeds 1
	}
	if got := h.getAddCount(); got != 1 {
		t.Fatalf("OnAdd count after revive = %d, want exactly 1 (no double-attach)", got)
	}
}

// stubRegistration is a minimal cache.ResourceEventHandlerRegistration for the nil-informer
// removal path (it never reaches the inner informer, so HasSynced is never consulted).
type stubRegistration struct{}

func (stubRegistration) HasSynced() bool { return true }

func (stubRegistration) HasSyncedChecker() cache.DoneChecker { return SyncedChecker("stub") }

// ensure cache import is used even if a future edit drops its only reference.
var _ = cache.SharedIndexInformer(nil)
