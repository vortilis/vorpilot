// replica_discovery_resolver_test.go covers the data-path discovery a replica
// keeps for itself (one resolver, used for remote and direct clusters alike):
// single-flight fills, waiters that give up without cancelling the shared fill,
// typed failures, miss and age refresh, invalidation of an in-flight fill, the
// failure hold-back and its early end, the installed hook, fetchNow (keeps
// nothing, reports a joined fill), idle eviction and stop. Stop's wait is
// proved by the fill's own finish flag; the package goleak
// gate (main_test.go) additionally catches fills still running at the end.
package kubernetes

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const testRemoteClusterID = "remote-449c19fd-50ce-488f-beb0-1176135ac909"

// fakeRemoteFetch is a scriptable replicaDiscoveryFetch. A non-nil gate holds
// every fetch until it is closed or the resolver's ctx ends.
type fakeRemoteFetch struct {
	mu       sync.Mutex
	calls    int
	gate     chan struct{}
	err      error
	extra    []string // CRD plurals served in example.com/v1
	empty    bool     // answer with a snapshot without resources
	failed   []string // groups reported as failed (a partial answer)
	finished bool     // a gated fetch returned after its ctx ended
	started  chan struct{}
}

func newFakeRemoteFetch() *fakeRemoteFetch {
	return &fakeRemoteFetch{started: make(chan struct{}, 64)}
}

func (f *fakeRemoteFetch) fetch(ctx context.Context, _ string) (*DiscoverySnapshot, error) {
	f.mu.Lock()
	f.calls++
	gate, err, extra, empty := f.gate, f.err, append([]string(nil), f.extra...), f.empty
	failed := append([]string(nil), f.failed...)
	f.mu.Unlock()
	f.started <- struct{}{}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			// Linger like a real request between its HTTP calls, so a stop that
			// did not wait for the fill would return before this flag is set.
			time.Sleep(20 * time.Millisecond)
			f.set(func(f *fakeRemoteFetch) { f.finished = true })
			return nil, ctx.Err()
		}
	}
	switch {
	case err != nil:
		return nil, err
	case empty:
		return &DiscoverySnapshot{resources: newDiscoveredResources()}, nil
	case len(failed) > 0:
		return partialTestSnapshot(failed, extra...), nil
	}
	return remoteTestSnapshot(extra...), nil
}

func (f *fakeRemoteFetch) set(update func(*fakeRemoteFetch)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	update(f)
}

func (f *fakeRemoteFetch) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeRemoteFetch) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("no fetch started")
	}
}

// remoteTestSnapshot serves core pods/nodes/events, the grouped
// discovery.k8s.io endpointslices and events.k8s.io events, plus CRD plurals.
func remoteTestSnapshot(crds ...string) *DiscoverySnapshot {
	snapshot, err := FetchDiscoverySnapshot(testRemoteClusterID, &mockDiscoveryClient{resources: remoteTestLists(crds...)}, testDiscoveryLogger)
	if err != nil {
		panic(err)
	}
	return snapshot
}

// partialTestSnapshot is remoteTestSnapshot as client-go returns it when the
// discovery of the failed groups broke (ErrGroupDiscoveryFailed with data).
func partialTestSnapshot(failed []string, crds ...string) *DiscoverySnapshot {
	groups := make(map[schema.GroupVersion]error, len(failed))
	for _, group := range failed {
		groups[schema.GroupVersion{Group: group, Version: "v1beta1"}] = errors.New("the server is currently unable to handle the request")
	}
	snapshot, err := FetchDiscoverySnapshot(testRemoteClusterID, &mockDiscoveryClient{
		resources:    remoteTestLists(crds...),
		partialError: &discovery.ErrGroupDiscoveryFailed{Groups: groups},
	}, testDiscoveryLogger)
	if err != nil {
		panic(err)
	}
	return snapshot
}

