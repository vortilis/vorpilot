// Package kubernetes provides functionality for working with Kubernetes clusters.
// It includes kubeconfig parsing, context management and cluster reachability validation.
//
// Files (cluster surface):
//   - cluster.go          (this file): Cluster + ClusterManager struct,
//     dependency interfaces, constructors, parseConfig,
//     RefreshConfig, SetDependencies, Start, Stop,
//     read-side getters
//   - cluster_diff.go:     ClusterChange + diffClusters + detectChangeType +
//     isCriticalChange
//   - cluster_helpers.go:  RetryBackoff + clone helpers + preserveHealthData +
//     mapClusterToProto
//   - access_gate.go:      SetAccessGate + CheckAccess (visibility gate;
//     the field lives here)
//   - cluster_client.go / cluster_debug.go / cluster_fingerprint.go /
//     cluster_health.go / cluster_notify.go / cluster_watcher.go:
//     pre-existing specialised surfaces (unchanged by this split)
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sync/singleflight"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Cluster describes a Kubernetes cluster.
type Cluster struct {
	ID                string                   `json:"id"`                  // Context name from kubeconfig
	Name              string                   `json:"name"`                // Human-readable cluster name
	Server            string                   `json:"server"`              // API server URL
	Status            pbv1.ClusterStatus       `json:"status"`              // Cluster availability status
	Context           string                   `json:"context"`             // Kubeconfig context
	Username          string                   `json:"username"`            // User name
	AuthFingerprint   string                   `json:"-"`                   // SHA-256 hash of all auth+TLS credentials (not serialized)
	Namespace         string                   `json:"namespace"`           // Default namespace
	Version           string                   `json:"version"`             // Kubernetes version (e.g. "v1.28.3")
	VersionLastUpdate time.Time                `json:"version_last_update"` // Time of the last version update (for caching)
	LastCheck         time.Time                `json:"last_check"`          // Time of the last health check
	ErrorMessage      string                   `json:"error_message"`       // Error message if the health check failed
	Reason            pbv1.ClusterStatusReason `json:"reason"`              // Machine-readable status reason (orthogonal to Status)

	// hasProxy: cached flag for an HTTP(S) proxy in the kubeconfig (clusterInfo.ProxyURL != "").
	// Cached at registration so the reachability probe can skip demoting
	// proxied clusters (a direct TCP dial that bypasses the proxy is an
	// unreliable reachability signal). NOT serialized.
	hasProxy bool `json:"-"`

	// unreachableOverlay: transient connectivity overlay for overlay-eligible
	// clusters — UNVERIFIED AND HEALTHY interactive. When
	// the controlplane of such a cluster is unreachable, the reachability worker
	// (cluster_health.go) SETS this bit and effectiveStatus re-projects the visible
	// status to UNHEALTHY (RED-connectivity); on reachable return the worker CLEARS
	// it and the cluster restores to its visible owner status (UNVERIFIED or
	// HEALTHY). cluster.Status stays at the owner-truth (UNVERIFIED or
	// HEALTHY) throughout. The set of eligible owner statuses is isOverlayEligible
	// (cluster_health.go), shared with effectiveStatus. Guarded by clustersMutex like
	// Status/Reason/hasProxy (NOT a bare/atomic bool). NOT
	// serialized; NOT preserved across RefreshConfig (re-derived next tick);
	// MUST be copied in Clone().
	unreachableOverlay bool `json:"-"`

	// checks: how the background passes check the cluster, for /debug/clusters.
	// Guarded by clustersMutex; NOT serialized.
	checks clusterChecks
}

// clusterChecks tells a cluster that is checked from one whose status is only
// left standing: the overlay passes (unverified_reach, healthy_reach) never
// move LastCheck, and reach moves it only when the status changes.
type clusterChecks struct {
	bucket string    // the arm of the last pass that took it (recordWorkItem)
	at     time.Time // when that pass was done with it
	dialed time.Time // the last pass that went by a dial of its API server alone
}

// Interfaces for dependencies (to avoid import cycles)

// ClientPoolInterface defines the methods used on ClientPool.
type ClientPoolInterface interface {
	InvalidateCluster(clusterID string) error
}

// InformerPoolInterface defines the methods used on InformerPool.
type InformerPoolInterface interface {
	InvalidateCluster(clusterID string) error
	// ResumeCluster clears the sign-in-expiry soft-hold for a cluster (called
	// on explicit ProbeCluster success); suspended informers re-establish via the
	// acquire-allowed GetOrCreate path. No-op if the cluster was not suspended.
	ResumeCluster(clusterID string)
	// SuspendCluster applies the sign-in-expiry soft-hold: stop the
	// reflectors but keep the cache (suspend != release; entry revives in place on
	// next GetOrCreate). Idempotent — early-returns when already
	// suspended. Widened into the interface so SoftHoldOnSignInExpired
	// can drive the soft-hold through the interface-typed cm.informerPool field; the
	// concrete *InformerPool already implements it (informer/pool.go).
	SuspendCluster(clusterName string) error
	// IsSuspended reports whether the cluster currently carries the
	// sign-in-expiry soft-hold. Widened into the interface for the
	// same reason SuspendCluster was: a CM-side seam —
	// ResumeOnSilentSuccess — must read the soft-hold through the interface-typed
	// cm.informerPool field. The concrete *InformerPool already implements it
	// (informer/pool.go), where it is also consulted by startTTL; no production
	// implementation changes, only this declaration and the test stubs.
	//
	// Load-bearing: the relist backstop (informer/pool_informer.go) suspends a cluster
	// WITHOUT flipping the auth owner, so "suspended" is the only evidence that such a
	// hold exists. Both SuspendCluster callers are sign-in-expiry auth-holds, so this
	// is a faithful "an auth-hold is in effect" predicate.
	IsSuspended(clusterName string) bool
}

