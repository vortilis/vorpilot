// registry_test.go — the Registry's lifetime rules:
// references and removal after RefreshTTL, one invalidation callback per
// cluster registered before its first scope, Forget racing Acquire, and the
// lock order against a cluster layer that runs callbacks under its own lock.
package access

import (
	"context"
	"sync"
	"testing"
	"time"
)

func scopeStopped(scope *Scope) bool {
	scope.mu.Lock()
	defer scope.mu.Unlock()
	return scope.stopped
}

func TestRegistry_ScopeWithoutReferencesIsRemovedAfterTTL(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{RefreshTTL: 30 * time.Millisecond})
	scope, release := registry.Acquire(context.Background(), "c1")
	if scope == nil {
		t.Fatal("a kubeconfig cluster gets a scope")
	}
	again, releaseAgain := registry.Acquire(context.Background(), "c1")
	if again != scope {
		t.Fatal("a second holder must share the scope")
	}
	release()
	release() // idempotent: must not drop the second holder's reference
	time.Sleep(90 * time.Millisecond)
	if scopeStopped(scope) {
		t.Fatal("a scope with a holder left must stay")
	}
	releaseAgain()
	deadline := time.Now().Add(2 * time.Second)
	for !scopeStopped(scope) {
		if time.Now().After(deadline) {
			t.Fatal("a scope without references was not removed after RefreshTTL")
		}
		time.Sleep(10 * time.Millisecond)
	}
	next, releaseNext := registry.Acquire(context.Background(), "c1")
	defer releaseNext()
	if next == nil || next == scope {
		t.Fatal("after removal an Acquire must create a new scope")
	}
}

// A holder that follows the scope keeps it past the TTL, and the scope keeps
// telling it about changes (an aggregator's LimitedSource must
// not lose its scope).
func TestRegistry_HeldScopeSurvivesTTLAndKeepsNotifying(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{RefreshTTL: 20 * time.Millisecond})
	scope := acquire(t, registry, "c1")
	notified := make(chan struct{}, 8)
	cancel := scope.Subscribe(func() { notified <- struct{}{} })
	defer cancel()
	time.Sleep(100 * time.Millisecond)
	if scopeStopped(scope) {
		t.Fatal("a held scope was removed")
	}
	drain(notified)
	registry.SetHints("c1", []string{"team-b"})
	waitNotified(t, notified)
}

// Acquire and the removal timer race: a holder never sees its scope stopped.
func TestRegistry_AcquireRacingRemoval(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{RefreshTTL: time.Millisecond})
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				scope, release := registry.Acquire(context.Background(), "c1")
				if scope == nil {
					t.Error("Acquire returned no scope")
					return
				}
				if scopeStopped(scope) {
					t.Error("a held scope was stopped")
				}
				if i%3 == 0 {
					time.Sleep(time.Millisecond)
				}
				release()
			}
		}()
	}
	wg.Wait()
}

