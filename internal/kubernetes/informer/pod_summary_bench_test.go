// pod_summary_bench_test.go — the memory a pod summary holds, and
// what computing one costs.
//
//   - held: bytes retained per summary of a realistic pod (two containers with
//     cpu and memory requests and a memory limit) — the price of keeping it
//     beside the compact pod;
//
//   - compute: one summary from the stored bytes (decode + PodRequests +
//     PodLimits + sums + owner), what a recalculation paid per pod per pass
//     before the summary and now pays once per version.
//
//     go test ./internal/kubernetes/informer/ -bench=PodSummary -benchmem -run='^$' -count=5
package informer

import (
	"runtime"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func BenchmarkPodSummary(b *testing.B) {
	stored, err := toCompact(bridgeBenchPod(), corev1.SchemeGroupVersion, true)
	if err != nil {
		b.Fatal(err)
	}

	b.Run("held", func(b *testing.B) {
		const n = 2000
		pod := podFrom(stored)
		for i := 0; i < b.N; i++ {
			held := make([]*PodSummary, n)
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			for j := range held {
				held[j] = newPodSummary(pod)
			}
			runtime.GC()
			runtime.ReadMemStats(&after)
			b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/n, "B/summary")
			runtime.KeepAlive(held)
		}
	})

	b.Run("compute", func(b *testing.B) {
		copies := freshCopies([]*compactObject{stored}, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSink = copies[i].podSummary()
		}
	})
}
