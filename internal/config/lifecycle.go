// Package config provides the lifecycle configuration (TTLs, intervals, buffer sizes).
//
// Files:
// - lifecycle.go          (this file): all config structs + the Validate/GetMaxAttemptsForAPI methods
// - lifecycle_defaults.go: DefaultLifecycleConfig factory + defaultUploadTempDir helper
// - lifecycle_env.go:      LoadLifecycleConfigFromEnv — overrides defaults through ENV
//
// Shared validation utilities live in enricher_config.go.
package config

import (
	"fmt"
	"time"
)

// LifecycleConfig holds all resource lifecycle parameters.
type LifecycleConfig struct {
	InformerPool       InformerPoolConfig       `json:"informer_pool"`
	AggregatorPool     AggregatorPoolConfig     `json:"aggregator_pool"`
	PollerPool         PollerPoolConfig         `json:"poller_pool"`
	ClientPool         ClientPoolConfig         `json:"client_pool"`
	Subscription       SubscriptionConfig       `json:"subscription"`
	Upload             UploadSessionConfig      `json:"upload"`
	ClusterManager     ClusterManagerConfig     `json:"cluster_manager"`
	ControllerLogs     ControllerLogsConfig     `json:"controller_logs"`
	Events             EventsConfig             `json:"events"`
	Session            SessionConfig            `json:"session"`
	Logs               LogsConfig               `json:"logs"`
	BulkSync           BulkSyncConfig           `json:"bulk_sync"`
	Auth               AuthConfig               `json:"auth"`                // AuthService RBAC
	AccessScope        AccessScopeConfig        `json:"access_scope"`        // Desktop access scope
	SubscriptionRepair SubscriptionRepairConfig `json:"subscription_repair"` // replaced periodic bulk sync
	KubeletStats       KubeletStatsConfig       `json:"kubelet_stats"`       // StatsService
	MetricsStore       MetricsStoreConfig       `json:"metrics_store"`       // Cluster Dashboard from Prometheus / VictoriaMetrics
	ResourceSchema     ResourceSchemaConfig     `json:"resource_schema"`     // GetResourceSchema reads of OpenAPI v3
	Download           DownloadConfig           `json:"download"`            // DownloadFile backpressure
	Sessions           SessionsConfig           `json:"sessions"`            // TTL reaper
	Helm               HelmConfig               `json:"helm"`                // HelmService operations
	BulkAction         BulkActionConfig         `json:"bulk_action"`         // Bulk workload, label, delete, CronJob and Job actions
}

// BulkActionConfig bounds one bulk action request (scale, restart, set image,
// set env, label, delete, CronJob suspend/resume/trigger, Job retrigger)
// against its cluster. A request covers one namespace
// and one kind of a selection; the web UI runs up to three of them at once, so
// a selection across namespaces may reach three times these limits. The rate
// is the request's, shared by its clients, not each client's: client-go's own
// 5 per second made a scale of 200 Deployments take two minutes. Desktop sets
// these in its own config (desktop/backend/scout.go): the embedded Scout reads
// no environment.
type BulkActionConfig struct {
	// Workers is how many targets of one request are in flight at once.
	// Default: 4
	// ENV: SCOUT_BULK_ACTION_WORKERS
	Workers int `json:"workers"`

	// QPS is the Kubernetes API requests per second one request may send once
	// its burst is spent.
	// Default: 30
	// ENV: SCOUT_BULK_ACTION_QPS
	QPS int `json:"qps"`

	// Burst is how many requests one request may send back to back before QPS
	// paces it (the size of its token bucket); raised to QPS when lower.
	// Default: 60
	// ENV: SCOUT_BULK_ACTION_BURST
	Burst int `json:"burst"`
}

