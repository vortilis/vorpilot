// Package session - PortForwardSession implementation
//
// PortForwardSession manages port-forward sessions to Kubernetes pods and services.
//
// Features:
// - Embedded mode: Scout creates a local TCP listener (for desktop apps)
// - Remote mode: no listener in Scout; the session's owner opens each
// connection with OpenConnection for a listener that runs elsewhere
// - Service support: port-forward to services with a multi-pod selector (first_available/round_robin)
// - The mode is detected automatically via peer.FromContext
//
// Architecture:
// - portforward.go: main struct, constructor, shared methods
// - portforward_transport.go: transport dialing, upgrade and physical connection ownership
// - portforward_embedded.go: K8s SPDY + TCP listener logic
// - portforward_connection.go: one Kubernetes connection for a remote multiplexer
// - portforward_helpers.go: utilities (session ID, validation)
//
// Usage:
//
//	// Embedded mode (to a pod)
//	session, err := NewPortForwardSession(ctx, &PortForwardConfig{
//	    ClusterName: "production",
//	    Namespace:   "default",
//	    PodName:     "nginx-abc123",
//	    PodPort:     80,
//	    LocalPort:   8080,
//	    Mode:        ModeEmbedded,
//	    Clientset:   clientset,
//	    RestConfig:  restConfig,
//	})
//	err = session.Start()
//	defer session.Stop()
//
//	// Service support (to a service)
//	session, err := NewPortForwardSession(ctx, &PortForwardConfig{
//	    ClusterName:     "production",
//	    Namespace:       "default",
//	    ServiceName:     "nginx-service",
//	    ServicePort:     80,
//	    LocalPort:       8080,
//	    ServiceStrategy: ServiceStrategyFirstAvailable,
//	    Mode:            ModeEmbedded,
//	    Clientset:       clientset,
//	    RestConfig:      restConfig,
//	})
package session

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Mode is the port-forward operating mode.
type Mode string

const (
	// ModeEmbedded - Scout creates the TCP listener locally (desktop app)
	ModeEmbedded Mode = "embedded"

	// ModeRemote - the listener runs outside Scout; the session's owner opens
	// its connections (OpenConnection)
	ModeRemote Mode = "remote"
)

// ServiceStrategy is the strategy for choosing a pod for a service.
type ServiceStrategy string

const (
	// ServiceStrategyFirstAvailable - pick the first ready pod
	ServiceStrategyFirstAvailable ServiceStrategy = "first_available"

	// ServiceStrategyRoundRobin - round-robin between ready pods (not implemented yet)
	ServiceStrategyRoundRobin ServiceStrategy = "round_robin"
)

// PortForwardConfig holds the configuration for creating a port-forward session.
type PortForwardConfig struct {
	// Cluster info
	ClusterName string

	// Target: Pod OR Service (oneof)
	Namespace string
	PodName   string // If set - port-forward to the pod
	PodPort   int32

	// Service target (if PodName is empty)
	ServiceName     string          // Service name
	ServicePort     int32           // Service port
	ServiceStrategy ServiceStrategy // Pod selection strategy

	// Port-forward settings
	LocalPort int32 // 0 = ephemeral

	// Mode
	Mode Mode // embedded or remote

	// Protocol (KEP-4006)
	Protocol scoutv1.PortForwardProtocol // AUTO/WEBSOCKET/SPDY (default: AUTO)

	// K8s clients (required)
	Clientset  kubernetes.Interface
	RestConfig *rest.Config
	// ResolveRestConfig is optional, for a credential that may change while the
	// session lives: a remote cluster's, or a direct cluster's client
	// certificate kept in files. It resolves the config for each new
	// connection, in both modes, and for each health probe; existing upgraded
	// streams keep their own transport until completion.
	ResolveRestConfig func(context.Context) (*rest.Config, error)

	// Logger (optional)
	Logger *logpkg.Logger

	// SessionConfig (optional, for resilience parameters)
	SessionConfig *config.SessionConfig

	// Context (optional, for graceful shutdown)
	Context context.Context

	// IsBackgroundPaused (optional) is the background-pause predicate,
	// injected from ClusterManager.IsBackgroundPaused at the service-layer
	// construction site (service/session.go — which holds the CM). core/session
	// does NOT import internal/kubernetes, so it consults this INJECTED callback
	// instead of a CM field (mirrors the InformerPoolInterface/SessionManager
	// decoupling). nil → never paused (embedded/test). Keyed on clusterID; threaded
	// to the PF-health probe (portforward_health.go) and the spdy reconnect
	// (spdy.go via the wrapper).
	IsBackgroundPaused func(clusterID string) bool
}