// AggregatorPoolInterface defines the methods used on MetricsAggregatorPool.
type AggregatorPoolInterface interface {
	InvalidateCluster(clusterID string) error
}

// SessionManagerInterface defines the methods used on SessionManager: the
// close of a removed cluster's sessions, and of one whose server, CA or
// credentials changed (they tell a terminal's user different reasons).
type SessionManagerInterface interface {
	CloseSessionsForCluster(clusterID string) error
	CloseSessionsForChangedCluster(clusterID string) error
}

// InvalidationCallback is called when ClusterManager detects an upcoming cluster invalidation.
//
// The callback runs BEFORE the caches (ClientPool, InformerPool, etc) are actually invalidated.
// This lets components prepare for the invalidation and recover gracefully.
//
// Parameters:
//   - changeType: type of change (CONFIGURATION or METADATA)
//   - reason: invalidation reason (for logging and debug)
//
// Use cases:
//   - MetricsAggregator: moves to the INVALIDATING state, sends ERROR events to clients
//   - SubscriptionManager: notifies subscriptions about the upcoming invalidation
//
// Guarantees:
//   - The callback runs SYNCHRONOUSLY in the ClusterManager goroutine (it blocks the invalidation)
//   - The callback must be FAST (< 100ms) and make no network calls
//   - Invalidation happens immediately after the callback returns
type InvalidationCallback func(changeType pbv1.ClusterUpdate_ChangeType, reason string)