func remoteTestLists(crds ...string) []*metav1.APIResourceList {
	lists := []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "pods", Kind: "Pod", Namespaced: true},
			{Name: "nodes", Kind: "Node", Namespaced: false},
			{Name: "events", Kind: "Event", Namespaced: true},
		}},
		{GroupVersion: "discovery.k8s.io/v1", APIResources: []metav1.APIResource{
			{Name: "endpointslices", Kind: "EndpointSlice", Namespaced: true},
		}},
		{GroupVersion: "events.k8s.io/v1", APIResources: []metav1.APIResource{
			{Name: "events", Kind: "Event", Namespaced: true},
		}},
	}
	if len(crds) > 0 {
		resources := make([]metav1.APIResource, 0, len(crds))
		for _, name := range crds {
			resources = append(resources, metav1.APIResource{Name: name, Kind: capitalize(name), Namespaced: false})
		}
		lists = append(lists, &metav1.APIResourceList{GroupVersion: "example.com/v1", APIResources: resources})
	}
	return lists
}

var testDiscoveryLogger = mustTestLogger()

func mustTestLogger() *logpkg.Logger {
	logger, err := logpkg.New(logpkg.DefaultConfig())
	if err != nil {
		panic(err)
	}
	return logger
}

// fakeClock is the resolver's age clock; idle timers still run on real time.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// resolverTiming is a timing without a failure hold-back; a test that needs
// one sets retryHold.
func resolverTiming(missRefresh, maxAge, idleTTL time.Duration) replicaDiscoveryTiming {
	return replicaDiscoveryTiming{missRefresh: missRefresh, maxAge: maxAge, idleTTL: idleTTL}
}

// newTestResolver builds a resolver on a fake clock and stops it at the end of
// the test.
func newTestResolver(t *testing.T, fetch *fakeRemoteFetch, timing replicaDiscoveryTiming) (*replicaDiscoveryResolver, *fakeClock) {
	t.Helper()
	r := newReplicaDiscoveryResolver(remoteDiscoveryKind, fetch.fetch, timing, testDiscoveryLogger)
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	r.now = clock.Now
	t.Cleanup(r.stop)
	return r, clock
}

func (r *replicaDiscoveryResolver) hasEntry(clusterID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.entries[clusterID]
	return ok
}

func TestReplicaDiscoveryResolver_ConcurrentMissesShareOneFill(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	r, _ := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, 0))

	const waiters = 8
	results := make(chan error, waiters)
	for range waiters {
		go func() {
			snapshot, err := r.refresh(context.Background(), testRemoteClusterID)
			if err == nil {
				if _, ok := snapshot.LookupGVR("discovery.k8s.io.endpointslices"); !ok {
					err = errors.New("snapshot without endpointslices")
				}
			}
			results <- err
		}()
	}
	fetch.waitStarted(t)
	// Every waiter must have joined the gated fill: a late one could otherwise
	// pass through the young-snapshot branch and hide a broken join.
	require.Eventually(t, func() bool { return r.fillWaiters(testRemoteClusterID) == waiters }, 5*time.Second, time.Millisecond)
	close(fetch.gate)
	for range waiters {
		require.NoError(t, <-results)
	}
	assert.Equal(t, 1, fetch.callCount(), "parallel misses of one cluster share one fill")
	assert.NotNil(t, r.current(testRemoteClusterID))
}

func (r *replicaDiscoveryResolver) fillWaiters(clusterID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry := r.entries[clusterID]; entry != nil && entry.fill != nil {
		return entry.fill.waiters
	}
	return -1
}

func (r *replicaDiscoveryResolver) entry(clusterID string) *replicaDiscoveryEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[clusterID]
}

func TestReplicaDiscoveryResolver_FailureHoldsBackForegroundFetches(t *testing.T) {
	cause := errors.New("tunnel dial timeout")
	fetch := newFakeRemoteFetch()
	fetch.err = cause
	timing := resolverTiming(30*time.Second, time.Hour, time.Hour)
	timing.retryHold = 5 * time.Second
	r, clock := newTestResolver(t, fetch, timing)

	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, cause)
	clock.advance(2 * time.Second)
	for range 8 {
		_, err = r.refresh(context.Background(), testRemoteClusterID)
		require.ErrorIs(t, err, ErrDiscoveryUnavailable)
		require.ErrorIs(t, err, cause, "the held-back answer carries the last cause")
	}
	assert.Equal(t, 1, fetch.callCount(), "no fetch within one discovery timeout of a failure")

	fetch.set(func(f *fakeRemoteFetch) { f.err = nil })
	clock.advance(4 * time.Second)
	_, err = r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	assert.Equal(t, 2, fetch.callCount())
}

