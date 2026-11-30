// Package subscription — Unsubscribe handler-deregistration tests.
//
// Covers the handler teardown: Unsubscribe must call RemoveEventHandler on the
// informer so the subscription's event handler does not leak in
// withRegistrationHandlers. Three contract cases:
//   - Unsubscribe deregisters the informer handler.
//   - len(withRegistrationHandlers) returns to baseline after N subscribe/unsubscribe
//     cycles (bounded handler count — a UNIT len() assertion via the
//     WithRegistrationHandlerCountForTesting accessor; no envtest, no OIDC blank import).
//   - double Unsubscribe is safe (idempotent RemoveEventHandler).
//
// UNIT test, in-package. It is a len() assertion, so the Kubernetes OIDC
// auth-provider blank import is NOT required here (it is mandatory only for
// integration tests against a real cluster, not pure in-package unit tests).
package subscription

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

const (
	unsubTestCluster   = "test-cluster"
	unsubTestResource  = "pods"
	unsubTestNamespace = "default"
	unsubTestGroups    = ""
)

// newUnsubscribeTestManager builds a SubscriptionManager whose informer pool is wired
// with a fake dynamic client for unsubTestCluster, plus a real *ManagedInformer (inner
// informer present, so AddEventHandlerWithRegistration succeeds).
func newUnsubscribeTestManager(t *testing.T) (*SubscriptionManager, *informer.ManagedInformer) {
	t.Helper()
	testLogger, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}
	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1 to scheme: %v", err)
	}
	dyn := dynamicfake.NewSimpleDynamicClient(scheme)
	informerPool.SetDynamicClientForTesting(unsubTestCluster, dyn)

	manager := NewSubscriptionManager(informerPool, nil, nil, nil, nil, testLogger)
	t.Cleanup(func() {
		_ = manager.Stop()
		_ = informerPool.Stop(2 * time.Second)
	})

	mi, err := informerPool.GetOrCreate(context.Background(), unsubTestCluster, unsubTestResource, unsubTestNamespace)
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	return manager, mi
}

// subscribeOne mirrors what the real subscribe path does for the handler-leak contract:
// it registers a subscriptionEventHandler on the informer via the removable registration
// method and stashes the reg + informer on a Subscription, then registers the subscription
// with the manager. Returns the subscription ID. This exercises the exact dereg contract
// (AddEventHandlerWithRegistration → Unsubscribe → RemoveEventHandler) without standing up
// a full gRPC stream / bulk-sync flow.
func subscribeOne(t *testing.T, sm *SubscriptionManager, mi *informer.ManagedInformer) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	subscription := &Subscription{
		subscriptionID: sm.generateSubscriptionID(),
		clusterName:    unsubTestCluster,
		resourceType:   unsubTestResource,
		namespace:      unsubTestNamespace,
		status:         LIVE,
		createdAt:      time.Now(),
		lastActivity:   time.Now(),
		ctx:            ctx,
		cancel:         cancel,
		eventChannel:   make(chan ResourceEvent, 10),
	}
	eventHandler := &subscriptionEventHandler{
		subscription: subscription,
		manager:      sm,
	}
	reg, err := mi.AddEventHandlerWithRegistration(eventHandler)
	if err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	subscription.bindSource(mi, reg, nil)

	sm.addSubscription(subscription)
	return subscription.subscriptionID
}

// acquireAndSubscribe is subscribeOne with the acquisition the real Subscribe
// makes: one more pool reference, recorded as this subscription's release
// (release exactly the informer acquired).
func acquireAndSubscribe(t *testing.T, sm *SubscriptionManager) (string, *informer.ManagedInformer) {
	t.Helper()
	mi, err := sm.informerPool.GetOrCreate(context.Background(), unsubTestCluster, unsubTestResource, unsubTestNamespace)
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	id := subscribeOne(t, sm, mi)
	subscription, _ := sm.getSubscription(id)
	subscription.setRelease(func() { sm.releaseAcquiredInformer(subscription, mi) })
	return id, mi
}

