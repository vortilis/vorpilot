// bulk_perf_test.go — a bulk sync pass counts its walked, sent and
// skipped objects.
package subscription

import (
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/observability/perf"
)

func TestCountBulkSync(t *testing.T) {
	passes := perf.BulkSyncPasses.WithLabelValues("perftest")
	sent := perf.BulkSyncObjects.WithLabelValues("perftest", "sent")
	skipped := perf.BulkSyncObjects.WithLabelValues("perftest", "skipped")
	p0, s0, k0 := perf.Value(passes), perf.Value(sent), perf.Value(skipped)

	countBulkSync("perftest", 10, 7, time.Millisecond)

	if got := perf.Value(passes) - p0; got != 1 {
		t.Fatalf("passes = %v, want 1", got)
	}
	if got := perf.Value(sent) - s0; got != 7 {
		t.Fatalf("sent = %v, want 7", got)
	}
	if got := perf.Value(skipped) - k0; got != 3 {
		t.Fatalf("skipped = %v, want 3", got)
	}
}
