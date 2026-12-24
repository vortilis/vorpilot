// Package config - lifecycle_defaults.go
//
// Default values factory for LifecycleConfig. All lifecycle tuning defaults
// live here (TTLs, timeouts, buffer sizes, retry counts) — edit this file
// to change production defaults, use lifecycle_env.go for ENV overrides.
//
// Type declarations live in lifecycle.go.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// defaultHelmConfig is the HelmService defaults (see HelmConfig).
func defaultHelmConfig() HelmConfig {
	return HelmConfig{
		OperationTimeout: 5 * time.Minute, SourceTimeout: 30 * time.Second, IndexTTL: 10 * time.Minute,
		IndexCacheMiB: 64, MaxIndexMiB: 32, MaxChartMiB: 16,
		SourceErrorTTL: time.Minute, SourceConcurrency: 4, MaxRedirects: 5, CredentialsTTL: time.Minute,
	}
}

// DefaultLifecycleConfig returns the default configuration.
func DefaultLifecycleConfig() *LifecycleConfig {
	config := &LifecycleConfig{
		InformerPool:       defaultInformerPoolConfig(),
		AggregatorPool:     defaultAggregatorPoolConfig(),
		PollerPool:         defaultPollerPoolConfig(),
		ClientPool:         defaultClientPoolConfig(),
		Subscription:       defaultSubscriptionConfig(),
		Upload:             defaultUploadSessionConfig(),
		ClusterManager:     defaultClusterManagerConfig(),
		ControllerLogs:     ControllerLogsConfig{PodWatcherResyncPeriod: 30 * time.Second},
		Events:             defaultEventsConfig(),
		Session:            defaultSessionConfig(),
		Logs:               LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second, IdleTimeout: 10 * time.Minute},
		BulkSync:           BulkSyncConfig{ChunkSize: 500, MaxChunks: 100},
		Auth:               AuthConfig{ConcurrencyLimit: 10, RequestTimeout: 25 * time.Second, SingleTimeout: 5 * time.Second},
		AccessScope:        defaultAccessScopeConfig(),
		KubeletStats:       KubeletStatsConfig{RequestTimeout: 60 * time.Second, KubeletTimeout: 55 * time.Second},
		MetricsStore:       defaultMetricsStoreConfig(),
		ResourceSchema:     DefaultResourceSchemaConfig(),
		Download:           DownloadConfig{BufferMultiplier: 256, ExitGrace: 2 * time.Second},
		Sessions:           defaultSessionsConfig(),
		Helm:               defaultHelmConfig(),
		SubscriptionRepair: DefaultSubscriptionRepairConfig(),
		BulkAction:         BulkActionConfig{Workers: 4, QPS: 30, Burst: 60},
	}

	// Set enricher-related defaults (defined in enricher_config.go)
	defaultEnricherConfig(&config.Subscription)

	return config
}

func defaultInformerPoolConfig() InformerPoolConfig {
	return InformerPoolConfig{TTL: 5 * time.Minute, WatchCloseGrace: 5 * time.Second, CompactCache: true, ObjectTTL: 20 * time.Second}
}

func defaultAggregatorPoolConfig() AggregatorPoolConfig {
	return AggregatorPoolConfig{TTL: 5 * time.Minute, StartTimeout: 60 * time.Second}
}

func defaultPollerPoolConfig() PollerPoolConfig {
	return PollerPoolConfig{TTL: 5 * time.Minute, CleanupInterval: 5 * time.Minute}
}

func defaultClientPoolConfig() ClientPoolConfig {
	return ClientPoolConfig{MaxIdleTime: 30 * time.Minute, CleanupInterval: 5 * time.Minute, MaxClientsPerCluster: 10}
}

func defaultSubscriptionConfig() SubscriptionConfig {
	return SubscriptionConfig{
		HeartbeatInterval: 30 * time.Second, BufferSize: 1000, EventBufferSize: 10000,
		PostBulkGracePeriod: 25 * time.Millisecond, ReplayDeliveryTimeout: time.Second, ErrorTimeout: 90 * time.Second, MaxErrorDuration: 3 * time.Minute,
		FullResyncBatchSize: 250, ResyncBatchDelay: 25 * time.Millisecond,
		InformerRecoveryTimeout: 10 * time.Second, StreamSendTimeout: 10 * time.Second,
		StreamSendInterval: 400 * time.Microsecond, SelectorExitSynthesis: true,
	}
}