// HealthStatus is the health status of a port-forward session.
type HealthStatus string

const (
	// HealthStatusHealthy - the session works normally
	HealthStatusHealthy HealthStatus = "healthy"

	// HealthStatusDegraded - the session works, but with problems
	HealthStatusDegraded HealthStatus = "degraded"

	// HealthStatusUnhealthy - the session does not work
	HealthStatusUnhealthy HealthStatus = "unhealthy"

	// HealthStatusUnknown - status unknown (no data)
	HealthStatusUnknown HealthStatus = "unknown"
)

// PortForwardSession is a port-forward session.
type PortForwardSession struct {
	// Session metadata
	id          string
	clusterName string
	namespace   string
	mode        Mode
	protocol    scoutv1.PortForwardProtocol // Protocol mode (KEP-4006)

	// Target info (pod or service)
	targetType string // "pod" or "service"
	targetName string // pod name or service name
	podPort    int32
	localPort  int32

	// Service-specific
	servicePort     int32 // Port on the service (for targetPort resolution)
	serviceStrategy ServiceStrategy
	resolvedPodName string // Actual pod name (resolved from service)

	// K8s clients
	clientset         kubernetes.Interface
	restConfig        *rest.Config
	resolveRestConfig func(context.Context) (*rest.Config, error)

	// Logger and config
	logger        *logpkg.Logger
	sessionConfig *config.SessionConfig

	// Port-forward resources
	// forwarder *portforward.PortForwarder // DEPRECATED: the standard forwarder is not used
	listener net.Listener // For embedded mode
	stopCh   chan struct{}
	readyCh  chan struct{}

	// Context and cancellation
	ctx    context.Context
	cancel context.CancelFunc

	// State management
	mu        sync.Mutex
	active    bool
	createdAt time.Time
	startedAt time.Time

	// isBackgroundPaused is the background-pause predicate,
	// injected from the service layer. nil-safe; read by the PF-health probe
	// (runHealthCheck) and threaded to the spdy wrapper.
	isBackgroundPaused func(clusterID string) bool

	// Health check (the same for embedded and remote)
	healthStatus      HealthStatus
	lastHealthCheck   time.Time
	lastHealthy       time.Time
	healthCheckErr    error
	healthCheckTicker *time.Ticker
	healthMu          sync.RWMutex

	// Passive monitoring (for the hybrid health check)
	activeConnections      int32     // Number of active connections (atomic)
	totalConnections       int64     // Total connections (atomic)
	errorConnections       int64     // Number of failed connections (atomic)
	lastSuccessfulConn     time.Time // Time of the last successful connection
	lastConnectionError    error     // Last connection error
	lastSPDYProbe          time.Time // Time of the last SPDY probe
	consecutiveProbeErrors int64     // Number of consecutive SPDY probe errors (atomic)

	// websocketRefused: the cluster answered the WebSocket upgrade with a
	// refusal (≤1.30 serves port-forward over SPDY only; a role without get on
	// pods/portforward is refused the upgrade); the AUTO dialers of the embedded
	// and the remote path go straight to SPDY for the rest of the session.
	websocketRefused atomic.Bool

	// Reap notification. Set by AttachPortForward handler.
	// Nil when no stream is attached (reaper skips notification for that case).
	// Guarded by errNotifyMu to allow concurrent Set (defer clear from handler)
	// and Call (from reaper goroutine). errNotifyMu is a LEAF lock — the
	// callback itself runs OUTSIDE the lock so we never hold it across a gRPC
	// send.
	errNotify   func(reason string)
	errNotifyMu sync.RWMutex

	// Remote mode. The owner of the published session holds its lifecycle
	// context (AdoptContext) and each logical connection opens an independent,
	// non-reconnecting Kubernetes tunnel (OpenConnection). Test hook only.
	remoteDialerOpener func(*rest.Config, *url.URL) (httpstream.Dialer, error)
}