// TestUnsubscribe_DeregistersInformerHandler verifies deregistration end-to-end at unit level:
// after Unsubscribe, the subscription's handler is no longer in withRegistrationHandlers.
func TestUnsubscribe_DeregistersInformerHandler(t *testing.T) {
	sm, mi := newUnsubscribeTestManager(t)
	baseline := mi.WithRegistrationHandlerCountForTesting()

	id := subscribeOne(t, sm, mi)
	if got := mi.WithRegistrationHandlerCountForTesting(); got != baseline+1 {
		t.Fatalf("set len after subscribe = %d, want %d", got, baseline+1)
	}

	if err := sm.Unsubscribe(id); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if got := mi.WithRegistrationHandlerCountForTesting(); got != baseline {
		t.Fatalf("set len after Unsubscribe = %d, want %d (handler deregistered)", got, baseline)
	}
}

// TestUnsubscribe_BoundedHandlerCountOverChurn verifies that len(withRegistrationHandlers)
// returns to its pre-loop baseline after N subscribe/unsubscribe cycles (no unbounded growth).
func TestUnsubscribe_BoundedHandlerCountOverChurn(t *testing.T) {
	sm, mi := newUnsubscribeTestManager(t)
	baseline := mi.WithRegistrationHandlerCountForTesting()

	for i := 0; i < 20; i++ {
		id := subscribeOne(t, sm, mi)
		if err := sm.Unsubscribe(id); err != nil {
			t.Fatalf("cycle %d Unsubscribe: %v", i, err)
		}
	}

	if got := mi.WithRegistrationHandlerCountForTesting(); got != baseline {
		t.Fatalf("set len after 20 churn cycles = %d, want baseline %d (no unbounded growth)", got, baseline)
	}
}

// TestUnsubscribe_DoubleUnsubscribeSafe verifies a second Unsubscribe is safe: the
// getSubscription guard early-returns (idempotent) and RemoveEventHandler's stale-reg
// fallback keeps it harmless.
func TestUnsubscribe_DoubleUnsubscribeSafe(t *testing.T) {
	sm, mi := newUnsubscribeTestManager(t)
	id := subscribeOne(t, sm, mi)

	if err := sm.Unsubscribe(id); err != nil {
		t.Fatalf("first Unsubscribe: %v", err)
	}
	if err := sm.Unsubscribe(id); err != nil {
		t.Fatalf("second Unsubscribe must be safe, got: %v", err)
	}
}

// TestUnsubscribe_NilInformerPool_NoPanic is a direct regression guard.
// Unsubscribe on a SubscriptionManager with informerPool == nil must finish
// without a panic and without calling ReleaseByKey.
//
// This guard used to come by accident from the gate
// `subscription.resumableWatcher == nil`; an explicit `sm.informerPool != nil`
// replaced it. Without this test a future refactor could carelessly remove the
// guard, and the bug would return — as a nil dereference inside the async
// cleanup goroutine, crashing the whole package test binary.
func TestUnsubscribe_NilInformerPool_NoPanic(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	managerCtx, managerCancel := context.WithCancel(context.Background())
	defer managerCancel()

	// informerPool is deliberately absent from the literal → nil. This is the
	// same form as in manager_error_handling_test.go, and the one the bug threatens to crash.
	sm := &SubscriptionManager{
		logger:          testLogger,
		ctx:             managerCtx,
		subscriptions:   make(map[string]*Subscription),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	subCtx, subCancel := context.WithCancel(managerCtx)
	subscription := &Subscription{
		subscriptionID: "test-sub-nil-pool",
		clusterName:    unsubTestCluster,
		resourceType:   unsubTestResource,
		namespace:      unsubTestNamespace,
		status:         LIVE,
		ctx:            subCtx,
		cancel:         subCancel,
		eventChannel:   make(chan ResourceEvent, 1),
	}
	sm.addSubscription(subscription)

	if err := sm.Unsubscribe("test-sub-nil-pool"); err != nil {
		t.Fatalf("Unsubscribe with nil informerPool must succeed, got: %v", err)
	}

	if _, exists := sm.getSubscription("test-sub-nil-pool"); exists {
		t.Fatal("subscription must be removed from the manager after Unsubscribe")
	}
}

// TestUnsubscribe_ReleasesInformer_Unconditionally pins the acquire/release
// symmetry (reference counting): every Unsubscribe releases exactly the
// reference the subscription took (by the informer object, not by a rebuilt key).
func TestUnsubscribe_ReleasesInformer_Unconditionally(t *testing.T) {
	sm, _ := newUnsubscribeTestManager(t)

	id, _ := acquireAndSubscribe(t, sm)
	key := sm.informerPool.GenerateKey(unsubTestCluster, unsubTestResource, unsubTestNamespace, unsubTestGroups)
	before, ok := sm.informerPool.GetInformerInfo(key)
	if !ok {
		t.Fatalf("informer %s must exist after GetOrCreate", key)
	}

	if err := sm.Unsubscribe(id); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}

	after, ok := sm.informerPool.GetInformerInfo(key)
	if !ok {
		t.Fatalf("informer %s must still be present after release (TTL, not immediate removal)", key)
	}
	if after.RefCount != before.RefCount-1 {
		t.Fatalf("refCount after Unsubscribe = %d, want %d (release must be unconditional)",
			after.RefCount, before.RefCount-1)
	}
}

