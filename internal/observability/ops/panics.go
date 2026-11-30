// panics.go counts panics a recovery handler caught: a process that keeps
// running after one is still worth an alert.
package ops

import "github.com/prometheus/client_golang/prometheus"

var panicsRecovered = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "scout_panics_recovered_total",
	Help: "Panics caught by a recovery handler, by where it caught them.",
}, []string{"where"})

// CountRecoveredPanic records one panic a recovery handler caught. where is a
// fixed name of the handler (never derived from the panic's value).
func CountRecoveredPanic(where string) {
	panicsRecovered.WithLabelValues(where).Inc()
}