// ClusterManager manages clusters and kubeconfig.
type ClusterManager struct {
	// Core fields
	config             *api.Config
	clusters           map[string]*Cluster
	current            string       // current active context
	embeddedRestConfig *rest.Config // for embedded mode (envtest, tests)
	logger             *logpkg.Logger

	// Manager config and lock
	managerConfig *config.ClusterManagerConfig
	clustersMutex sync.RWMutex

	// Lifecycle management
	ctx     context.Context    // long-lived context for operations outside a Start cycle (TriggerSingleValidation, debug)
	cancel  context.CancelFunc // cancels cm.ctx
	started bool               // true once Start() has been called

	// Per-Start() lifecycle: derived from ctx passed to Start(), cancelled by Stop()
	startCtx    context.Context
	startCancel context.CancelFunc

	// Background goroutines
	healthValidatorDone chan struct{}
	fileWatcherDone     chan struct{}
	fileWatcher         *fsnotify.Watcher // fsnotify watcher for kubeconfig

	// Tracks the validateAllClusters coordinator + its in-flight discovery
	// workers for a single validation pass. Zero-value usable: Wait() returns
	// immediately when no pass is outstanding (covers a never-started CM or one
	// with no pass). healthValidatorDone covers only the startHealthValidator goroutine,
	// NOT the coordinator that parks on wg.Wait() (cluster_health.go) — so this
	// is an additive drain, not a duplicate. A WaitGroup (no rebind,
	// no nil-field race), not an atomic.Bool guarding a channel field.
	validationPassWG sync.WaitGroup

	// Validation state
	validationInProgress bool                                                                // true ONLY during initial validation (for the ListClustersResponse API)
	validatingNow        atomic.Bool                                                         // true while all-clusters validation is running (periodic or force-all)
	validationGen        atomic.Uint64                                                       // bumped per validateAllClusters pass; stale-write guard
	validatorRunning     atomic.Bool                                                         // the health validator runs on this replica (startHealthValidator)
	stampRevalidation    stampRevalidator                                                    // re-check of data-path auth marks where it does not (stamp_revalidation.go)
	validateClusterFn    func(ctx context.Context, clusterID string) error                   // test seam; nil → cm.ValidateClusterHealth
	reachabilityDialFn   func(network, addr string, timeout time.Duration) (net.Conn, error) // test seam; nil → net.DialTimeout
	envProxyFn           func(*url.URL) (*url.URL, error)                                    // test seam; nil → the process environment's proxy rule (envProxyApplies)
	lastValidation       time.Time                                                           // time of the last full validation

	// The first validation pass can be driven by the host instead of firing at
	// startup, so that a desktop UI gets the machine to itself while it draws.
	// initialValidationKick is how ForceRevalidate asks for that pass (buffered 1;
	// senders MUST stay non-blocking — the sender is a gRPC handler);
	// initialValidationDone marks the pass as taken so a later kick is a no-op and
	// the periodic backstop stands down. Both are meaningless unless
	// ClusterManagerConfig.InitialValidationOnDemand is set, but they are wired
	// unconditionally so the code path does not fork on config.
	initialValidationKick chan struct{}
	initialValidationDone atomic.Bool

	// WatchClusters streaming
	watchers      []chan<- *pbv1.ClusterUpdate
	watchersMutex sync.RWMutex

	// overflowWatchers are consumers that must LEARN about a dropped update
	// instead of silently missing it (an extension's view of the kubeconfig
	// clusters). Guarded
	// by watchersMutex like watchers; a separate slice so the watchers type and
	// RegisterWatcher/UnregisterWatcher keep their shape. nil is valid (no
	// constructor initialises it). See RegisterOverflowWatcher.
	overflowWatchers []overflowWatcher

	// Dependencies (for invalidation)
	clientPool     ClientPoolInterface
	informerPool   InformerPoolInterface
	aggregatorPool AggregatorPoolInterface
	sessionManager SessionManagerInterface

	// remoteProviderBox holds the remote clusters' provider (remote_provider.go),
	// installed before startup; nil box = no provider. atomic.Pointer because
	// CheckAccess asks it on every rest.Config build.
	remoteProviderBox atomic.Pointer[remoteProviderBox]

	// accessGate is the visibility gate (access_gate.go). nil box = no
	// gate (Desktop, Server CE): every check passes. An extension installs it.
	// atomic.Pointer because CheckAccess runs on every rest.Config build.
	accessGate atomic.Pointer[accessGateBox]

	// Direct and remote discovery have separate owners even when a kubeconfig
	// context and a remote cluster use the same key.
	discoveryCacheMutex  sync.RWMutex
	discoveryCache       map[string]*DiscoveryCache // direct key: kubeconfig context
	remoteDiscoveryCache map[string]*DiscoveryCache // remote key: the installed cache, an extension's

	// remoteDiscoveryResolver / directDiscoveryResolver are this replica's
	// data-path discovery of remote clusters and of kubeconfig contexts
	// (replica_discovery.go), built on first use and stopped for good by Stop;
	// remoteDiscoveryTiming is what ConfigureRemoteDiscovery set before the
	// remote one was built (nil: the manager config's timings). Guarded by
	// replicaDiscoveryMu.
	replicaDiscoveryMu      sync.Mutex
	remoteDiscoveryResolver *replicaDiscoveryResolver
	directDiscoveryResolver *replicaDiscoveryResolver
	replicaDiscoveryStopped bool
	remoteDiscoveryTiming   *RemoteDiscoveryTiming

	// callerCredential is how an extension acts as the caller on a cluster.
	// nil = never: Desktop, Server CE and the free core act with Scout's own
	// credential for everyone.
	callerCredential CallerCredential

	// appConfig holds the top-level scout config for deployment-mode checks
	// (an embedded Scout never acts as a caller, caller_credential.go). Named
	// appConfig to avoid collision with cm.config (*api.Config kubeconfig).
	// Wired via SetAppConfig post-construction in app_init.go; nil (tests)
	// forbids acting as a caller.
	appConfig *config.Config

	// execAuthEngine is the per-CM execfork engine. It
	// owns the vendored client-go fork authenticator (driven EAGERLY via GetCredsEager:
	// the plugin runs NOW under the killable launch plumbing and creds are injected into
	// native rest.Config fields by the Scout resolver — exec_resolve.go; the old lazy
	// fork-baked roundTripper / token-wrap / next-request 401-refresh was removed),
	// a bounded kill-context derived from cm.ctx (which
	// Stop() does NOT cancel — so the engine has its OWN cancel), the
	// interactive/non-interactive timeout policy, and a per-cluster timeout-kill
	// marker. GetExecRestConfig drives GetCredsEager for Silent/LikelyInteractive/Unknown
	// exec plugins so ctx
	// cancellation tears down the subprocess (no orphans). Per-CM
	// scope = multi-tenancy boundary. Stop() calls execAuthEngine.Shutdown() to
	// SIGKILL in-flight exec-plugin process groups on teardown (per-CM kill
	// granularity). Allocated at BOTH constructor sites; nil-safe in
	// Stop() and in ValidateClusterHealth's LastKillWasTimeout consult.
	execAuthEngine *execauth.Engine

	// execReaper is the abandoned-plugin OS-reaper: a daily janitor that
	// kills hours-old orphaned exec-plugin subtrees identified by the engine's
	// durable env marker (survives a Scout restart, unlike in-memory liveLaunches).
	// Constructed beside the engine at NewClusterManager and Stop()ped in Stop()
	// (no goroutine leak). nil-safe: embedded/non-exec CMs that built an engine
	// still get one, but its marker-keyed scan is a no-op when nothing is marked.
	execReaper *execauth.ExecReaper

	// execResolveSF coalesces concurrent eager exec-auth resolves for the SAME
	// cluster into ONE plugin launch. Keyed
	// by contextName (the CLUSTER), NOT by InteractiveMode, so a user (interactive)
	// and a background (Never) acquire for the same cluster collapse to exactly one
	// launch — the fork cache-key includes InteractiveMode, so a naive a.mu reuse
	// would give two Authenticators / two launches. A REAL singleflight.Group,
	// not an atomic.Bool over a rebindable field (an anti-pattern). Used by GetExecRestConfig (exec_resolve.go).
	execResolveSF singleflight.Group

	// authStates is the authoritative per-cluster auth-state owner.
	// One entry per cluster, keyed by clusterID. Guarded by authStatesMu — a REAL
	// RWMutex, NOT an atomic.Bool beside a mutated field.
	// The three former stores (engine cooldown, informer suspended-set,
	// cluster.Reason) are now PROJECTIONS of this owner. See cluster_auth_state.go.
	// Lock order: a path that holds clustersMutex (the projection writer pushing
	// cluster.Reason) takes authStatesMu SECOND, never the reverse — authStatesMu
	// is a dedicated leaf, never held across a clustersMutex acquire.
	authStates   map[string]*ClusterAuthState
	authStatesMu sync.RWMutex

	// Invalidation callbacks
	// key: callback ID (e.g. "aggregator_pool")
	// value: list of callbacks for that component
	invalidationCallbacks      map[string][]InvalidationCallback
	invalidationCallbacksMutex sync.RWMutex

	// clusterRemovedListeners run after a cluster left the kubeconfig
	// (processRemovedCluster) — e.g. the Desktop access registry drops the
	// cluster's scope and hints.
	clusterRemovedListeners   []func(clusterID string)
	clusterRemovedListenersMu sync.Mutex

	// changeCh signals kubeconfig changes for processing.
	// Buffered channel size 1 - coalesces multiple rapid changes into single processing.
	// Used by file watcher to queue changes for worker goroutine.
	changeCh chan struct{}

	// kubeconfigBroken: the last load of the kubeconfig failed — the start of
	// a manager allowed to start so (StartWithUnloadableKubeconfig), or a
	// reload. While it is set on such a manager, the file watcher polls for the
	// files to load (cluster_watcher.go, pollUnloadable).
	kubeconfigBroken atomic.Bool
	// unloadablePoll is that poll's interval; 0 means unloadableKubeconfigPoll.
	unloadablePoll time.Duration
}