// TestUnsubscribe_ReleaseFailure_DoesNotAbortTeardown covers the second branch
// of the same case: the subscription holds no pool reference (its acquire did
// not happen), so there is nothing to release — release goes by the acquired
// object, not by a key built from the subscription's fields.
//
// Contract: a release miss is a warn, not a failure. The rest of the teardown
// (removal from the collection, closing the channel) must run to the end, and
// Unsubscribe must return nil. The second claim is that the miss did not touch
// a NEIGHBOURING live key: the refCount of the really acquired informer does
// not change (a guard against the bug where a release by a matching key
// decremented someone else's counter).
func TestUnsubscribe_ReleaseFailure_DoesNotAbortTeardown(t *testing.T) {
	sm, _ := newUnsubscribeTestManager(t)

	const (
		missSubID    = "test-sub-release-miss"
		missNamespce = "never-acquired"
	)

	liveKey := sm.informerPool.GenerateKey(unsubTestCluster, unsubTestResource, unsubTestNamespace, unsubTestGroups)
	before, ok := sm.informerPool.GetInformerInfo(liveKey)
	if !ok {
		t.Fatalf("informer %s must exist after GetOrCreate", liveKey)
	}

	missKey := sm.informerPool.GenerateKey(unsubTestCluster, unsubTestResource, missNamespce, unsubTestGroups)
	if _, exists := sm.informerPool.GetInformerInfo(missKey); exists {
		t.Fatalf("precondition broken: informer %s must NOT be in the pool", missKey)
	}

	ctx, cancel := context.WithCancel(context.Background())
	subscription := &Subscription{
		subscriptionID: missSubID,
		clusterName:    unsubTestCluster,
		resourceType:   unsubTestResource,
		namespace:      missNamespce,
		status:         LIVE,
		createdAt:      time.Now(),
		lastActivity:   time.Now(),
		ctx:            ctx,
		cancel:         cancel,
		eventChannel:   make(chan ResourceEvent, 1),
	}
	sm.addSubscription(subscription)

	if err := sm.Unsubscribe(missSubID); err != nil {
		t.Fatalf("Unsubscribe must not surface a release miss as an error, got: %v", err)
	}

	if _, exists := sm.getSubscription(missSubID); exists {
		t.Fatal("teardown must complete: subscription is still registered after Unsubscribe")
	}
	if !subscription.IsEventChannelClosed() {
		t.Fatal("teardown must complete: event channel was not closed after a release miss")
	}

	after, ok := sm.informerPool.GetInformerInfo(liveKey)
	if !ok {
		t.Fatalf("live informer %s disappeared after an unrelated release miss", liveKey)
	}
	if after.RefCount != before.RefCount {
		t.Fatalf("live informer refCount = %d, want %d (a release miss must not touch a foreign key)",
			after.RefCount, before.RefCount)
	}
}
