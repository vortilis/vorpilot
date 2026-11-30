// limited_source_test.go — Registry.LimitedSource / CanRead / LimitedNamespaces
// — the limited-mode source background readers get.
package access

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func testPool(t *testing.T) *informer.InformerPool {
	t.Helper()
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pool := informer.NewInformerPool(nil, clusterManager, testLogger(t))
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	pool.SetDynamicClientForTesting("c1", dynamicfake.NewSimpleDynamicClient(scheme))
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	return pool
}

func TestLimitedSource_NamespaceSetOverReadableNamespaces(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{})
	registry.SetHints("c1", []string{"team-b", "team-c"})
	source, release, ok, err := registry.LimitedSource(context.Background(), testPool(t), "c1", "pods", podsGVR)
	if err != nil || !ok {
		t.Fatalf("LimitedSource = ok %v err %v, want a limited source", ok, err)
	}
	defer release()
	set := source.(*informer.NamespaceSetInformer)
	deadline := time.Now().Add(3 * time.Second)
	for !equal(set.Namespaces(), []string{"team-a", "team-b"}) {
		if time.Now().After(deadline) {
			t.Fatalf("members = %v, want the readable team-a and team-b", set.Namespaces())
		}
		time.Sleep(20 * time.Millisecond)
	}
	release()
	release() // idempotent
	select {
	case <-set.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("release did not close the set")
	}
}

func TestLimitedSource_ClusterWideRightKeepsTheUsualPath(t *testing.T) {
	cluster := newFakeCluster()
	cluster.clusterWide["list/pods"] = true
	cluster.clusterWide["watch/pods"] = true
	registry, _ := newTestRegistry(t, cluster, Config{})
	if _, _, ok, err := registry.LimitedSource(context.Background(), testPool(t), "c1", "pods", podsGVR); ok || err != nil {
		t.Fatalf("LimitedSource = ok %v err %v, want the cluster-wide path", ok, err)
	}
	var nilRegistry *Registry
	if _, _, ok, _ := nilRegistry.LimitedSource(context.Background(), testPool(t), "c1", "pods", podsGVR); ok {
		t.Fatal("no registry (Server) keeps the cluster-wide path")
	}
}

func TestCanReadAndLimitedNamespaces(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{})
	registry.SetHints("c1", []string{"team-b", "team-c"})
	ctx := context.Background()
	if !registry.CanRead(ctx, "c1", "team-a", podsGVR) || registry.CanRead(ctx, "c1", "team-c", podsGVR) {
		t.Fatal("CanRead must follow the rules: team-a yes, team-c no")
	}
	endpoints := schema.GroupVersionResource{Version: "v1", Resource: "endpoints"}
	if registry.CanRead(ctx, "c1", "team-a", endpoints) {
		t.Fatal("no rule grants endpoints in the fixture")
	}
	namespaces, limited, err := registry.LimitedNamespaces(ctx, "c1", podsGVR)
	if err != nil || !limited || !equal(namespaces, []string{"team-a", "team-b"}) {
		t.Fatalf("LimitedNamespaces = %v limited=%v err=%v", namespaces, limited, err)
	}
	var nilRegistry *Registry
	if nilRegistry.CanRead(ctx, "c1", "team-a", podsGVR) {
		t.Fatal("a nil registry answers false")
	}
	if _, limited, _ := nilRegistry.LimitedNamespaces(ctx, "c1", podsGVR); limited {
		t.Fatal("a nil registry is never limited")
	}
}
