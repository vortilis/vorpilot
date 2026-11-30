// Package metrics provides Prometheus metrics for CronJob and File Copy operations.
//
// This file implements metrics collection for:
// - CronJob operations (SUSPEND, RESUME, TRIGGER)
// - File copy operations (DOWNLOAD, UPLOAD) - Week 3-4
//
// Metrics:
// - scout_cronjob_operations_total: Total number of CronJob operations
// - scout_cronjob_duration_seconds: Duration of CronJob operations
// - scout_cronjob_targets_total: Number of CronJobs targeted by operations
// - scout_cronjob_errors_total: Total number of CronJob operation errors
// - scout_cronjob_trigger_jobs_created: Number of Jobs created via TRIGGER
//
// Labels:
// - cluster: Kubernetes cluster ID
// - action: Operation type (SUSPEND, RESUME, TRIGGER)
// - status: Operation result (success, failed)
// - error_type: Type of error (if applicable)
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Phase10Metrics contains Prometheus metrics for CronJob and File Copy operations.
type Phase10Metrics struct {
	// CronJob operations
	cronJobOperationsTotal *prometheus.CounterVec
	cronJobDuration        *prometheus.HistogramVec
	cronJobTargets         *prometheus.CounterVec
	cronJobErrors          *prometheus.CounterVec
	cronJobTriggeredJobs   *prometheus.CounterVec

	// File Copy operations (Week 3-4)
	fileCopyBytesTotal *prometheus.CounterVec
	fileCopyDuration   *prometheus.HistogramVec
	fileCopyErrors     *prometheus.CounterVec
}

// NewPhase10Metrics creates a new Phase10Metrics instance.
func NewPhase10Metrics() *Phase10Metrics {
	return &Phase10Metrics{
		// scout_cronjob_operations_total - total number of CronJob operations
		cronJobOperationsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "scout_cronjob_operations_total",
				Help: "Total number of CronJob operations (SUSPEND, RESUME, TRIGGER)",
			},
			[]string{"target_cluster", "action", "status"},
		),

		// scout_cronjob_duration_seconds - latency of CronJob operations
		cronJobDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "scout_cronjob_duration_seconds",
				Help:    "Duration of CronJob operations in seconds",
				Buckets: []float64{0.1, 0.5, 1, 2, 5, 10, 30},
			},
			[]string{"target_cluster", "action"},
		),

		// scout_cronjob_targets_total - number of CronJobs targeted
		cronJobTargets: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "scout_cronjob_targets_total",
				Help: "Total number of CronJobs targeted by operations",
			},
			[]string{"target_cluster", "action", "status"},
		),

		// scout_cronjob_errors_total - errors in CronJob operations
		cronJobErrors: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "scout_cronjob_errors_total",
				Help: "Total number of CronJob operation errors",
			},
			[]string{"target_cluster", "action", "error_type"},
		),

		// scout_cronjob_trigger_jobs_created - Jobs created via TRIGGER
		cronJobTriggeredJobs: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "scout_cronjob_trigger_jobs_created",
				Help: "Total number of Jobs created via CronJob TRIGGER operation",
			},
			[]string{"target_cluster", "cronjob_name"},
		),

		// File Copy operations (Week 3-4)
		fileCopyBytesTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "scout_file_copy_bytes_total",
				Help: "Total number of bytes transferred via file copy operations",
			},
			[]string{"target_cluster", "operation"}, // operation: download, upload
		),

		fileCopyDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "scout_file_copy_duration_seconds",
				Help:    "Duration of file copy operations in seconds",
				Buckets: []float64{0.1, 0.5, 1, 5, 10, 30, 60},
			},
			[]string{"target_cluster", "operation"},
		),

		fileCopyErrors: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "scout_file_copy_errors_total",
				Help: "Total number of file copy operation errors",
			},
			[]string{"target_cluster", "operation", "error_type"},
		),
	}
}

// Register registers all CronJob and File Copy metrics with the provided registry.
func (m *Phase10Metrics) Register(registry *prometheus.Registry) error {
	collectors := []prometheus.Collector{
		m.cronJobOperationsTotal,
		m.cronJobDuration,
		m.cronJobTargets,
		m.cronJobErrors,
		m.cronJobTriggeredJobs,
		m.fileCopyBytesTotal,
		m.fileCopyDuration,
		m.fileCopyErrors,
	}

	for _, collector := range collectors {
		if err := registry.Register(collector); err != nil {
			return err
		}
	}

	return nil
}

// RecordCronJobOperation records a CronJob operation.
//
// Parameters:
//   - cluster: Kubernetes cluster ID
//   - action: Operation type (SUSPEND, RESUME, TRIGGER)
//   - status: Operation result (success, failed)
func (m *Phase10Metrics) RecordCronJobOperation(cluster, action, status string) {
	m.cronJobOperationsTotal.WithLabelValues(cluster, action, status).Inc()
}

// RecordCronJobDuration records the duration of a CronJob operation.
//
// Parameters:
//   - cluster: Kubernetes cluster ID
//   - action: Operation type
//   - duration: Operation duration in seconds
func (m *Phase10Metrics) RecordCronJobDuration(cluster, action string, duration float64) {
	m.cronJobDuration.WithLabelValues(cluster, action).Observe(duration)
}

// RecordCronJobTargets records the number of CronJobs targeted.
//
// Parameters:
//   - cluster: Kubernetes cluster ID
//   - action: Operation type
//   - status: Result status (success, failed)
//   - count: Number of targets
func (m *Phase10Metrics) RecordCronJobTargets(cluster, action, status string, count int) {
	m.cronJobTargets.WithLabelValues(cluster, action, status).Add(float64(count))
}

// RecordCronJobError records a CronJob operation error.
//
// Parameters:
//   - cluster: Kubernetes cluster ID
//   - action: Operation type
//   - errorType: Type of error (not_found, permission_denied, invalid, etc.)
func (m *Phase10Metrics) RecordCronJobError(cluster, action, errorType string) {
	m.cronJobErrors.WithLabelValues(cluster, action, errorType).Inc()
}

// RecordTriggeredJob records a Job created via TRIGGER operation.
//
// Parameters:
//   - cluster: Kubernetes cluster ID
//   - cronJobName: Name of the source CronJob
func (m *Phase10Metrics) RecordTriggeredJob(cluster, cronJobName string) {
	m.cronJobTriggeredJobs.WithLabelValues(cluster, cronJobName).Inc()
}

// RecordFileCopyBytes records bytes transferred via file copy. (Week 3-4)
func (m *Phase10Metrics) RecordFileCopyBytes(cluster, operation string, bytes int64) {
	m.fileCopyBytesTotal.WithLabelValues(cluster, operation).Add(float64(bytes))
}

// RecordFileCopyDuration records file copy duration. (Week 3-4)
func (m *Phase10Metrics) RecordFileCopyDuration(cluster, operation string, duration float64) {
	m.fileCopyDuration.WithLabelValues(cluster, operation).Observe(duration)
}

// RecordFileCopyError records a file copy error. (Week 3-4)
func (m *Phase10Metrics) RecordFileCopyError(cluster, operation, errorType string) {
	m.fileCopyErrors.WithLabelValues(cluster, operation, errorType).Inc()
}