// HelmConfig holds the HelmService operations configuration.
type HelmConfig struct {
	// OperationTimeout bounds one rollback, redeploy, uninstall or values
	// upgrade, waiting for the resources included (the Helm CLI's --timeout),
	// and each of its API calls.
	// Default: 5m
	// ENV: SCOUT_HELM_OPERATION_TIMEOUT
	OperationTimeout time.Duration `json:"operation_timeout"`

	// Sources is the chart sources list of a server, JSON (see
	// core/helm/sources); empty: no outbound chart request at all. Desktop
	// reads the user's Helm repositories instead.
	// ENV: SCOUT_HELM_SOURCES
	Sources string `json:"-"`

	// AppSourcesFile is Desktop's own chart sources list (the app sets it to a
	// file of its config directory); empty: none.
	// ENV: SCOUT_HELM_APP_SOURCES_FILE
	AppSourcesFile string `json:"-"`

	// SourceTimeout bounds one request to a chart source.
	// Default: 30s
	// ENV: SCOUT_HELM_SOURCE_TIMEOUT
	SourceTimeout time.Duration `json:"source_timeout"`

	// IndexTTL is how long a repository index is kept before it is fetched again.
	// Default: 10m
	// ENV: SCOUT_HELM_INDEX_TTL
	IndexTTL time.Duration `json:"index_ttl"`

	// IndexCacheMiB bounds the indexes kept together, by their size on the wire.
	// Default: 64
	// ENV: SCOUT_HELM_INDEX_CACHE_MIB
	IndexCacheMiB int `json:"index_cache_mib"`

	// MaxIndexMiB bounds one repository index (or an OCI tag list);
	// MaxChartMiB one chart archive, HTTP or OCI, checked before it is read
	// whole.
	// Defaults: 32, 16
	// ENV: SCOUT_HELM_MAX_INDEX_MIB, SCOUT_HELM_MAX_CHART_MIB
	MaxIndexMiB int `json:"max_index_mib"`
	MaxChartMiB int `json:"max_chart_mib"`

	// SourceErrorTTL is how long a failed index or tag list fetch is
	// remembered: a source that does not answer costs one timeout per period,
	// not one per chart that asks about it.
	// Default: 1m
	// ENV: SCOUT_HELM_SOURCE_ERROR_TTL
	SourceErrorTTL time.Duration `json:"source_error_ttl"`

	// SourceConcurrency bounds the chart lookups in flight for one request.
	// Default: 4
	// ENV: SCOUT_HELM_SOURCE_CONCURRENCY
	SourceConcurrency int `json:"source_concurrency"`

	// MaxRedirects bounds the redirects one chart request follows.
	// Default: 5
	// ENV: SCOUT_HELM_MAX_REDIRECTS
	MaxRedirects int `json:"max_redirects"`

	// CredentialsTTL is how long a source's credentials are kept before they
	// are read again — from its Secret on a server (a rotation takes effect
	// within it), from the system keychain on Desktop.
	// Default: 1m
	// ENV: SCOUT_HELM_CREDENTIALS_TTL
	CredentialsTTL time.Duration `json:"credentials_ttl"`

	// ArtifactHub lets a server search the public Artifact Hub catalog and
	// install the charts it lists, from the repository the catalog names
	// (public addresses only). Off: no request to it at all. Desktop has it on
	// whatever this says.
	// Default: false
	// ENV: SCOUT_HELM_ARTIFACT_HUB
	ArtifactHub bool `json:"artifact_hub"`
}

// SessionsConfig controls the SessionManager TTL reaper.
//
// Distinct from SessionConfig (AttachPortForward/WatchExecOutput resilience)
// and an extension's user-session TTL. All three coexist.
type SessionsConfig struct {
	// ExecIdleTTL — exec session reaped after this much idle time.
	// 0 disables exec reaping. ENV: SCOUT_SESSION_EXEC_IDLE_TTL (default: 30m)
	ExecIdleTTL time.Duration `json:"exec_idle_ttl"`

	// ExecCloseGrace — how long closing a terminal (TTY exec session) lets its
	// shell end on its own (^C ^C, then ^D, in rounds) before the stream is
	// cut. 0 cuts at once, which leaves the shell running in the container.
	// ENV: SCOUT_SESSION_EXEC_CLOSE_GRACE (default: 2s, 0–3s)
	ExecCloseGrace time.Duration `json:"exec_close_grace"`

	// PfIdleTTL — port-forward reap threshold when auto-close enabled.
	// 0 disables PF reaping. ENV: SCOUT_SESSION_PF_IDLE_TTL (default: 8h)
	PfIdleTTL time.Duration `json:"pf_idle_ttl"`

	// PfAutoCloseEnabled — master toggle for PF reaping.
	// ENV: SCOUT_SESSION_PF_AUTOCLOSE_ENABLED (default: true)
	PfAutoCloseEnabled bool `json:"pf_autoclose_enabled"`

	// PfHealthGraceProbes — PF reap requires this many consecutive probe
	// failures IN ADDITION to idle TTL. 0 disables the probe gate.
	// Effective time-grace ≈ PfHealthGraceProbes × DefaultHealthCheckInterval
	// (where DefaultHealthCheckInterval = 30s in portforward_health.go).
	// ENV: SCOUT_SESSION_PF_HEALTH_GRACE_PROBES (default: 3)
	PfHealthGraceProbes int `json:"pf_health_grace_probes"`

	// ReaperInterval — reaper sweep cadence. Must be > 0.
	// ENV: SCOUT_SESSION_REAPER_INTERVAL (default: 1m)
	ReaperInterval time.Duration `json:"reaper_interval"`

	// ReapDrainDelay — sleep between sending ERROR{idle_timeout} on the
	// attached AttachPortForward stream and calling Unregister on a PF
	// session, giving the remote client time to receive the event. 0 skips
	// the drain (abrupt close). The drain is ctx-cancellable inside
	// reapOnce — SIGTERM aborts the sweep.
	// ENV: SCOUT_SESSION_REAP_DRAIN_DELAY (default: 500ms)
	ReapDrainDelay time.Duration `json:"reap_drain_delay"`

	// ShutdownTimeout bounds the session manager's stop on process shutdown:
	// the owner of external sessions (remote port-forward) stops its sessions
	// first, then the manager stops its own, within this one budget.
	// Zero (a config built in code) keeps the session manager's default.
	// ENV: SCOUT_SESSION_SHUTDOWN_TIMEOUT (default: 10s, 1s–5m)
	ShutdownTimeout time.Duration `json:"shutdown_timeout"`
}

