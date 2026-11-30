// Package metrics - Prometheus metrics for ActionService operations.
package metrics

import "github.com/prometheus/client_golang/prometheus"

// Phase7Metrics holds the metrics for ActionService operations.
type Phase7Metrics struct {
	GetManifestTotal         *prometheus.CounterVec
	GetManifestDuration      *prometheus.HistogramVec
	GetManifestErrorsTotal   *prometheus.CounterVec
	ApplyManifestTotal       *prometheus.CounterVec
	ApplyManifestDuration    *prometheus.HistogramVec
	ApplyManifestErrorsTotal *prometheus.CounterVec
	PatchResourceTotal       *prometheus.CounterVec
	PatchResourceDuration    *prometheus.HistogramVec
	PatchResourceErrorsTotal *prometheus.CounterVec
	BulkDeleteTotal          *prometheus.CounterVec
	BulkDeleteDuration       *prometheus.HistogramVec
	BulkDeleteTargetsTotal   *prometheus.CounterVec
	BulkDeleteErrorsTotal    *prometheus.CounterVec
	BulkLabelTotal           *prometheus.CounterVec
	BulkLabelDuration        *prometheus.HistogramVec
	BulkLabelTargetsTotal    *prometheus.CounterVec
	BulkLabelErrorsTotal     *prometheus.CounterVec
	BulkLabelOperationsTotal *prometheus.CounterVec
	WorkloadScaleTotal       *prometheus.CounterVec
	WorkloadScaleDuration    *prometheus.HistogramVec
	WorkloadScaleTargets     *prometheus.CounterVec
	WorkloadScaleErrors      *prometheus.CounterVec
	WorkloadRestartTotal     *prometheus.CounterVec
	WorkloadRestartDuration  *prometheus.HistogramVec
	WorkloadRestartTargets   *prometheus.CounterVec
	WorkloadRestartErrors    *prometheus.CounterVec
	WorkloadSetImageTotal    *prometheus.CounterVec
	WorkloadSetImageDuration *prometheus.HistogramVec
	WorkloadSetImageTargets  *prometheus.CounterVec
	WorkloadSetImageErrors   *prometheus.CounterVec
	WorkloadSetEnvTotal      *prometheus.CounterVec
	WorkloadSetEnvDuration   *prometheus.HistogramVec
	WorkloadSetEnvTargets    *prometheus.CounterVec
	WorkloadSetEnvErrors     *prometheus.CounterVec
	WorkloadSuspendTotal     *prometheus.CounterVec
	WorkloadSuspendDuration  *prometheus.HistogramVec
	WorkloadSuspendTargets   *prometheus.CounterVec
	WorkloadSuspendErrors    *prometheus.CounterVec
	WorkloadResumeTotal      *prometheus.CounterVec
	WorkloadResumeDuration   *prometheus.HistogramVec
	WorkloadResumeTargets    *prometheus.CounterVec
	WorkloadResumeErrors     *prometheus.CounterVec
}

