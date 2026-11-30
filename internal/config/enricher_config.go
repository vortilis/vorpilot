// Package config - enricher_config.go
//
// Enricher-related configuration for subscription enrichment pipelines.
// Contains config fields, defaults, ENV loading, and validation for:
// - EndpointEnricher (service endpoint enrichment)
// - NodeMetricsEnricher (node metrics enrichment)
// - NamespaceMetricsEnricher (namespace metrics enrichment)
// - WorkloadMetricsEnricher + WorkloadMetricsAggregator (workload metrics)
//
// Extracted from lifecycle.go to keep file sizes under 700-line limit.
package config

import (
	"fmt"
	"os"
	"time"
)

// --- Enricher field definitions ---
// These fields are part of SubscriptionConfig (defined in lifecycle.go).
// Default values and ENV loading are handled here.

// defaultEnricherConfig sets enricher-related defaults on SubscriptionConfig.
func defaultEnricherConfig(sub *SubscriptionConfig) {
	sub.EndpointEnricherDebounce = 300 * time.Millisecond           // debounce for endpoint-triggered MODIFIED events
	sub.NodeMetricsEnricherDebounce = 500 * time.Millisecond        // global batch debounce for node metrics MODIFIED events
	sub.NodeMetricsEnricherAcquireTimeout = 5 * time.Second         // hybrid Acquire blocking timeout
	sub.NamespaceMetricsEnricherDebounce = 500 * time.Millisecond   // global batch debounce for namespace metrics MODIFIED events
	sub.NamespaceMetricsEnricherAcquireTimeout = 5 * time.Second    // Acquire blocking timeout for namespace aggregator pool
	sub.NamespaceMetricsAggregatorDebounce = 100 * time.Millisecond // namespace-level recalculation debounce
	sub.WorkloadMetricsEnricherDebounce = 500 * time.Millisecond    // global batch debounce for workload metrics MODIFIED events
	sub.WorkloadMetricsEnricherAcquireTimeout = 5 * time.Second     // Acquire blocking timeout for workload aggregator pool
	sub.WorkloadMetricsAggregatorDebounce = 100 * time.Millisecond  // workload-level recalculation debounce
}

// loadEnricherConfig loads enricher-related ENV variables into SubscriptionConfig.
func (env envSource) loadEnricherConfig(config *SubscriptionConfig) {
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_ENDPOINT_ENRICHER_DEBOUNCE", &config.EndpointEnricherDebounce)
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_NODE_METRICS_ENRICHER_DEBOUNCE", &config.NodeMetricsEnricherDebounce)
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_NODE_METRICS_ENRICHER_ACQUIRE_TIMEOUT", &config.NodeMetricsEnricherAcquireTimeout)
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_NAMESPACE_METRICS_ENRICHER_DEBOUNCE", &config.NamespaceMetricsEnricherDebounce)
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_NAMESPACE_METRICS_ENRICHER_ACQUIRE_TIMEOUT", &config.NamespaceMetricsEnricherAcquireTimeout)
	env.loadOptionalZeroDuration("SCOUT_NAMESPACE_METRICS_AGGREGATOR_DEBOUNCE", &config.NamespaceMetricsAggregatorDebounce)
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_WORKLOAD_METRICS_ENRICHER_DEBOUNCE", &config.WorkloadMetricsEnricherDebounce)
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_WORKLOAD_METRICS_ENRICHER_ACQUIRE_TIMEOUT", &config.WorkloadMetricsEnricherAcquireTimeout)
	env.loadOptionalZeroDuration("SCOUT_WORKLOAD_METRICS_AGGREGATOR_DEBOUNCE", &config.WorkloadMetricsAggregatorDebounce)
}

func (env envSource) loadOptionalZeroDuration(name string, target *time.Duration) {
	if value := env.getEnvDuration(name, 0); value > 0 {
		*target = value
		return
	}
	raw := env.getEnv(name, "")
	if raw == "0" || raw == "0s" {
		*target = 0
	}
}

// --- Validation ---
// Validate and utility functions for LifecycleConfig.

