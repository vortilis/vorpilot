// Package operations provides metrics recording helpers for workload operations.
//
// This file contains helper methods for recording Prometheus metrics
// in a consistent way across all workload operations (SCALE, RESTART,
// SET_IMAGE, SET_ENV, SUSPEND, RESUME).
package operations

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/observability/metrics"
)

// workloadMetricsRecorder encapsulates metrics recording for a single workload operation.
type workloadMetricsRecorder struct {
	metrics       *metrics.Phase7Metrics
	clusterId     string
	workloadType  string
	operationType string // "scale", "restart", "set_image", "set_env", "suspend", "resume"
	startTime     time.Time
}

// operationVectors are the four metric vectors of one workload operation.
type operationVectors struct {
	total    *prometheus.CounterVec
	duration *prometheus.HistogramVec
	targets  *prometheus.CounterVec
	errors   *prometheus.CounterVec
}

// newMetricsRecorder creates a metrics recorder for a workload operation.
//
// Parameters:
//   - wh: WorkloadHandler with metrics
//   - req: Workload action request
//   - operationType: Type of operation ("scale", "restart", "set_image", "set_env", "suspend", "resume")
//
// Returns:
//   - *workloadMetricsRecorder: Metrics recorder (may have nil metrics if not available)
func (wh *WorkloadHandler) newMetricsRecorder(
	req *pbv1.WorkloadActionRequest,
	operationType string,
) *workloadMetricsRecorder {
	recorder := &workloadMetricsRecorder{
		clusterId:     req.ClusterId,
		workloadType:  req.WorkloadType.String(),
		operationType: operationType,
		startTime:     time.Now(),
	}

	// Type assert metrics
	if wh.metrics != nil {
		if m, ok := wh.metrics.(*metrics.Phase7Metrics); ok {
			recorder.metrics = m
		}
	}

	return recorder
}

// vectors are the recorder's operation's metric vectors; false when there
// are no metrics or the operation has none.
func (r *workloadMetricsRecorder) vectors() (operationVectors, bool) {
	if r.metrics == nil {
		return operationVectors{}, false
	}
	m := r.metrics
	switch r.operationType {
	case "scale":
		return operationVectors{m.WorkloadScaleTotal, m.WorkloadScaleDuration, m.WorkloadScaleTargets, m.WorkloadScaleErrors}, true
	case "restart":
		return operationVectors{m.WorkloadRestartTotal, m.WorkloadRestartDuration, m.WorkloadRestartTargets, m.WorkloadRestartErrors}, true
	case "set_image":
		return operationVectors{m.WorkloadSetImageTotal, m.WorkloadSetImageDuration, m.WorkloadSetImageTargets, m.WorkloadSetImageErrors}, true
	case "set_env":
		return operationVectors{m.WorkloadSetEnvTotal, m.WorkloadSetEnvDuration, m.WorkloadSetEnvTargets, m.WorkloadSetEnvErrors}, true
	case "suspend":
		return operationVectors{m.WorkloadSuspendTotal, m.WorkloadSuspendDuration, m.WorkloadSuspendTargets, m.WorkloadSuspendErrors}, true
	case "resume":
		return operationVectors{m.WorkloadResumeTotal, m.WorkloadResumeDuration, m.WorkloadResumeTargets, m.WorkloadResumeErrors}, true
	default:
		return operationVectors{}, false
	}
}

// recordTargetSuccess records successful processing of a target workload.
func (r *workloadMetricsRecorder) recordTargetSuccess() {
	if v, ok := r.vectors(); ok {
		v.targets.WithLabelValues(r.clusterId, r.workloadType, "successful").Inc()
	}
}

// recordTargetFailure records failed processing of a target workload.
//
// Parameters:
//   - errorType: Type of error (e.g., "scale_failed", "patch_failed", "not_found")
func (r *workloadMetricsRecorder) recordTargetFailure(errorType string) {
	if v, ok := r.vectors(); ok {
		v.targets.WithLabelValues(r.clusterId, r.workloadType, "failed").Inc()
		v.errors.WithLabelValues(r.clusterId, r.workloadType, errorType).Inc()
	}
}

// recordOperationComplete records completion of the entire operation.
//
// Parameters:
//   - successful: Number of successfully processed workloads
//   - failed: Number of failed workloads
func (r *workloadMetricsRecorder) recordOperationComplete(successful, failed int) {
	v, ok := r.vectors()
	if !ok {
		return
	}

	// Determine overall status
	status := "success"
	if failed > 0 && successful == 0 {
		status = "error"
	} else if failed > 0 {
		status = "partial"
	}

	v.total.WithLabelValues(r.clusterId, r.workloadType, status).Inc()
	v.duration.WithLabelValues(r.clusterId, r.workloadType).Observe(time.Since(r.startTime).Seconds())
}
