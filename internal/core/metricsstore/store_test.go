// store_test.go — the per-cluster cache: TTL, one fill per cluster, the
// bounded wait for a detection, backoff of a "none" result, invalidation, and
// the fill's independence from the request that started it.
package metricsstore

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type storeFixture struct {
	store   *Store
	query   *fakeQuerier
	cluster *fakeCluster
	clock   *clock
	opens   int
	openCtx []context.Context
	mu      sync.Mutex
}

func newStoreFixture(t *testing.T, mutate func(*config.MetricsStoreConfig)) *storeFixture {
	t.Helper()
	cfg := config.DefaultLifecycleConfig().MetricsStore
	if mutate != nil {
		mutate(&cfg)
	}
	f := &storeFixture{
		query: newFakeQuerier(),
		cluster: &fakeCluster{
			services: map[string][]corev1.Service{
				"operated-prometheus=true": {service("monitoring", "prometheus-operated", nil, port("web", 9090))},
			},
			nodeNames: []string{"node-a"},
		},
		clock: &clock{now: time.Unix(1_800_000_000, 0)},
	}
	usableAnswers(f.query, "prometheus-operated", "node-a")
	f.store = NewStore(Options{
		Config: cfg,
		Now:    f.clock.Now,
		Open: func(ctx context.Context, _ string) (Querier, Cluster, func(), error) {
			f.mu.Lock()
			f.opens++
			f.openCtx = append(f.openCtx, ctx)
			f.mu.Unlock()
			return f.query, f.cluster, func() {}, nil
		},
	})
	t.Cleanup(f.store.Close)
	return f
}

func TestStore_ServesFromCacheWithinTTL(t *testing.T) {
	f := newStoreFixture(t, nil)
	first := f.store.Get(context.Background(), "c1")
	if first.Status != StatusStore || len(first.Nodes) != 1 {
		t.Fatalf("first: %+v", first)
	}
	calls := f.query.calls.Load()
	if second := f.store.Get(context.Background(), "c1"); second != first || f.query.calls.Load() != calls {
		t.Fatal("a request within CacheTTL must be served from the cache")
	}
	f.clock.advance(f.store.opts.Config.CacheTTL)
	if third := f.store.Get(context.Background(), "c1"); third == first || f.query.calls.Load() == calls {
		t.Fatal("past CacheTTL a request must refill")
	}
}

func TestStore_KnownStoreIsNotDetectedAgain(t *testing.T) {
	f := newStoreFixture(t, nil)
	f.store.Get(context.Background(), "c1")
	f.cluster.services = nil // a new detection would find nothing
	f.clock.advance(f.store.opts.Config.CacheTTL)
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusStore {
		t.Fatalf("a refill must collect from the known store: %+v", got)
	}
	f.clock.advance(f.store.opts.Config.RedetectInterval)
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusNone || got.Reason != ReasonNotFound {
		t.Fatalf("past RedetectInterval the store is looked for again: %+v", got)
	}
}

func TestStore_OneFillPerCluster(t *testing.T) {
	f := newStoreFixture(t, func(c *config.MetricsStoreConfig) { c.DetectWait = 5 * time.Second })
	f.query.block = make(chan struct{})
	var wg sync.WaitGroup
	results := make([]*Result, 5)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = f.store.Get(context.Background(), "c1")
		}(i)
	}
	time.Sleep(50 * time.Millisecond)
	close(f.query.block)
	wg.Wait()
	if f.opens != 1 {
		t.Fatalf("concurrent requests must share one fill, got %d", f.opens)
	}
	for _, result := range results {
		if result.Status != StatusStore {
			t.Fatalf("every waiter gets the fill's result: %+v", result)
		}
	}
}

