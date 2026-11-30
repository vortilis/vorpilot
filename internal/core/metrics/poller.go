// Package metrics - poller.go
//
// Implements MetricsPoller - the component that polls the metrics.k8s.io API.
//
// The Metrics API (PodMetrics/NodeMetrics) does not support watch (List only),
// so using informers leads to "watch is not supported" errors.
// The poller uses periodic List requests with an adaptive interval.
//
// Key capabilities:
// - Adaptive polling: the interval changes with activity (10-60 sec)
// - Batch processing: parallel PodMetrics + NodeMetrics requests
// - Graceful degradation: stops automatically when the API is unavailable
// - Prometheus metrics: monitoring of poll operations
//
// Methods:
// - Start: starts the polling loop
// - Stop: graceful stop
// - GetStatus: current poller status
//
// Thread-safety: all public methods are thread-safe
package metrics

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsclientset "k8s.io/metrics/pkg/client/clientset/versioned"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PollerStatus represents the poller status
type PollerStatus int32

const (
	// PollerStatusStopped - the poller is stopped
	PollerStatusStopped PollerStatus = iota
	// PollerStatusRunning - the poller is active
	PollerStatusRunning
	// PollerStatusDegraded - the poller runs with errors
	PollerStatusDegraded
)

// String returns the string representation of the status
func (s PollerStatus) String() string {
	switch s {
	case PollerStatusStopped:
		return "stopped"
	case PollerStatusRunning:
		return "running"
	case PollerStatusDegraded:
		return "degraded"
	default:
		return "unknown"
	}
}

// PollerConfig is the MetricsPoller configuration
type PollerConfig struct {
	// ClusterName - cluster name
	ClusterName string

	// BaseInterval - base polling interval (default 30 sec)
	BaseInterval time.Duration

	// FastInterval - fast interval when changes are detected (default 10 sec)
	FastInterval time.Duration

	// SlowInterval - slow interval when stable (default 60 sec)
	SlowInterval time.Duration

	// ChangeThreshold - change threshold for switching to fast mode (default 5%)
	ChangeThreshold float64

	// StableWindowSize - number of polls without changes for slow mode (default 5)
	StableWindowSize int

	// PollTimeout - timeout of a single poll request (default 10 sec)
	PollTimeout time.Duration

	// PodNamespaces (Desktop only; nil elsewhere) says where pod
	// metrics may be read when the kubeconfig user may not list them across the
	// cluster: limited=true → poll those namespaces instead, and treat refused
	// node metrics as none (not asked again for nodeMetricsRefusalTTL). err →
	// skip the round, the last snapshot stays. Filled in by MetricsPollerPool.
	PodNamespaces func(ctx context.Context) (namespaces []string, limited bool, err error)
}

// limitedPollConcurrency bounds the per-namespace pod-metrics lists of one
// limited poll (up to 50 namespaces within PollTimeout).
const limitedPollConcurrency = 8

// nodeMetricsRefusalTTL: after node metrics are refused in limited mode, they
// are not asked again for this long (permissions change rarely; one request per
// round would be a refusal each time).
const nodeMetricsRefusalTTL = 5 * time.Minute

// DefaultPollerConfig returns the default configuration
func DefaultPollerConfig(clusterName string) *PollerConfig {
	return &PollerConfig{
		ClusterName:      clusterName,
		BaseInterval:     60 * time.Second,  // Normal mode: once a minute
		FastInterval:     30 * time.Second,  // On changes: every 30 sec
		SlowInterval:     120 * time.Second, // Stable cluster: every 2 minutes
		ChangeThreshold:  0.05,              // 5%
		StableWindowSize: 3,                 // 3 polls without changes for slow mode
		PollTimeout:      10 * time.Second,
	}
}