func TestReplicaDiscoveryResolver_FailedEntryLivesOnlyThroughItsHoldBack(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.err = errors.New("no such registration")
	timing := resolverTiming(time.Minute, time.Hour, time.Hour)
	timing.retryHold = 50 * time.Millisecond
	r := newReplicaDiscoveryResolver(remoteDiscoveryKind, fetch.fetch, timing, testDiscoveryLogger)
	t.Cleanup(r.stop)

	_, err := r.refresh(context.Background(), "remote-unknown")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.True(t, r.hasEntry("remote-unknown"))
	require.Eventually(t, func() bool { return !r.hasEntry("remote-unknown") }, 5*time.Second, 5*time.Millisecond,
		"an unknown cluster leaves nothing behind once its hold-back passed, despite the hour-long IdleTTL")
}

func TestReplicaDiscoveryResolver_EntryIsNotEvictedWhileItsFillRuns(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	r, clock := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, time.Second))

	result := make(chan error, 1)
	go func() {
		_, err := r.refresh(context.Background(), testRemoteClusterID)
		result <- err
	}()
	fetch.waitStarted(t)
	entry := r.entry(testRemoteClusterID)
	require.NotNil(t, entry)
	clock.advance(time.Hour)
	r.expireIdle(entry) // what the idle timer would do now
	assert.Same(t, entry, r.entry(testRemoteClusterID), "a running fill keeps its entry")

	close(fetch.gate)
	require.NoError(t, <-result)
	assert.NotNil(t, r.current(testRemoteClusterID), "the fill's result is installed")
}

func TestReplicaDiscoveryResolver_StaleTimerSparesARecreatedEntry(t *testing.T) {
	fetch := newFakeRemoteFetch()
	r, clock := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, time.Second))
	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	old := r.entry(testRemoteClusterID)

	r.invalidate(testRemoteClusterID)
	_, err = r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	recreated := r.entry(testRemoteClusterID)
	require.NotSame(t, old, recreated)

	clock.advance(time.Hour)
	r.expireIdle(old) // the old entry's timer firing late
	assert.Same(t, recreated, r.entry(testRemoteClusterID), "a timer of a dropped entry never touches its successor")
}

func TestReplicaDiscoveryResolver_EmptyAnswerIsAFailure(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.empty = true
	r, _ := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, 0))

	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.ErrorIs(t, err, errEmptyDiscovery)
	assert.Nil(t, r.current(testRemoteClusterID), "an empty answer installs nothing")
}

func TestReplicaDiscoveryResolver_CancelledCallerStartsNothing(t *testing.T) {
	fetch := newFakeRemoteFetch()
	r, _ := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := r.refresh(ctx, testRemoteClusterID)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, fetch.callCount())
	assert.False(t, r.hasEntry(testRemoteClusterID))
}

func TestReplicaDiscoveryResolver_WaiterGivingUpLeavesTheFillRunning(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	r, _ := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, 0))

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := r.refresh(ctx, testRemoteClusterID)
		first <- err
	}()
	fetch.waitStarted(t)
	cancel()
	err := <-first
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.ErrorIs(t, err, context.Canceled)

	second := make(chan error, 1)
	go func() {
		_, err := r.refresh(context.Background(), testRemoteClusterID)
		second <- err
	}()
	close(fetch.gate)
	require.NoError(t, <-second)
	assert.Equal(t, 1, fetch.callCount(), "the second waiter joined the fill the first one left")
	assert.NotNil(t, r.current(testRemoteClusterID))
}

func TestReplicaDiscoveryResolver_FailedFillIsUnavailableWithItsCause(t *testing.T) {
	cause := errors.New("tunnel dial timeout")
	fetch := newFakeRemoteFetch()
	fetch.err = cause
	r, _ := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, 0))

	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.ErrorIs(t, err, cause)
	assert.Nil(t, r.current(testRemoteClusterID), "a failure installs nothing")

	fetch.set(func(f *fakeRemoteFetch) { f.err = nil })
	_, err = r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err, "without a failure hold-back (retryHold 0) the next miss retries")
	assert.Equal(t, 2, fetch.callCount())
}