// Bounds of SessionsConfig.ShutdownTimeout.
const (
	MinSessionsShutdownTimeout = time.Second
	MaxSessionsShutdownTimeout = 5 * time.Minute
)

// MaxSessionsExecCloseGrace bounds SessionsConfig.ExecCloseGrace below the
// credential session close timeout (5s) that bounds a close from a request or
// a credential change: the cut and the wait for the workers need time after
// the grace, or every such close of a shell that does not end would report a
// close that did not finish in time.
const MaxSessionsExecCloseGrace = 3 * time.Second

// Validate returns an error for invalid SessionsConfig values.
//
// Zero durations / counts mean "disabled" for their respective fields,
// except ReaperInterval which must be > 0 for the reaper to run at all.
// Wired into LifecycleConfig.Validate() via enricher_config.go so
// misconfiguration is caught at process startup.
func (c SessionsConfig) Validate() error {
	if c.ExecIdleTTL < 0 {
		return fmt.Errorf("sessions.exec_idle_ttl must be >= 0, got %s", c.ExecIdleTTL)
	}
	if c.ExecCloseGrace < 0 || c.ExecCloseGrace > MaxSessionsExecCloseGrace {
		return fmt.Errorf("sessions.exec_close_grace must be between 0 and %s, got %s",
			MaxSessionsExecCloseGrace, c.ExecCloseGrace)
	}
	if c.PfIdleTTL < 0 {
		return fmt.Errorf("sessions.pf_idle_ttl must be >= 0, got %s", c.PfIdleTTL)
	}
	if c.PfHealthGraceProbes < 0 {
		return fmt.Errorf("sessions.pf_health_grace_probes must be >= 0, got %d", c.PfHealthGraceProbes)
	}
	if c.ReaperInterval <= 0 {
		return fmt.Errorf("sessions.reaper_interval must be > 0, got %s", c.ReaperInterval)
	}
	if c.ReapDrainDelay < 0 {
		return fmt.Errorf("sessions.reap_drain_delay must be >= 0, got %s", c.ReapDrainDelay)
	}
	if c.ShutdownTimeout != 0 && (c.ShutdownTimeout < MinSessionsShutdownTimeout || c.ShutdownTimeout > MaxSessionsShutdownTimeout) {
		return fmt.Errorf("sessions.shutdown_timeout must be between %s and %s, got %s",
			MinSessionsShutdownTimeout, MaxSessionsShutdownTimeout, c.ShutdownTimeout)
	}
	return nil
}

// InformerPoolConfig holds the InformerPool configuration.
type InformerPoolConfig struct {
	TTL             time.Duration `json:"ttl"`               // Lifetime of an unused informer
	WatchCloseGrace time.Duration `json:"watch_close_grace"` // Grace window before a benign bare watch-close is promoted to a client ERROR (debounce)
	// CompactCache keeps cached objects in their wire form (protobuf for built-in
	// types, compact JSON otherwise) and decodes them per read.
	// false is the kill switch back to Unstructured in the cache.
	CompactCache bool `json:"compact_cache"`
	// ObjectTTL is the idle lifetime of a one-object informer (a detail page);
	// short — each holds an API connection of its own.
	ObjectTTL time.Duration `json:"object_ttl"`
}

// AggregatorPoolConfig holds the MetricsAggregatorPool configuration.
type AggregatorPoolConfig struct {
	TTL          time.Duration `json:"ttl"`           // Lifetime of an unused aggregator
	StartTimeout time.Duration `json:"start_timeout"` // Timeout for aggregator Start() (cache sync)
}

// PollerPoolConfig holds the MetricsPollerPool configuration.
type PollerPoolConfig struct {
	TTL             time.Duration `json:"ttl"`              // Lifetime of an unused poller
	CleanupInterval time.Duration `json:"cleanup_interval"` // Interval for checking idle pollers
}

// ClientPoolConfig holds the ClientPool configuration.
type ClientPoolConfig struct {
	MaxIdleTime          time.Duration `json:"max_idle_time"`           // Maximum client idle time
	CleanupInterval      time.Duration `json:"cleanup_interval"`        // Interval for cleaning up inactive clients
	MaxClientsPerCluster int           `json:"max_clients_per_cluster"` // Maximum clients per cluster
}

