// config.go defines the top-level Config aggregate, Load (environment →
// per-subsystem sections → fail-fast validation) and the nil-safe deployment
// accessors (IsMainRole, ...).
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config holds the application configuration.
type Config struct {
	Server      ServerConfig    `json:"server"`
	Logger      LoggerConfig    `json:"logger"`
	Debug       DebugConfig     `json:"debug"`
	Metrics     MetricsConfig   `json:"metrics"`
	Health      HealthConfig    `json:"health"`
	Lifecycle   LifecycleConfig `json:"lifecycle"`
	BuffConn    BuffConnConfig  `json:"buffconn"`                                            // Embedded mode (in-memory gRPC)
	Topology    TopologyConfig  `json:"topology"`                                            // Topology Graph API configuration
	ProcessRole ProcessRole     `json:"process_role" env:"SCOUT_PROCESS_ROLE" expose:"true"` // Runtime role; independent of embedded/standalone mode
	Embedded    bool            `json:"embedded"`                                            // Set by NewEmbedded — disables OIDC guard (no Envoy in desktop)

	// ApplyCRDEstablishTimeout bounds the wait of ApplyManifest for a CRD applied
	// earlier in the same manifest before applying its objects, once per CRD;
	// ApplyCRDEstablishPollInterval is how often the CRD is read meanwhile
	// Defaults match operations.DefaultCRDEstablish*.
	ApplyCRDEstablishTimeout      time.Duration `json:"apply_crd_establish_timeout" env:"SCOUT_APPLY_CRD_ESTABLISH_TIMEOUT"`
	ApplyCRDEstablishPollInterval time.Duration `json:"apply_crd_establish_poll_interval" env:"SCOUT_APPLY_CRD_ESTABLISH_POLL_INTERVAL"`

	// DebugImage is the image the web UI offers for debug containers, for
	// clusters that cannot pull from Docker Hub. Scout itself does not use it:
	// every request names its image. Empty: the UI's own default.
	DebugImage string `json:"debug_image" env:"SCOUT_DEBUG_IMAGE" expose:"true"`

	// LicensingRequired says this process runs only under a licence an
	// extension verifies. The free core has no such licence: a standalone
	// Scout of this build refuses to start with it on (app_not_in_build.go)
	// and runs with it off as Server CE; an embedded Scout (Desktop) never
	// needs one. Default false: a build with an extension that needs a
	// licence is deployed with it set, and refuses to run unlicensed in a
	// cluster itself.
	// ENV: SCOUT_LICENSING_REQUIRED
	LicensingRequired bool `json:"licensing_required"`
}

// ServerConfig holds the gRPC server configuration.
type ServerConfig struct {
	Host         string        `json:"host"`
	Port         int           `json:"port"`
	ReadTimeout  time.Duration `json:"read_timeout"`
	WriteTimeout time.Duration `json:"write_timeout"`
	// Compression holds the compression settings.
	Compression CompressionConfig `json:"compression"`
	// Keepalive holds the gRPC keepalive settings (MaxConnectionAge is a safety net).
	Keepalive KeepaliveConfig `json:"keepalive"`
	// ShutdownDelay is how long a standalone Scout keeps serving after the
	// shutdown signal, before the shutdown proper: the time the proxy in front of it
	// needs to stop sending it requests (a replaced pod drops out of the
	// Service when the signal comes, the proxy learns of it later). The
	// extension hands its work over first (Runtime.BeginShutdown). Default 0:
	// shutdown starts at once. Not used embedded.
	// ENV: SCOUT_SHUTDOWN_DELAY
	ShutdownDelay time.Duration `json:"shutdown_delay"`
}

// CompressionConfig holds the gRPC compression settings.
type CompressionConfig struct {
	Enabled bool   `json:"enabled"`
	Type    string `json:"type"`  // "gzip", "deflate" or "snappy"
	Level   int    `json:"level"` // gzip compression level (1-9)
}

// KeepaliveConfig contains gRPC keepalive settings
type KeepaliveConfig struct {
	// MaxConnectionAge is the maximum duration a connection may exist
	// before being forcefully closed. Acts as safety net for stuck connections.
	// Default: 0 (disabled, connections live forever).
	// Recommended for production: 30m.
	// ENV: SCOUT_GRPC_MAX_CONNECTION_AGE
	MaxConnectionAge time.Duration `json:"max_connection_age"`

	// MaxConnectionAgeGrace is additional time after MaxConnectionAge
	// to allow pending RPCs to complete before forceful close.
	// Default: 30s.
	// ENV: SCOUT_GRPC_MAX_CONNECTION_AGE_GRACE
	MaxConnectionAgeGrace time.Duration `json:"max_connection_age_grace"`
}