// validate auto-fixes the Helm settings a zero or negative value would break.
func (h *HelmConfig) validate() {
	ensurePositiveDuration("SCOUT_HELM_OPERATION_TIMEOUT", &h.OperationTimeout, 5*time.Minute)
	ensurePositiveDuration("SCOUT_HELM_SOURCE_TIMEOUT", &h.SourceTimeout, 30*time.Second)
	ensurePositiveDuration("SCOUT_HELM_INDEX_TTL", &h.IndexTTL, 10*time.Minute)
	ensurePositiveInt("SCOUT_HELM_INDEX_CACHE_MIB", &h.IndexCacheMiB, 64)
	ensurePositiveInt("SCOUT_HELM_MAX_INDEX_MIB", &h.MaxIndexMiB, 32)
	ensurePositiveInt("SCOUT_HELM_MAX_CHART_MIB", &h.MaxChartMiB, 16)
	ensurePositiveDuration("SCOUT_HELM_SOURCE_ERROR_TTL", &h.SourceErrorTTL, time.Minute)
	ensurePositiveInt("SCOUT_HELM_SOURCE_CONCURRENCY", &h.SourceConcurrency, 4)
	ensurePositiveInt("SCOUT_HELM_MAX_REDIRECTS", &h.MaxRedirects, 5)
	ensurePositiveDuration("SCOUT_HELM_CREDENTIALS_TTL", &h.CredentialsTTL, time.Minute)
}

// validate auto-fixes the bulk action limits: a zero or negative value takes
// its default, and a burst below the rate is raised to it (a token bucket
// smaller than one second of its rate only slows the operation down).
func (b *BulkActionConfig) validate() {
	ensurePositiveInt("SCOUT_BULK_ACTION_WORKERS", &b.Workers, 4)
	ensurePositiveInt("SCOUT_BULK_ACTION_QPS", &b.QPS, 30)
	ensurePositiveInt("SCOUT_BULK_ACTION_BURST", &b.Burst, 60)
	if b.Burst < b.QPS {
		// Not the default: the burst follows the rate, so its own message.
		fmt.Fprintf(os.Stderr, "[CONFIG WARNING] SCOUT_BULK_ACTION_BURST=%d is below SCOUT_BULK_ACTION_QPS=%d, raised to %d\n",
			b.Burst, b.QPS, b.QPS)
		b.Burst = b.QPS
	}
}

