// pool_credential_swap_test.go — a routine credential renewal swaps the
// reflector's client without a relist: the informer, its store and handlers stay, the
// next watch goes through the new client from the last resourceVersion, stopped entries
// are left to the revive, and the swapped-out transports are closed once.
package informer

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// swapTestClient is a fake dynamic client whose pod watches the test can end, and which
// counts its pod lists and watches.
type swapTestClient struct {
	dyn     *dynamicfake.FakeDynamicClient
	lists   atomic.Int32
	watches chan *watch.RaceFreeFakeWatcher
}

func newSwapTestClient(t *testing.T) *swapTestClient {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1 to scheme: %v", err)
	}
	c := &swapTestClient{dyn: dynamicfake.NewSimpleDynamicClient(scheme), watches: make(chan *watch.RaceFreeFakeWatcher, 8)}
	c.dyn.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
		c.lists.Add(1)
		return false, nil, nil
	})
	c.dyn.PrependWatchReactor("pods", func(clienttesting.Action) (bool, watch.Interface, error) {
		w := watch.NewRaceFreeFake()
		c.watches <- w
		return true, w, nil
	})
	return c
}

func (c *swapTestClient) nextWatch(t *testing.T) *watch.RaceFreeFakeWatcher {
	t.Helper()
	select {
	case w := <-c.watches:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("no pod watch opened")
		return nil
	}
}

func swapTestPod(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": name, "namespace": "default", "resourceVersion": "10"},
	}}
}

func TestSwapClusterCredential_NextWatchUsesNewClientWithoutRelist(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	oldClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, oldClient.dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	h := newMockRegularHandler()
	mustRegister(t, mi, h)
	oldWatch := oldClient.nextWatch(t)
	oldWatch.Add(swapTestPod("before"))
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == 1 }) {
		t.Fatal("pod never reached the cache")
	}
	mi.mutex.RLock()
	inner := mi.informer
	mi.mutex.RUnlock()
	stored := mi.storeList()[0]

	newClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, newClient.dyn)
	if err := pool.SwapClusterCredential(context.Background(), reviveTestCluster); err != nil {
		t.Fatalf("SwapClusterCredential: %v", err)
	}
	oldWatch.Stop() // the running watch ends; the reflector re-watches
	newWatch := newClient.nextWatch(t)
	newWatch.Add(swapTestPod("after"))

	added := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.addedEvents)
	}
	if !waitFor(t, 5*time.Second, func() bool { return added() == 2 }) {
		t.Fatalf("handler saw %d adds, want 2 (one per watch)", added())
	}
	if n := newClient.lists.Load(); n != 0 {
		t.Fatalf("the new client listed %d times: the swap must not relist", n)
	}
	mi.mutex.RLock()
	sameInner := mi.informer == inner
	mi.mutex.RUnlock()
	if !sameInner || stopChClosed(mi) {
		t.Fatal("the swap must keep the running informer")
	}
	found := false
	for _, obj := range mi.storeList() {
		found = found || obj == stored
	}
	if !found {
		t.Fatal("the store lost the object it held before the swap")
	}
}

func TestSwapClusterCredential_LeavesStoppedEntriesToTheRevive(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	oldClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, oldClient.dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	oldClient.nextWatch(t)
	if err := pool.SuspendCluster(reviveTestCluster); err != nil {
		t.Fatalf("SuspendCluster: %v", err)
	}
	before := mi.resource.Load()

	pool.SetDynamicClientForTesting(reviveTestCluster, newSwapTestClient(t).dyn)
	if err := pool.SwapClusterCredential(context.Background(), reviveTestCluster); err != nil {
		t.Fatalf("SwapClusterCredential: %v", err)
	}
	if mi.resource.Load() != before || !stopChClosed(mi) {
		t.Fatal("a stopped entry must keep its client and stay stopped")
	}
}

// An entry whose new client cannot be built must not stay on the old one (every request
// through it is refused): it is fenced and rebuilt like RefreshClusterCredential does,
// and once the credential works again an ordinary retry revives it.
func TestSwapClusterCredential_FailedEntryIsFencedAndRebuilt(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	oldClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, oldClient.dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	oldClient.nextWatch(t)
	generation := mi.errorGeneration.Load()

	pool.testClients.Delete(reviveTestCluster) // no client can be built for the cluster now
	if err := pool.SwapClusterCredential(context.Background(), reviveTestCluster); err == nil {
		t.Fatal("a swap that could build no client must report it")
	}
	if !stopChClosed(mi) {
		t.Fatal("the entry left on the refused old client must be stopped")
	}
	if mi.errorGeneration.Load() == generation {
		t.Fatal("the old reflector's late results must be fenced (error generation)")
	}

	newClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, newClient.dyn)
	if err := pool.RetryClusterCredential(context.Background(), reviveTestCluster, true); err != nil {
		t.Fatalf("RetryClusterCredential: %v", err)
	}
	newClient.nextWatch(t)
	if stopChClosed(mi) {
		t.Fatal("the retry must revive the held entry on the new client")
	}
}

// A late List of a retired reflector (client-go's pager keeps paging after stopCh)
// is refused instead of going out through its successor's client.
func TestInformerListWatch_RefusesARetiredGeneration(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	client := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, client.dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	client.nextWatch(t)
	retired := pool.informerListWatch(mi, informerErrorCallbacks{generation: mi.resource.Load().generation - 1}, "retired")
	lists := client.lists.Load()
	if _, err := retired.List(metav1.ListOptions{}); err == nil {
		t.Fatal("a retired generation's List must be refused")
	}
	if client.lists.Load() != lists {
		t.Fatal("the refused List reached the client")
	}
}

func TestSwapClusterCredential_RetiresTheOldTransportUntilTheNextWatch(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	oldClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, oldClient.dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	oldWatch := oldClient.nextWatch(t)
	var oldClosed atomic.Int32
	mi.mutex.Lock()
	mi.closeIdle = func() { oldClosed.Add(1) } // the old reflector's private transport
	mi.mutex.Unlock()

	newClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, newClient.dyn)
	if err := pool.SwapClusterCredential(context.Background(), reviveTestCluster); err != nil {
		t.Fatalf("SwapClusterCredential: %v", err)
	}
	if n := oldClosed.Load(); n != 0 {
		t.Fatalf("the old transport was closed %d times while its watch still ran", n)
	}
	oldWatch.Stop()
	newClient.nextWatch(t)
	if !waitFor(t, 5*time.Second, func() bool { return oldClosed.Load() == 1 }) {
		t.Fatalf("the old transport was closed %d times by the next watch, want 1", oldClosed.Load())
	}
	mi.mutex.RLock()
	closeIdle := mi.closeIdle
	mi.mutex.RUnlock()
	closeIdle() // a later stop closes the current transport, not the retired one again
	if n := oldClosed.Load(); n != 1 {
		t.Fatalf("the retired transport was closed %d times, want once", n)
	}
}

func TestCloseIdleAndRetired_ClosesEachRetiredOnceWithoutChaining(t *testing.T) {
	mi := &ManagedInformer{}
	var mu sync.Mutex
	var calls []string
	record := func(name string) func() {
		return func() {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, name)
		}
	}
	mi.retiredCloseIdle = []func(){record("old-1"), record("old-2")}
	current := mi.closeIdleAndRetired(record("current"))
	current()
	current()
	mu.Lock()
	defer mu.Unlock()
	want := []string{"current", "old-1", "old-2", "current"}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	}
}
