// Package config - lifecycle_env.go
//
// Loads LifecycleConfig with ENV variable overrides on top of defaults.
package config

import "time"

// LoadLifecycleConfigFromEnv loads the configuration from environment variables.
func LoadLifecycleConfigFromEnv() *LifecycleConfig {
	return loadLifecycleConfigFrom(processEnv())
}

func loadLifecycleConfigFrom(env envSource) *LifecycleConfig {
	config := DefaultLifecycleConfig()
	env.loadPoolConfig(config)
	env.loadSubscriptionConfig(config)
	env.loadClusterConfig(config)
	env.loadStreamConfig(config)
	env.loadSessionConfig(config)
	env.loadRemainingLifecycleConfig(config)
	_ = config.Validate()
	return config
}

func (env envSource) loadPoolConfig(config *LifecycleConfig) {
	env.loadPositiveDurationEnv("SCOUT_INFORMER_TTL", &config.InformerPool.TTL)
	env.loadPositiveDurationEnv("SCOUT_INFORMER_WATCH_CLOSE_GRACE", &config.InformerPool.WatchCloseGrace)
	env.loadExplicitBoolEnv("SCOUT_INFORMER_COMPACT_CACHE", &config.InformerPool.CompactCache, true)
	env.loadPositiveDurationEnv("SCOUT_INFORMER_OBJECT_TTL", &config.InformerPool.ObjectTTL)
	env.loadPositiveDurationEnv("SCOUT_AGGREGATOR_TTL", &config.AggregatorPool.TTL)
	env.loadPositiveDurationEnv("SCOUT_AGGREGATOR_START_TIMEOUT", &config.AggregatorPool.StartTimeout)
	env.loadPositiveDurationEnv("SCOUT_POLLER_TTL", &config.PollerPool.TTL)
	env.loadPositiveDurationEnv("SCOUT_POLLER_CLEANUP_INTERVAL", &config.PollerPool.CleanupInterval)
	env.loadPositiveDurationEnv("SCOUT_CLIENT_MAX_IDLE_TIME", &config.ClientPool.MaxIdleTime)
	env.loadPositiveDurationEnv("SCOUT_CLIENT_CLEANUP_INTERVAL", &config.ClientPool.CleanupInterval)
	env.loadPositiveIntEnv("SCOUT_CLIENT_MAX_PER_CLUSTER", &config.ClientPool.MaxClientsPerCluster)
}

func (env envSource) loadSubscriptionConfig(config *LifecycleConfig) {
	env.loadPositiveDurationEnv("SCOUT_SUBSCRIPTION_HEARTBEAT_INTERVAL", &config.Subscription.HeartbeatInterval)
	env.loadPositiveIntEnv("SCOUT_SUBSCRIPTION_BUFFER_SIZE", &config.Subscription.BufferSize)
	env.loadPositiveIntEnv("SCOUT_SUBSCRIPTION_EVENT_BUFFER_SIZE", &config.Subscription.EventBufferSize)
	env.loadPositiveDurationEnv("SCOUT_POST_BULK_GRACE_PERIOD", &config.Subscription.PostBulkGracePeriod)
	env.loadPositiveDurationEnv("SCOUT_SUBSCRIPTION_REPLAY_DELIVERY_TIMEOUT", &config.Subscription.ReplayDeliveryTimeout)
	env.loadPositiveDurationEnv("SCOUT_SUBSCRIPTION_ERROR_TIMEOUT", &config.Subscription.ErrorTimeout)
	env.loadOptionalZeroDuration("SCOUT_SUBSCRIPTION_MAX_ERROR_DURATION", &config.Subscription.MaxErrorDuration)
	env.loadPositiveIntEnv("SCOUT_SUBSCRIPTION_FULL_RESYNC_BATCH_SIZE", &config.Subscription.FullResyncBatchSize)
	env.loadPositiveDurationEnv("SCOUT_SUBSCRIPTION_RESYNC_BATCH_DELAY", &config.Subscription.ResyncBatchDelay)
	env.loadPositiveDurationEnv("SCOUT_SUBSCRIPTION_INFORMER_RECOVERY_TIMEOUT", &config.Subscription.InformerRecoveryTimeout)
	env.loadOptionalZeroDuration("SCOUT_STREAM_SEND_TIMEOUT", &config.Subscription.StreamSendTimeout)
	env.loadOptionalZeroDuration("SCOUT_STREAM_SEND_INTERVAL", &config.Subscription.StreamSendInterval)
	config.Subscription.SelectorExitSynthesis = env.getEnvBool("SCOUT_SUBSCRIPTION_SELECTOR_EXIT_SYNTHESIS", true)
	env.loadEnricherConfig(&config.Subscription)
	env.loadPositiveDurationEnv("SCOUT_UPLOAD_SESSION_TTL", &config.Upload.SessionTTL)
	env.loadPositiveDurationEnv("SCOUT_UPLOAD_CLEANUP_INTERVAL", &config.Upload.CleanupInterval)
	env.loadPositiveIntEnv("SCOUT_UPLOAD_MAX_SESSIONS", &config.Upload.MaxConcurrentSessions)
	env.loadNonEmptyStringEnv("SCOUT_UPLOAD_TEMP_DIR", &config.Upload.TempDir)
	config.Upload.AllowLocalFilePath = env.getEnvBool("SCOUT_UPLOAD_ALLOW_LOCAL_FILE_PATH", false)
}

