// bulk_perf.go — performance counters of subscription bulk sync.
package subscription

import (
	"time"

	"vortilis.com/vorpilot/internal/observability/perf"
)

// countBulkSync records one completed bulk sync pass: the cached objects it
// walked, how many it sent (the rest were filtered out), and — with level B on —
// how long it took.
func countBulkSync(resourceType string, total, sent int, duration time.Duration) {
	perf.BulkSyncPasses.WithLabelValues(resourceType).Inc()
	perf.BulkSyncObjects.WithLabelValues(resourceType, "sent").Add(float64(sent))
	if skipped := total - sent; skipped > 0 {
		perf.BulkSyncObjects.WithLabelValues(resourceType, "skipped").Add(float64(skipped))
	}
	if perf.Detail() {
		perf.BulkSyncDuration.WithLabelValues(resourceType).Observe(duration.Seconds())
	}
}
