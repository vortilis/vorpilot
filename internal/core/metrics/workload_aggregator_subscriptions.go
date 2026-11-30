// Package metrics - workload_aggregator_subscriptions.go
//
// Workload-level debounce and callback broadcasting for WorkloadMetricsAggregator.
// Independent debounce timer (not shared with MetricsAggregator or NamespaceMetricsAggregator).
package metrics

import (
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// scheduleWorkloadRecalculate adds workload to pending set, resets debounce timer.
// Sliding window: timer resets on each call within the interval.
func (a *WorkloadMetricsAggregator) scheduleWorkloadRecalculate(workloadKey string) {
	a.debounceMutex.Lock()
	defer a.debounceMutex.Unlock()

	a.pendingWorkloads[workloadKey] = struct{}{}

	if a.workloadDebounceTimer != nil {
		a.workloadDebounceTimer.Stop()
	}
	a.workloadDebounceTimer = time.AfterFunc(a.config.DebounceInterval, func() {
		a.flushPendingWorkloadRecalculates()
	})
}

// flushPendingWorkloadRecalculates processes all pending workloads in single pass.
// Called when debounce timer fires.
// Critical: snapshot-and-clear semantics — events arriving during recalculation
// are captured in the fresh pending set for the next debounce cycle.
func (a *WorkloadMetricsAggregator) flushPendingWorkloadRecalculates() {
	// Guard: exit early during Stop() teardown
	if !a.started.Load() {
		return
	}

	// Snapshot and clear under lock
	a.debounceMutex.Lock()
	if len(a.pendingWorkloads) == 0 {
		a.debounceMutex.Unlock()
		return
	}
	snapshot := a.pendingWorkloads
	a.pendingWorkloads = make(map[string]struct{})
	a.workloadDebounceTimer = nil
	a.debounceMutex.Unlock()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   a.config.ClusterName,
		"workloads": len(snapshot),
	}).Debug("WorkloadAggregator: flushing pending workload recalculates")

	// Recalculate without holding lock
	a.recalculateWorkloadsFromPendingSet(snapshot)
}

// broadcastWorkloadUpdate notifies external consumer of workload change.
// Copy-then-release pattern: callback reference copied under RLock, invoked after unlock.
func (a *WorkloadMetricsAggregator) broadcastWorkloadUpdate(workloadKey string) {
	a.subMutex.RLock()
	fn := a.onWorkloadMetricsChanged
	a.subMutex.RUnlock()

	if fn != nil {
		fn(workloadKey)
	}
}

// --- Callback registration (single-slot — safe, only one enricher per aggregator) ---

// SetOnWorkloadMetricsChanged sets the callback for workload metrics changes.
func (a *WorkloadMetricsAggregator) SetOnWorkloadMetricsChanged(fn func(string)) {
	a.subMutex.Lock()
	defer a.subMutex.Unlock()
	a.onWorkloadMetricsChanged = fn
}

// SetOnMetricsError sets the callback for metrics errors.
func (a *WorkloadMetricsAggregator) SetOnMetricsError(fn func(error)) {
	a.subMutex.Lock()
	defer a.subMutex.Unlock()
	a.onMetricsError = fn
}

// SetOnMetricsRecovery sets the callback for metrics recovery.
func (a *WorkloadMetricsAggregator) SetOnMetricsRecovery(fn func()) {
	a.subMutex.Lock()
	defer a.subMutex.Unlock()
	a.onMetricsRecovery = fn
}

// ClearCallbacks nils all three callbacks under lock.
func (a *WorkloadMetricsAggregator) ClearCallbacks() {
	a.subMutex.Lock()
	defer a.subMutex.Unlock()
	a.onWorkloadMetricsChanged = nil
	a.onMetricsError = nil
	a.onMetricsRecovery = nil
}
