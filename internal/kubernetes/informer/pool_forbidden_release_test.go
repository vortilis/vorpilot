// pool_forbidden_release_test.go pins that an informer RBAC refuses is
// stopped as soon as its last reference goes — asynchronously, so a release made
// inside the error broadcast (which holds reviveMu) cannot deadlock — and a
// late stop never touches a newer entry under the same key.
package informer

import (
	"context"
	"errors"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// rbacDenial is the apiserver authorizer's 403 for a named user: request-local
// since S0, so it takes the ordinary error path (errorState, OnError).
func rbacDenial() error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "",
		errors.New(`User "system:serviceaccount:team-a:limited" cannot list resource "pods" in API group "" in the namespace "team-c"`))
}

func refuseList(dyn *dynamicfake.FakeDynamicClient, err error) {
	dyn.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
}

func waitInError(t *testing.T, mi *ManagedInformer) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !mi.IsInError() {
		if time.Now().After(deadline) {
			t.Fatal("informer never entered its error episode")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitGone(t *testing.T, pool *InformerPool, key string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := pool.informers.Load(key); !ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("informer %s still in the pool: a Forbidden informer must stop at its last release", key)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRelease_ForbiddenInformerStopsAtOnce(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	refuseList(dyn, rbacDenial())
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "team-c")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	waitInError(t, mi)
	if !mi.lastErrorIsForbidden() {
		t.Fatalf("precondition: last error should be Forbidden, got %v", mi.errorState.lastError)
	}

	if err := pool.ReleaseInformer(mi); err != nil {
		t.Fatalf("ReleaseInformer: %v", err)
	}
	waitGone(t, pool, mi.GetKey())
	if !stopChClosed(mi) {
		t.Fatal("the stopped informer's reflector is still running")
	}
}

func TestRelease_OtherErrorKeepsTTL(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	refuseList(dyn, apierrors.NewInternalError(errors.New("etcd hiccup")))
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "team-c")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	waitInError(t, mi)

	if err := pool.ReleaseInformer(mi); err != nil {
		t.Fatalf("ReleaseInformer: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, ok := pool.informers.Load(mi.GetKey()); !ok {
		t.Fatal("a non-RBAC error must keep the ordinary TTL, not stop at once")
	}
	if mi.GetStatus() != STALE {
		t.Fatalf("status = %v, want STALE (TTL armed)", mi.GetStatus())
	}
}

// A new acquisition racing the asynchronous stop ends with a live informer
// under the key whichever goroutine wins.
func TestRelease_ForbiddenStopRacesNewAcquisition(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	refuseList(dyn, rbacDenial())
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "team-c")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	waitInError(t, mi)

	if err := pool.ReleaseInformer(mi); err != nil {
		t.Fatalf("ReleaseInformer: %v", err)
	}
	again, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "team-c")
	if err != nil {
		t.Fatalf("GetOrCreate again: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	value, ok := pool.informers.Load(again.GetKey())
	if !ok || value.(*ManagedInformer) != again {
		t.Fatal("the informer acquired after the release must stay in the pool")
	}
	if got := again.GetRefCount(); got != 1 {
		t.Fatalf("refCount = %d, want 1", got)
	}
}

// R2c: releasing the last reference from inside OnError — the broadcast holds
// the informer's reviveMu for a classified error — must not deadlock.
func TestRelease_FromOnErrorDoesNotDeadlock(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	refuseList(dyn, rbacDenial())
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "team-c")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}

	released := make(chan struct{})
	handler := newMockErrorAwareHandler()
	handler.errorCallbackFunc = func(error) {
		select {
		case <-released:
		default:
			_ = pool.ReleaseInformer(mi)
			close(released)
		}
	}
	if _, err := mi.AddEventHandlerWithRegistration(handler); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}

	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("OnError never ran")
	}
	waitGone(t, pool, mi.GetKey())
}

// A late TTL of a removed informer leaves the entry that replaced it alone.
func TestExecuteTTL_SkipsReplacedEntry(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	old, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "default")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if err := pool.InvalidateCluster(reviveTestCluster); err != nil {
		t.Fatalf("InvalidateCluster: %v", err)
	}
	fresh, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "default")
	if err != nil {
		t.Fatalf("GetOrCreate after invalidation: %v", err)
	}
	if err := pool.ReleaseInformer(fresh); err != nil {
		t.Fatalf("ReleaseInformer: %v", err)
	}

	pool.executeTTL(old, old.GetKey())

	value, ok := pool.informers.Load(fresh.GetKey())
	if !ok || value.(*ManagedInformer) != fresh {
		t.Fatal("a late TTL of the replaced informer removed the fresh entry")
	}
}