// SubscriptionConfig holds the Subscription configuration.
type SubscriptionConfig struct {
	HeartbeatInterval   time.Duration `json:"heartbeat_interval"`     // Heartbeat send interval
	BufferSize          int           `json:"buffer_size"`            // Subscription buffer size
	EventBufferSize     int           `json:"event_buffer_size"`      // Shared event buffer size
	PostBulkGracePeriod time.Duration `json:"post_bulk_grace_period"` // Delay after bulk sync

	// ReplayDeliveryTimeout bounds how long a subscription whose selector needs
	// the object waits, after registering its handler, for the source's replay
	// of its cache before the bulk sync starts: the replay is then
	// buffered unchecked instead of decoded for the selector. On timeout the
	// bulk sync starts anyway and the rest of the replay is checked as before.
	// Default: 1s. ENV: SCOUT_SUBSCRIPTION_REPLAY_DELIVERY_TIMEOUT
	ReplayDeliveryTimeout time.Duration `json:"replay_delivery_timeout"`

	// Resilience: error handling and recovery parameters
	ErrorTimeout            time.Duration `json:"error_timeout"`             // Sliding window: force close if the informer does not retry for longer than this (default: 90s)
	MaxErrorDuration        time.Duration `json:"max_error_duration"`        // Absolute cap: force close after this time in error state (default: 3m, 0=disabled)
	FullResyncBatchSize     int           `json:"full_resync_batch_size"`    // Batch size for full resync after recovery (default: 250)
	ResyncBatchDelay        time.Duration `json:"resync_batch_delay"`        // Delay between batch sends (default: 25ms)
	InformerRecoveryTimeout time.Duration `json:"informer_recovery_timeout"` // Timeout waiting for informer recovery (default: 10s)

	// StreamSendTimeout is the maximum time to wait for stream.SendMsg() to complete.
	// If exceeded, subscription is force-closed to release resources.
	// Default: 10s. Set to 0 to disable (not recommended).
	// ENV: SCOUT_STREAM_SEND_TIMEOUT
	StreamSendTimeout time.Duration `json:"stream_send_timeout"`

	// StreamSendInterval is the minimum pause between consecutive stream.SendMsg() calls.
	// Reduces transport buffer pressure by giving clients time to read between sends.
	// Default: 700µs (light throttling). Set to 0 to disable (maximum throughput).
	// ENV: SCOUT_STREAM_SEND_INTERVAL
	StreamSendInterval time.Duration `json:"stream_send_interval"`

	// EndpointEnricherDebounce is the debounce delay for endpoint-triggered MODIFIED events.
	// Coalesces rapid endpoint changes (e.g., rolling update 50 pods → 1-2 events).
	// Default: 300ms. Set to 0 to disable (fires immediately, not recommended for production).
	// ENV: SCOUT_SUBSCRIPTION_ENDPOINT_ENRICHER_DEBOUNCE
	EndpointEnricherDebounce time.Duration `json:"endpoint_enricher_debounce"`

	// NodeMetricsEnricherDebounce is the global batch debounce delay for node-metrics-triggered MODIFIED events.
	// Coalesces rapid metric updates (e.g., poller updates all 1000 nodes → 1 batch event).
	// Default: 500ms. Set to 0 to disable (fires immediately, not recommended for production).
	// ENV: SCOUT_SUBSCRIPTION_NODE_METRICS_ENRICHER_DEBOUNCE
	NodeMetricsEnricherDebounce time.Duration `json:"node_metrics_enricher_debounce"`

	// NodeMetricsEnricherAcquireTimeout is the blocking timeout for hybrid Acquire on MetricsAggregatorPool.
	// If aggregator Start() doesn't complete within this timeout, enricher activates deferred mode.
	// Default: 5s. Set to 0 to block indefinitely (until Start completes or caller cancels).
	// ENV: SCOUT_SUBSCRIPTION_NODE_METRICS_ENRICHER_ACQUIRE_TIMEOUT
	NodeMetricsEnricherAcquireTimeout time.Duration `json:"node_metrics_enricher_acquire_timeout"`

	// NamespaceMetricsEnricherDebounce is the global batch debounce delay for namespace-metrics-triggered MODIFIED events.
	// Default: 500ms. Set to 0 to disable.
	// ENV: SCOUT_SUBSCRIPTION_NAMESPACE_METRICS_ENRICHER_DEBOUNCE
	NamespaceMetricsEnricherDebounce time.Duration `json:"namespace_metrics_enricher_debounce"`

	// NamespaceMetricsEnricherAcquireTimeout is the blocking timeout for Acquire on NamespaceMetricsAggregatorPool.
	// Default: 5s. Set to 0 to block indefinitely.
	// ENV: SCOUT_SUBSCRIPTION_NAMESPACE_METRICS_ENRICHER_ACQUIRE_TIMEOUT
	NamespaceMetricsEnricherAcquireTimeout time.Duration `json:"namespace_metrics_enricher_acquire_timeout"`

	// NamespaceMetricsAggregatorDebounce is the debounce interval for namespace-level recalculation
	// inside NamespaceMetricsAggregator. Coalesces pod events across namespaces.
	// Default: 100ms. Set to 0 to disable.
	// ENV: SCOUT_NAMESPACE_METRICS_AGGREGATOR_DEBOUNCE
	NamespaceMetricsAggregatorDebounce time.Duration `json:"namespace_metrics_aggregator_debounce"`

	// WorkloadMetricsEnricherDebounce is the global batch debounce delay for workload-metrics-triggered MODIFIED events.
	// Default: 500ms. Set to 0 to disable.
	// ENV: SCOUT_SUBSCRIPTION_WORKLOAD_METRICS_ENRICHER_DEBOUNCE
	WorkloadMetricsEnricherDebounce time.Duration `json:"workload_metrics_enricher_debounce"`

	// WorkloadMetricsEnricherAcquireTimeout is the blocking timeout for Acquire on WorkloadMetricsAggregatorPool.
	// Default: 5s. Set to 0 to block indefinitely.
	// ENV: SCOUT_SUBSCRIPTION_WORKLOAD_METRICS_ENRICHER_ACQUIRE_TIMEOUT
	WorkloadMetricsEnricherAcquireTimeout time.Duration `json:"workload_metrics_enricher_acquire_timeout"`

	// WorkloadMetricsAggregatorDebounce is the debounce interval for workload-level recalculation
	// inside WorkloadMetricsAggregator. Coalesces pod events across workloads.
	// Default: 100ms. Set to 0 to disable.
	// ENV: SCOUT_WORKLOAD_METRICS_AGGREGATOR_DEBOUNCE
	WorkloadMetricsAggregatorDebounce time.Duration `json:"workload_metrics_aggregator_debounce"`

	// SelectorExitSynthesis enables synthetic DELETED/ADDED events when an
	// object enters/exits a watch's label or field selector. Default: true.
	// Covers both LIVE-path predicate-leg synthesis AND bulk-resync diff-prune
	// recovery. Set to false for clients that do not need filter-exit semantics
	// (kill-switch for strict UID-tracking clients).
	// ENV: SCOUT_SUBSCRIPTION_SELECTOR_EXIT_SYNTHESIS
	SelectorExitSynthesis bool `json:"selector_exit_synthesis"`
}