// NewPhase7Metrics creates the ActionService metrics.
func NewPhase7Metrics(namespace string) *Phase7Metrics {
	shortBuckets := []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1.0}
	applyBuckets := []float64{0.01, 0.05, 0.1, 0.5, 1.0, 2.0, 5.0}
	bulkBuckets := []float64{0.1, 0.5, 1.0, 2.0, 5.0, 10.0, 30.0}
	m := &Phase7Metrics{}
	m.GetManifestTotal = actionCounter(namespace, "action_get_manifest_total", "Total number of GetManifest requests", []string{"target_cluster", "resource_type", "format", "export", "status"})
	m.GetManifestDuration = actionHistogram(namespace, "action_get_manifest_duration_seconds", "Duration of GetManifest operations in seconds", shortBuckets, []string{"target_cluster", "resource_type", "format"})
	m.GetManifestErrorsTotal = actionCounter(namespace, "action_get_manifest_errors_total", "Total number of GetManifest errors", []string{"target_cluster", "resource_type", "error_type"})
	m.ApplyManifestTotal = actionCounter(namespace, "action_apply_manifest_total", "Total number of ApplyManifest requests", []string{"target_cluster", "dry_run", "force", "status"})
	m.ApplyManifestDuration = actionHistogram(namespace, "action_apply_manifest_duration_seconds", "Duration of ApplyManifest operations in seconds", applyBuckets, []string{"target_cluster", "dry_run"})
	m.ApplyManifestErrorsTotal = actionCounter(namespace, "action_apply_manifest_errors_total", "Total number of ApplyManifest errors", []string{"target_cluster", "error_type"})
	m.PatchResourceTotal = actionCounter(namespace, "action_patch_resource_total", "Total number of PatchResource requests", []string{"target_cluster", "patch_type", "dry_run", "status"})
	m.PatchResourceDuration = actionHistogram(namespace, "action_patch_resource_duration_seconds", "Duration of PatchResource operations in seconds", applyBuckets, []string{"target_cluster", "patch_type"})
	m.PatchResourceErrorsTotal = actionCounter(namespace, "action_patch_resource_errors_total", "Total number of PatchResource errors", []string{"target_cluster", "error_type"})
	m.BulkDeleteTotal = actionCounter(namespace, "action_bulk_delete_total", "Total number of BulkDelete requests", []string{"target_cluster", "resource_type", "selector_type", "status"})
	m.BulkDeleteDuration = actionHistogram(namespace, "action_bulk_delete_duration_seconds", "Duration of BulkDelete operations in seconds", bulkBuckets, []string{"target_cluster", "resource_type", "selector_type"})
	m.BulkDeleteTargetsTotal = actionCounter(namespace, "action_bulk_delete_targets_total", "Total number of resources targeted by BulkDelete operations", []string{"target_cluster", "resource_type", "result"})
	m.BulkDeleteErrorsTotal = actionCounter(namespace, "action_bulk_delete_errors_total", "Total number of BulkDelete errors", []string{"target_cluster", "resource_type", "error_type"})
	m.BulkLabelTotal = actionCounter(namespace, "action_bulk_label_total", "Total number of BulkLabel requests", []string{"target_cluster", "resource_type", "selector_type", "status"})
	m.BulkLabelDuration = actionHistogram(namespace, "action_bulk_label_duration_seconds", "Duration of BulkLabel operations in seconds", bulkBuckets, []string{"target_cluster", "resource_type", "selector_type"})
	m.BulkLabelTargetsTotal = actionCounter(namespace, "action_bulk_label_targets_total", "Total number of resources targeted by BulkLabel operations", []string{"target_cluster", "resource_type", "result"})
	m.BulkLabelErrorsTotal = actionCounter(namespace, "action_bulk_label_errors_total", "Total number of BulkLabel errors", []string{"target_cluster", "resource_type", "error_type"})
	m.BulkLabelOperationsTotal = actionCounter(namespace, "action_bulk_label_operations_total", "Total number of label operations (add/remove) performed", []string{"target_cluster", "resource_type", "operation"})
	initWorkloadActionMetrics(m, namespace, bulkBuckets)
	return m
}