func defaultUploadSessionConfig() UploadSessionConfig {
	return UploadSessionConfig{
		SessionTTL: 5 * time.Minute, CleanupInterval: time.Minute,
		MaxConcurrentSessions: 100, TempDir: defaultUploadTempDir(),
	}
}

func defaultClusterManagerConfig() ClusterManagerConfig {
	return ClusterManagerConfig{
		ValidationInterval: 60 * time.Second, ValidationTimeout: 5 * time.Second,
		ValidationHardTimeout: 30 * time.Second, ValidationWorkers: 20,
		InitialValidationWorkers: 100, MaxConcurrentExecLaunches: 0,
		InitialValidationOnDemand: false, StartWithUnloadableKubeconfig: false,
		DebounceInterval: 500 * time.Millisecond, RetryAttempts: 3,
		WatcherBufferSize: 100, DiscoveryTimeout: 5 * time.Second,
		DiscoveryDebounceInterval: 2 * time.Second, TCPKeepAlive: 3 * time.Second,
		ReachabilityProbeTimeout:           3 * time.Second,
		RemoteDiscoveryMissRefreshInterval: 30 * time.Second, RemoteDiscoveryMaxAge: 10 * time.Minute,
		RemoteDiscoveryIdleTTL: 15 * time.Minute,
	}
}

func defaultEventsConfig() EventsConfig {
	return EventsConfig{
		MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second,
		InitialBackoff: time.Second, MaxBackoff: 16 * time.Second,
		ResourceEventsMaxAttempts: 0, NamespaceEventsMaxAttempts: 0, ControllerEventsMaxAttempts: 0,
	}
}

func defaultSessionConfig() SessionConfig {
	return SessionConfig{
		PortForwardMaxAttempts: 3, PortForwardReconnectTimeout: 30 * time.Second,
		PortForwardInitialBackoff: time.Second, PortForwardMaxBackoff: 10 * time.Second,
		PortForwardPayloadBuffer: 32 * 1024, ExecOutputBufferSize: 4 * 1024,
		ExecExitWaitTimeout: 5 * time.Second, ExecFinalFlushTimeout: 5 * time.Second,
		ExecExitCodeHintsEnabled: true, ExecPodStatusCacheTTL: 5 * time.Second,
	}
}

func defaultSessionsConfig() SessionsConfig {
	return SessionsConfig{
		ExecIdleTTL: 30 * time.Minute, ExecCloseGrace: 2 * time.Second, PfIdleTTL: 8 * time.Hour,
		PfAutoCloseEnabled: true, PfHealthGraceProbes: 3,
		ReaperInterval: time.Minute, ReapDrainDelay: 500 * time.Millisecond,
		ShutdownTimeout: 10 * time.Second,
	}
}

// defaultUploadTempDir returns the default temp directory for upload sessions.
// It is rooted at os.TempDir() and made per-user so that distinct OS users on a
// shared host never collide on a single 0700-owned directory:
//   - Unix (os.Getuid() >= 0): os.TempDir()/scout-uploads-<uid>
//     Linux: /tmp/scout-uploads-1000 (uid disambiguates the shared /tmp);
//     macOS: $TMPDIR is already per-user, e.g. /var/folders/.../T/scout-uploads-501.
//   - Windows (os.Getuid() == -1): os.TempDir()/scout-uploads (%TEMP% is already per-user).
//
// The SCOUT_UPLOAD_TEMP_DIR env override (lifecycle_env.go) is applied after this
// default and wins when set.
func defaultUploadTempDir() string {
	base := filepath.Join(os.TempDir(), "scout-uploads")
	if uid := os.Getuid(); uid >= 0 {
		return fmt.Sprintf("%s-%d", base, uid)
	}
	return base
}
