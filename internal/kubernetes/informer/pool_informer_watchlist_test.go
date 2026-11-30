// pool_informer_watchlist_test.go — a pool informer fills its cache with a
// LIST through its ListFunc, not with a streaming list: client-go
// 0.35+ streams by default, and kubefeatures turns that off for now.
package informer

import (
	"context"
	"testing"
	"time"

	clienttesting "k8s.io/client-go/testing"
)

func TestPoolInformer_InitialListGoesThroughListFunc(t *testing.T) {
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
		t.Fatal("the listed pod is not cached")
	}

	var first clienttesting.Action
	for _, action := range dyn.Actions() {
		if action.GetResource().Resource == "pods" && (action.GetVerb() == "list" || action.GetVerb() == "watch") {
			first = action
			break
		}
	}
	if first == nil || first.GetVerb() != "list" {
		t.Fatalf("the reflector's first request = %v, want a list", first)
	}
}