// NewPortForwardSession creates a new port-forward session.
func NewPortForwardSession(ctx context.Context, cfg *PortForwardConfig) (*PortForwardSession, error) {
	// Validation
	if err := validateConfig(cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	// Create a context with cancel
	sessionCtx, cancel := context.WithCancel(ctx)

	// Logger - create a default one if none is given
	logger := cfg.Logger
	if logger == nil {
		var err error
		logger, err = logpkg.New(&logpkg.Config{
			Level:  logpkg.LevelInfo,
			Format: "text",
			Output: "stdout",
		})
		if err != nil {
			cancel()
			return nil, fmt.Errorf("failed to create default logger: %w", err)
		}
	}

	// SessionConfig - use defaults if none is given
	sessionConfig := cfg.SessionConfig
	if sessionConfig == nil {
		lifecycleConfig := config.DefaultLifecycleConfig()
		sessionConfig = &lifecycleConfig.Session
	}

	session := &PortForwardSession{
		id:                 generateSessionID(),
		clusterName:        cfg.ClusterName,
		namespace:          cfg.Namespace,
		mode:               cfg.Mode,
		protocol:           cfg.Protocol,
		isBackgroundPaused: cfg.IsBackgroundPaused,
		podPort:            cfg.PodPort,
		localPort:          cfg.LocalPort,
		clientset:          cfg.Clientset,
		restConfig:         cfg.RestConfig,
		resolveRestConfig:  cfg.ResolveRestConfig,
		logger:             logger,
		sessionConfig:      sessionConfig,
		stopCh:             make(chan struct{}),
		readyCh:            make(chan struct{}),
		ctx:                sessionCtx,
		cancel:             cancel,
		createdAt:          time.Now(),
		healthStatus:       HealthStatusUnknown, // Initial status
	}

	// Default to AUTO if not specified
	if session.protocol == 0 {
		session.protocol = scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO
	}

	// Determine target type (pod or service)
	if cfg.PodName != "" {
		session.targetType = "pod"
		session.targetName = cfg.PodName
		session.resolvedPodName = cfg.PodName
	} else if cfg.ServiceName != "" {
		session.targetType = "service"
		session.targetName = cfg.ServiceName
		session.servicePort = cfg.ServicePort
		session.serviceStrategy = cfg.ServiceStrategy
		if session.serviceStrategy == "" {
			session.serviceStrategy = ServiceStrategyFirstAvailable
		}
		// Pod name will be resolved in Start()
	} else {
		return nil, fmt.Errorf("either pod_name or service_name must be specified")
	}

	return session, nil
}

// Start starts the port-forward session.
func (pfs *PortForwardSession) Start() error {
	pfs.mu.Lock()
	defer pfs.mu.Unlock()

	if pfs.active {
		return fmt.Errorf("session already active")
	}

	// Resolve service to pod (if target is service)
	if pfs.targetType == "service" {
		podName, targetPort, err := pfs.resolveServiceToPod()
		if err != nil {
			return fmt.Errorf("failed to resolve service %s: %w", pfs.targetName, err)
		}
		pfs.resolvedPodName = podName
		pfs.podPort = targetPort

		pfs.logger.TypedInfof(logpkg.LogTypeSession,
			"Resolved service %s (port %d) to pod %s (targetPort %d)",
			pfs.targetName, pfs.servicePort, podName, targetPort)
	}

	// Start based on mode
	var err error
	switch pfs.mode {
	case ModeEmbedded:
		err = pfs.startEmbedded()
	case ModeRemote:
		err = pfs.startRemote()
	default:
		err = fmt.Errorf("unknown mode: %s", pfs.mode)
	}

	if err != nil {
		return err
	}

	pfs.active = true
	pfs.startedAt = time.Now()

	// Start health check goroutine
	go pfs.runHealthCheck()

	return nil
}

// Stop stops the port-forward session.
func (pfs *PortForwardSession) Stop() error {
	pfs.mu.Lock()
	if !pfs.active {
		pfs.mu.Unlock()
		return nil // Already stopped
	}

	// Signal stop (this will stop health check goroutine too)
	select {
	case <-pfs.stopCh:
	default:
		close(pfs.stopCh)
	}

	// Cancel context
	pfs.cancel()

	// Stop health check ticker
	pfs.StopHealthCheck()

	// Close listener (embedded mode)
	if pfs.listener != nil {
		_ = pfs.listener.Close()
	}

	pfs.active = false
	pfs.mu.Unlock()
	return nil
}

// SetErrorNotifier preserves the legacy embedded-PF reaper callback surface.
// Remote wire attachments use their owner's serialized writer instead.
// nil = no-op (clears the notifier).
//
// The callback is expected to be non-blocking and must tolerate concurrent
// Stop and clear operations. Guarded by errNotifyMu for compatibility users.
//
// errNotifyMu is a LEAF lock — the callback is invoked OUTSIDE the lock
// (see CallErrorNotifier) so we never hold a lock across a gRPC send.
func (pfs *PortForwardSession) SetErrorNotifier(fn func(reason string)) {
	pfs.errNotifyMu.Lock()
	defer pfs.errNotifyMu.Unlock()
	pfs.errNotify = fn
}

// CallErrorNotifier invokes the compatibility notifier if one is set. Safe to
// call from any goroutine; no-op when nil. The callback itself runs OUTSIDE
// errNotifyMu to avoid holding a lock across external work.
func (pfs *PortForwardSession) CallErrorNotifier(reason string) {
	pfs.errNotifyMu.RLock()
	fn := pfs.errNotify
	pfs.errNotifyMu.RUnlock()
	if fn != nil {
		fn(reason)
	}
}

// IsActive reports whether the session is active.
func (pfs *PortForwardSession) IsActive() bool {
	pfs.mu.Lock()
	defer pfs.mu.Unlock()
	return pfs.active
}

// ID returns the unique session ID.
func (pfs *PortForwardSession) ID() string {
	return pfs.id
}

// GetClusterName returns the cluster name.
func (pfs *PortForwardSession) GetClusterName() string {
	return pfs.clusterName
}

// Type returns the session type (always SessionTypePortForward).
func (pfs *PortForwardSession) Type() SessionType {
	return SessionTypePortForward
}

// LocalPort returns the local port (may differ from the requested one if it was ephemeral).
func (pfs *PortForwardSession) LocalPort() int32 {
	pfs.mu.Lock()
	defer pfs.mu.Unlock()
	return pfs.localPort
}

// SetRemoteLocalPort records the port the listener outside Scout actually
// bound. Embedded sessions own their listener locally and must not use this.
func (pfs *PortForwardSession) SetRemoteLocalPort(port int32) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("remote local port must be between 1 and 65535")
	}
	pfs.mu.Lock()
	defer pfs.mu.Unlock()
	if pfs.mode != ModeRemote {
		return fmt.Errorf("local port can only be updated for a remote session")
	}
	pfs.localPort = port
	return nil
}

