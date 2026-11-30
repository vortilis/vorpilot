// manager_unsubscribe_release_test.go pins that a subscription releases
// exactly the informer it acquired, once — never a regenerated key that an
// invalidation could have handed to someone else's entry.
package subscription

import (
	"context"
	"sync"
	"testing"
)

func refCountOf(t *testing.T, sm *SubscriptionManager) int32 {
	t.Helper()
	key := sm.informerPool.GenerateKey(unsubTestCluster, unsubTestResource, unsubTestNamespace, unsubTestGroups)
	info, ok := sm.informerPool.GetInformerInfo(key)
	if !ok {
		t.Fatalf("informer %s not in the pool", key)
	}
	return info.RefCount
}

// After InvalidateCluster removed the subscription's informer and a fresh one
// took its key, the old subscription's release leaves the fresh entry alone.
func TestUnsubscribe_StaleReleaseDoesNotTouchFreshInformer(t *testing.T) {
	sm, _ := newUnsubscribeTestManager(t)
	id, old := acquireAndSubscribe(t, sm)

	if err := sm.informerPool.InvalidateCluster(unsubTestCluster); err != nil {
		t.Fatalf("InvalidateCluster: %v", err)
	}
	fresh, err := sm.informerPool.GetOrCreate(context.Background(), unsubTestCluster, unsubTestResource, unsubTestNamespace)
	if err != nil {
		t.Fatalf("GetOrCreate after invalidation: %v", err)
	}
	if fresh == old {
		t.Fatal("precondition: invalidation must leave a fresh informer under the key")
	}
	before := refCountOf(t, sm)

	if err := sm.Unsubscribe(id); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if after := refCountOf(t, sm); after != before {
		t.Fatalf("fresh informer refCount = %d after the stale subscription left, want %d", after, before)
	}
}

// Concurrent teardown paths (Unsubscribe, the zombie goroutine) release once.
func TestUnsubscribe_ConcurrentTeardownReleasesOnce(t *testing.T) {
	sm, _ := newUnsubscribeTestManager(t)
	id, _ := acquireAndSubscribe(t, sm)
	subscription, _ := sm.getSubscription(id)
	before := refCountOf(t, sm)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _ = sm.Unsubscribe(id) }()
		go func() { defer wg.Done(); subscription.releaseSource() }()
	}
	wg.Wait()

	if after := refCountOf(t, sm); after != before-1 {
		t.Fatalf("refCount = %d after concurrent teardown, want %d (exactly one release)", after, before-1)
	}
}

// A subscription cancelled before its acquisition finished (Unsubscribe found
// nothing to release) drops the reference the moment the release is recorded.
func TestSetRelease_AfterCancelReleasesAtOnce(t *testing.T) {
	sm, mi := newUnsubscribeTestManager(t)
	before := refCountOf(t, sm)
	if _, err := sm.informerPool.GetOrCreate(context.Background(), unsubTestCluster, unsubTestResource, unsubTestNamespace); err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	subscription := &Subscription{subscriptionID: "cancelled-before-acquire", ctx: ctx, cancel: cancel}
	subscription.setRelease(func() { sm.releaseAcquiredInformer(subscription, mi) })

	if after := refCountOf(t, sm); after != before {
		t.Fatalf("refCount = %d, want %d: the late acquisition must be released at once", after, before)
	}
	subscription.releaseSource() // already released: a no-op
	if after := refCountOf(t, sm); after != before {
		t.Fatalf("refCount = %d after a second release, want %d", after, before)
	}
}

// The event loop bound its handler after Unsubscribe had already looked for a
// binding (and found none): the handler is removed at bind time, exactly once,
// instead of living on the shared informer.
func TestBindSource_AfterCancelRemovesTheHandler(t *testing.T) {
	sm, mi := newUnsubscribeTestManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	subscription := &Subscription{subscriptionID: "bound-after-unsubscribe", ctx: ctx, cancel: cancel}
	sm.deregisterSubscriptionHandler(subscription) // Unsubscribe's look: nothing bound yet
	cancel()

	handlersBefore := mi.WithRegistrationHandlerCountForTesting()
	registration, err := mi.AddEventHandlerWithRegistration(&subscriptionEventHandler{subscription: subscription, manager: sm})
	if err != nil {
		t.Fatal(err)
	}
	subscription.bindSource(mi, registration, nil)
	if got := mi.WithRegistrationHandlerCountForTesting(); got != handlersBefore {
		t.Fatalf("handlers = %d, want %d: a handler bound after Unsubscribe must be removed", got, handlersBefore)
	}
	sm.deregisterSubscriptionHandler(subscription) // a late second look: no double removal
	if got := mi.WithRegistrationHandlerCountForTesting(); got != handlersBefore {
		t.Fatalf("handlers = %d after a second removal, want %d", got, handlersBefore)
	}
}