// UploadSessionConfig holds the upload session management configuration.
type UploadSessionConfig struct {
	SessionTTL            time.Duration `json:"session_ttl"`             // Lifetime of an inactive session
	CleanupInterval       time.Duration `json:"cleanup_interval"`        // How often expired sessions are checked
	MaxConcurrentSessions int           `json:"max_concurrent_sessions"` // Limit on concurrent sessions
	TempDir               string        `json:"temp_dir"`                // Directory for temp files

	// AllowLocalFilePath permits reading files from host filesystem during upload.
	// Only enable in embedded mode where client and server are the same process.
	// Default: false (secure default for standalone deployments).
	// ENV: SCOUT_UPLOAD_ALLOW_LOCAL_FILE_PATH
	AllowLocalFilePath bool `json:"allow_local_file_path"`
}

// ClusterManagerConfig holds the ClusterManager configuration.
type ClusterManagerConfig struct {
	// Health Validation
	ValidationInterval       time.Duration `json:"validation_interval"`        // Background validation interval (default: 60s)
	ValidationTimeout        time.Duration `json:"validation_timeout"`         // Timeout for one cluster's healthcheck (default: 5s)
	ValidationHardTimeout    time.Duration `json:"validation_hard_timeout"`    // Outer deadline for a full validateAllClusters pass — releases gate if a worker wedges (default: max(30s, ValidationTimeout×6); <=0 disables the wrapper). ENV: SCOUT_CLUSTER_VALIDATION_HARD_TIMEOUT
	ValidationWorkers        int           `json:"validation_workers"`         // Parallel workers for periodic validation (default: 20)
	InitialValidationWorkers int           `json:"initial_validation_workers"` // Parallel workers for the initial validation at startup (default: 100)

	// MaxConcurrentExecLaunches limits the number of CONCURRENT launches of
	// exec-credential plugins. It is NOT the size of the worker pool: cheap
	// checks (TCP/GET) stay fully parallel, only the expensive operation —
	// spawning a process — takes the semaphore.
	//
	// Why: on a desktop a kubeconfig can hold dozens of exec clusters, and with
	// InitialValidationWorkers=100 the startup pass spawns them all at once.
	// Measured on Windows: 25 × gke-gcloud-auth-plugin + 6 × aws kept 24–28 live
	// processes for 25 seconds in a row and left the renderer ~1/26 of the CPU —
	// the app window opened after 14 seconds.
	//
	// ⚠️ Default 0 = NO LIMIT (today's behaviour, bit for bit). The problem is
	// desktop-specific: on a server the kubeconfig is a pod SA or Silent plugins,
	// and a width of 6 there would stretch the pass to 17 waves, risking not
	// fitting into ValidationHardTimeout. Only an embedded host sets the value
	// (the Desktop app: the number of logical CPUs).
	//
	// ⚠️ Validation of the value lives in the consumer, execauth.WithMaxConcurrentLaunches,
	// not in LifecycleConfig.Validate(): on the embedded path Validate() is not
	// called at all (the only production call is LoadLifecycleConfigFromEnv).
	// ENV (standalone only): SCOUT_CLUSTER_MAX_CONCURRENT_EXEC_LAUNCHES
	MaxConcurrentExecLaunches int `json:"max_concurrent_exec_launches"`

	// LowPriorityExecLaunches runs non-interactive launches of Silent-class exec
	// plugins (gcloud, aws, …) below normal scheduling priority, so that what does
	// launch yields the CPU to the user's foreground work
	// (execauth.WithLowPriorityLaunches). Interactive launches and plugins that may
	// open a browser keep normal priority: the browser would inherit the lowered one.
	//
	// Default false — a server has no foreground to protect. The Desktop app
	// turns it on. ENV (standalone only): SCOUT_CLUSTER_LOW_PRIORITY_EXEC_LAUNCHES
	LowPriorityExecLaunches bool `json:"low_priority_exec_launches"`

	// InitialValidationOnDemand hands the moment of the FIRST validation pass to
	// the host: scout does not start it at startup but waits for a request —
	// ForceRevalidate over all clusters works as "begin". Periodic passes are
	// not affected.
	//
	// Why: on a desktop the startup pass and the window opening compete for the
	// same CPU, and the pass wins. Measured on Windows (4 cores): even with a limit
	// on concurrent plugin launches the renderer sat idle for 9 seconds, because
	// the amount of work is fixed — 31 plugin launches hit 4 cores both as a crowd
	// and as a steady stream. Throttling does not cure it; what does is not
	// overlapping the storm with the first frame. Guessing the moment with a timer
	// is pointless — only the host knows it.
	//
	// Cost: the correct cluster status arrives later. Before the first pass,
	// clusters are served from the cache (exec clusters already as UNVERIFIED,
	// which is always done at startup), and ListClustersResponse honestly reports
	// ValidationInProgress=true. A safety net for a host that never asked: the
	// first pass runs on the first periodic tick.
	//
	// ⚠️ Default false = today's behaviour, the first pass at startup.
	// ⚠️ The mode is NOT derived from the embedded transport: pkg/embedded describes
	// the transport, not whether a UI exists, and a headless consumer would
	// silently wait for a request nobody can send. The host enables it explicitly.
	// ENV (standalone only): SCOUT_CLUSTER_INITIAL_VALIDATION_ON_DEMAND
	InitialValidationOnDemand bool `json:"initial_validation_on_demand"`

	// StartWithUnloadableKubeconfig lets the manager start when the kubeconfig
	// does not load — a file of the list with a name defined twice, or one the
	// system will not let it read: with no clusters and the problem logged; the
	// file watcher picks up the fixed file. Without it the start fails.
	//
	// ⚠️ Default false: a server fails at start, which its orchestrator shows.
	// Only the Desktop app sets it: there a failed start is an app that does
	// not open, and the files can be chosen again only from inside it.
	// No ENV: the host sets it.
	StartWithUnloadableKubeconfig bool `json:"start_with_unloadable_kubeconfig"`

	// File Watcher
	DebounceInterval time.Duration `json:"debounce_interval"` // Debounce interval for file events (default: 500ms)
	RetryAttempts    int           `json:"retry_attempts"`    // Attempts on reload error (default: 3)

	// WatchClusters
	WatcherBufferSize int `json:"watcher_buffer_size"` // Buffer size for each watcher channel (default: 100)

	// Discovery API
	DiscoveryTimeout          time.Duration `json:"discovery_timeout"`           // Timeout for a Discovery API call (default: 5s)
	DiscoveryDebounceInterval time.Duration `json:"discovery_debounce_interval"` // Debounce for WatchApiDiscovery (default: 2s)

	// Remote cluster discovery of the data path: every replica that
	// serves a remote cluster's requests keeps its own snapshot
	// (kubernetes.replicaDiscoveryResolver; the direct clusters' instance follows
	// ValidationInterval instead and never reads these). The core reads no environment for
	// these: a process may override them on its ClusterManager before it
	// serves (ClusterManager.ConfigureRemoteDiscovery); the fields keep the
	// defaults.
	//   - RemoteDiscoveryMissRefreshInterval: a type missing from a snapshot at
	//     least this old refetches it (a new CRD shows up within the interval;
	//     an unknown type never storms the connection).
	//   - RemoteDiscoveryMaxAge: a hit on an older snapshot refreshes it in the
	//     background and answers from the current one.
	//   - RemoteDiscoveryIdleTTL: a snapshot nobody used for this long is dropped.
	RemoteDiscoveryMissRefreshInterval time.Duration `json:"remote_discovery_miss_refresh_interval"` // default: 30s
	RemoteDiscoveryMaxAge              time.Duration `json:"remote_discovery_max_age"`               // default: 10m
	RemoteDiscoveryIdleTTL             time.Duration `json:"remote_discovery_idle_ttl"`              // default: 15m

	// TCP Keepalive for K8s REST clients — INFORMERS AND LONG-LIVED STREAMS ONLY.
	// Enables early detection of half-open TCP (silent network drops) on the two
	// long-lived transports: the informer dynamic client
	// (internal/kubernetes/informer/pool_informer.go) and the no-timeout caller
	// clientset (internal/kubernetes/caller_credential.go).
	// Detection time ≈ TCPKeepAlive × 9 OS probes. Default: 3s (~27s detection).
	//
	// This knob does NOT govern TICK transports — health validation, discovery
	// refresh, metrics polling, resource listing, topology crawl. Those deliberately
	// leave rest.Config.Dial unset so client-go's tlsTransportCache can hit instead of
	// minting a transport per call; client-go substitutes its own dialer with a 30s
	// keepalive for them, and their half-open detector is the HTTP/2 connection health
	// check client-go configures unconditionally (ReadIdleTimeout 30s + PingTimeout
	// 15s ⇒ ~45s), NOT the OS-probe formula above. Tuning this value has no effect on
	// cluster-health detection latency.
	//
	// Set to 0 to disable. ENV: SCOUT_TCP_KEEPALIVE_INTERVAL
	TCPKeepAlive time.Duration `json:"tcp_keepalive"`

	// ReachabilityProbeTimeout is the timeout for the auth-free TCP reachability
	// dial of a NeedsAuth cluster. The probe is a strict subset of the healthcheck
	// GET, so it MUST be < ValidationTimeout (clamped in Validate()).
	// Default: 3s (= half of ValidationTimeout, covers RTT with a margin).
	// ENV: SCOUT_CLUSTER_REACHABILITY_PROBE_TIMEOUT
	ReachabilityProbeTimeout time.Duration `json:"reachability_probe_timeout"`
}