// Mode returns the operating mode (embedded/remote).
func (pfs *PortForwardSession) Mode() Mode {
	return pfs.mode
}

// ClusterName returns the cluster name.
func (pfs *PortForwardSession) ClusterName() string {
	return pfs.clusterName
}

// Namespace returns the namespace.
func (pfs *PortForwardSession) Namespace() string {
	return pfs.namespace
}

// TargetType returns the target type ("pod" or "service").
func (pfs *PortForwardSession) TargetType() string {
	return pfs.targetType
}

// TargetName returns the target name (pod name or service name).
func (pfs *PortForwardSession) TargetName() string {
	return pfs.targetName
}

// ResolvedPodName returns the actual pod name (for services - the resolved pod).
func (pfs *PortForwardSession) ResolvedPodName() string {
	return pfs.resolvedPodName
}

// PodPort returns the port on the pod.
func (pfs *PortForwardSession) PodPort() int32 {
	return pfs.podPort
}

// CreatedAt returns the session creation time.
func (pfs *PortForwardSession) CreatedAt() time.Time {
	return pfs.createdAt
}

// StartedAt returns the session start time.
func (pfs *PortForwardSession) StartedAt() time.Time {
	pfs.mu.Lock()
	defer pfs.mu.Unlock()
	return pfs.startedAt
}