func TestRegistry_OneInvalidationCallbackPerClusterResetsEveryScope(t *testing.T) {
	cluster := newFakeCluster()
	registry, backend := newTestRegistry(t, cluster, Config{})
	scope := acquire(t, registry, "c1")
	acquire(t, registry, "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	callbacks := len(backend.callbacks)
	backend.mu.Unlock()
	if callbacks != 1 {
		t.Fatalf("%d invalidation callbacks, want 1 per cluster", callbacks)
	}
	reviews := cluster.rulesReviews.Load()
	backend.invalidate("c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cluster.rulesReviews.Load() == reviews {
		t.Fatal("the cluster callback must reset its scopes")
	}
}

// forgettingBackend starts Forget while Acquire registers the callback — the
// window between Acquire's look and its insert.
// Forget runs on its own goroutine, as on the cluster watcher's worker.
type forgettingBackend struct {
	*fakeBackend
	registry *Registry
	once     sync.Once
	forgot   chan struct{}
}

func (b *forgettingBackend) RegisterInvalidation(clusterID, id string, fn func()) {
	b.fakeBackend.RegisterInvalidation(clusterID, id, fn)
	b.once.Do(func() {
		go func() {
			b.registry.Forget(clusterID)
			close(b.forgot)
		}()
	})
}

func TestRegistry_ForgetDuringAcquireLeavesNoScopeOrCallback(t *testing.T) {
	inner := &fakeBackend{cluster: newFakeCluster(), contextNS: "team-a", callbacks: map[string]func(){}}
	backend := &forgettingBackend{fakeBackend: inner, forgot: make(chan struct{})}
	registry := NewRegistry(backend, Config{}, testLogger(t))
	t.Cleanup(registry.Stop)
	backend.registry = registry

	_, release := registry.Acquire(context.Background(), "c1")
	defer release()
	select {
	case <-backend.forgot:
	case <-time.After(2 * time.Second):
		t.Fatal("Forget did not finish")
	}
	// Whoever won, the forgotten cluster is left with neither a scope nor a
	// callback.
	if scopes := registry.scopesOf("c1"); len(scopes) != 0 {
		t.Fatalf("%d scopes left for a forgotten cluster", len(scopes))
	}
	inner.mu.Lock()
	callbacks := len(inner.callbacks)
	inner.mu.Unlock()
	if callbacks != 0 {
		t.Fatalf("%d invalidation callbacks left after Forget raced Acquire", callbacks)
	}
}

// lockingBackend runs callbacks under a read lock and (un)registers under the
// write lock, like the cluster layer (cluster_notify.go): with the registry
// taking its own lock inside a callback, a registration under that lock would
// deadlock.
type lockingBackend struct {
	*fakeBackend
	layer sync.RWMutex
	fns   map[string]func()
}

func (b *lockingBackend) RegisterInvalidation(clusterID, id string, fn func()) {
	b.layer.Lock()
	defer b.layer.Unlock()
	b.fns[clusterID+":"+id] = fn
}

func (b *lockingBackend) UnregisterInvalidation(clusterID, id string) {
	b.layer.Lock()
	defer b.layer.Unlock()
	delete(b.fns, clusterID+":"+id)
}

func (b *lockingBackend) invalidateUnderLock(clusterID string) {
	b.layer.RLock()
	defer b.layer.RUnlock()
	if fn := b.fns[clusterID+":"+invalidationCallbackID]; fn != nil {
		fn()
	}
}

func TestRegistry_InvalidationRacingAcquireAndRemovalDoesNotDeadlock(t *testing.T) {
	inner := &fakeBackend{cluster: newFakeCluster(), contextNS: "team-a", callbacks: map[string]func(){}}
	backend := &lockingBackend{fakeBackend: inner, fns: map[string]func(){}}
	registry := NewRegistry(backend, Config{RefreshTTL: time.Millisecond}, testLogger(t))
	t.Cleanup(registry.Stop)

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			backend.invalidateUnderLock("c1")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			_, release := registry.Acquire(context.Background(), "c1")
			release()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			registry.Forget("c1")
			_, release := registry.Acquire(context.Background(), "c1")
			release()
		}
	}()
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("invalidation, Acquire and Forget deadlocked")
	}
}

func TestRegistry_StopUnregistersCallbacksAndStopsScopes(t *testing.T) {
	registry, backend := newTestRegistry(t, newFakeCluster(), Config{})
	scope := acquire(t, registry, "c1")
	acquire(t, registry, "c2")
	registry.Stop()
	if !scopeStopped(scope) {
		t.Fatal("Stop must stop the scopes")
	}
	backend.mu.Lock()
	callbacks := len(backend.callbacks)
	backend.mu.Unlock()
	if callbacks != 0 {
		t.Fatalf("%d invalidation callbacks left after Stop", callbacks)
	}
	if again, release := registry.Acquire(context.Background(), "c1"); again != nil {
		release()
		t.Fatal("a stopped registry hands out no scopes")
	}
}