// pollerErrorState tracks the polling error state (Hybrid Resilience Pattern)
//
// Used to track the first error and the recovery:
// - Notify on FIRST error → ERROR event
// - Auto-recovery → RECONNECTED event + full resync
//
// Thread-safe: protected by MetricsPoller.mutex
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
type pollerErrorState struct {
	// isInError - true if the poller is in an error state
	// Set to true on the first poll error
	// Reset to false on the first successful poll after an error
	isInError bool

	// firstErrorTime - time of the first poll error
	// Used to compute the error duration
	// Reset on successful recovery
	firstErrorTime time.Time

	// lastError - the last poll error
	// Passed to the error callbacks
	// Updated on every error
	lastError error

	// errorCount - number of consecutive errors
	// Incremented on every error
	// Reset on a successful poll
	errorCount int
}

// MetricsPoller runs periodic polling of the metrics API
type MetricsPoller struct {
	// config - poller configuration
	config *PollerConfig

	// logger - structured logger
	logger *logpkg.Logger

	// clusterManager - cluster manager used to get the metrics client
	// IMPORTANT: the client is NOT cached in the poller, it is obtained fresh on every poll
	// through GetMetricsClient → GetRestConfigForContext → NewForConfig. ClientPool
	// is not involved — this is critical for token-rotation resilience: every poll takes
	// current credentials from a fresh build.
	clusterManager *kubernetes.ClusterManager

	// entry - reference to the PollerEntry used to update the shared cache and callbacks
	// Replaces the aggregator reference to decouple from MetricsAggregator
	entry *PollerEntry

	// status - current poller status
	status atomic.Int32

	// currentInterval - current polling interval
	currentInterval atomic.Int64 // time.Duration as int64

	// nodeMetricsRefusedUntil (unix nanos): limited mode skips node metrics
	// until then after a refusal
	nodeMetricsRefusedUntil atomic.Int64

	// ctx - context for graceful shutdown
	ctx context.Context

	// cancel - context cancel function
	cancel context.CancelFunc

	// stopCh - channel that stops the polling loop
	stopCh chan struct{}

	// stoppedCh - channel that signals a full stop
	stoppedCh chan struct{}

	// kickCh - external trigger for an immediate fast poll.
	// INVARIANT: SET-ONCE — created once in NewMetricsPoller as a stable
	// reference and NEVER recreated or reassigned. A buffer of size 1 and a
	// non-blocking send (select default in Kick) rule out a field race (not an
	// atomic.Bool + unlocked read) and blocking of the sender.
	// Drained/dropped in pollingLoop on Stop() (stopCh/ctx.Done win).
	kickCh chan struct{}

	// mutex - guards the mutable fields
	mutex sync.RWMutex

	// lastPodMetricsCount - number of PodMetrics in the last poll
	lastPodMetricsCount int

	// lastNodeMetricsCount - number of NodeMetrics in the last poll
	lastNodeMetricsCount int

	// stableCounter - counter of polls without changes
	stableCounter int

	// pollCount - total number of poll operations (for metrics)
	pollCount atomic.Uint64

	// errorCount - number of errors (for metrics)
	errorCount atomic.Uint64

	// lastPollTime - time of the last poll (for metrics)
	lastPollTime atomic.Int64 // Unix timestamp

	// errorState - error state for the Hybrid Resilience Pattern
	// Protected by mutex
	// Resilience - WatchAggregatedNodeMetrics Error Handling
	errorState pollerErrorState

	// isBackgroundPaused, when set, reports whether background work is paused
	// for this cluster. Set in NewMetricsPoller from
	// ClusterManager.IsBackgroundPaused — reads LIVE state by clusterID, captures
	// no per-session pointer. nil → never paused (embedded/test). Consulted
	// nil-safe at the top of the pollingLoop ticker branch.
	isBackgroundPaused func(clusterID string) bool
}