// NewClusterManager creates a new cluster manager.
func NewClusterManager(managerConfig *config.ClusterManagerConfig, logger *logpkg.Logger) (*ClusterManager, error) {
	// Use defaults when no config is passed
	if managerConfig == nil {
		lifecycleConfig := config.DefaultLifecycleConfig()
		managerConfig = &lifecycleConfig.ClusterManager
	}

	// Use the default logger when none is passed
	if logger == nil {
		var err error
		logger, err = logpkg.New(logpkg.DefaultConfig())
		if err != nil {
			return nil, fmt.Errorf("failed to create logger: %w", err)
		}
	}

	// Load kubeconfig from the standard paths; a load error quotes nothing of
	// the files (KubeconfigLoadError).
	config, err := newKubeconfigClientConfig(&clientcmd.ConfigOverrides{}).RawConfig()
	startedBroken := false
	if err != nil {
		var unloadable *KubeconfigLoadError
		if !managerConfig.StartWithUnloadableKubeconfig || !errors.As(err, &unloadable) {
			return nil, fmt.Errorf("failed to load kubeconfig: %w", err)
		}
		// The host asked to start anyway (Desktop): no clusters until the file
		// watcher reloads the fixed files.
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"problem": unloadable.Problem,
		}).Warn("Kubeconfig does not load; starting with no clusters")
		config = *api.NewConfig()
		startedBroken = true
	}

	// Create the context for lifecycle management
	ctx, cancel := context.WithCancel(context.Background())

	manager := &ClusterManager{
		// Core fields
		config:   &config,
		clusters: make(map[string]*Cluster),
		current:  config.CurrentContext,
		logger:   logger,

		// Manager state
		managerConfig:         managerConfig,
		ctx:                   ctx,
		cancel:                cancel,
		healthValidatorDone:   make(chan struct{}),
		fileWatcherDone:       make(chan struct{}),
		initialValidationKick: make(chan struct{}, 1), // buffered — see the field doc
		watchers:              make([]chan<- *pbv1.ClusterUpdate, 0),
		discoveryCache:        make(map[string]*DiscoveryCache),
		remoteDiscoveryCache:  make(map[string]*DiscoveryCache),
		invalidationCallbacks: make(map[string][]InvalidationCallback),
		changeCh:              make(chan struct{}, 1),             // Buffered 1 - coalesces rapid changes
		authStates:            make(map[string]*ClusterAuthState), // auth-state owner
	}
	manager.kubeconfigBroken.Store(startedBroken)

	// Per-CM execfork engine. Drives exec-auth EAGERLY
	// via GetCredsEager → native rest.Config field injection (the lazy fork-baked
	// transport path was removed). The engine's parent ctx is
	// manager.ctx (long-lived; NOT cancelled by Stop() — the engine carries its
	// OWN cancel for Shutdown()). GetExecRestConfig short-circuits for
	// non-exec kubeconfigs, so the engine adds zero cost on those paths.
	//
	// The launch limit comes from the config the embedded host hands in, not
	// from the environment — SCOUT_CLUSTER_* is only read on the standalone path, and
	// the problem this solves (a desktop kubeconfig with dozens of exec clusters
	// starving the UI thread at startup) is the embedded one. Zero = unlimited, so a
	// server keeps today's behaviour untouched. The same holds for the lowered
	// launch priority.
	manager.execAuthEngine = execauth.NewEngine(
		manager.ctx,
		execauth.InteractiveTimeout(),
		execauth.NonInteractiveTimeout(),
		execauth.KillGrace(),
		logger,
		execauth.WithMaxConcurrentLaunches(manager.managerConfig.MaxConcurrentExecLaunches),
		execauth.WithLaunchSlotMaxHold(execauth.LaunchSlotMaxHold()),
		// Rate limit for re-minting credentials the API server rejected.
		// ⚠️ There are TWO NewEngine sites in this file — both must pass it, or the
		// apparatus is silently off in one construction path.
		execauth.WithRemintInterval(execauth.RemintInterval()),
		execauth.WithLowPriorityLaunches(manager.managerConfig.LowPriorityExecLaunches),
	)
	// Early detect: wire the soft-hold callback so the engine's on-launch detect
	// timer (fires after NonInteractiveTimeout if the cooldown is still armed) reds +
	// suspends the cluster ~budget after expiry, instead of waiting for the data-plane
	// RPC blocked behind the in-flight 300s launch. Set once, before any launch.
	// This callback DRIVES the ClusterAuthState owner —
	// SoftHoldOnSignInExpired routes through OnAuthFailure (class-aware flip),
	// and the informer suspend is the PROJECTION of NeedsAuth, not the source of
	// truth. The callback still takes only
	// clusterID (the class lookup happens INSIDE SoftHoldOnSignInExpired).
	manager.execAuthEngine.SetOnSignInExpired(func(clusterID string) {
		manager.SoftHoldOnSignInExpired(clusterID)
	})
	// The silent-success RECOVERY twin. The fork's clearOnSuccess seam fires the
	// engine's onSilentSuccess; route it into the CM so a background silent re-mint
	// un-pauses + greens the cluster via OnSuccess (ResumeOnSilentSuccess). The
	// engine already dispatches this on a goroutine (clearOnSuccess runs under the
	// fork a.mu), so the silent-success recovery is not orphaned.
	manager.execAuthEngine.SetOnSilentSuccess(func(clusterID string) {
		manager.ResumeOnSilentSuccess(clusterID)
	})

	// Construct + start the abandoned-plugin OS-reaper beside the engine
	// callbacks (lifecycle coherent — same construction site as the engine). It
	// scans for Scout exec-plugin processes marked by the engine fork and
	// kills abandoned (hours-old) subtrees. Desktop/embedded-only effect: a server
	// kubeconfig launches no interactive plugin, so the marker-keyed scan finds
	// nothing. ctx is manager.ctx (long-lived; Stop() tears the reaper down
	// explicitly). NewReaper() carries the engine's per-instance marker so
	// the scanner matches exactly the launches the engine tagged (single source).
	manager.execReaper = manager.execAuthEngine.NewReaper()
	manager.execReaper.Start(manager.ctx)

	// Parse the clusters from the config
	if err := manager.parseConfig(); err != nil {
		cancel() // Release the context on error
		return nil, fmt.Errorf("failed to parse kubeconfig: %w", err)
	}

	return manager, nil
}

