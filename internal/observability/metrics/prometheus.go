// Package metrics provides Prometheus metrics for Scout.
//
// Files:
//   - prometheus.go        (this file): MetricsCollector struct, Config,
//     NewMetricsCollector, Start/Stop/collectLoop,
//     recording helpers (RecordAPIRequest/RecordError/
//     RecordCompression), GetMetrics, phase accessors
//   - prometheus_init.go:   initMetrics (collector creation) + Register
//   - prometheus_update.go: updateAllMetrics + per-subsystem update* functions
//   - runtimeStats helpers
//
// Feature-specific metric groups live in their own files (action_metrics.go,
// session_metrics.go, node_metrics.go, phase10_metrics.go,
// subscription_resilience_metrics.go, degradation_metrics.go).
package metrics

import (
	"context"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// MetricsCollector manages the Prometheus metrics for Scout.
type MetricsCollector struct {
	// Core metrics
	informersActive     *prometheus.GaugeVec
	subscriptionsTotal  *prometheus.GaugeVec
	cacheSizeTotal      *prometheus.GaugeVec
	apiRequestsTotal    *prometheus.CounterVec
	requestDurationHist *prometheus.HistogramVec
	errorCount          *prometheus.CounterVec

	// Runtime metrics
	goroutineCount   prometheus.Gauge
	memoryUsageBytes prometheus.Gauge
	gcCount          prometheus.Gauge

	// Compression metrics
	compressionBytesTotal    *prometheus.CounterVec
	compressionRatio         prometheus.Gauge
	compressionRequestsTotal prometheus.Counter

	// MetricsAggregator metrics
	aggregatorsActive      *prometheus.GaugeVec
	aggregatorNodesTracked *prometheus.GaugeVec
	aggregatorLastUpdate   *prometheus.GaugeVec
	aggregatorSubscribers  *prometheus.GaugeVec

	// MetricsPoller metrics
	pollerPollsTotal      *prometheus.CounterVec
	pollerPollDuration    *prometheus.HistogramVec
	pollerErrorsTotal     *prometheus.CounterVec
	pollerIntervalSeconds *prometheus.GaugeVec
	pollerStatus          *prometheus.GaugeVec

	// Metrics for the degradation/restoration flow
	phase32Metrics *Phase3_2Metrics

	// Metrics for Action operations
	phase7Metrics *Phase7Metrics

	// Metrics for Node operations
	phase9Metrics *Phase9Metrics

	// Metrics for subscription resilience
	subscriptionResilienceMetrics *SubscriptionResilienceMetrics

	// Metrics for Events API backpressure observability
	eventsMetrics *EventsMetrics

	// Metrics for session lifecycle observability
	sessionMetrics *SessionMetrics

	// Components that supply the data
	informerPool        *informer.InformerPool
	subscriptionManager *subscription.SubscriptionManager
	aggregatorPool      *metrics.MetricsAggregatorPool
	logger              *logpkg.Logger

	// Lifecycle management
	ctx            context.Context
	cancel         context.CancelFunc
	updateInterval time.Duration
	mutex          sync.RWMutex
	running        bool
}

// Config holds the metrics configuration.
type Config struct {
	Namespace      string        `json:"namespace" yaml:"namespace"`
	UpdateInterval time.Duration `json:"update_interval" yaml:"update_interval"`
	Enabled        bool          `json:"enabled" yaml:"enabled"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Namespace:      "scout",
		UpdateInterval: 30 * time.Second,
		Enabled:        true,
	}
}

// NewMetricsCollector creates a new metrics collector.
func NewMetricsCollector(
	pool *informer.InformerPool,
	subMgr *subscription.SubscriptionManager,
	aggPool *metrics.MetricsAggregatorPool,
	logger *logpkg.Logger,
	config *Config,
) *MetricsCollector {
	if config == nil {
		config = DefaultConfig()
	}

	ctx, cancel := context.WithCancel(context.Background())

	mc := &MetricsCollector{
		informerPool:        pool,
		subscriptionManager: subMgr,
		aggregatorPool:      aggPool,
		logger:              logger,
		ctx:                 ctx,
		cancel:              cancel,
		updateInterval:      config.UpdateInterval,
	}

	// Initialize the metrics
	mc.initMetrics(config.Namespace)

	return mc
}

// Start starts automatic metrics collection.
func (mc *MetricsCollector) Start() error {
	mc.mutex.Lock()
	defer mc.mutex.Unlock()

	if mc.running {
		return nil
	}

	mc.running = true
	mc.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{"interval": mc.updateInterval}).Info("Starting metrics collection")

	// Start a goroutine that updates the metrics periodically
	go mc.collectLoop()

	return nil
}

// Stop stops metrics collection.
func (mc *MetricsCollector) Stop() error {
	mc.mutex.Lock()
	defer mc.mutex.Unlock()

	if !mc.running {
		return nil
	}

	mc.logger.TypedInfo(logpkg.LogTypeMetrics, "Stopping metrics collection")
	mc.cancel()
	mc.running = false

	return nil
}

// collectLoop is the main metrics collection loop.
func (mc *MetricsCollector) collectLoop() {
	ticker := time.NewTicker(mc.updateInterval)
	defer ticker.Stop()

	// Collect the metrics right away at start
	mc.updateAllMetrics()

	for {
		select {
		case <-mc.ctx.Done():
			mc.logger.TypedInfo(logpkg.LogTypeMetrics, "Metrics collection stopped")
			return
		case <-ticker.C:
			mc.updateAllMetrics()
		}
	}
}

// updateAllMetrics updates all metrics.
func (mc *MetricsCollector) updateAllMetrics() {
	mc.updateInformerMetrics()
	mc.updateSubscriptionMetrics()
	mc.updateAggregatorMetrics()
	mc.updateRuntimeMetrics()
}

// RecordAPIRequest records an API request metric.
func (mc *MetricsCollector) RecordAPIRequest(method, endpoint, status string, duration time.Duration) {
	mc.apiRequestsTotal.WithLabelValues(method, endpoint, status).Inc()
	mc.requestDurationHist.WithLabelValues(method, endpoint).Observe(duration.Seconds())
}

// RecordError records an error metric.
func (mc *MetricsCollector) RecordError(component, errorType string) {
	mc.errorCount.WithLabelValues(component, errorType).Inc()
}

// RecordCompression records compression metrics.
func (mc *MetricsCollector) RecordCompression(compressedBytes, uncompressedBytes int64) {
	mc.compressionBytesTotal.WithLabelValues("compressed").Add(float64(compressedBytes))
	mc.compressionBytesTotal.WithLabelValues("uncompressed").Add(float64(uncompressedBytes))
	mc.compressionRequestsTotal.Inc()

	// Update the compression ratio
	if uncompressedBytes > 0 {
		ratio := float64(compressedBytes) / float64(uncompressedBytes)
		mc.compressionRatio.Set(ratio)
	}
}

// GetMetrics returns a snapshot of the current metrics for debugging.
func (mc *MetricsCollector) GetMetrics() map[string]interface{} {
	stats := make(map[string]interface{})

	if mc.informerPool != nil {
		informers := mc.informerPool.ListAllInformers()
		stats["informers_count"] = len(informers)
	}

	if mc.subscriptionManager != nil {
		subscriptions := mc.subscriptionManager.GetAllSubscriptions()
		stats["subscriptions_count"] = len(subscriptions)
	}

	stats["goroutines"] = mc.getGoroutineCount()

	memStats := mc.getMemoryStats()
	stats["memory_bytes"] = memStats.alloc
	stats["gc_count"] = memStats.numGC

	return stats
}

// GetPhase32Metrics returns the metrics for the degradation/restoration flow.
func (mc *MetricsCollector) GetPhase32Metrics() *Phase3_2Metrics {
	return mc.phase32Metrics
}

// GetPhase7Metrics returns the metrics for Action operations.
func (mc *MetricsCollector) GetPhase7Metrics() *Phase7Metrics {
	return mc.phase7Metrics
}

// GetPhase9Metrics returns the metrics for Node operations.
func (mc *MetricsCollector) GetPhase9Metrics() *Phase9Metrics {
	return mc.phase9Metrics
}

// GetPhase10Metrics returns the metrics for CronJob and File Copy operations.
func (mc *MetricsCollector) GetPhase10Metrics() interface{} {
	// TODO: Implement Phase10Metrics
	// return mc.phase10Metrics
	return nil
}

// GetSubscriptionResilienceMetrics returns the metrics for subscription resilience.
func (mc *MetricsCollector) GetSubscriptionResilienceMetrics() *SubscriptionResilienceMetrics {
	return mc.subscriptionResilienceMetrics
}

// GetEventsMetrics returns metrics for Events API.
// Callers must nil-check (collector may be disabled in tests / minimal boot).
func (mc *MetricsCollector) GetEventsMetrics() *EventsMetrics {
	return mc.eventsMetrics
}

// GetSessionMetrics returns the metrics for session lifecycle observability.
// Used by NewDebugServer to call WireSessionHooks() on the instance whose
// collectors are actually registered to the scraped registry.
func (mc *MetricsCollector) GetSessionMetrics() *SessionMetrics {
	return mc.sessionMetrics
}
