// value.go — reading a counter without prometheus/testutil, which would pull
// extra modules into go.mod only for tests.
package perf

import (
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// Value reads a counter's current value (for tests and diagnostics).
func Value(c prometheus.Counter) float64 {
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		return 0
	}
	return m.GetCounter().GetValue()
}
