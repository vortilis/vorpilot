// object_informer_test.go — GetOrCreateObject keys an entry
// by the object's name and sends metadata.name=<name> to the API server on every
// LIST and WATCH, also after a revive; it is a different entry from the
// namespace informer and shares GetOrCreate's refCount.
package informer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	clienttesting "k8s.io/client-go/testing"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// selectorRecorder records the field selector of every pods LIST and WATCH.
type selectorRecorder struct {
	mu      sync.Mutex
	lists   []string
	watches []string
}

func (r *selectorRecorder) last() (list, watch string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lists) > 0 {
		list = r.lists[len(r.lists)-1]
	}
	if len(r.watches) > 0 {
		watch = r.watches[len(r.watches)-1]
	}
	return list, watch
}

func (r *selectorRecorder) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.lists), len(r.watches)
}

func TestGetOrCreateObject_SendsTheNameToTheAPIServer(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	rec := &selectorRecorder{}
	dyn.PrependReactor("list", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		rec.mu.Lock()
		rec.lists = append(rec.lists, action.(clienttesting.ListAction).GetListRestrictions().Fields.String())
		rec.mu.Unlock()
		return false, nil, nil
	})
	dyn.PrependWatchReactor("pods", func(action clienttesting.Action) (bool, watch.Interface, error) {
		rec.mu.Lock()
		rec.watches = append(rec.watches, action.(clienttesting.WatchAction).GetWatchRestrictions().Fields.String())
		rec.mu.Unlock()
		return false, nil, nil
	})
	createPod(t, dyn, "default", "a")
	createPod(t, dyn, "default", "b")

	ctx := context.Background()
	mi, err := pool.GetOrCreateObject(ctx, reviveTestCluster, "pods", "default", "a")
	if err != nil {
		t.Fatalf("GetOrCreateObject: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { l, w := rec.counts(); return l > 0 && w > 0 }) {
		t.Fatal("no LIST and WATCH")
	}
	if list, watch := rec.last(); list != "metadata.name=a" || watch != "metadata.name=a" {
		t.Fatalf("LIST %q, WATCH %q: want metadata.name=a on both", list, watch)
	}

	// A different entry from the namespace informer, with its own key.
	whole, err := pool.GetOrCreate(ctx, reviveTestCluster, "pods", "default")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if whole == mi || mi.GetKey() == whole.GetKey() {
		t.Fatalf("object entry %q must differ from namespace entry %q", mi.GetKey(), whole.GetKey())
	}
	again, err := pool.GetOrCreateObject(ctx, reviveTestCluster, "pods", "default", "a")
	if err != nil || again != mi || mi.GetRefCount() != 2 {
		t.Fatalf("second GetOrCreateObject: same entry %v, refCount %d, err %v", again == mi, mi.GetRefCount(), err)
	}

	// A revive rebuilds the reflector from mi: the name still goes out.
	lists, _ := rec.counts()
	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreateObject(ctx, reviveTestCluster, "pods", "default", "a"); err != nil {
		t.Fatalf("revive: %v", err)
	}
	// Both entries revive; the namespace entry's LIST (no selector) may come
	// first, so wait for the object entry's own.
	revivedLists := func() []string {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return append([]string(nil), rec.lists[lists:]...)
	}
	if !waitFor(t, 5*time.Second, func() bool {
		for _, selector := range revivedLists() {
			if selector == "metadata.name=a" {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("revived LISTs %q: none carries metadata.name=a", revivedLists())
	}
	for _, selector := range revivedLists() {
		if selector != "metadata.name=a" && selector != "" {
			t.Fatalf("revived LIST selector %q", selector)
		}
	}

	if _, err := pool.GetOrCreateObject(ctx, reviveTestCluster, "pods", "default", ""); err == nil {
		t.Fatal("an empty name must be refused")
	}
}

// A credential swap rebinds the client only: the next WATCH, on the new
// client, still carries the name.
func TestGetOrCreateObject_SelectorSurvivesCredentialSwap(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	oldClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, oldClient.dyn)
	if _, err := pool.GetOrCreateObject(context.Background(), reviveTestCluster, "pods", "default", "a"); err != nil {
		t.Fatalf("GetOrCreateObject: %v", err)
	}
	oldWatch := oldClient.nextWatch(t)

	newClient := newSwapTestClient(t)
	var selector string
	newClient.dyn.PrependWatchReactor("pods", func(action clienttesting.Action) (bool, watch.Interface, error) {
		selector = action.(clienttesting.WatchAction).GetWatchRestrictions().Fields.String()
		return false, nil, nil
	})
	pool.SetDynamicClientForTesting(reviveTestCluster, newClient.dyn)
	if err := pool.SwapClusterCredential(context.Background(), reviveTestCluster); err != nil {
		t.Fatalf("SwapClusterCredential: %v", err)
	}
	oldWatch.Stop()
	newClient.nextWatch(t)
	if selector != "metadata.name=a" {
		t.Fatalf("WATCH after the swap carries %q, want metadata.name=a", selector)
	}
}

// The visibility gate refuses a hidden caller before any entry or probe.
func TestGetOrCreateObject_VisibilityGate(t *testing.T) {
	pool, gate := newGatedPool(t, "prod")
	mi, err := pool.GetOrCreateObject(gateUserCtx(), "prod", "pods", "default", "a")
	if err != nil {
		t.Fatalf("visible caller: %v", err)
	}
	gate.set(clusteraccess.OutcomeInvisible)
	if _, err := pool.GetOrCreateObject(gateUserCtx(), "prod", "pods", "default", "a"); !errors.Is(err, kubernetes.ErrClusterContextNotFound) {
		t.Fatalf("hidden caller: %v, want the absent-context chain", err)
	}
	if refs := mi.GetRefCount(); refs != 1 {
		t.Fatalf("a refusal took a reference: refCount %d", refs)
	}
}

func TestObjectProbeVerdict(t *testing.T) {
	gr := schema.GroupResource{Group: "example.com", Resource: "widgets"}
	for name, c := range map[string]struct {
		err              error
		supported, known bool
	}{
		"served":           {nil, true, true},
		"selector refused": {apierrors.NewBadRequest(`field label not supported: metadata.name`), false, true},
		"forbidden":        {apierrors.NewForbidden(gr, "", errors.New("no")), true, false},
		"server down":      {errors.New("connection refused"), true, false},
	} {
		supported, known := objectProbeVerdict(c.err)
		if supported != c.supported || known != c.known {
			t.Errorf("%s: (%v, %v), want (%v, %v)", name, supported, known, c.supported, c.known)
		}
	}
}
