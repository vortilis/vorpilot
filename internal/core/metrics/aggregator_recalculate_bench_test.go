// Package metrics - aggregator_recalculate_bench_test.go
//
// Benchmarks of the per-poll metrics hot path over the compact informer cache
// Per pod metric, every poll, the aggregators need the pod's node
// (node usage, affected nodes) and phase (namespace usage). A cache field read
// per (node, pod metric) decoded a whole compact pod each time; one placements
// map per poll (informer.PodPlacements) decoded every pod once, and now
// reads each compact pod's recorded placement without decoding. The
// pass below is the whole per-poll cost at N pods × nodes. Before that change
// (M-series Mac, N=5000): 8.79 MB and 70k allocs per pass, both.
// The fixtures are JSON-compact pods; production pods are protobuf, whose
// decode the "before" figure would show cheaper — the placement read does not
// depend on the format.
//
// Re-run after any change to the cache or the metrics hot path:
//
//	go test ./internal/core/metrics/ -bench=. -benchmem -run=^$
package metrics

import (
	"fmt"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func fabricatePods(n int) []interface{} {
	out := make([]interface{}, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]interface{}{
				"name":      fmt.Sprintf("p-%d", i),
				"namespace": "ns",
			},
			"spec": map[string]interface{}{
				"nodeName": fmt.Sprintf("node-%d", i%50),
			},
			"status": map[string]interface{}{
				"phase": "Running",
			},
		}})
	}
	return out
}

func fabricatePodMetrics(n int) []*metricsv1beta1.PodMetrics {
	out := make([]*metricsv1beta1.PodMetrics, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, &metricsv1beta1.PodMetrics{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("p-%d", i), Namespace: "ns"},
		})
	}
	return out
}

// BenchmarkPollPass_NodeUsage is one poll of the node aggregator at N pods on
// 50 nodes: one placements map, the affected-node scan, and every node's
// filter over the pod metrics — no cache read per (node, pod metric).
func BenchmarkPollPass_NodeUsage(b *testing.B) {
	const N = 5000
	mi := informer.NewTestManagedInformer(fabricatePods(N))
	pms := fabricatePodMetrics(N)

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		placements := informer.PodPlacements(mi)
		affected := affectedMetricNodes(pms, nil, placements)
		for nodeName := range affected {
			for _, pm := range pms {
				_ = placements[pm.Namespace+"/"+pm.Name].NodeName == nodeName
			}
		}
	}
}

// BenchmarkPollPass_NamespacePhases is the namespace usage filter at N pods:
// one placements map per pass.
func BenchmarkPollPass_NamespacePhases(b *testing.B) {
	const N = 5000
	mi := informer.NewTestManagedInformer(fabricatePods(N))
	pms := fabricatePodMetrics(N)

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		placements := informer.PodPlacements(mi)
		for _, pm := range pms {
			_ = includePodUsage(pm, placements)
		}
	}
}

// BenchmarkListCachedKeys_Nodes documents the allocation of the ListCachedKeys migration.
// Target: ~N × (pointer + string header) ≈ N × 24 B for a slice of strings
// backed by existing store strings. For N=200: < ~5000 B/op.
func BenchmarkListCachedKeys_Nodes(b *testing.B) {
	const N = 200
	nodes := make([]interface{}, 0, N)
	for i := 0; i < N; i++ {
		nodes = append(nodes, &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Node",
			"metadata": map[string]interface{}{"name": fmt.Sprintf("node-%d", i)},
		}})
	}
	mi := informer.NewTestManagedInformer(nodes)

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		_ = mi.ListCachedKeys()
	}
}