func TestReplicaDiscoveryResolver_MissRefetchesOnlyAfterTheInterval(t *testing.T) {
	fetch := newFakeRemoteFetch()
	r, clock := newTestResolver(t, fetch, resolverTiming(30*time.Second, time.Hour, 0))

	first, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	_, ok := first.LookupGVR("widgets")
	require.False(t, ok)

	clock.advance(10 * time.Second)
	again, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	assert.Same(t, first, again, "a young snapshot answers the miss itself")
	assert.Equal(t, 1, fetch.callCount())

	fetch.set(func(f *fakeRemoteFetch) { f.extra = []string{"widgets"} })
	clock.advance(21 * time.Second)
	fresh, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	assert.Equal(t, 2, fetch.callCount())
	_, ok = fresh.LookupGVR("widgets")
	assert.True(t, ok, "a CRD installed later is found once the interval passed")
	assert.Same(t, fresh, r.current(testRemoteClusterID))
}

func TestReplicaDiscoveryResolver_OldSnapshotRefreshesInTheBackground(t *testing.T) {
	fetch := newFakeRemoteFetch()
	r, clock := newTestResolver(t, fetch, resolverTiming(30*time.Second, 10*time.Minute, 0))
	old, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	fetch.waitStarted(t)

	clock.advance(9 * time.Minute)
	assert.Same(t, old, r.current(testRemoteClusterID))
	assert.Equal(t, 1, fetch.callCount(), "no refresh before MaxAge")

	fetch.set(func(f *fakeRemoteFetch) { f.gate = make(chan struct{}) })
	clock.advance(2 * time.Minute)
	assert.Same(t, old, r.current(testRemoteClusterID), "an old snapshot still answers at once")
	fetch.waitStarted(t)
	assert.Same(t, old, r.current(testRemoteClusterID), "one background refresh at a time")
	assert.Equal(t, 2, fetch.callCount())

	fetch.set(func(f *fakeRemoteFetch) { close(f.gate); f.gate = nil })
	require.Eventually(t, func() bool { return r.current(testRemoteClusterID) != old }, 5*time.Second, 5*time.Millisecond)
}

func TestReplicaDiscoveryResolver_FailedBackgroundRefreshBacksOff(t *testing.T) {
	fetch := newFakeRemoteFetch()
	r, clock := newTestResolver(t, fetch, resolverTiming(30*time.Second, 10*time.Minute, 0))
	old, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	fetch.waitStarted(t)

	fetch.set(func(f *fakeRemoteFetch) { f.err = errors.New("tunnel down") })
	clock.advance(11 * time.Minute)
	assert.Same(t, old, r.current(testRemoteClusterID))
	fetch.waitStarted(t)
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.entries[testRemoteClusterID].fill == nil
	}, 5*time.Second, 5*time.Millisecond)

	clock.advance(10 * time.Second)
	assert.Same(t, old, r.current(testRemoteClusterID), "the stale snapshot keeps answering")
	assert.Equal(t, 2, fetch.callCount(), "no new background fill within MissRefreshInterval of a failure")

	clock.advance(21 * time.Second)
	r.current(testRemoteClusterID)
	fetch.waitStarted(t)
	assert.Equal(t, 3, fetch.callCount())
}

func TestReplicaDiscoveryResolver_InvalidateDiscardsTheFillInFlight(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	r, _ := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, 0))

	result := make(chan error, 1)
	go func() {
		snapshot, err := r.refresh(context.Background(), testRemoteClusterID)
		if err == nil && snapshot == nil {
			err = errors.New("no snapshot")
		}
		result <- err
	}()
	fetch.waitStarted(t)
	r.invalidate(testRemoteClusterID)
	close(fetch.gate)
	require.NoError(t, <-result, "the waiter still gets the fill's answer")
	assert.Nil(t, r.current(testRemoteClusterID), "a fill that outlived its entry installs nothing")
	assert.False(t, r.hasEntry(testRemoteClusterID))

	r.invalidate(testRemoteClusterID) // idempotent on an absent entry
}