// NewMetricsPoller creates a new MetricsPoller
//
// IMPORTANT: The poller works through a PollerEntry instead of a direct reference to the aggregator.
// The entry holds the shared cache and callbacks to decouple from MetricsAggregator.
//
// IMPORTANT: The metrics client is NOT cached at creation, it is obtained fresh on every poll
// through GetMetricsClient → GetRestConfigForContext → NewForConfig. ClientPool is NOT
// consulted — this is critical for Token Rotation Resilience: a fresh build on
// every poll picks up updated credentials.
//
// Parameters:
// - config: poller configuration
// - clusterManager: used to get the metrics client
// - entry: PollerEntry used to update the cache and call callbacks
// - logger: structured logger
//
// Returns:
// - *MetricsPoller: the created poller (not started yet, needs Start)
// - error: if creation failed
func NewMetricsPoller(
	config *PollerConfig,
	clusterManager *kubernetes.ClusterManager,
	entry *PollerEntry,
	logger *logpkg.Logger,
) (*MetricsPoller, error) {
	if config == nil {
		return nil, fmt.Errorf("config is required")
	}

	if clusterManager == nil {
		return nil, fmt.Errorf("clusterManager is required")
	}

	if entry == nil {
		return nil, fmt.Errorf("entry is required")
	}

	if logger == nil {
		return nil, fmt.Errorf("logger is required")
	}

	ctx, cancel := context.WithCancel(context.Background())

	poller := &MetricsPoller{
		config:         config,
		logger:         logger,
		clusterManager: clusterManager,
		entry:          entry,
		ctx:            ctx,
		cancel:         cancel,
		stopCh:         make(chan struct{}),
		stoppedCh:      make(chan struct{}),
		kickCh:         make(chan struct{}, 1), // set-once, buffered size 1
		// The background-pause predicate, wired from the CM the poller
		// already holds (it imports internal/kubernetes — same shape as the
		// aggregator direct consult). nil-safe at the consult site.
		isBackgroundPaused: clusterManager.IsBackgroundPaused,
	}

	// Set the initial status and interval
	poller.status.Store(int32(PollerStatusStopped))
	poller.currentInterval.Store(int64(config.BaseInterval))

	return poller, nil
}

// Start starts the polling loop
func (p *MetricsPoller) Start() error {
	// Check that it is not running
	if p.status.Load() == int32(PollerStatusRunning) {
		return fmt.Errorf("poller already running")
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  p.config.ClusterName,
		"interval": p.config.BaseInterval.String(),
	}).Info("Starting MetricsPoller")

	// Set the status
	p.status.Store(int32(PollerStatusRunning))

	// Run the polling loop in a goroutine
	go p.pollingLoop()

	return nil
}

// Stop stops the polling loop
func (p *MetricsPoller) Stop() {
	// Check that it is running
	if p.status.Load() == int32(PollerStatusStopped) {
		return
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": p.config.ClusterName,
	}).Info("Stopping MetricsPoller")

	// Cancel the context
	p.cancel()

	// Close stopCh (if not closed yet)
	select {
	case <-p.stopCh:
		// Already closed
	default:
		close(p.stopCh)
	}

	// Wait for the polling loop to finish
	<-p.stoppedCh

	// Set the status
	p.status.Store(int32(PollerStatusStopped))

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": p.config.ClusterName,
	}).Info("MetricsPoller stopped")
}

// Kick requests an immediate fast poll outside the tick schedule.
//
// Used on the resume seam (ProbeCluster success), when metrics need to be
// restored quickly after a sign-in expiry without waiting for the next tick
// (up to SlowInterval=120s).
//
// Non-blocking send into a set-once buffered channel (size 1).
// If a kick is already queued, extra kicks coalesce (select default) and the call
// does NOT block. Safe after Stop(): pollingLoop has already exited, the send just
// fills the buffer once and does not block.
func (p *MetricsPoller) Kick() {
	select {
	case p.kickCh <- struct{}{}:
		// kick queued
	default:
		// a kick is already waiting to be handled — coalesce, do not block
	}
}

// GetStatus returns the current poller status
func (p *MetricsPoller) GetStatus() PollerStatus {
	return PollerStatus(p.status.Load())
}

// GetCurrentInterval returns the current polling interval
func (p *MetricsPoller) GetCurrentInterval() time.Duration {
	return time.Duration(p.currentInterval.Load())
}