// NewClusterManagerWithConfig creates a cluster manager from a ready rest.Config.
// Used for embedded mode (for example, in tests with envtest).
//
// Parameters:
//   - restConfig: ready connection config for the Kubernetes API
//   - clusterName: cluster name (for example, "envtest" or "embedded")
//
// Example:
//
//	restConfig := envTestManager.GetRESTConfig()
//	clusterMgr, err := NewClusterManagerWithConfig(restConfig, "envtest")
func NewClusterManagerWithConfig(restConfig *rest.Config, clusterName string) (*ClusterManager, error) {
	if restConfig == nil {
		return nil, fmt.Errorf("rest config is required")
	}
	if clusterName == "" {
		clusterName = "embedded"
	}

	// Create a logger for embedded mode
	logger, err := logpkg.New(logpkg.DefaultConfig())
	if err != nil {
		return nil, fmt.Errorf("failed to create logger: %w", err)
	}

	// Use the default config for embedded mode
	lifecycleConfig := config.DefaultLifecycleConfig()
	managerConfig := &lifecycleConfig.ClusterManager

	ctx, cancel := context.WithCancel(context.Background())
	manager := newEmbeddedClusterManager(
		restConfig, clusterName, logger, managerConfig, ctx, cancel,
	)
	manager.initEmbeddedExecAuth(logger)
	return manager, nil
}

func embeddedAPIConfig(restConfig *rest.Config, clusterName string) *api.Config {
	return &api.Config{
		Clusters: map[string]*api.Cluster{
			clusterName: {Server: restConfig.Host},
		},
		Contexts: map[string]*api.Context{
			clusterName: {Cluster: clusterName, AuthInfo: "embedded-user", Namespace: "default"},
		},
		AuthInfos:      map[string]*api.AuthInfo{"embedded-user": {}},
		CurrentContext: clusterName,
	}
}

func embeddedCluster(restConfig *rest.Config, clusterName string) *Cluster {
	return &Cluster{
		ID:        clusterName,
		Name:      clusterName,
		Server:    restConfig.Host,
		Status:    pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
		Context:   clusterName,
		Username:  "embedded-user",
		Namespace: "default",
	}
}

func newEmbeddedClusterManager(
	restConfig *rest.Config,
	clusterName string,
	logger *logpkg.Logger,
	managerConfig *config.ClusterManagerConfig,
	ctx context.Context,
	cancel context.CancelFunc,
) *ClusterManager {
	return &ClusterManager{
		config:             embeddedAPIConfig(restConfig, clusterName),
		clusters:           map[string]*Cluster{clusterName: embeddedCluster(restConfig, clusterName)},
		current:            clusterName,
		embeddedRestConfig: restConfig,
		logger:             logger,

		managerConfig:       managerConfig,
		ctx:                 ctx,
		cancel:              cancel,
		healthValidatorDone: make(chan struct{}),
		fileWatcherDone:     make(chan struct{}),

		initialValidationKick: make(chan struct{}, 1),
		watchers:              make([]chan<- *pbv1.ClusterUpdate, 0),
		discoveryCache:        make(map[string]*DiscoveryCache),
		remoteDiscoveryCache:  make(map[string]*DiscoveryCache),
		invalidationCallbacks: make(map[string][]InvalidationCallback),
		changeCh:              make(chan struct{}, 1),             // Buffered 1 - coalesces rapid changes
		authStates:            make(map[string]*ClusterAuthState), // auth-state owner
	}
}

