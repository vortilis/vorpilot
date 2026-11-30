// pool_release_informer_test.go pins ReleaseInformer: a release
// names the very informer acquired, so a stale holder cannot decrement the
// fresh entry that took the same key after an invalidation.
package informer

import (
	"context"
	"testing"
	"time"
)

func TestReleaseInformer_ReleasesTheAcquiredEntry(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "default")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if _, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "default"); err != nil {
		t.Fatalf("second GetOrCreate: %v", err)
	}
	if err := pool.ReleaseInformer(mi); err != nil {
		t.Fatalf("ReleaseInformer: %v", err)
	}
	if got := mi.GetRefCount(); got != 1 {
		t.Fatalf("refCount = %d, want 1", got)
	}
}

func TestReleaseInformer_StaleHolderLeavesFreshEntry(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	stale, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "default")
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
	if fresh == stale {
		t.Fatal("precondition: invalidation must leave a fresh informer under the key")
	}

	if err := pool.ReleaseInformer(stale); err == nil {
		t.Fatal("releasing an informer the pool no longer holds must report it")
	}
	if got := fresh.GetRefCount(); got != 1 {
		t.Fatalf("fresh refCount = %d after a stale release, want 1", got)
	}
}

func TestReleaseInformer_Nil(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	if err := pool.ReleaseInformer(nil); err != nil {
		t.Fatalf("ReleaseInformer(nil) = %v, want nil", err)
	}
}

func TestManagedInformer_GetCachedObject(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "default", "p1")
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "default")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if !mi.WaitForCacheSync(context.Background(), 5*time.Second) {
		t.Fatal("cache did not sync")
	}
	if _, ok := mi.GetCachedObject("default/p1"); !ok {
		t.Fatal("GetCachedObject missed a cached pod")
	}
	if _, ok := mi.GetCachedObject("default/absent"); ok {
		t.Fatal("GetCachedObject found an absent pod")
	}
}