// GetStats returns poller statistics
func (p *MetricsPoller) GetStats() map[string]interface{} {
	return map[string]interface{}{
		"status":           p.GetStatus().String(),
		"current_interval": p.GetCurrentInterval().String(),
		"poll_count":       p.pollCount.Load(),
		"error_count":      p.errorCount.Load(),
		"last_poll_time":   time.Unix(p.lastPollTime.Load(), 0),
	}
}

// pollingLoop - the main polling loop
func (p *MetricsPoller) pollingLoop() {
	defer close(p.stoppedCh)

	// Create a ticker with the current interval
	interval := p.GetCurrentInterval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  p.config.ClusterName,
		"interval": interval.String(),
	}).Debug("MetricsPoller loop started")

	// Do the first poll immediately
	p.doPoll()

	for {
		select {
		case <-p.stopCh:
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": p.config.ClusterName,
			}).Debug("MetricsPoller loop stopped")
			return

		case <-p.ctx.Done():
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": p.config.ClusterName,
			}).Debug("MetricsPoller loop cancelled")
			return

		case <-p.kickCh:
			// External resume kick — an immediate poll + reset to FastInterval.
			// Reuses the existing doPoll() and ticker.Reset (no new interval).
			p.doPoll()
			interval = p.config.FastInterval
			ticker.Reset(interval)
			p.currentInterval.Store(int64(interval))
			p.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
				"cluster":  p.config.ClusterName,
				"interval": interval.String(),
			}).Debug("MetricsPoller kicked: immediate poll + reset to FastInterval")

		case <-ticker.C:
			// Skip-tick: a NeedsAuth/Cooldown cluster fires no background
			// poll. The loop SURVIVES (no Stop, stays ctx-cancellable);
			// `continue` (not return) so a later un-pause resumes polling without
			// rebuilding the goroutine. The kickCh branch above is unaffected —
			// an explicit resume kick still fast-polls immediately.
			if p.isBackgroundPaused != nil && p.isBackgroundPaused(p.config.ClusterName) {
				continue
			}
			p.doPoll()

			// Check whether the interval needs to change
			newInterval := p.calculateInterval()
			if newInterval != interval {
				interval = newInterval
				ticker.Reset(interval)

				p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster":      p.config.ClusterName,
					"old_interval": p.GetCurrentInterval().String(),
					"new_interval": newInterval.String(),
				}).Debug("MetricsPoller interval adjusted")

				p.currentInterval.Store(int64(newInterval))
			}
		}
	}
}