func (env envSource) loadClusterConfig(config *LifecycleConfig) {
	env.loadPositiveDurationEnv("SCOUT_CLUSTER_VALIDATION_INTERVAL", &config.ClusterManager.ValidationInterval)
	env.loadPositiveDurationEnv("SCOUT_CLUSTER_VALIDATION_TIMEOUT", &config.ClusterManager.ValidationTimeout)
	env.loadPositiveDurationEnv("SCOUT_CLUSTER_VALIDATION_HARD_TIMEOUT", &config.ClusterManager.ValidationHardTimeout)
	env.loadPositiveDurationEnv("SCOUT_CLUSTER_REACHABILITY_PROBE_TIMEOUT", &config.ClusterManager.ReachabilityProbeTimeout)
	env.loadPositiveIntEnv("SCOUT_CLUSTER_VALIDATION_WORKERS", &config.ClusterManager.ValidationWorkers)
	env.loadPositiveIntEnv("SCOUT_CLUSTER_INITIAL_VALIDATION_WORKERS", &config.ClusterManager.InitialValidationWorkers)
	env.loadPositiveIntEnv("SCOUT_CLUSTER_MAX_CONCURRENT_EXEC_LAUNCHES", &config.ClusterManager.MaxConcurrentExecLaunches)
	config.ClusterManager.LowPriorityExecLaunches = env.getEnvBool(
		"SCOUT_CLUSTER_LOW_PRIORITY_EXEC_LAUNCHES", config.ClusterManager.LowPriorityExecLaunches)
	config.ClusterManager.InitialValidationOnDemand = env.getEnvBool(
		"SCOUT_CLUSTER_INITIAL_VALIDATION_ON_DEMAND", config.ClusterManager.InitialValidationOnDemand)
	env.loadPositiveDurationEnv("SCOUT_KUBECONFIG_DEBOUNCE_INTERVAL", &config.ClusterManager.DebounceInterval)
	env.loadPositiveIntEnv("SCOUT_KUBECONFIG_RETRY_ATTEMPTS", &config.ClusterManager.RetryAttempts)
	env.loadPositiveIntEnv("SCOUT_CLUSTER_WATCHER_BUFFER_SIZE", &config.ClusterManager.WatcherBufferSize)
	env.loadPositiveDurationEnv("SCOUT_DISCOVERY_TIMEOUT", &config.ClusterManager.DiscoveryTimeout)
	env.loadPositiveDurationEnv("SCOUT_DISCOVERY_DEBOUNCE_INTERVAL", &config.ClusterManager.DiscoveryDebounceInterval)
	env.loadOptionalZeroDuration("SCOUT_TCP_KEEPALIVE_INTERVAL", &config.ClusterManager.TCPKeepAlive)
	env.loadPositiveDurationEnv("SCOUT_CONTROLLER_LOGS_POD_WATCHER_RESYNC", &config.ControllerLogs.PodWatcherResyncPeriod)
}