// Validate checks that the configuration is valid and auto-fixes dangerous values.
// An auto-fix prints a warning to stderr.
func (c *LifecycleConfig) Validate() error {
	ensurePositiveInt("SCOUT_CLUSTER_VALIDATION_WORKERS", &c.ClusterManager.ValidationWorkers, 20)
	ensurePositiveInt("SCOUT_CLUSTER_INITIAL_VALIDATION_WORKERS", &c.ClusterManager.InitialValidationWorkers, 100)
	ensureNonNegativeInt("SCOUT_CLUSTER_MAX_CONCURRENT_EXEC_LAUNCHES", &c.ClusterManager.MaxConcurrentExecLaunches, 0)

	// ClusterManager: ValidationHardTimeout must comfortably exceed per-worker
	// ValidationTimeout so a slow-but-healthy pass is never abandoned.
	// Floor = max(30s, ValidationTimeout×6) ≥ ValidationTimeout (×6 ≥ ×1).
	if floor := maxDuration(30*time.Second, c.ClusterManager.ValidationTimeout*6); c.ClusterManager.ValidationHardTimeout < floor {
		logWarning("SCOUT_CLUSTER_VALIDATION_HARD_TIMEOUT", c.ClusterManager.ValidationHardTimeout, floor)
		c.ClusterManager.ValidationHardTimeout = floor
	}

	// ClusterManager: ReachabilityProbeTimeout — auth-free TCP probe is a
	// strict subset of the healthcheck GET, so it MUST be < ValidationTimeout.
	// Unset/<=0 → 3s default; >= ValidationTimeout → clamped to ValidationTimeout/2.
	if c.ClusterManager.ReachabilityProbeTimeout <= 0 {
		c.ClusterManager.ReachabilityProbeTimeout = 3 * time.Second
	}
	if c.ClusterManager.ReachabilityProbeTimeout >= c.ClusterManager.ValidationTimeout {
		clamped := c.ClusterManager.ValidationTimeout / 2
		logWarning("SCOUT_CLUSTER_REACHABILITY_PROBE_TIMEOUT", c.ClusterManager.ReachabilityProbeTimeout, clamped)
		c.ClusterManager.ReachabilityProbeTimeout = clamped
	}

	ensurePositiveDuration("ClusterManager.RemoteDiscoveryMissRefreshInterval", &c.ClusterManager.RemoteDiscoveryMissRefreshInterval, 30*time.Second)
	ensurePositiveDuration("ClusterManager.RemoteDiscoveryMaxAge", &c.ClusterManager.RemoteDiscoveryMaxAge, 10*time.Minute)
	ensurePositiveDuration("ClusterManager.RemoteDiscoveryIdleTTL", &c.ClusterManager.RemoteDiscoveryIdleTTL, 15*time.Minute)
	ensurePositiveInt("SCOUT_CLUSTER_WATCHER_BUFFER_SIZE", &c.ClusterManager.WatcherBufferSize, 100)
	ensureNonNegativeInt("SCOUT_KUBECONFIG_RETRY_ATTEMPTS", &c.ClusterManager.RetryAttempts, 3)
	ensurePositiveInt("SCOUT_CLIENT_POOL_MAX_CLIENTS_PER_CLUSTER", &c.ClientPool.MaxClientsPerCluster, 10)
	ensurePositiveDuration("SCOUT_CLIENT_POOL_CLEANUP_INTERVAL", &c.ClientPool.CleanupInterval, 5*time.Minute)
	ensurePositiveInt("SCOUT_SUBSCRIPTION_BUFFER_SIZE", &c.Subscription.BufferSize, 1000)
	ensurePositiveInt("SCOUT_SUBSCRIPTION_EVENT_BUFFER_SIZE", &c.Subscription.EventBufferSize, 10000)
	ensurePositiveInt("SCOUT_SUBSCRIPTION_FULL_RESYNC_BATCH_SIZE", &c.Subscription.FullResyncBatchSize, 250)

	// StreamSendTimeout: 0 disables timeout (warn but don't auto-fix - user choice)
	if c.Subscription.StreamSendTimeout == 0 {
		fmt.Fprintf(os.Stderr, "[CONFIG WARNING] SCOUT_STREAM_SEND_TIMEOUT=0 disables send timeout. "+
			"This may cause subscriptions to hang indefinitely if client stops reading.\n")
	}

	ensurePositiveDuration("SCOUT_POLLER_CLEANUP_INTERVAL", &c.PollerPool.CleanupInterval, 5*time.Minute)
	ensurePositiveInt("SCOUT_UPLOAD_MAX_CONCURRENT_SESSIONS", &c.Upload.MaxConcurrentSessions, 10)
	ensurePositiveDuration("SCOUT_UPLOAD_CLEANUP_INTERVAL", &c.Upload.CleanupInterval, 5*time.Minute)
	ensureNonNegativeInt("SCOUT_EVENTS_MAX_RECONNECT_ATTEMPTS", &c.Events.MaxReconnectAttempts, 5)
	ensureNonNegativeInt("SCOUT_PORTFORWARD_SPDY_RECONNECT_ATTEMPTS", &c.Session.PortForwardMaxAttempts, 3)
	ensurePositiveInt("SCOUT_EXEC_OUTPUT_BUFFER_SIZE", &c.Session.ExecOutputBufferSize, 4096)
	ensurePositiveInt("SCOUT_PORTFORWARD_PAYLOAD_BUFFER_SIZE", &c.Session.PortForwardPayloadBuffer, 32768)
	ensureNonNegativeInt("SCOUT_LOG_STREAM_MAX_RECONNECT_ATTEMPTS", &c.Logs.MaxReconnectAttempts, 5)

	// BulkSync: delegate to existing Validate()
	if err := c.BulkSync.Validate(); err != nil {
		// BulkSync.Validate() also does auto-fix, no need to log here
		return err
	}

	// SubscriptionRepair: auto-fix invalid values
	c.SubscriptionRepair.Validate()

	// Sessions reaper.
	// Hard-fail on invalid — matches BulkSync precedent above.
	if err := c.Sessions.Validate(); err != nil {
		return fmt.Errorf("invalid SessionsConfig: %w", err)
	}

	ensurePositiveInt("SCOUT_AUTH_CONCURRENCY_LIMIT", &c.Auth.ConcurrencyLimit, 10)
	ensurePositiveDuration("SCOUT_AUTH_REQUEST_TIMEOUT", &c.Auth.RequestTimeout, 30*time.Second)
	ensurePositiveDuration("SCOUT_AUTH_SINGLE_TIMEOUT", &c.Auth.SingleTimeout, 5*time.Second)
	c.BulkAction.validate()
	c.Helm.validate()
	ensurePositiveDuration("SCOUT_KUBELET_STATS_REQUEST_TIMEOUT", &c.KubeletStats.RequestTimeout, 30*time.Second)
	ensurePositiveDuration("SCOUT_KUBELET_STATS_KUBELET_TIMEOUT", &c.KubeletStats.KubeletTimeout, 25*time.Second)
	if err := c.MetricsStore.Validate(); err != nil {
		return fmt.Errorf("invalid MetricsStoreConfig: %w", err)
	}

	// Cross-parameter validation: batch sizes vs buffer sizes
	// These are warnings only (no auto-fix) - user should decide how to fix
	c.validateBatchBufferRelationship()

	return nil
}