// doPoll runs one poll cycle
func (p *MetricsPoller) doPoll() {
	startTime := time.Now()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": p.config.ClusterName,
	}).Debug("Starting metrics poll")

	// Increment the poll counter
	p.pollCount.Add(1)

	// CRITICAL for Token Rotation Resilience: get a FRESH client on every poll
	// through GetMetricsClient → GetRestConfigForContext → NewForConfig. ClientPool is NOT
	// consulted — a fresh build guarantees current credentials on every poll.
	metricsClient, releaseClient, err := p.clusterManager.GetMetricsClient(p.config.ClusterName)
	if err != nil {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": p.config.ClusterName,
			"error":   err.Error(),
		}).Error("Failed to get metrics client")

		// Handle as a poll error (for resilience)
		p.handlePollError(fmt.Errorf("failed to get metrics client: %w", err))
		return
	}
	// Frees a remote cluster's per-poll private transport; after
	// cancel below, so no request of this poll is still on it.
	defer releaseClient()

	// Create a context with a timeout
	ctx, cancel := context.WithTimeout(p.ctx, p.config.PollTimeout)
	defer cancel()

	// A Desktop user with permissions in part of the namespaces reads pod
	// metrics per namespace; node metrics are read when allowed (pods
	// cluster-wide but not their metrics is a valid role), and a refusal
	// is remembered for nodeMetricsRefusalTTL so it is not asked every round.
	var namespaces []string
	limited := false
	if p.config.PodNamespaces != nil {
		var scopeErr error
		namespaces, limited, scopeErr = p.config.PodNamespaces(ctx)
		if scopeErr != nil {
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": p.config.ClusterName, "error": scopeErr.Error(),
			}).Debug("Metrics poll skipped: the access scope could not be evaluated; the last snapshot stays")
			return
		}
	}

	// Run the batch poll (PodMetrics + NodeMetrics in parallel)
	var wg sync.WaitGroup
	var podMetricsList *metricsv1beta1.PodMetricsList
	nodeMetricsList := &metricsv1beta1.NodeMetricsList{}
	var podErr, nodeErr error

	// Poll PodMetrics
	wg.Add(1)
	go func() {
		defer wg.Done()
		if limited {
			podMetricsList, podErr = p.listPodMetricsIn(ctx, podMetricsLister(metricsClient), namespaces)
			return
		}
		podMetricsList, podErr = metricsClient.MetricsV1beta1().PodMetricses(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	}()

	// Poll NodeMetrics
	wg.Add(1)
	go func() {
		defer wg.Done()
		nodeMetricsList, nodeErr = p.listNodeMetrics(ctx, func(ctx context.Context) (*metricsv1beta1.NodeMetricsList, error) {
			return metricsClient.MetricsV1beta1().NodeMetricses().List(ctx, metav1.ListOptions{})
		}, limited)
	}()

	// Wait for both requests to finish
	wg.Wait()

	duration := time.Since(startTime)

	// Handle errors
	if podErr != nil || nodeErr != nil {
		p.errorCount.Add(1)
		p.status.Store(int32(PollerStatusDegraded))

		// Decide which error to pass on (pod or node)
		pollError := podErr
		if pollError == nil {
			pollError = nodeErr
		}

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":     p.config.ClusterName,
			"pod_error":   podErr,
			"node_error":  nodeErr,
			"duration_ms": duration.Milliseconds(),
		}).Warn("Metrics poll failed")

		// Resilience: track the error state and notify on the FIRST error
		p.handlePollError(pollError)

		return
	}

	// The poll succeeded - update the status
	p.status.Store(int32(PollerStatusRunning))
	p.lastPollTime.Store(time.Now().Unix())

	// Handle the results
	p.processPollResults(podMetricsList, nodeMetricsList)

	// DEBUG: a line per cluster per poll is routine traffic, not an event;
	// failed polls log at their own levels.
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":     p.config.ClusterName,
		"pods_count":  len(podMetricsList.Items),
		"nodes_count": len(nodeMetricsList.Items),
		"duration_ms": duration.Milliseconds(),
	}).Debug("Metrics poll completed successfully")
}

// listNodeMetrics lists node metrics. In limited mode a refusal is
// no metrics, not a failed poll, and is remembered for nodeMetricsRefusalTTL —
// no request in the meantime; a role with cluster-wide pods but not their
// metrics still gets node metrics when it may read those.
func (p *MetricsPoller) listNodeMetrics(
	ctx context.Context, list func(context.Context) (*metricsv1beta1.NodeMetricsList, error), limited bool,
) (*metricsv1beta1.NodeMetricsList, error) {
	if limited && time.Now().UnixNano() < p.nodeMetricsRefusedUntil.Load() {
		return &metricsv1beta1.NodeMetricsList{}, nil
	}
	nodes, err := list(ctx)
	if limited && apierrors.IsForbidden(err) {
		p.nodeMetricsRefusedUntil.Store(time.Now().Add(nodeMetricsRefusalTTL).UnixNano())
		return &metricsv1beta1.NodeMetricsList{}, nil
	}
	return nodes, err
}

// podMetricsListFunc lists the pod metrics of one namespace.
type podMetricsListFunc func(ctx context.Context, namespace string) (*metricsv1beta1.PodMetricsList, error)

func podMetricsLister(client metricsclientset.Interface) podMetricsListFunc {
	return func(ctx context.Context, namespace string) (*metricsv1beta1.PodMetricsList, error) {
		return client.MetricsV1beta1().PodMetricses(namespace).List(ctx, metav1.ListOptions{})
	}
}

