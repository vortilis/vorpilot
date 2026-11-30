// namespace_metrics_enricher_limited_test.go — the namespace
// metrics enricher's ResourceQuota source on a limited Desktop (a namespace set
// with a one-shot release) and the metrics enrichers a limited subscription
// takes. The test cluster has no discovery and resourcequotas is not in the
// static GVR table, so the set's members cannot attach here; which namespaces
// it serves is the scope's answer (scope_test.go) and the live check's.
package subscription

import (
	"context"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func TestNamespaceMetricsEnricher_LimitedQuotaSourceIsANamespaceSet(t *testing.T) {
	f := newScopeFixture(t, true)
	enricher := NewNamespaceMetricsEnricher(context.Background(), nil, f.pool, f.sm.logger)
	enricher.SetAccessRegistry(f.registry)
	t.Cleanup(enricher.Stop)

	source, release, err := enricher.acquireQuotaSource(context.Background(), scopeTestCluster)
	if err != nil {
		t.Fatal(err)
	}
	set, ok := source.(*informer.NamespaceSetInformer)
	if !ok {
		t.Fatalf("source = %T, want a namespace set for a user without cluster-wide quotas", source)
	}
	if mi := f.pool.Peek(scopeTestCluster, "resourcequotas", "", ""); mi != nil {
		t.Fatal("a cluster-wide quota informer was created for a limited user")
	}
	release()
	release()
	select {
	case <-set.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("release did not close the quota namespace set")
	}
}

// A limited namespaces stream takes the namespace metrics enricher and a
// limited workload subscription the workload one: both read through the
// registry's limited sources, so neither is cluster-wide.
func TestScopeMode_LimitedSubscriptionsTakeMetricsEnrichers(t *testing.T) {
	f := newScopeFixture(t, true)
	f.sm.namespaceMetricsEnricher = NewNamespaceMetricsEnricher(f.sm.ctx, nil, f.pool, f.sm.logger)
	f.sm.workloadMetricsEnricher = NewWorkloadMetricsEnricher(f.sm.ctx, nil, f.sm.logger)

	namespaces, _ := f.subscribe(t, "namespaces", "")
	if !namespaces.hasNamespaceMetricsEnricher {
		t.Fatal("a limited namespaces stream did not take the namespace metrics enricher")
	}
	deployments, _ := f.subscribe(t, "deployments", "")
	if _, ok := boundSourceOf(t, deployments).(*informer.NamespaceSetInformer); !ok {
		t.Fatal("deployments should be served by a namespace set")
	}
	if !deployments.hasWorkloadMetricsEnricher {
		t.Fatal("a limited workload subscription did not take the workload metrics enricher")
	}
	nodes, _ := f.subscribe(t, "nodes", "")
	if nodes.hasNodeMetricsEnricher {
		t.Fatal("a refused nodes stream must not take the cluster-wide node metrics enricher")
	}
}

// A user who may list nodes but not pods across the cluster gets the nodes
// table without the node metrics aggregator (it reads every pod); on Server
// nothing changes.
func TestScopeMode_NodeMetricsNeedClusterWidePods(t *testing.T) {
	for _, tc := range []struct {
		name    string
		desktop bool
		want    bool
	}{
		{"limited desktop", true, false},
		{"server", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScopeFixture(t, tc.desktop)
			f.sm.nodeMetricsEnricher = NewNodeMetricsEnricher(f.sm.ctx, nil, f.sm.logger)
			request := SubscribeRequest{ClusterName: scopeTestCluster, ResourceType: "nodes"}
			subscription := f.sm.newSubscription(request, &lockedStream{ctx: context.Background()})
			t.Cleanup(subscription.cancel)

			f.sm.acquireSubscriptionEnrichers(request, subscription)
			if subscription.hasNodeMetricsEnricher != tc.want {
				t.Fatalf("hasNodeMetricsEnricher = %v, want %v", subscription.hasNodeMetricsEnricher, tc.want)
			}
		})
	}
}
