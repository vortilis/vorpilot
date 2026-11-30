// projection_test.go — projection entries: the reduced
// store, the key no request can reach, the entry state, the listener told
// after InvalidateCluster, and a revive that keeps the projection.
package informer

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

// namesOnly keeps the name and namespace of an object.
func namesOnly(u *unstructured.Unstructured) *unstructured.Unstructured {
	out := &unstructured.Unstructured{Object: map[string]interface{}{}}
	out.SetAPIVersion(u.GetAPIVersion())
	out.SetKind(u.GetKind())
	out.SetName(u.GetName())
	out.SetNamespace(u.GetNamespace())
	return out
}

func createPodWithLabels(t *testing.T, dyn *dynamicfake.FakeDynamicClient, namespace, name string, labels map[string]string) {
	t.Helper()
	pod := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "v1", "kind": "Pod"}}
	pod.SetName(name)
	pod.SetNamespace(namespace)
	pod.SetLabels(labels)
	if _, err := dyn.Resource(podsGVR).Namespace(namespace).Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create pod %s/%s: %v", namespace, name, err)
	}
}

func cachedLabels(t *testing.T, mi *ManagedInformer, key string) map[string]string {
	t.Helper()
	obj, ok := mi.GetCachedObject(key)
	if !ok {
		t.Fatalf("%s not cached", key)
	}
	return obj.(*unstructured.Unstructured).GetLabels()
}

// After a credential swap a projection entry fed a compact object (as
// the protobuf path delivers one) still stores its projected Unstructured — the
// decision lives in the transform, which the swap keeps.
func TestProjection_CompactEventAfterSwapStaysProjected(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	oldClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, oldClient.dyn)
	projection, err := pool.AcquireProjection(context.Background(), reviveTestCluster, "pods", "names", namesOnly)
	if err != nil {
		t.Fatalf("AcquireProjection: %v", err)
	}
	oldWatch := oldClient.nextWatch(t)
	before := swapTestPod("before")
	before.SetLabels(map[string]string{"app": "x"})
	oldWatch.Add(before)
	if !waitFor(t, 5*time.Second, func() bool { return len(projection.ListCachedKeys()) == 1 }) {
		t.Fatal("pod never reached the projection")
	}

	newClient := newSwapTestClient(t)
	pool.SetDynamicClientForTesting(reviveTestCluster, newClient.dyn)
	if err := pool.SwapClusterCredential(context.Background(), reviveTestCluster); err != nil {
		t.Fatalf("SwapClusterCredential: %v", err)
	}
	oldWatch.Stop()
	after := testPod("after") // labels app=a
	compact, err := toCompact(after, corev1.SchemeGroupVersion, false)
	if err != nil {
		t.Fatalf("toCompact: %v", err)
	}
	newClient.nextWatch(t).Add(compact)
	if !waitFor(t, 5*time.Second, func() bool { return len(projection.ListCachedKeys()) == 2 }) {
		t.Fatal("the compact event never reached the projection")
	}
	stored, ok := projection.StoredObjectForTest("default/after")
	if !ok {
		t.Fatal("default/after not stored")
	}
	u, isUnstructured := stored.(*unstructured.Unstructured)
	if !isUnstructured {
		t.Fatalf("projection stores %T, want its projected Unstructured", stored)
	}
	if len(u.GetLabels()) != 0 || u.GetName() != "after" {
		t.Fatalf("not projected: %v", u.Object)
	}
}

func TestAcquireProjection_ReducedStoreOutOfRequestsReach(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPodWithLabels(t, dyn, "team-a", "a1", map[string]string{"app": "web"})

	projection, err := pool.AcquireProjection(context.Background(), reviveTestCluster, "pods", "names", namesOnly)
	if err != nil {
		t.Fatalf("AcquireProjection: %v", err)
	}
	if !waitFor(t, 5*time.Second, projection.HasSynced) {
		t.Fatal("projection never synced")
	}
	if labels := cachedLabels(t, projection, "team-a/a1"); len(labels) != 0 {
		t.Fatalf("projection kept labels %v", labels)
	}
	if again, err := pool.AcquireProjection(context.Background(), reviveTestCluster, "pods", "names", namesOnly); err != nil || again != projection {
		t.Fatalf("a second acquire must share the entry (err=%v)", err)
	}
	_ = pool.ReleaseInformer(projection)

	if _, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods#names", ""); err == nil {
		t.Fatal("a request naming the projection key must be refused")
	}
	full, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	t.Cleanup(func() { _ = pool.ReleaseInformer(full) })
	if full == projection {
		t.Fatal("a request must never share the projection entry")
	}
	if !waitFor(t, 5*time.Second, full.HasSynced) {
		t.Fatal("full informer never synced")
	}
	if labels := cachedLabels(t, full, "team-a/a1"); labels["app"] != "web" {
		t.Fatalf("the ordinary entry lost its labels: %v", labels)
	}
}

func TestAcquireProjection_EntryStateAndInvalidationListener(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	invalidated := make(chan string, 1)
	pool.OnClusterInvalidated(func(cluster string) { invalidated <- cluster })

	projection, err := pool.AcquireProjection(context.Background(), reviveTestCluster, "pods", "names", namesOnly)
	if err != nil {
		t.Fatalf("AcquireProjection: %v", err)
	}
	if current, running := pool.EntryState(projection); !current || !running {
		t.Fatalf("fresh entry state = %v %v", current, running)
	}
	if err := pool.SuspendCluster(reviveTestCluster); err != nil {
		t.Fatal(err)
	}
	if current, running := pool.EntryState(projection); !current || running {
		t.Fatalf("suspended entry state = %v %v, want current and stopped", current, running)
	}
	// Created while the reflector is stopped: the revive's LIST brings it (a
	// fake watch does not replay what lands between LIST and watch).
	createPodWithLabels(t, dyn, "team-a", "a2", map[string]string{"app": "web"})
	pool.ResumeCluster(reviveTestCluster)
	revived, err := pool.AcquireProjection(context.Background(), reviveTestCluster, "pods", "names", namesOnly)
	if err != nil || revived != projection {
		t.Fatalf("re-acquire after resume must revive the same entry (err=%v)", err)
	}
	_ = pool.ReleaseInformer(revived)
	if current, running := pool.EntryState(projection); !current || !running {
		t.Fatalf("revived entry state = %v %v", current, running)
	}
	if !waitFor(t, 5*time.Second, func() bool { _, ok := projection.GetCachedObject("team-a/a2"); return ok }) {
		t.Fatal("revived projection did not receive a new object")
	}
	if labels := cachedLabels(t, projection, "team-a/a2"); len(labels) != 0 {
		t.Fatalf("revive dropped the projection: labels %v", labels)
	}

	if err := pool.InvalidateCluster(reviveTestCluster); err != nil {
		t.Fatal(err)
	}
	select {
	case cluster := <-invalidated:
		if cluster != reviveTestCluster {
			t.Fatalf("listener told %q", cluster)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the invalidation listener was not told")
	}
	if current, _ := pool.EntryState(projection); current {
		t.Fatal("an invalidated entry is no longer current")
	}
}