// listPodMetricsIn lists pod metrics of the namespaces in parallel, at most
// limitedPollConcurrency at a time. A namespace that fails is
// skipped — its pods have no usage this round — so one slow or revoked
// namespace does not fail the poll; the poll fails only when every namespace
// failed with something other than a refusal (metrics-server down, say), which
// is what the poller's degradation tracks.
func (p *MetricsPoller) listPodMetricsIn(ctx context.Context, list podMetricsListFunc, namespaces []string) (*metricsv1beta1.PodMetricsList, error) {
	out := &metricsv1beta1.PodMetricsList{}
	var mu sync.Mutex
	var failed int
	var firstErr error
	group := errgroup.Group{}
	group.SetLimit(limitedPollConcurrency)
	for _, namespace := range namespaces {
		group.Go(func() error {
			metrics, err := list(ctx, namespace)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				out.Items = append(out.Items, metrics.Items...)
			case apierrors.IsForbidden(err):
			default:
				failed++
				if firstErr == nil {
					firstErr = err
				}
				p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster": p.config.ClusterName, "namespace": namespace, "error": err.Error(),
				}).Debug("Pod metrics of one namespace unavailable this round")
			}
			return nil
		})
	}
	_ = group.Wait()
	if len(namespaces) > 0 && failed == len(namespaces) {
		return nil, firstErr
	}
	return out, nil
}

// GetMetricsSnapshot returns a metrics snapshot for Prometheus
func (p *MetricsPoller) GetMetricsSnapshot() PollerMetricsSnapshot {
	return PollerMetricsSnapshot{
		ClusterName:     p.config.ClusterName,
		Status:          p.GetStatus(),
		CurrentInterval: p.GetCurrentInterval(),
		PollCount:       p.pollCount.Load(),
		ErrorCount:      p.errorCount.Load(),
		LastPollTime:    time.Unix(p.lastPollTime.Load(), 0),
	}
}

// PollerMetricsSnapshot represents a snapshot of the poller metrics
type PollerMetricsSnapshot struct {
	ClusterName     string
	Status          PollerStatus
	CurrentInterval time.Duration
	PollCount       uint64
	ErrorCount      uint64
	LastPollTime    time.Time
}

// processPollResults handles the poll results
//
// Updates the shared cache in the entry and calls callbacks
// instead of calling aggregator methods directly.
//
// Algorithm:
// 1. Update the counters for adaptive polling (pod/node count changed)
// 2. Update entry.cache through entry.updateCache()
// 3. Call entry.notifyCallbacks() to notify all consumers
//
// Consumers (through callbacks) decide for themselves what to do with the data:
// - MetricsAggregator: recalculates the aggregated metrics
// - SubscriptionManager: just knows the cache is updated (for enrichment)
func (p *MetricsPoller) processPollResults(
	podMetricsList *metricsv1beta1.PodMetricsList,
	nodeMetricsList *metricsv1beta1.NodeMetricsList,
) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	// Count the changes for adaptive polling
	podCountChanged := len(podMetricsList.Items) != p.lastPodMetricsCount
	nodeCountChanged := len(nodeMetricsList.Items) != p.lastNodeMetricsCount

	// Update the counters
	p.lastPodMetricsCount = len(podMetricsList.Items)
	p.lastNodeMetricsCount = len(nodeMetricsList.Items)

	// Update the stable counter for adaptive polling
	if podCountChanged || nodeCountChanged {
		p.stableCounter = 0 // There are changes - reset
	} else {
		p.stableCounter++ // No changes - increment
	}

	// Convert to slices of pointers for the entry API
	podMetrics := make([]*metricsv1beta1.PodMetrics, len(podMetricsList.Items))
	for i := range podMetricsList.Items {
		podMetrics[i] = &podMetricsList.Items[i]
	}

	nodeMetrics := make([]*metricsv1beta1.NodeMetrics, len(nodeMetricsList.Items))
	for i := range nodeMetricsList.Items {
		nodeMetrics[i] = &nodeMetricsList.Items[i]
	}

	// Resilience: check for recovery and notify callbacks
	// IMPORTANT: call WITHOUT the mutex (handlePollSuccess takes the mutex itself)
	// So temporarily unlock, call, then lock again
	p.mutex.Unlock()
	p.handlePollSuccess(podMetrics, nodeMetrics)
	p.mutex.Lock()

	// Update the shared cache in the entry
	p.entry.updateCache(podMetrics, nodeMetrics)

	// Notify all consumers through callbacks
	// Each callback runs in a separate goroutine (non-blocking)
	p.entry.notifyCallbacks(podMetrics, nodeMetrics)
}