func (manager *ClusterManager) initEmbeddedExecAuth(logger *logpkg.Logger) {
	// Per-CM execfork engine. Embedded mode rarely uses exec
	// plugins (envtest fixtures use static service-account tokens), but init
	// unconditionally so wrapExecAuthIfBypass does not need a nil guard. The
	// engine's parent ctx is manager.ctx (long-lived; NOT cancelled by Stop()).
	//
	// managerConfig here comes from DefaultLifecycleConfig(), i.e. no launch
	// limit — correct for this single-cluster embedded/envtest constructor, which has
	// nothing to throttle.
	manager.execAuthEngine = execauth.NewEngine(
		manager.ctx,
		execauth.InteractiveTimeout(),
		execauth.NonInteractiveTimeout(),
		execauth.KillGrace(),
		logger,
		execauth.WithMaxConcurrentLaunches(manager.managerConfig.MaxConcurrentExecLaunches),
		execauth.WithLaunchSlotMaxHold(execauth.LaunchSlotMaxHold()),
		// Rate limit for re-minting credentials the API server rejected.
		// ⚠️ There are TWO NewEngine sites in this file — both must pass it, or the
		// apparatus is silently off in one construction path.
		execauth.WithRemintInterval(execauth.RemintInterval()),
		execauth.WithLowPriorityLaunches(manager.managerConfig.LowPriorityExecLaunches),
	)
	// Early detect: wire the soft-hold callback so the engine's on-launch detect
	// timer (fires after NonInteractiveTimeout if the cooldown is still armed) reds +
	// suspends the cluster ~budget after expiry, instead of waiting for the data-plane
	// RPC blocked behind the in-flight 300s launch. Set once, before any launch.
	manager.execAuthEngine.SetOnSignInExpired(func(clusterID string) {
		manager.SoftHoldOnSignInExpired(clusterID)
	})
	// Silent-success recovery twin (see NewClusterManager for rationale).
	manager.execAuthEngine.SetOnSilentSuccess(func(clusterID string) {
		manager.ResumeOnSilentSuccess(clusterID)
	})

	// Start the abandoned-plugin OS-reaper (see NewClusterManager for
	// rationale). Stop() tears it down via the shared teardown block.
	manager.execReaper = manager.execAuthEngine.NewReaper()
	manager.execReaper.Start(manager.ctx)
}

// parseConfig parses kubeconfig and creates the Cluster objects.
func (cm *ClusterManager) parseConfig() error {
	for contextName, context := range cm.config.Contexts {
		clusterInfo, exists := cm.config.Clusters[context.Cluster]
		if !exists {
			continue
		}

		// Take the username from the AuthInfo name (for example "minikube", "admin@cluster").
		// Modern kubeconfigs rarely use the authInfo.Username field
		username := context.AuthInfo
		if username == "" {
			username = "unknown"
		}

		// If authInfo does have an explicit username, use it
		authInfo, exists := cm.config.AuthInfos[context.AuthInfo]
		if exists && authInfo.Username != "" {
			username = authInfo.Username
		}

		// Compute the full auth fingerprint for credential change detection.
		// It covers ALL auth types: bearer, OIDC, exec, client certs, impersonation, TLS config.
		// authInfo may be nil (a context without auth) → computeContextFingerprint returns "".
		fingerprint := computeContextFingerprint(authInfo, clusterInfo)

		namespace := "default"
		if context.Namespace != "" {
			namespace = context.Namespace
		}

		cluster := &Cluster{
			ID:              contextName,
			Name:            context.Cluster,
			Server:          clusterInfo.Server,
			Status:          pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
			Context:         contextName,
			Username:        username,
			AuthFingerprint: fingerprint,
			Namespace:       namespace,
			hasProxy:        clusterInfo.ProxyURL != "", // cache the proxy flag for the reachability edge-skip
		}

		cm.clusters[contextName] = cluster
	}

	return nil
}

// GetClusters returns all clusters.
//
// Thread-safe: holds an RLock for the duration of the snapshot; every returned
// `*Cluster` is a deep copy (Clone), not a shared pointer to the mutable state in
// `cm.clusters`. Same guarantees as `ListClusters()` (see its godoc for the
// rationale: avoiding a race with processValidationResult / RefreshConfig
// writes under clustersMutex.Lock()).
func (cm *ClusterManager) GetClusters() []*Cluster {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	clusters := make([]*Cluster, 0, len(cm.clusters))
	for _, cluster := range cm.clusters {
		clusters = append(clusters, cluster.Clone())
	}
	return clusters
}

// GetCluster returns a cluster by ID.
//
// Thread-safe: holds an RLock; returns a deep copy (Clone) instead of a shared
// pointer to avoid a race with concurrent writes from
// processValidationResult / RefreshConfig under clustersMutex.Lock().
func (cm *ClusterManager) GetCluster(id string) (*Cluster, error) {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	cluster, exists := cm.clusters[id]
	if !exists {
		return nil, fmt.Errorf("cluster with ID %q not found", id)
	}
	return cluster.Clone(), nil
}

// SetCurrentContext sets the current active context.
//
// Thread-safe: holds the Lock — atomically checks that contextName exists and
// writes cm.current + cm.config.CurrentContext. Without the Lock, writes to
// cm.current raced with reads from GetCurrentContext / GetCurrentCluster /
// GetClientConfig.
func (cm *ClusterManager) SetCurrentContext(contextName string) error {
	cm.clustersMutex.Lock()
	defer cm.clustersMutex.Unlock()

	if _, exists := cm.clusters[contextName]; !exists {
		return fmt.Errorf("context %q not found", contextName)
	}

	cm.current = contextName
	cm.config.CurrentContext = contextName

	return nil
}

// GetCurrentContext returns the current active context.
//
// Thread-safe: holds an RLock — read consistency with writes from SetCurrentContext
// and RefreshConfig.
func (cm *ClusterManager) GetCurrentContext() string {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	return cm.current
}

