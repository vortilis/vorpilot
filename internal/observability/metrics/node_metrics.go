// Package metrics - Prometheus metrics for Node operations
//
// Metrics for monitoring:
// - CORDON operations (mark node as unschedulable)
// - UNCORDON operations (remove unschedulable from node)
// - DRAIN operations (safely evict all pods from node)
//
// The metrics include:
// - Operation counters (total, success, failed)
// - Operation latency (duration histograms)
// - Counters of affected nodes (targets)
// - Error counters by type
// - Gauge for schedulability status
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Phase9Metrics holds the metrics for Node operations.
type Phase9Metrics struct {
	// Node operations - general metrics
	NodeOperationsTotal   *prometheus.CounterVec   // Total number of node operations
	NodeOperationDuration *prometheus.HistogramVec // Node operation latency
	NodeTargetsTotal      *prometheus.CounterVec   // Number of affected nodes
	NodeOperationErrors   *prometheus.CounterVec   // Operation errors

	// Node state gauge
	NodeSchedulable *prometheus.GaugeVec // Schedulability status (1=schedulable, 0=unschedulable)

	// DRAIN-specific metrics
	DrainPodsEvicted   *prometheus.CounterVec   // Number of evicted pods (by status)
	DrainDuration      *prometheus.HistogramVec // Drain operation latency
	DrainPDBViolations *prometheus.CounterVec   // PodDisruptionBudget violations
	DrainTimeouts      *prometheus.CounterVec   // Drain timeouts
}

// NewPhase9Metrics creates the Node operation metrics.
func NewPhase9Metrics(namespace string) *Phase9Metrics {
	return &Phase9Metrics{
		// scout_node_operations_total - total number of node operations
		NodeOperationsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "node_operations_total",
				Help:      "Total number of node operations",
			},
			[]string{"target_cluster", "action", "status"}, // action: "cordon", "uncordon", "drain"; status: "success", "partial", "error"
		),

		// scout_node_operation_duration_seconds - node operation latency
		NodeOperationDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "node_operation_duration_seconds",
				Help:      "Duration of node operations in seconds",
				Buckets:   []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60}, // Up to 60 seconds (drain can be slow)
			},
			[]string{"target_cluster", "action"}, // action: "cordon", "uncordon", "drain"
		),

		// scout_node_targets_total - number of affected nodes
		NodeTargetsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "node_targets_total",
				Help:      "Total number of nodes targeted by operations",
			},
			[]string{"target_cluster", "action", "status"}, // status: "successful", "failed"
		),

		// scout_node_operation_errors_total - operation errors
		NodeOperationErrors: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "node_operation_errors_total",
				Help:      "Total number of node operation errors",
			},
			[]string{"target_cluster", "action", "error_type"}, // error_type: "not_found", "permission_denied", "internal", "timeout"
		),

		// scout_node_schedulable - schedulability status
		// 1 = schedulable (node can accept new pods)
		// 0 = unschedulable (node is cordoned)
		NodeSchedulable: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: namespace,
				Name:      "node_schedulable",
				Help:      "Node schedulability status (1=schedulable, 0=unschedulable)",
			},
			[]string{"target_cluster", "node_name"},
		),

		// DRAIN-specific metrics

		// scout_drain_pods_evicted_total - number of evicted pods
		DrainPodsEvicted: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "drain_pods_evicted_total",
				Help:      "Total number of pods evicted during drain operations",
			},
			[]string{"target_cluster", "node", "status"}, // status: "success", "failed"
		),

		// scout_drain_duration_seconds - drain operation latency (per node)
		DrainDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "drain_duration_seconds",
				Help:      "Duration of drain operations per node in seconds",
				Buckets:   []float64{1, 5, 10, 30, 60, 120, 300}, // Up to 5 minutes (drain can be slow)
			},
			[]string{"target_cluster"},
		),

		// scout_drain_pdb_violations_total - PodDisruptionBudget violations
		DrainPDBViolations: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "drain_pdb_violations_total",
				Help:      "Total number of PodDisruptionBudget violations during drain",
			},
			[]string{"target_cluster", "namespace"},
		),

		// scout_drain_timeouts_total - drain timeouts
		DrainTimeouts: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "drain_timeouts_total",
				Help:      "Total number of drain operation timeouts",
			},
			[]string{"target_cluster"},
		),
	}
}

// Register registers all Node operation metrics in the Prometheus registry.
func (m *Phase9Metrics) Register(registry *prometheus.Registry) error {
	collectors := []prometheus.Collector{
		m.NodeOperationsTotal,
		m.NodeOperationDuration,
		m.NodeTargetsTotal,
		m.NodeOperationErrors,
		m.NodeSchedulable,
		// DRAIN-specific metrics
		m.DrainPodsEvicted,
		m.DrainDuration,
		m.DrainPDBViolations,
		m.DrainTimeouts,
	}

	for _, collector := range collectors {
		if err := registry.Register(collector); err != nil {
			return err
		}
	}

	return nil
}