// calculateInterval computes the next interval using the adaptive logic
func (p *MetricsPoller) calculateInterval() time.Duration {
	p.mutex.RLock()
	defer p.mutex.RUnlock()

	// If there were no changes N times in a row → slow mode
	if p.stableCounter >= p.config.StableWindowSize {
		return p.config.SlowInterval
	}

	// If there were recent changes → fast mode
	if p.stableCounter == 0 {
		return p.config.FastInterval
	}

	// Otherwise → base mode
	return p.config.BaseInterval
}

// ============================================================================
// Resilience: ERROR/RECOVERY DETECTION for the Hybrid Resilience Pattern
// ============================================================================

// handlePollError handles a poll error and notifies callbacks on the FIRST error
//
// Hybrid Resilience Pattern:
// - Notify on FIRST error → ERROR event (short-term, 2min timeout)
// - Subsequent errors → just track, no notify
//
// Parameters:
// - err: the poll error (podErr or nodeErr)
//
// Thread-safe: protected by mutex
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (p *MetricsPoller) handlePollError(err error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	// Check whether this was the FIRST error
	wasInError := p.errorState.isInError

	if !wasInError {
		// This is the FIRST error → initialize the error state
		p.errorState.isInError = true
		p.errorState.firstErrorTime = time.Now()
		p.errorState.lastError = err
		p.errorState.errorCount = 1

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": p.config.ClusterName,
			"error":   err.Error(),
		}).Warn("First poll error detected, notifying error callbacks")

		// Notify error callbacks (ONLY on the first error!)
		if p.entry != nil {
			p.entry.notifyError(err)
		}
	} else {
		// This is NOT the first error → just update the state
		p.errorState.lastError = err
		p.errorState.errorCount++

		errorDuration := time.Since(p.errorState.firstErrorTime)

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":        p.config.ClusterName,
			"error":          err.Error(),
			"error_count":    p.errorState.errorCount,
			"error_duration": errorDuration.String(),
		}).Debug("Poll error continues")
	}
}

// handlePollSuccess handles a successful poll and notifies callbacks on recovery
//
// Hybrid Resilience Pattern:
// - If it was in an error state → notify recovery callbacks → RECONNECTED event
// - Otherwise → plain success (no notify)
//
// Parameters:
// - podMetrics: result of the successful poll
// - nodeMetrics: result of the successful poll
//
// Thread-safe: protected by mutex
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (p *MetricsPoller) handlePollSuccess(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	// Check whether it was in an error state
	wasInError := p.errorState.isInError

	if wasInError {
		// Recovery detected!
		errorDuration := time.Since(p.errorState.firstErrorTime)

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":        p.config.ClusterName,
			"error_count":    p.errorState.errorCount,
			"error_duration": errorDuration.String(),
		}).Info("Poll recovered, notifying recovery callbacks")

		// Reset the error state
		p.errorState.isInError = false
		p.errorState.firstErrorTime = time.Time{}
		p.errorState.lastError = nil
		p.errorState.errorCount = 0

		// Notify recovery callbacks (ONLY on recovery!)
		if p.entry != nil {
			p.entry.notifyRecovery(podMetrics, nodeMetrics)
		}
	}
	// If it was not in an error state → plain success, do nothing
}