// RefreshConfig reloads kubeconfig from the files. A load error (a
// KubeconfigLoadError, quoting nothing of the files) leaves the clusters as
// they were and marks the kubeconfig broken until a reload succeeds.
func (cm *ClusterManager) RefreshConfig() error {
	config, err := newKubeconfigClientConfig(&clientcmd.ConfigOverrides{}).RawConfig()
	if err != nil {
		cm.kubeconfigBroken.Store(true)
		return fmt.Errorf("failed to reload kubeconfig: %w", err)
	}
	cm.kubeconfigBroken.Store(false)

	// Update the config and re-parse the clusters (with the write lock)
	cm.clustersMutex.Lock()
	defer cm.clustersMutex.Unlock()

	// Save old clusters BEFORE resetting
	// This preserves health data for clusters that exist in both old and new config
	oldClusters := cm.clusters

	// Reset and parse (existing logic)
	cm.config = &config
	cm.clusters = make(map[string]*Cluster)
	cm.current = config.CurrentContext

	if err := cm.parseConfig(); err != nil {
		return err
	}

	// Preserve health data for existing clusters
	// New clusters will have Status=UNKNOWN (correct behavior)
	for id, newCluster := range cm.clusters {
		if oldCluster, exists := oldClusters[id]; exists {
			preserveHealthData(newCluster, oldCluster)
		}
	}

	// Mark exec-auth clusters as UNVERIFIED (defer probe). Only flips UNKNOWN,
	// so previously-HEALTHY clusters preserved above are not downgraded.
	// *Locked variant: clustersMutex.Lock() already held since the start of
	// this function.
	cm.markUnverifiedClustersLocked()

	return nil
}

// ListClusters returns all clusters.
//
// Thread-safe: holds an RLock for the duration of the snapshot; every returned
// `*Cluster` is a deep copy (Clone), not a shared pointer to the mutable state in
// `cm.clusters`. Without a deep copy, reads after the RLock is released race with
// concurrent writes from processValidationResult (cluster.Status =) under
// clustersMutex.Lock() — the race detector catches it. All Cluster fields are
// scalar value types, so Clone is enough.
func (cm *ClusterManager) ListClusters() []*Cluster {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	clusters := make([]*Cluster, 0, len(cm.clusters))
	for _, cluster := range cm.clusters {
		clusters = append(clusters, cluster.Clone())
	}
	return clusters
}

// GetCurrentCluster returns the name of the current active cluster.
//
// Thread-safe: holds an RLock — read consistency with writes from SetCurrentContext
// and RefreshConfig.
func (cm *ClusterManager) GetCurrentCluster() string {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	return cm.current
}

// GetClusterByName returns cluster info by name (= kubeconfig context name).
//
// Thread-safe: holds an RLock; returns a deep copy (Clone) instead of a shared
// pointer to avoid a race with concurrent writes from
// processValidationResult / RefreshConfig under clustersMutex.Lock().
//
// When the cluster is missing from the map it returns (nil, false) without calling
// Clone (safe for a nil receiver, but it avoids a needless allocation).
func (cm *ClusterManager) GetClusterByName(name string) (*Cluster, bool) {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	cluster, exists := cm.clusters[name]
	if !exists {
		return nil, false
	}
	return cluster.Clone(), true
}

// GetValidationState returns the current validation state.
func (cm *ClusterManager) GetValidationState() (inProgress bool, lastValidation time.Time) {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	return cm.validationInProgress, cm.lastValidation
}

// InteractiveSignInTimeout returns the engine's interactive (browser) exec
// sign-in budget. The async ProbeCluster path sizes its client
// request deadline to this PLUS a GET budget so a slow browser login does NOT
// exhaust restConfig.Timeout before the post-sign-in API call (which previously
// produced a false UNHEALTHY after a >5s sign-in). Reads process config, not
// receiver state — nil-receiver safe.
func (cm *ClusterManager) InteractiveSignInTimeout() time.Duration {
	return execauth.InteractiveTimeout()
}

// ProbeTimeout returns the request-deadline budget for an explicit probe of this
// cluster: the SHORT non-interactive budget (NonInteractiveTimeout, ≈5s, env
// SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS) for a Silent exec plugin — it never
// opens a browser, so a 300s interactive budget just hangs the reconnect banner on an
// unreachable endpoint — and the long interactive budget otherwise.
// Reuses the disarm-safe IsSilentClass class read (the eager probe path disarms
// rc.ExecProvider, so the class must be read from the raw config inside this package);
// nil/err/non-exec → long budget (unchanged behavior). Env-sourced (execauth/config.go),
// no hardcoded duration, no new ENV.
func (cm *ClusterManager) ProbeTimeout(clusterID string) time.Duration {
	if cm.IsSilentClass(clusterID) {
		return execauth.NonInteractiveTimeout()
	}
	return execauth.InteractiveTimeout()
}

// SetDependencies sets the dependencies of ClusterManager.
// It must be called after ClusterManager is created and before Start().
func (cm *ClusterManager) SetDependencies(
	clientPool ClientPoolInterface,
	informerPool InformerPoolInterface,
	aggregatorPool AggregatorPoolInterface,
	sessionManager SessionManagerInterface,
) {
	cm.clientPool = clientPool
	cm.informerPool = informerPool
	cm.aggregatorPool = aggregatorPool
	cm.sessionManager = sessionManager
}