func (env envSource) loadStreamConfig(config *LifecycleConfig) {
	env.loadPositiveIntEnv("SCOUT_EVENTS_MAX_RECONNECT_ATTEMPTS", &config.Events.MaxReconnectAttempts)
	env.loadPositiveDurationEnv("SCOUT_EVENTS_RECONNECT_TIMEOUT", &config.Events.ReconnectTimeout)
	env.loadPositiveDurationEnv("SCOUT_EVENTS_INITIAL_BACKOFF", &config.Events.InitialBackoff)
	env.loadPositiveDurationEnv("SCOUT_EVENTS_MAX_BACKOFF", &config.Events.MaxBackoff)
	env.loadPositiveIntEnv("SCOUT_RESOURCE_EVENTS_MAX_ATTEMPTS", &config.Events.ResourceEventsMaxAttempts)
	env.loadPositiveIntEnv("SCOUT_NAMESPACE_EVENTS_MAX_ATTEMPTS", &config.Events.NamespaceEventsMaxAttempts)
	env.loadPositiveIntEnv("SCOUT_CONTROLLER_EVENTS_MAX_ATTEMPTS", &config.Events.ControllerEventsMaxAttempts)
	env.loadPositiveIntEnv("SCOUT_PORTFORWARD_SPDY_RECONNECT_ATTEMPTS", &config.Session.PortForwardMaxAttempts)
	env.loadPositiveDurationEnv("SCOUT_PORTFORWARD_SPDY_RECONNECT_TIMEOUT", &config.Session.PortForwardReconnectTimeout)
	env.loadPositiveDurationEnv("SCOUT_PORTFORWARD_RECONNECT_BACKOFF_INITIAL", &config.Session.PortForwardInitialBackoff)
	env.loadPositiveDurationEnv("SCOUT_PORTFORWARD_RECONNECT_BACKOFF_MAX", &config.Session.PortForwardMaxBackoff)
	env.loadPositiveIntEnv("SCOUT_PORTFORWARD_PAYLOAD_BUFFER_SIZE", &config.Session.PortForwardPayloadBuffer)
	env.loadPositiveIntEnv("SCOUT_EXEC_OUTPUT_BUFFER_SIZE", &config.Session.ExecOutputBufferSize)
	env.loadPositiveDurationEnv("SCOUT_EXEC_EXIT_WAIT_TIMEOUT", &config.Session.ExecExitWaitTimeout)
	env.loadPositiveDurationEnv("SCOUT_EXEC_FINAL_FLUSH_TIMEOUT", &config.Session.ExecFinalFlushTimeout)
	env.loadExplicitBoolEnv("SCOUT_EXEC_EXIT_CODE_HINTS_ENABLED", &config.Session.ExecExitCodeHintsEnabled, true)
	env.loadPositiveDurationEnv("SCOUT_SESSION_POD_STATUS_CACHE_TTL", &config.Session.ExecPodStatusCacheTTL)
}

func (env envSource) loadSessionConfig(config *LifecycleConfig) {
	env.loadNonNegativeDurationEnv("SCOUT_SESSION_EXEC_IDLE_TTL", &config.Sessions.ExecIdleTTL)
	env.loadNonNegativeDurationEnv("SCOUT_SESSION_EXEC_CLOSE_GRACE", &config.Sessions.ExecCloseGrace)
	env.loadNonNegativeDurationEnv("SCOUT_SESSION_PF_IDLE_TTL", &config.Sessions.PfIdleTTL)
	env.loadExplicitBoolEnv("SCOUT_SESSION_PF_AUTOCLOSE_ENABLED", &config.Sessions.PfAutoCloseEnabled, true)
	if env.getEnv("SCOUT_SESSION_PF_HEALTH_GRACE_PROBES", "") != "" {
		config.Sessions.PfHealthGraceProbes = env.getEnvInt("SCOUT_SESSION_PF_HEALTH_GRACE_PROBES", 3)
	}
	env.loadPositiveDurationEnv("SCOUT_SESSION_REAPER_INTERVAL", &config.Sessions.ReaperInterval)
	env.loadNonNegativeDurationEnv("SCOUT_SESSION_REAP_DRAIN_DELAY", &config.Sessions.ReapDrainDelay)
	env.loadPositiveDurationEnv("SCOUT_SESSION_SHUTDOWN_TIMEOUT", &config.Sessions.ShutdownTimeout)
}

