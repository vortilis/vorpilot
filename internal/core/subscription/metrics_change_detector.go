// Package subscription - MetricsChangeDetector detects significant metrics changes
//
// MetricsChangeDetector:
// - Tracks changes of pod usage metrics (>5% threshold)
// - Implements debouncing (30 seconds minimum interval between updates)
// - Generates METRICS_UPDATE events on significant changes
// - Memory efficient: ~200 bytes per pod (20000 pods = ~4MB)
//
// Main methods:
// - CheckAndEstablishBaseline() - checks whether a METRICS_UPDATE must be sent
// - RecordSent() - records a metrics send (establishes the baseline)
// - Clear() - clears the state (on METRICS_DEGRADED)
//
// Change Detection Algorithm:
// 1. Get the current metrics from the poll
// 2. Get the last sent metrics from the cache (the lastSentMetrics map)
// 3. If last sent does NOT exist → return true (must send)
// 4. Compute the delta:
//   - cpu_delta = abs(current.cpu - last.cpu) / last.cpu * 100
//   - mem_delta = abs(current.memory - last.memory) / last.memory * 100
//
// 5. If cpu_delta > 5% OR mem_delta > 5%:
//   - Check debounce (last update < 30 seconds ago?) → skip
//   - Return true (should send METRICS_UPDATE)
//
// The baseline is established in 3 places (NOT in CheckAndEstablishBaseline!):
// 1. PodEnricher.Enrich() — on successful enrichment (bulk sync/ADDED/MODIFIED)
// 2. handleMetricsPolled() — after a METRICS_UPDATE send
// 3. onMetricsRestoredForSubscription() — on METRICS_RESTORED
//
// This is critical for the "bulk without metrics" scenario:
// - Bulk sync WITHOUT metrics → RecordSent is NOT called → NO baseline
// - The poll gets metrics → CheckAndEstablishBaseline sees !exists → return true
// - METRICS_UPDATE is sent → handleMetricsPolled() → RecordSent establishes the baseline
//
// Thread-safety:
// - Safe for concurrent calls (an RWMutex protects the maps)
// - Atomic operations are not needed (a mutex is used)
package subscription

import (
	"sync"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	// DefaultChangeThreshold - the metrics change threshold for generating METRICS_UPDATE
	// 5% = 0.05
	DefaultChangeThreshold = 0.05

	// DefaultDebounceInterval - the minimum interval between METRICS_UPDATE for one pod
	DefaultDebounceInterval = 30 * time.Second
)

// MetricsSnapshot is a snapshot of the metrics of one pod.
// Used for comparison with the current metrics.
type MetricsSnapshot struct {
	// CPU usage in milliCPU (for fast comparison)
	CPUMilliValue int64

	// Memory usage in bytes (for fast comparison)
	MemoryBytes int64

	// Timestamp when these metrics were measured
	MeasuredAt time.Time
}

// MetricsChangeDetector tracks metrics changes and generates METRICS_UPDATE events.
type MetricsChangeDetector struct {
	// lastSentMetrics - map[podUID]MetricsSnapshot
	// Holds the last sent metrics of each pod
	lastSentMetrics map[string]*MetricsSnapshot

	// lastUpdateTime - map[podUID]time.Time
	// Holds the time of the last METRICS_UPDATE send, for debouncing
	lastUpdateTime map[string]time.Time

	// mu - protects the maps (concurrent access)
	mu sync.RWMutex

	// logger
	logger *logpkg.Logger

	// changeThreshold - the change threshold (default: 0.05 = 5%)
	changeThreshold float64

	// debounceInterval - the minimum interval between updates (default: 30s)
	debounceInterval time.Duration
}

// NewMetricsChangeDetector creates a new MetricsChangeDetector.
func NewMetricsChangeDetector(logger *logpkg.Logger) *MetricsChangeDetector {
	return &MetricsChangeDetector{
		lastSentMetrics:  make(map[string]*MetricsSnapshot),
		lastUpdateTime:   make(map[string]time.Time),
		logger:           logger,
		changeThreshold:  DefaultChangeThreshold,
		debounceInterval: DefaultDebounceInterval,
	}
}