// ControllerLogsConfig holds the WatchControllerLogs configuration.
type ControllerLogsConfig struct {
	// PodWatcherResyncPeriod is the resync period for the pod informer (default: 30s)
	PodWatcherResyncPeriod time.Duration `json:"pod_watcher_resync_period"`
}

// EventsConfig holds the Events API resilience configuration.
type EventsConfig struct {
	// Unified defaults for all Events APIs
	MaxReconnectAttempts int           `json:"max_reconnect_attempts"` // Maximum reconnect attempts (default: 5)
	ReconnectTimeout     time.Duration `json:"reconnect_timeout"`      // Total reconnect timeout (default: 30s)
	InitialBackoff       time.Duration `json:"initial_backoff"`        // Initial backoff (default: 1s)
	MaxBackoff           time.Duration `json:"max_backoff"`            // Maximum backoff (default: 16s)

	// Per-API overrides (optional, 0 = use unified default)
	ResourceEventsMaxAttempts   int `json:"resource_events_max_attempts"`   // Override for WatchResourceEvents
	NamespaceEventsMaxAttempts  int `json:"namespace_events_max_attempts"`  // Override for WatchNamespaceEvents
	ControllerEventsMaxAttempts int `json:"controller_events_max_attempts"` // Override for WatchControllerEvents
}