// HealthStatus returns the current session health status.
func (pfs *PortForwardSession) HealthStatus() HealthStatus {
	pfs.healthMu.RLock()
	defer pfs.healthMu.RUnlock()
	return pfs.healthStatus
}

// LastHealthCheck returns the time of the last health check.
func (pfs *PortForwardSession) LastHealthCheck() time.Time {
	pfs.healthMu.RLock()
	defer pfs.healthMu.RUnlock()
	return pfs.lastHealthCheck
}

// LastHealthy returns the time of the last healthy status.
func (pfs *PortForwardSession) LastHealthy() time.Time {
	pfs.healthMu.RLock()
	defer pfs.healthMu.RUnlock()
	return pfs.lastHealthy
}

// HealthCheckError returns the last health check error (if any).
func (pfs *PortForwardSession) HealthCheckError() error {
	pfs.healthMu.RLock()
	defer pfs.healthMu.RUnlock()
	return pfs.healthCheckErr
}

// ConnectionStats returns connection statistics (for debugging).
func (pfs *PortForwardSession) ConnectionStats() (active int32, total int64, errors int64) {
	return atomic.LoadInt32(&pfs.activeConnections),
		atomic.LoadInt64(&pfs.totalConnections),
		atomic.LoadInt64(&pfs.errorConnections)
}

// LastSuccessfulConnection returns the time of the last successful connection.
func (pfs *PortForwardSession) LastSuccessfulConnection() time.Time {
	pfs.healthMu.RLock()
	defer pfs.healthMu.RUnlock()
	return pfs.lastSuccessfulConn
}

// LastActivity implements Session.LastActivity.
//
// Returns max(createdAt, lastSuccessfulConn). Never returns the zero
// time.Time — a freshly created session with no connections yet returns
// createdAt so the TTL reaper sees a valid idle-window baseline.
//
// Reuses existing healthMu (same state as LastSuccessfulConnection) — no
// new lock, no new tracked field.
func (pfs *PortForwardSession) LastActivity() time.Time {
	pfs.healthMu.RLock()
	last := pfs.lastSuccessfulConn
	pfs.healthMu.RUnlock()

	if last.IsZero() || last.Before(pfs.createdAt) {
		return pfs.createdAt
	}
	return last
}

// getProtocols returns protocols list based on mode
func (pfs *PortForwardSession) getProtocols() []string {
	switch pfs.protocol {
	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO:
		// Try v2 (WebSocket) first, fallback to v1 (SPDY)
		return []string{
			"v2.portforward.k8s.io",               // KEP-4006 WebSocket
			portforward.PortForwardProtocolV1Name, // "portforward.k8s.io" (SPDY)
		}

	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET:
		// Force v2 only
		return []string{"v2.portforward.k8s.io"}

	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY:
		// Force v1 only
		return []string{portforward.PortForwardProtocolV1Name}

	default:
		// Unknown → AUTO behavior
		return []string{
			"v2.portforward.k8s.io",
			portforward.PortForwardProtocolV1Name,
		}
	}
}