// CheckAndEstablishBaseline checks whether a METRICS_UPDATE must be sent for a pod.
//
// ⚠️ IMPORTANT: this method does NOT establish the baseline automatically!
// The baseline is established separately through RecordSent() in 3 places:
// 1. PodEnricher.Enrich() — on successful enrichment with metrics
// 2. handleMetricsPolled() — after a successful METRICS_UPDATE send
// 3. onMetricsRestoredForSubscription() — on METRICS_RESTORED
//
// Returns:
// - true: if there is NO baseline (the first time, the metrics must be sent)
// - true: if the change is >5% AND >30s passed since the last update
// - false: if there IS a baseline AND the change is <5% OR debounce is active
//
// Parameters:
//   - podKey: the pod key in the form "namespace/name" (NOT the UID!)
//     The Metrics-server API does not fill UID in PodMetrics.
//   - currentMetrics: the current metrics from PodMetrics
//
// Thread-safe (RWMutex read lock only)
func (d *MetricsChangeDetector) CheckAndEstablishBaseline(
	podKey string,
	currentMetrics *metricsv1beta1.PodMetrics,
) bool {
	// Extract the aggregated values from currentMetrics
	var currentCPU int64
	var currentMemory int64

	for _, container := range currentMetrics.Containers {
		if cpu := container.Usage.Cpu(); cpu != nil {
			currentCPU += cpu.MilliValue()
		}
		if memory := container.Usage.Memory(); memory != nil {
			currentMemory += memory.Value()
		}
	}

	// Acquire the read lock to check lastSent
	d.mu.RLock()
	lastSent, exists := d.lastSentMetrics[podKey]
	lastUpdateTime, hasUpdateTime := d.lastUpdateTime[podKey]
	d.mu.RUnlock()

	// No lastSent - the baseline is not established.
	// This means the bulk sync was WITHOUT metrics (the poller cache was empty)
	// or this is a new pod after the bulk sync.
	//
	// In this case a METRICS_UPDATE must be sent so the client gets the metrics.
	// The baseline is established in handleMetricsPolled() after a successful send.
	if !exists {
		d.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"podKey": podKey,
		}).Debug("No baseline for pod - will send METRICS_UPDATE")

		return true // Send METRICS_UPDATE, the baseline is established after the send
	}

	// Debouncing check - if the last update was <30s ago, skip
	if hasUpdateTime {
		elapsed := time.Since(lastUpdateTime)
		if elapsed < d.debounceInterval {
			d.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"podKey":   podKey,
				"elapsed":  elapsed,
				"debounce": d.debounceInterval,
			}).Debug("Debounce active - skipping METRICS_UPDATE")
			return false
		}
	}

	// Calculate delta percentage
	cpuDelta := calculateDeltaPercent(currentCPU, lastSent.CPUMilliValue)
	memDelta := calculateDeltaPercent(currentMemory, lastSent.MemoryBytes)

	// Check if change exceeds threshold
	exceedsThreshold := cpuDelta > d.changeThreshold || memDelta > d.changeThreshold

	if exceedsThreshold {
		d.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"podKey":     podKey,
			"cpuDelta":   cpuDelta * 100, // Convert to percentage for logging
			"memDelta":   memDelta * 100,
			"threshold":  d.changeThreshold * 100,
			"currentCPU": currentCPU,
			"lastCPU":    lastSent.CPUMilliValue,
			"currentMem": currentMemory,
			"lastMem":    lastSent.MemoryBytes,
		}).Debug("Significant metrics change detected - will send METRICS_UPDATE")
	}

	return exceedsThreshold
}

// RecordSent records a metrics send for a pod.
// It updates lastSentMetrics and lastUpdateTime.
//
// Parameters:
// - podKey: the pod key in the form "namespace/name" (NOT the UID!)
// - podMetrics: the pod metrics
//
// Thread-safe (write lock)
func (d *MetricsChangeDetector) RecordSent(
	podKey string,
	podMetrics *metricsv1beta1.PodMetrics,
) {
	// Aggregate current metrics
	var currentCPU int64
	var currentMemory int64

	for _, container := range podMetrics.Containers {
		if cpu := container.Usage.Cpu(); cpu != nil {
			currentCPU += cpu.MilliValue()
		}
		if memory := container.Usage.Memory(); memory != nil {
			currentMemory += memory.Value()
		}
	}

	// Create snapshot
	snapshot := &MetricsSnapshot{
		CPUMilliValue: currentCPU,
		MemoryBytes:   currentMemory,
		MeasuredAt:    podMetrics.Timestamp.Time,
	}

	// Update state (write lock)
	d.mu.Lock()
	d.lastSentMetrics[podKey] = snapshot
	d.lastUpdateTime[podKey] = time.Now()
	d.mu.Unlock()

	d.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"podKey":     podKey,
		"cpu":        currentCPU,
		"memory":     currentMemory,
		"measuredAt": podMetrics.Timestamp.Time,
	}).Debug("Recorded sent metrics for pod")
}

// RemovePod removes a pod from tracking when the pod is deleted.
//
// Parameters:
// - podKey: the pod key in the form "namespace/name" (NOT the UID!)
//
// Thread-safe (write lock)
func (d *MetricsChangeDetector) RemovePod(podKey string) {
	d.mu.Lock()
	delete(d.lastSentMetrics, podKey)
	delete(d.lastUpdateTime, podKey)
	d.mu.Unlock()

	d.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"podKey": podKey,
	}).Debug("Removed pod from metrics change detector")
}

// Clear clears the whole detector state.
// Used on METRICS_DEGRADED (metrics-server is unavailable).
// Thread-safe (write lock)
func (d *MetricsChangeDetector) Clear() {
	d.mu.Lock()
	prevCount := len(d.lastSentMetrics)
	d.lastSentMetrics = make(map[string]*MetricsSnapshot)
	d.lastUpdateTime = make(map[string]time.Time)
	d.mu.Unlock()

	d.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"clearedPods": prevCount,
	}).Info("Cleared metrics change detector state (METRICS_DEGRADED)")
}

// GetTrackedPodsCount returns the number of tracked pods.
// Used for observability and debugging.
// Thread-safe (read lock)
func (d *MetricsChangeDetector) GetTrackedPodsCount() int {
	d.mu.RLock()
	count := len(d.lastSentMetrics)
	d.mu.RUnlock()
	return count
}

// calculateDeltaPercent computes the percentage change.
// Returns: delta as fraction (0.15 = 15% change)
//
// Formula: |current - last| / last
//
// Edge cases:
// - last == 0: return 1.0 (100% change) if current != 0
// - current == last: return 0.0 (no change)
func calculateDeltaPercent(current, last int64) float64 {
	// Edge case: last was zero
	if last == 0 {
		if current == 0 {
			return 0.0 // No change
		}
		// Changed from 0 to non-zero -> 100% change
		return 1.0
	}

	// Calculate absolute difference
	var diff int64
	if current > last {
		diff = current - last
	} else {
		diff = last - current
	}

	// Return as fraction
	return float64(diff) / float64(last)
}