func initWorkloadActionMetrics(m *Phase7Metrics, namespace string, buckets []float64) {
	m.WorkloadScaleTotal = actionCounter(namespace, "workload_scale_total", "Total number of workload scale operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadScaleDuration = actionHistogram(namespace, "workload_scale_duration_seconds", "Duration of workload scale operations in seconds", buckets, []string{"target_cluster", "workload_type"})
	m.WorkloadScaleTargets = actionCounter(namespace, "workload_scale_targets_total", "Total number of workloads targeted by scale operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadScaleErrors = actionCounter(namespace, "workload_scale_errors_total", "Total number of workload scale errors", []string{"target_cluster", "workload_type", "error_type"})
	m.WorkloadRestartTotal = actionCounter(namespace, "workload_restart_total", "Total number of workload restart operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadRestartDuration = actionHistogram(namespace, "workload_restart_duration_seconds", "Duration of workload restart operations in seconds", buckets, []string{"target_cluster", "workload_type"})
	m.WorkloadRestartTargets = actionCounter(namespace, "workload_restart_targets_total", "Total number of workloads targeted by restart operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadRestartErrors = actionCounter(namespace, "workload_restart_errors_total", "Total number of workload restart errors", []string{"target_cluster", "workload_type", "error_type"})
	m.WorkloadSetImageTotal = actionCounter(namespace, "workload_set_image_total", "Total number of workload set image operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadSetImageDuration = actionHistogram(namespace, "workload_set_image_duration_seconds", "Duration of workload set image operations in seconds", buckets, []string{"target_cluster", "workload_type"})
	m.WorkloadSetImageTargets = actionCounter(namespace, "workload_set_image_targets_total", "Total number of workloads targeted by set image operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadSetImageErrors = actionCounter(namespace, "workload_set_image_errors_total", "Total number of workload set image errors", []string{"target_cluster", "workload_type", "error_type"})
	m.WorkloadSetEnvTotal = actionCounter(namespace, "workload_set_env_total", "Total number of workload set env operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadSetEnvDuration = actionHistogram(namespace, "workload_set_env_duration_seconds", "Duration of workload set env operations in seconds", buckets, []string{"target_cluster", "workload_type"})
	m.WorkloadSetEnvTargets = actionCounter(namespace, "workload_set_env_targets_total", "Total number of workloads targeted by set env operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadSetEnvErrors = actionCounter(namespace, "workload_set_env_errors_total", "Total number of workload set env errors", []string{"target_cluster", "workload_type", "error_type"})
	m.WorkloadSuspendTotal = actionCounter(namespace, "workload_suspend_total", "Total number of workload suspend operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadSuspendDuration = actionHistogram(namespace, "workload_suspend_duration_seconds", "Duration of workload suspend operations in seconds", buckets, []string{"target_cluster", "workload_type"})
	m.WorkloadSuspendTargets = actionCounter(namespace, "workload_suspend_targets_total", "Total number of workloads targeted by suspend operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadSuspendErrors = actionCounter(namespace, "workload_suspend_errors_total", "Total number of workload suspend errors", []string{"target_cluster", "workload_type", "error_type"})
	m.WorkloadResumeTotal = actionCounter(namespace, "workload_resume_total", "Total number of workload resume operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadResumeDuration = actionHistogram(namespace, "workload_resume_duration_seconds", "Duration of workload resume operations in seconds", buckets, []string{"target_cluster", "workload_type"})
	m.WorkloadResumeTargets = actionCounter(namespace, "workload_resume_targets_total", "Total number of workloads targeted by resume operations", []string{"target_cluster", "workload_type", "status"})
	m.WorkloadResumeErrors = actionCounter(namespace, "workload_resume_errors_total", "Total number of workload resume errors", []string{"target_cluster", "workload_type", "error_type"})
}

func actionCounter(namespace, name, help string, labels []string) *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: name, Help: help}, labels)
}

func actionHistogram(namespace, name, help string, buckets []float64, labels []string) *prometheus.HistogramVec {
	return prometheus.NewHistogramVec(
		prometheus.HistogramOpts{Namespace: namespace, Name: name, Help: help, Buckets: buckets}, labels,
	)
}

// Register registers all ActionService metrics in the Prometheus registry.
func (m *Phase7Metrics) Register(registry *prometheus.Registry) error {
	collectors := []prometheus.Collector{
		m.GetManifestTotal, m.GetManifestDuration, m.GetManifestErrorsTotal,
		m.ApplyManifestTotal, m.ApplyManifestDuration, m.ApplyManifestErrorsTotal,
		m.PatchResourceTotal, m.PatchResourceDuration, m.PatchResourceErrorsTotal,
		m.BulkDeleteTotal, m.BulkDeleteDuration, m.BulkDeleteTargetsTotal, m.BulkDeleteErrorsTotal,
		m.BulkLabelTotal, m.BulkLabelDuration, m.BulkLabelTargetsTotal, m.BulkLabelErrorsTotal,
		m.BulkLabelOperationsTotal,
		m.WorkloadScaleTotal, m.WorkloadScaleDuration, m.WorkloadScaleTargets, m.WorkloadScaleErrors,
		m.WorkloadRestartTotal, m.WorkloadRestartDuration, m.WorkloadRestartTargets, m.WorkloadRestartErrors,
		m.WorkloadSetImageTotal, m.WorkloadSetImageDuration, m.WorkloadSetImageTargets, m.WorkloadSetImageErrors,
		m.WorkloadSetEnvTotal, m.WorkloadSetEnvDuration, m.WorkloadSetEnvTargets, m.WorkloadSetEnvErrors,
		m.WorkloadSuspendTotal, m.WorkloadSuspendDuration, m.WorkloadSuspendTargets, m.WorkloadSuspendErrors,
		m.WorkloadResumeTotal, m.WorkloadResumeDuration, m.WorkloadResumeTargets, m.WorkloadResumeErrors,
	}
	for _, collector := range collectors {
		if err := registry.Register(collector); err != nil {
			return err
		}
	}
	return nil
}