func TestReplicaDiscoveryResolver_IdleEntryIsDroppedAndUseKeepsIt(t *testing.T) {
	fetch := newFakeRemoteFetch()
	const idle = 300 * time.Millisecond
	r := newReplicaDiscoveryResolver(remoteDiscoveryKind, fetch.fetch, resolverTiming(time.Minute, time.Hour, idle), testDiscoveryLogger)
	t.Cleanup(r.stop)

	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	for deadline := time.Now().Add(3 * idle); time.Now().Before(deadline); time.Sleep(idle / 6) {
		require.NotNil(t, r.current(testRemoteClusterID), "an entry in use is never dropped")
	}
	require.Eventually(t, func() bool { return !r.hasEntry(testRemoteClusterID) }, 5*time.Second, 10*time.Millisecond)
}

func TestReplicaDiscoveryResolver_StopCancelsFillsAndRefusesNewOnes(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{}) // never closed: only stop's cancel ends the fetch
	r := newReplicaDiscoveryResolver(remoteDiscoveryKind, fetch.fetch, resolverTiming(time.Minute, time.Hour, time.Hour), testDiscoveryLogger)

	result := make(chan error, 1)
	go func() {
		_, err := r.refresh(context.Background(), testRemoteClusterID)
		result <- err
	}()
	fetch.waitStarted(t)
	r.stop()
	fetch.mu.Lock()
	finished := fetch.finished
	fetch.mu.Unlock()
	assert.True(t, finished, "stop returns only after the cancelled fill did")
	require.ErrorIs(t, <-result, ErrDiscoveryUnavailable)

	assert.Nil(t, r.current(testRemoteClusterID))
	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	assert.Equal(t, 1, fetch.callCount(), "a stopped resolver starts no fill")
	r.stop() // idempotent
}

func TestReplicaDiscoveryResolver_NilIsSafe(t *testing.T) {
	var r *replicaDiscoveryResolver
	assert.Nil(t, r.current(testRemoteClusterID))
	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	r.invalidate(testRemoteClusterID)
	r.clearFailure(testRemoteClusterID)
	r.stop()
}

func TestReplicaDiscoveryResolver_ClearFailureEndsTheHoldBack(t *testing.T) {
	cause := errors.New("exec plugin needs sign-in")
	fetch := newFakeRemoteFetch()
	fetch.err = cause
	timing := resolverTiming(30*time.Second, time.Hour, time.Hour)
	timing.retryHold = 5 * time.Second
	r, clock := newTestResolver(t, fetch, timing)

	_, err := r.refresh(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, cause)
	r.clearFailure(testRemoteClusterID)
	assert.False(t, r.hasEntry(testRemoteClusterID), "an entry kept only for its hold-back goes")

	fetch.set(func(f *fakeRemoteFetch) { f.err = nil })
	_, err = r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err, "the next lookup fetches at once")
	assert.Equal(t, 2, fetch.callCount())
	kept := r.current(testRemoteClusterID)
	require.NotNil(t, kept)

	// A failed refresh of a held snapshot: clearing keeps the snapshot.
	fetch.set(func(f *fakeRemoteFetch) { f.err = cause })
	clock.advance(31 * time.Second)
	_, err = r.refresh(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, cause)
	r.clearFailure(testRemoteClusterID)
	assert.Same(t, kept, r.current(testRemoteClusterID), "the snapshot does not depend on the failed credential")
	fetch.set(func(f *fakeRemoteFetch) { f.err = nil })
	_, err = r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err, "no held-back failure after the clear")
	assert.Equal(t, 4, fetch.callCount())

	r.clearFailure("remote-absent") // no entry: a no-op
}