// LoggerConfig holds the logger configuration.
type LoggerConfig struct {
	Level            string `json:"level"`
	Format           string `json:"format"`
	Output           string `json:"output"`
	Component        string `json:"component"`
	UseColoredOutput bool   `json:"use_colored_output"`
	ForceLogTypes    bool   `json:"force_log_types"`
}

// DebugConfig holds the debug server configuration.
type DebugConfig struct {
	Enabled      bool          `json:"enabled"`
	Port         int           `json:"port"`
	ReadTimeout  time.Duration `json:"read_timeout"`
	WriteTimeout time.Duration `json:"write_timeout"`
	EnableCORS   bool          `json:"enable_cors"`
}

// MetricsConfig holds the metrics configuration.
type MetricsConfig struct {
	Enabled        bool          `json:"enabled"`
	Namespace      string        `json:"namespace"`
	UpdateInterval time.Duration `json:"update_interval"`
	// Port of the metrics server (/metrics only); 0 = no server.
	// The debug server serves the same registry when it is on.
	Port int `json:"port"`
	// PerfDetail turns on the level B performance metrics (timings, per-cluster
	// breakdown). Default: off; SCOUT_PERF_DETAIL=true turns it on.
	PerfDetail bool `json:"perf_detail"`
	// AccessLog writes one INFO line per public RPC (SCOUT_ACCESS_LOG, default
	// on); never in embedded mode, where one user runs everything.
	AccessLog bool `json:"access_log"`
	// ClusterSizeInterval is how often the process that samples cluster sizes
	// counts each cluster's nodes, pods and namespaces
	// (SCOUT_CLUSTER_SIZE_INTERVAL, default 10m, at least 1m).
	ClusterSizeInterval time.Duration `json:"cluster_size_interval"`
}

// HealthConfig holds the health server configuration.
type HealthConfig struct {
	// Port of the health server (/readyz/<name> only, the readiness checks an
	// extension registers); 0 = no server, the checks go to the debug server
	// when that one runs.
	Port int `json:"port"`
}

// Load loads the configuration from environment variables.
func Load() (*Config, error) {
	return loadFrom(processEnv())
}

// LoadFrom is Load over env instead of the process environment: an
// extension that describes the core's settings sees through it which
// variables the core reads and what each value becomes.
func LoadFrom(env EnvSource) (*Config, error) {
	return loadFrom(envSource(env))
}

// Defaults is the config Scout runs with when nothing is set in the
// environment: the same loaders over an empty source, so the literals in the
// loaders and the substitutions of Validate are not repeated anywhere. An
// error means the defaults alone do not validate — a test keeps that from
// happening.
func Defaults() (*Config, error) {
	return loadFrom(emptyEnv)
}