// Start launches the background processes of ClusterManager.
//
// Accepts an external context that controls goroutine lifecycle. Derives a
// cancellable startCtx so Stop() can cancel goroutines independently.
// Safe to call multiple times (an extension may start it once per cycle of its
// own): drains previous goroutines,
// recreates done channels, and cancels previous startCancel to prevent context leaks.
//
// It:
// 1. Runs the initial blocking validation of all clusters (~6 seconds for 38 clusters)
// 2. Starts the background health validator (every 60 seconds)
// 3. Starts the file watcher for kubeconfig hot-reload
func (cm *ClusterManager) Start(ctx context.Context) error {
	cm.logger.TypedInfo(logpkg.LogTypeSystem, "ClusterManager starting")

	// Drain previous goroutines before overwriting done channels.
	// startHealthValidator/startFileWatcher use `defer close(cm.healthValidatorDone)` which
	// evaluates the field at defer execution time. If we overwrite done channels before old
	// goroutines exit, the old defer would close the NEW channel (race / double-close panic).
	// Fix: cancel previous context and wait for old goroutines to exit first.
	cm.clustersMutex.Lock()
	prevCancel := cm.startCancel
	prevStarted := cm.started
	oldHealthDone := cm.healthValidatorDone
	oldFileDone := cm.fileWatcherDone
	cm.clustersMutex.Unlock()

	if prevCancel != nil {
		prevCancel() // signal old goroutines to exit
	}
	if prevStarted {
		<-oldHealthDone
		<-oldFileDone
	}

	// Now safe to create new done channels -- old goroutines have exited.
	cm.clustersMutex.Lock()
	cm.healthValidatorDone = make(chan struct{})
	cm.fileWatcherDone = make(chan struct{})
	cm.validationInProgress = true
	cm.started = true
	// Derive cancellable context so Stop() can cancel goroutines
	cm.startCtx, cm.startCancel = context.WithCancel(ctx)
	cm.clustersMutex.Unlock()

	// 1. Start background health validator (NOT blocking!)
	//    The first cycle runs the initial validation. The flag is set here, not
	//    in the goroutine, so a request right after Start already takes the
	//    validator's tiers (gvr_resolve.go); the goroutine's exit clears it.
	cm.validatorRunning.Store(true)
	go cm.startHealthValidator(cm.startCtx)

	// 2. Start file watcher
	go cm.startFileWatcher(cm.startCtx)

	cm.logger.TypedInfo(logpkg.LogTypeSystem, "ClusterManager started (validation in background)")
	return nil
}

// Started reports whether Start ran and Stop has not run since.
func (cm *ClusterManager) Started() bool {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	return cm.started
}

// Stop stops the background processes of ClusterManager.
//
// Idempotent: safe to call multiple times or without prior Start().
// Does NOT cancel cm.ctx (long-lived for TriggerSingleValidation/debug).
// Cancels startCtx (derived in Start) and waits for goroutines to exit.
//
// When an extension starts it with a context it cancels (its cycle ended),
// the goroutines typically exit before Stop() is called. In that case,
// startCancel() is a no-op and done channel receives return immediately.
func (cm *ClusterManager) Stop() error {
	if cm.logger != nil {
		cm.logger.TypedInfo(logpkg.LogTypeSystem, "ClusterManager stopping")
	}

	// Tear down the exec-auth engine FIRST, before the !wasStarted
	// early-return below — an exec plugin can be in flight on a CM that was
	// never Start()ed (the Layer-2 bypass is wired in GetClientForContext* /
	// GetRestConfigForContext, none of which require Start()). Cancels the
	// engine ctx (derived from cm.ctx, which Stop() does NOT cancel — see the
	// doc-comment) → SIGKILLs any in-flight exec-plugin process group across
	// all clusters on this CM (per-CM kill granularity). Idempotent +
	// nil-safe (embedded-mode CMs that never built an engine).
	if cm.execAuthEngine != nil {
		cm.execAuthEngine.Shutdown()
	}
	// Stop the abandoned-plugin reaper's daily ticker
	// goroutine so it does not leak across CM teardown. nil-safe + idempotent;
	// blocks until the ticker goroutine has exited (goleak-clean). Placed
	// in the same early teardown block as engine.Shutdown(), BEFORE the wasStarted
	// early-return — the reaper Start()s at construction, not at CM Start(), so it
	// must be stopped unconditionally (mirrors the engine Shutdown rationale).
	if cm.execReaper != nil {
		cm.execReaper.Stop()
	}
	// Replica discovery fills (remote and direct) run without Start() (any
	// data-path request), so they are stopped and drained unconditionally as
	// well — after the engine, whose shutdown ends a fill's plugin launch.
	// Terminal: a later Start does not revive them (Stop runs only on shutdown).
	cm.stopReplicaDiscovery()
	// The data-path mark re-check runs without Start() too (where no validator
	// runs); stopped first, so the validator's exit below schedules nothing.
	cm.stopStampRevalidation()

	// Check if Start() was called
	cm.clustersMutex.Lock()
	wasStarted := cm.started
	cm.clustersMutex.Unlock()

	if !wasStarted {
		if cm.logger != nil {
			cm.logger.TypedInfo(logpkg.LogTypeSystem, "ClusterManager was not started, nothing to stop")
		}
		return nil
	}

	// Cancel goroutines via startCtx (no-op if external ctx already cancelled)
	if cm.startCancel != nil {
		cm.startCancel()
	}

	// Wait for goroutines to exit
	if cm.logger != nil {
		cm.logger.TypedDebug(logpkg.LogTypeKubernetes, "Waiting for health validator to stop")
	}
	<-cm.healthValidatorDone

	if cm.logger != nil {
		cm.logger.TypedDebug(logpkg.LogTypeKubernetes, "Waiting for file watcher to stop")
	}
	<-cm.fileWatcherDone

	// Block until any in-flight validation pass (coordinator + the finite,
	// DiscoveryTimeout-bounded discovery worker) has fully drained. This
	// is what closes the execTokenInjector.RoundTrip / validateAllClusters.func1
	// goroutines the goleak test catches. No-op when no pass is outstanding.
	if cm.logger != nil {
		cm.logger.TypedDebug(logpkg.LogTypeKubernetes, "Waiting for in-flight validation pass to drain")
	}
	cm.validationPassWG.Wait()

	// Reset started flag so Stop() is idempotent
	cm.clustersMutex.Lock()
	cm.started = false
	cm.clustersMutex.Unlock()

	if cm.logger != nil {
		cm.logger.TypedInfo(logpkg.LogTypeSystem, "ClusterManager stopped")
	}
	return nil
}