// fetchNow keeps nothing: no snapshot, no failure, no hook, no entry left
// behind — and a snapshot a kept fill holds is left alone.
func TestReplicaDiscoveryResolver_FetchNowKeepsNothing(t *testing.T) {
	fetch := newFakeRemoteFetch()
	timing := resolverTiming(time.Minute, time.Hour, time.Hour)
	timing.retryHold = time.Hour
	r, _ := newTestResolver(t, fetch, timing)
	hooked := make(chan struct{}, 4)
	r.installed = func(string, *DiscoverySnapshot, time.Time) { hooked <- struct{}{} }

	snapshot, joined, err := r.fetchNow(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	assert.False(t, joined)
	assert.False(t, r.hasEntry(testRemoteClusterID), "no snapshot kept, no entry left")

	fetch.set(func(f *fakeRemoteFetch) { f.err = errors.New("down") })
	_, _, err = r.fetchNow(context.Background(), testRemoteClusterID)
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	assert.False(t, r.hasEntry(testRemoteClusterID), "nor a failure")
	fetch.set(func(f *fakeRemoteFetch) { f.err = nil })
	_, _, err = r.fetchNow(context.Background(), testRemoteClusterID)
	require.NoError(t, err, "nothing is held back")
	assert.Equal(t, 3, fetch.callCount())

	kept, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	<-hooked
	_, _, err = r.fetchNow(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	r.wg.Wait() // the hook would run after the waiters are released
	assert.Same(t, kept, r.current(testRemoteClusterID), "the kept snapshot is left alone")
	select {
	case <-hooked:
		t.Fatal("fetchNow's fill is not handed to the hook")
	default:
	}
}

// fetchNow reports whether its answer is a fill that was already running.
func TestReplicaDiscoveryResolver_FetchNowReportsAJoinedFill(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	r, _ := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, time.Hour))
	joined := make(chan bool, 2)
	call := func() {
		_, wasJoined, err := r.fetchNow(context.Background(), testRemoteClusterID)
		assert.NoError(t, err)
		joined <- wasJoined
	}
	go call()
	fetch.waitStarted(t)
	go call()
	require.Eventually(t, func() bool { return r.fillWaiters(testRemoteClusterID) == 2 }, 5*time.Second, time.Millisecond)
	close(fetch.gate)
	assert.ElementsMatch(t, []bool{false, true}, []bool{<-joined, <-joined})
	assert.Equal(t, 1, fetch.callCount())
}

func TestReplicaDiscoveryResolver_InstalledHookSeesOnlyInstalledSnapshots(t *testing.T) {
	fetch := newFakeRemoteFetch()
	r, clock := newTestResolver(t, fetch, resolverTiming(time.Minute, time.Hour, time.Hour))
	type seen struct {
		snapshot *DiscoverySnapshot
		started  time.Time
	}
	hooks := make(chan seen, 4)
	r.installed = func(clusterID string, snapshot *DiscoverySnapshot, fetchStarted time.Time) {
		assert.Equal(t, testRemoteClusterID, clusterID)
		hooks <- seen{snapshot, fetchStarted}
	}

	started := clock.Now()
	snapshot, err := r.refresh(context.Background(), testRemoteClusterID)
	require.NoError(t, err)
	fetch.waitStarted(t)
	got := <-hooks
	assert.Same(t, snapshot, got.snapshot)
	assert.Equal(t, started, got.started, "the hook gets when the fetch began")

	fetch.set(func(f *fakeRemoteFetch) { f.gate = make(chan struct{}) })
	clock.advance(2 * time.Minute)
	result := make(chan error, 1)
	go func() {
		_, err := r.refresh(context.Background(), testRemoteClusterID)
		result <- err
	}()
	fetch.waitStarted(t)
	r.invalidate(testRemoteClusterID)
	fetch.set(func(f *fakeRemoteFetch) { close(f.gate) })
	require.NoError(t, <-result)
	r.wg.Wait() // the hook runs after the waiters are released: let the fill end
	select {
	case <-hooks:
		t.Fatal("a fill that outlived its entry is not handed to the hook")
	default:
	}

	fetch.set(func(f *fakeRemoteFetch) { f.gate, f.err = nil, errors.New("down") })
	_, err = r.refresh(context.Background(), testRemoteClusterID)
	require.Error(t, err)
	r.wg.Wait()
	select {
	case <-hooks:
		t.Fatal("a failed fill is not handed to the hook")
	default:
	}
}