// GetMaxAttemptsForAPI returns the max attempts for a given API, with a fallback.
func (c *EventsConfig) GetMaxAttemptsForAPI(apiName string) int {
	switch apiName {
	case "RESOURCE_EVENTS":
		if c.ResourceEventsMaxAttempts > 0 {
			return c.ResourceEventsMaxAttempts
		}
	case "NAMESPACE_EVENTS":
		if c.NamespaceEventsMaxAttempts > 0 {
			return c.NamespaceEventsMaxAttempts
		}
	case "CONTROLLER_EVENTS":
		if c.ControllerEventsMaxAttempts > 0 {
			return c.ControllerEventsMaxAttempts
		}
	}

	// Fallback to unified default
	return c.MaxReconnectAttempts
}

// SessionConfig holds the Session APIs resilience configuration.
type SessionConfig struct {
	// AttachPortForward resilience
	PortForwardMaxAttempts      int           `json:"port_forward_max_attempts"`      // Max reconnect attempts (default: 3)
	PortForwardReconnectTimeout time.Duration `json:"port_forward_reconnect_timeout"` // Total reconnect timeout (default: 30s)
	PortForwardInitialBackoff   time.Duration `json:"port_forward_initial_backoff"`   // Initial backoff (default: 1s)
	PortForwardMaxBackoff       time.Duration `json:"port_forward_max_backoff"`       // Max backoff (default: 10s)
	PortForwardPayloadBuffer    int           `json:"port_forward_payload_buffer"`    // Payload buffer size (default: 32KB)

	// WatchExecOutput resilience
	ExecOutputBufferSize     int           `json:"exec_output_buffer_size"`      // stdout/stderr buffer size (default: 4KB)
	ExecExitWaitTimeout      time.Duration `json:"exec_exit_wait_timeout"`       // Wait for final output (default: 5s)
	ExecFinalFlushTimeout    time.Duration `json:"exec_final_flush_timeout"`     // Final flush timeout (default: 5s)
	ExecExitCodeHintsEnabled bool          `json:"exec_exit_code_hints_enabled"` // Enable exit code hints fallback (default: true)
	ExecPodStatusCacheTTL    time.Duration `json:"exec_pod_status_cache_ttl"`    // Cache TTL for pod status (default: 5s)
}