// loadFrom builds and validates the config from one environment source.
func loadFrom(env envSource) (*Config, error) {
	processRole := ProcessRole(env.getEnv("SCOUT_PROCESS_ROLE", string(ProcessRoleDefault)))
	cfg := &Config{
		Server: env.loadServerConfig(),
		Logger: LoggerConfig{
			Level:            env.getEnv("SCOUT_LOG_LEVEL", "INFO"),
			Format:           env.getEnv("SCOUT_LOG_FORMAT", "colored"),
			Output:           env.getEnv("SCOUT_LOG_OUTPUT", "stdout"),
			Component:        env.getEnv("SCOUT_COMPONENT", "scout"),
			UseColoredOutput: env.getEnvBool("SCOUT_LOG_COLORED", true),
			ForceLogTypes:    env.getEnvBool("SCOUT_LOG_FORCE_TYPES", false),
		},
		Debug: DebugConfig{
			// Off unless asked for: it serves pprof and the process's internal state.
			// A readiness probe uses the health server (SCOUT_HEALTH_PORT) instead.
			Enabled:      env.getEnvBool("SCOUT_DEBUG_ENABLED", false),
			Port:         env.getEnvInt("SCOUT_DEBUG_PORT", 9090),
			ReadTimeout:  env.getEnvDuration("SCOUT_DEBUG_READ_TIMEOUT", 30*time.Second),
			WriteTimeout: env.getEnvDuration("SCOUT_DEBUG_WRITE_TIMEOUT", 30*time.Second),
			EnableCORS:   env.getEnvBool("SCOUT_DEBUG_CORS", true),
		},
		Metrics: MetricsConfig{
			Enabled:        env.getEnvBool("SCOUT_METRICS_ENABLED", true),
			Namespace:      env.getEnv("SCOUT_METRICS_NAMESPACE", "scout"),
			UpdateInterval: env.getEnvDuration("SCOUT_METRICS_UPDATE_INTERVAL", 30*time.Second),
			Port:           env.getEnvInt("SCOUT_METRICS_PORT", 0),
			PerfDetail:     env.getEnvBool("SCOUT_PERF_DETAIL", false),
			AccessLog:      env.getEnvBool("SCOUT_ACCESS_LOG", true),
			// Floored in validateLoaded: a shorter one would LIST every cluster
			// too often for a number that changes slowly.
			ClusterSizeInterval: env.getEnvDuration("SCOUT_CLUSTER_SIZE_INTERVAL", 10*time.Minute),
		},
		Health: HealthConfig{
			Port: env.getEnvInt("SCOUT_HEALTH_PORT", 0),
		},
		Lifecycle:   *loadLifecycleConfigFrom(env),
		BuffConn:    *loadBuffConnConfigFrom(env),
		Topology:    *loadTopologyConfigFrom(env),
		ProcessRole: processRole,

		ApplyCRDEstablishTimeout:      env.getEnvDuration("SCOUT_APPLY_CRD_ESTABLISH_TIMEOUT", 10*time.Second),
		ApplyCRDEstablishPollInterval: env.getEnvDuration("SCOUT_APPLY_CRD_ESTABLISH_POLL_INTERVAL", 200*time.Millisecond),

		DebugImage: env.getEnv("SCOUT_DEBUG_IMAGE", ""),

		LicensingRequired: env.getEnvBool("SCOUT_LICENSING_REQUIRED", false),
	}

	if err := cfg.validateLoaded(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (env envSource) loadServerConfig() ServerConfig {
	return ServerConfig{
		Host:         env.getEnv("SCOUT_HOST", "0.0.0.0"),
		Port:         env.getEnvInt("SCOUT_PORT", 50051),
		ReadTimeout:  env.getEnvDuration("SCOUT_READ_TIMEOUT", 30*time.Second),
		WriteTimeout: env.getEnvDuration("SCOUT_WRITE_TIMEOUT", 30*time.Second),
		Compression: CompressionConfig{
			Enabled: env.getEnvBool("SCOUT_COMPRESSION_ENABLED", true),
			Type:    env.getEnv("SCOUT_COMPRESSION_TYPE", "gzip"),
			Level:   env.getEnvInt("SCOUT_COMPRESSION_LEVEL", 6),
		},
		Keepalive: KeepaliveConfig{
			MaxConnectionAge:      env.getEnvDuration("SCOUT_GRPC_MAX_CONNECTION_AGE", 8*time.Hour),
			MaxConnectionAgeGrace: env.getEnvDuration("SCOUT_GRPC_MAX_CONNECTION_AGE_GRACE", 30*time.Second),
		},
		ShutdownDelay: env.getEnvDuration("SCOUT_SHUTDOWN_DELAY", 0),
	}
}

// validateLoaded is the fail-fast per-subsystem validation of a freshly loaded
// config. Sections an extension loads itself are its own to check.
func (c *Config) validateLoaded() error {
	if err := c.validateMetricsPort(); err != nil {
		return err
	}
	if err := c.validateHealthPort(); err != nil {
		return err
	}
	if c.Server.ShutdownDelay < 0 {
		return fmt.Errorf("SCOUT_SHUTDOWN_DELAY must not be negative, got %v", c.Server.ShutdownDelay)
	}
	if c.Metrics.ClusterSizeInterval < time.Minute {
		return fmt.Errorf("SCOUT_CLUSTER_SIZE_INTERVAL must be at least 1m, got %v", c.Metrics.ClusterSizeInterval)
	}
	return c.ProcessRole.Validate()
}

// Address returns the full server address.
func (s *ServerConfig) Address() string {
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}

// IsMainRole reports whether this process is the main Scout: the default role,
// or no role at all in a config built in code (config.Load reads an unset role
// as the default). Every other role is a dedicated process — it never runs
// embedded.
func (c *Config) IsMainRole() bool {
	return c != nil && (c.ProcessRole == "" || c.ProcessRole == ProcessRoleDefault)
}

// DeferExecAuthProbeEnabled is the runtime decision: defer exec-auth cluster
// probes at startup so a kubeconfig flood doesn't spawn N browser windows on
// Desktop. Default: ON when embedded (NewEmbedded sets c.Embedded=true), OFF
// otherwise. SCOUT_DEFER_EXEC_AUTH_PROBE=true|false overrides; invalid value
// falls back to the default.
//
// Exported because cross-package callers in internal/kubernetes consume it.
// Nil-safe: nil receiver returns false (callers may check before config is
// fully loaded — same pattern as the role accessors).
func (c *Config) DeferExecAuthProbeEnabled() bool {
	if c == nil {
		return false
	}
	if v, ok := os.LookupEnv("SCOUT_DEFER_EXEC_AUTH_PROBE"); ok {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			// Invalid value → fall through to default. Loud diagnostic is
			// emitted lazily by call sites that have a logger (e.g. the
			// marking helpers in cluster_auth_detect.go). Config has no
			// logger plumbing and we don't introduce one here.
			return c.Embedded
		}
		return parsed
	}
	return c.Embedded
}