func (env envSource) loadRemainingLifecycleConfig(config *LifecycleConfig) {
	env.loadPositiveIntEnv("SCOUT_LOG_STREAM_MAX_RECONNECT_ATTEMPTS", &config.Logs.MaxReconnectAttempts)
	env.loadPositiveDurationEnv("SCOUT_LOG_STREAM_RECONNECT_TIMEOUT", &config.Logs.ReconnectTimeout)
	env.loadPositiveDurationEnv("SCOUT_LOG_STREAM_IDLE_TIMEOUT", &config.Logs.IdleTimeout)
	env.loadPositiveIntEnv("SCOUT_BULK_SYNC_CHUNK_SIZE", &config.BulkSync.ChunkSize)
	env.loadPositiveIntEnv("SCOUT_BULK_SYNC_MAX_CHUNKS", &config.BulkSync.MaxChunks)
	env.loadPositiveIntEnv("SCOUT_BULK_ACTION_WORKERS", &config.BulkAction.Workers)
	env.loadPositiveIntEnv("SCOUT_BULK_ACTION_QPS", &config.BulkAction.QPS)
	env.loadPositiveIntEnv("SCOUT_BULK_ACTION_BURST", &config.BulkAction.Burst)
	env.loadNonNegativeDurationEnv("SCOUT_SUBSCRIPTION_REPAIR_INTERVAL", &config.SubscriptionRepair.Interval)
	env.loadPositiveDurationEnv("SCOUT_SUBSCRIPTION_REPAIR_DELAY", &config.SubscriptionRepair.Delay)
	env.loadPositiveIntEnv("SCOUT_SUBSCRIPTION_REPAIR_MAX_DIRTY", &config.SubscriptionRepair.MaxDirty)
	env.loadNonNegativeDurationEnv("SCOUT_SUBSCRIPTION_REPAIR_RESYNC_GAP", &config.SubscriptionRepair.ResyncGap)
	env.loadPositiveIntEnv("SCOUT_AUTH_CONCURRENCY_LIMIT", &config.Auth.ConcurrencyLimit)
	env.loadPositiveDurationEnv("SCOUT_AUTH_REQUEST_TIMEOUT", &config.Auth.RequestTimeout)
	env.loadPositiveDurationEnv("SCOUT_AUTH_SINGLE_TIMEOUT", &config.Auth.SingleTimeout)
	env.loadPositiveDurationEnv("SCOUT_HELM_OPERATION_TIMEOUT", &config.Helm.OperationTimeout)
	env.loadNonEmptyStringEnv("SCOUT_HELM_SOURCES", &config.Helm.Sources)
	env.loadNonEmptyStringEnv("SCOUT_HELM_APP_SOURCES_FILE", &config.Helm.AppSourcesFile)
	env.loadPositiveDurationEnv("SCOUT_HELM_SOURCE_TIMEOUT", &config.Helm.SourceTimeout)
	env.loadPositiveDurationEnv("SCOUT_HELM_INDEX_TTL", &config.Helm.IndexTTL)
	env.loadPositiveIntEnv("SCOUT_HELM_INDEX_CACHE_MIB", &config.Helm.IndexCacheMiB)
	env.loadPositiveIntEnv("SCOUT_HELM_MAX_INDEX_MIB", &config.Helm.MaxIndexMiB)
	env.loadPositiveIntEnv("SCOUT_HELM_MAX_CHART_MIB", &config.Helm.MaxChartMiB)
	env.loadPositiveDurationEnv("SCOUT_HELM_SOURCE_ERROR_TTL", &config.Helm.SourceErrorTTL)
	env.loadPositiveIntEnv("SCOUT_HELM_SOURCE_CONCURRENCY", &config.Helm.SourceConcurrency)
	env.loadPositiveIntEnv("SCOUT_HELM_MAX_REDIRECTS", &config.Helm.MaxRedirects)
	env.loadPositiveDurationEnv("SCOUT_HELM_CREDENTIALS_TTL", &config.Helm.CredentialsTTL)
	env.loadExplicitBoolEnv("SCOUT_HELM_ARTIFACT_HUB", &config.Helm.ArtifactHub, false)
	env.loadAccessScopeConfig(&config.AccessScope)
	env.loadPositiveDurationEnv("SCOUT_KUBELET_STATS_REQUEST_TIMEOUT", &config.KubeletStats.RequestTimeout)
	env.loadPositiveDurationEnv("SCOUT_KUBELET_STATS_KUBELET_TIMEOUT", &config.KubeletStats.KubeletTimeout)
	env.loadMetricsStoreConfig(&config.MetricsStore)
	env.loadResourceSchemaConfig(&config.ResourceSchema)
	env.loadPositiveIntEnv("SCOUT_DOWNLOAD_BUFFER_MULTIPLIER", &config.Download.BufferMultiplier)
	config.Download.AllowLocalTargetPath = env.getEnvBool("SCOUT_DOWNLOAD_ALLOW_LOCAL_TARGET_PATH", false)
	env.loadPositiveDurationEnv("SCOUT_DOWNLOAD_EXIT_GRACE", &config.Download.ExitGrace)
}

func (env envSource) loadPositiveDurationEnv(name string, target *time.Duration) {
	if value := env.getEnvDuration(name, 0); value > 0 {
		*target = value
	}
}

func (env envSource) loadPositiveIntEnv(name string, target *int) {
	if value := env.getEnvInt(name, 0); value > 0 {
		*target = value
	}
}

func (env envSource) loadNonNegativeDurationEnv(name string, target *time.Duration) {
	if value := env.getEnvDuration(name, -1); value >= 0 {
		*target = value
	}
}

func (env envSource) loadNonEmptyStringEnv(name string, target *string) {
	if value := env.getEnv(name, ""); value != "" {
		*target = value
	}
}

func (env envSource) loadExplicitBoolEnv(name string, target *bool, defaultValue bool) {
	if env.getEnv(name, "") != "" {
		*target = env.getEnvBool(name, defaultValue)
	}
}