// AuthConfig holds the AuthService (RBAC permissions API) configuration.
type AuthConfig struct {
	// ConcurrencyLimit is the maximum number of concurrent SelfSubjectRulesReview requests;
	// their rate follows it (10 a second for each).
	// Default: 10
	// ENV: SCOUT_AUTH_CONCURRENCY_LIMIT
	ConcurrencyLimit int `json:"concurrency_limit"`

	// RequestTimeout is the overall timeout for GetAllPermissions (all namespaces):
	// it then answers with the namespaces it has. Keep it below the timeout of a
	// proxy in front of Scout (30s in the Server chart's Envoy), or that one
	// ends the request and the caller gets an error instead.
	// Default: 25s
	// ENV: SCOUT_AUTH_REQUEST_TIMEOUT
	RequestTimeout time.Duration `json:"request_timeout"`

	// SingleTimeout is the timeout for one SelfSubjectRulesReview request (per namespace)
	// Default: 5s
	// ENV: SCOUT_AUTH_SINGLE_TIMEOUT
	SingleTimeout time.Duration `json:"single_timeout"`
}

// KubeletStatsConfig holds the Kubelet Stats API (StatsService) configuration.
type KubeletStatsConfig struct {
	// RequestTimeout is the overall timeout of the gRPC request (validation + API call + conversion)
	// Default: 30s
	// ENV: SCOUT_KUBELET_STATS_REQUEST_TIMEOUT
	RequestTimeout time.Duration `json:"request_timeout"`

	// KubeletTimeout is the timeout of the API proxy call to the kubelet (subset of RequestTimeout)
	// Default: 25s
	// ENV: SCOUT_KUBELET_STATS_KUBELET_TIMEOUT
	KubeletTimeout time.Duration `json:"kubelet_timeout"`
}

// DownloadConfig holds the file download operations configuration.
type DownloadConfig struct {
	// BufferMultiplier is the chunk size multiplier for the buffer between exec stdout and the tar reader.
	// Buffer = ChunkSize * BufferMultiplier.
	// Under backpressure from the gRPC client, the buffer lets exec keep writing,
	// preventing the SPDY idle timeout.
	// Default: 256 (with ChunkSize 32KB → 8MB buffer).
	// ENV: SCOUT_DOWNLOAD_BUFFER_MULTIPLIER
	BufferMultiplier int `json:"buffer_multiplier"`

	// AllowLocalTargetPath permits writing files to a host filesystem path during download.
	// Only enable in embedded mode where client and server are the same process.
	// When true and local_target_path is set in DownloadFileRequest, Scout writes the file
	// directly to that path and sends progress-only FileChunk messages (data is empty).
	// Default: false (secure default for standalone deployments).
	// ENV: SCOUT_DOWNLOAD_ALLOW_LOCAL_TARGET_PATH
	AllowLocalTargetPath bool `json:"allow_local_target_path"`

	// ExitGrace bounds the wait for the pod's tar process to end once Scout,
	// having read the whole archive, closes its stdin (the process waits for
	// that EOF so the exec transport is not closed with the file's tail still
	// in flight). The close does not always arrive at once — seen on k3s 1.35
	// over WebSocket: a few seconds on some large downloads, though client-go
	// sends it at once. Past ExitGrace the exec is cancelled. That is
	// harmless — the data is complete, and the closed connection ends the
	// process's stdin too — so the grace only decides whether tar's exit
	// status is seen.
	// Default: 2s.
	// ENV: SCOUT_DOWNLOAD_EXIT_GRACE
	ExitGrace time.Duration `json:"exit_grace"`
}

// LogsConfig holds the log streaming resilience configuration.
type LogsConfig struct {
	// MaxReconnectAttempts is how many requests in a row may fail before a container's log is given up: of the pod,
	// or of the log of a container that has finished. The log of a live container is tried for as long as it lives
	// Default: 5
	// ENV: SCOUT_LOG_STREAM_MAX_RECONNECT_ATTEMPTS
	MaxReconnectAttempts int `json:"max_reconnect_attempts"`

	// ReconnectTimeout is how long the pod watch of a controller's logs waits for an unavailable credential
	// Default: 30s
	// ENV: SCOUT_LOG_STREAM_RECONNECT_TIMEOUT
	ReconnectTimeout time.Duration `json:"reconnect_timeout"`

	// IdleTimeout is how long a log may stay silent before it is opened again, from its last line
	// Default: 10m
	// ENV: SCOUT_LOG_STREAM_IDLE_TIMEOUT
	IdleTimeout time.Duration `json:"idle_timeout"`
}

// Validate is defined in enricher_config.go (together with validation utilities)