func ensurePositiveInt(name string, value *int, fallback int) {
	if *value <= 0 {
		logWarning(name, *value, fallback)
		*value = fallback
	}
}

func ensureNonNegativeInt(name string, value *int, fallback int) {
	if *value < 0 {
		logWarning(name, *value, fallback)
		*value = fallback
	}
}

func ensurePositiveDuration(name string, value *time.Duration, fallback time.Duration) {
	if *value <= 0 {
		logWarning(name, *value, fallback)
		*value = fallback
	}
}

// --- Validation utilities ---

// maxDuration returns the larger of two durations (clamp-floor helper).
func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// logWarning prints a warning about an auto-fixed configuration parameter.
func logWarning(envVar string, invalidValue interface{}, fixedValue interface{}) {
	// Use os.Stderr because the logger is not initialized yet (config loads first)
	fmt.Fprintf(os.Stderr, "[CONFIG WARNING] Invalid value for %s=%v, using default: %v\n",
		envVar, invalidValue, fixedValue)
}

// logBatchBufferWarning prints a warning about mismatched batch/buffer sizes.
func logBatchBufferWarning(batchVar string, batchValue int, bufferVar string, bufferValue int, reason string) {
	fmt.Fprintf(os.Stderr,
		"[CONFIG WARNING] %s=%d > %s=%d: %s. Recommendation: set %s < %s\n",
		batchVar, batchValue, bufferVar, bufferValue, reason, batchVar, bufferVar)
}

// validateBatchBufferRelationship checks the ratio of batch sizes to buffer sizes.
// If batch > buffer, it can cause overflow and memory pressure.
func (c *LifecycleConfig) validateBatchBufferRelationship() {
	bufferSize := c.Subscription.BufferSize

	// BulkSync.ChunkSize vs Subscription.BufferSize
	if c.BulkSync.ChunkSize > bufferSize {
		logBatchBufferWarning(
			"SCOUT_BULK_SYNC_CHUNK_SIZE",
			c.BulkSync.ChunkSize,
			"SCOUT_SUBSCRIPTION_BUFFER_SIZE",
			bufferSize,
			"bulk sync chunks may overflow subscription buffer, causing memory pressure",
		)
	}

	// Subscription.FullResyncBatchSize vs Subscription.BufferSize
	if c.Subscription.FullResyncBatchSize > bufferSize {
		logBatchBufferWarning(
			"SCOUT_SUBSCRIPTION_FULL_RESYNC_BATCH_SIZE",
			c.Subscription.FullResyncBatchSize,
			"SCOUT_SUBSCRIPTION_BUFFER_SIZE",
			bufferSize,
			"resync batches may overflow subscription buffer, causing memory pressure",
		)
	}
}