func TestStore_DetectWaitAnswersDetecting(t *testing.T) {
	f := newStoreFixture(t, func(c *config.MetricsStoreConfig) { c.DetectWait = 20 * time.Millisecond })
	f.query.block = make(chan struct{})
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusDetecting {
		t.Fatalf("a slow detection must answer detecting: %+v", got)
	}
	close(f.query.block)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := f.store.Get(context.Background(), "c1"); got.Status == StatusStore {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the detection must finish for the next request")
}

// TestStore_FillIgnoresRequestContext: the fill's context carries neither the
// caller's identity nor its cancellation.
func TestStore_FillIgnoresRequestContext(t *testing.T) {
	f := newStoreFixture(t, func(c *config.MetricsStoreConfig) { c.DetectWait = 2 * time.Second })
	f.query.block = make(chan struct{})
	ctx, cancel := context.WithCancel(identity.ContextWithIdentity(context.Background(), "alice", []string{"admins"}))
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	f.store.Get(ctx, "c1") // returns early: its context ended
	close(f.query.block)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := f.store.Get(context.Background(), "c1"); got.Status == StatusStore {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.openCtx) != 1 {
		t.Fatalf("opens: %d", len(f.openCtx))
	}
	if identity.UserFromContext(f.openCtx[0]) != "" {
		t.Fatal("the fill must not carry the caller's identity")
	}
	if f.store.Get(context.Background(), "c1").Status != StatusStore {
		t.Fatal("the first caller's cancellation must not cancel the fill")
	}
}

func TestStore_BackoffOfNone(t *testing.T) {
	f := newStoreFixture(t, func(c *config.MetricsStoreConfig) { c.RetryBackoffMin = 3 * c.CacheTTL })
	f.cluster.services = nil
	first := f.store.Get(context.Background(), "c1")
	if first.Status != StatusNone {
		t.Fatalf("first: %+v", first)
	}
	opens := f.opens
	f.clock.advance(f.store.opts.Config.CacheTTL) // past the TTL, inside the backoff
	if f.store.Get(context.Background(), "c1"); f.opens != opens {
		t.Fatal("a none result must be served until its backoff ends")
	}
	f.clock.advance(f.store.opts.Config.RetryBackoffMin - f.store.opts.Config.CacheTTL)
	f.store.Get(context.Background(), "c1")
	if f.opens != opens+1 {
		t.Fatal("after the backoff the store is looked for again")
	}
	e := f.store.entries["c1"]
	if e.backoff != 2*f.store.opts.Config.RetryBackoffMin {
		t.Fatalf("the backoff doubles: %s", e.backoff)
	}
}

func TestStore_InvalidateAndIdleSweep(t *testing.T) {
	f := newStoreFixture(t, nil)
	f.store.Get(context.Background(), "c1")
	f.store.Invalidate("c1")
	opens := f.opens
	f.store.Get(context.Background(), "c1")
	if f.opens != opens+1 {
		t.Fatal("an invalidated cluster refills at once")
	}
	f.clock.advance(f.store.opts.Config.IdleTTL)
	f.store.Get(context.Background(), "c2") // sweeps c1
	if _, kept := f.store.entries["c1"]; kept {
		t.Fatal("an idle cluster must be swept")
	}
}

// TestStore_WatchSubscribesOnceAndUnwatchesOnSweep: one subscription per
// cluster; its invalidation drops the entry without unsubscribing (it runs
// under the cluster layer's lock); the sweep of an idle cluster unsubscribes.
func TestStore_WatchSubscribesOnceAndUnwatchesOnSweep(t *testing.T) {
	f := newStoreFixture(t, nil)
	var mu sync.Mutex
	subscribed, unsubscribed := 0, 0
	var invalidate func()
	f.store.opts.Watch = func(_ string, fn func()) func() {
		mu.Lock()
		defer mu.Unlock()
		subscribed++
		invalidate = fn
		return func() {
			mu.Lock()
			unsubscribed++
			mu.Unlock()
		}
	}
	f.store.Get(context.Background(), "c1")
	f.store.Get(context.Background(), "c1")
	mu.Lock()
	if subscribed != 1 {
		t.Fatalf("subscriptions: %d", subscribed)
	}
	mu.Unlock()
	opens := f.opens
	invalidate()
	f.store.Get(context.Background(), "c1")
	if f.opens != opens+1 {
		t.Fatal("an invalidation must drop the cached result")
	}
	mu.Lock()
	if subscribed != 1 || unsubscribed != 0 {
		t.Fatalf("the invalidation must keep the subscription: %d/%d", subscribed, unsubscribed)
	}
	mu.Unlock()
	f.clock.advance(f.store.opts.Config.IdleTTL)
	f.store.Get(context.Background(), "c2") // sweeps c1
	mu.Lock()
	defer mu.Unlock()
	if unsubscribed != 1 {
		t.Fatalf("an idle cluster must be unsubscribed: %d", unsubscribed)
	}
}

func TestStore_DisabledAndOpenFailure(t *testing.T) {
	f := newStoreFixture(t, func(c *config.MetricsStoreConfig) { c.Enabled = false })
	if got := f.store.Get(context.Background(), "c1"); got.Reason != ReasonDisabled || f.opens != 0 {
		t.Fatalf("disabled: %+v", got)
	}
	g := newStoreFixture(t, nil)
	g.store.opts.Open = func(context.Context, string) (Querier, Cluster, func(), error) {
		return nil, nil, nil, errors.New("tunnel down")
	}
	if got := g.store.Get(context.Background(), "c1"); got.Status != StatusNone || got.Reason != ReasonUnavailable {
		t.Fatalf("open failure: %+v", got)
	}
}

// TestStore_UnauthorizedCallback: only the cluster API's own 401
// reaches the cluster layer; a store's 401 through the proxy does not.
func TestStore_UnauthorizedCallback(t *testing.T) {
	f := newStoreFixture(t, nil)
	reported := make(chan string, 1)
	f.store.opts.OnUnauthorized = func(clusterID string, _ error) { reported <- clusterID }

	f.query.fail("prometheus-operated", classifyQueryError(apierrors.NewUnauthorized("no org id")))
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusNone {
		t.Fatalf("a refusing store is not used: %+v", got)
	}
	select {
	case got := <-reported:
		t.Fatalf("a store's 401 was reported for %q", got)
	default:
	}

	f.cluster.serviceErr = apierrors.NewUnauthorized("token expired")
	f.store.Invalidate("c1")
	f.store.Get(context.Background(), "c1")
	select {
	case got := <-reported:
		if got != "c1" {
			t.Fatalf("reported %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("the cluster API's 401 must be reported")
	}
}

// TestStore_NodeListFailure: a failed node list keeps the
// previous index; without one, a refusal (Desktop without list nodes) lets
// names through, any other failure uses nothing.
func TestStore_NodeListFailure(t *testing.T) {
	f := newStoreFixture(t, func(c *config.MetricsStoreConfig) { c.IdleTTL = 2 * c.RedetectInterval })
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusStore {
		t.Fatalf("first: %+v", got)
	}
	f.cluster.nodesErr = errors.New("tunnel down")
	f.clock.advance(f.store.opts.Config.RedetectInterval) // the index is due again
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusStore || len(got.Nodes) != 1 {
		t.Fatalf("the previous index must be kept: %+v", got)
	}

	g := newStoreFixture(t, nil)
	g.cluster.nodesErr = errors.New("tunnel down")
	if got := g.store.Get(context.Background(), "c1"); got.Status != StatusNone || got.Reason != ReasonUnavailable {
		t.Fatalf("no index and an outage: nothing is used: %+v", got)
	}

	h := newStoreFixture(t, nil)
	h.cluster.nodesErr = apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", errors.New("rbac"))
	if got := h.store.Get(context.Background(), "c1"); got.Status != StatusStore {
		t.Fatalf("a refusal lets names through: %+v", got)
	}
}

func TestStore_RebuildDue(t *testing.T) {
	s := NewStore(Options{Config: config.DefaultLifecycleConfig().MetricsStore})
	defer s.Close()
	cfg := s.opts.Config
	now := time.Unix(1_800_000_000, 0)
	if !s.rebuildDue(time.Time{}, time.Time{}, now) {
		t.Fatal("no index yet: due")
	}
	if s.rebuildDue(now.Add(-cfg.RetryBackoffMin/2), time.Time{}, now) {
		t.Fatal("rebuilt just now: not due")
	}
	if s.rebuildDue(now.Add(-cfg.RetryBackoffMin), now.Add(-cfg.RetryBackoffMin), now) {
		t.Fatal("after a futile rebuild: not due before RedetectInterval")
	}
	if !s.rebuildDue(now.Add(-cfg.RedetectInterval), now.Add(-cfg.RedetectInterval), now) {
		t.Fatal("after RedetectInterval: due again")
	}
}

// TestStore_CloseCancelsTheFill (review m1): Close ends a running fill at
// once, and it calls nothing back.
func TestStore_CloseCancelsTheFill(t *testing.T) {
	f := newStoreFixture(t, func(c *config.MetricsStoreConfig) { c.DetectWait = 10 * time.Millisecond })
	f.query.block = make(chan struct{}) // never released: only cancellation ends the queries
	reported := make(chan string, 1)
	f.store.opts.OnUnauthorized = func(clusterID string, _ error) { reported <- clusterID }
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusDetecting {
		t.Fatalf("got %+v", got)
	}
	f.store.Close()
	f.mu.Lock()
	fillCtx := f.openCtx[0]
	f.mu.Unlock()
	select {
	case <-fillCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("Close must cancel the running fill")
	}
	select {
	case got := <-reported:
		t.Fatalf("a cancelled fill called back for %q", got)
	case <-time.After(50 * time.Millisecond):
	}
}
