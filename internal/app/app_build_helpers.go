// app_build_helpers.go contains optional dependency builders used by NewWithConfig.
package app

import (
	"fmt"

	"github.com/prometheus/client_golang/prometheus"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/events"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/observability/debug"
	"vortilis.com/vorpilot/internal/observability/healthserver"
	observabilityMetrics "vortilis.com/vorpilot/internal/observability/metrics"
	"vortilis.com/vorpilot/internal/observability/metricsserver"
	"vortilis.com/vorpilot/internal/observability/ops"
	"vortilis.com/vorpilot/internal/observability/perf"
	"vortilis.com/vorpilot/internal/server"
	"vortilis.com/vorpilot/internal/service"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

type baseRuntimeDeps struct {
	pools              *poolDeps
	metricsCollector   *observabilityMetrics.MetricsCollector
	metricsRegistry    *prometheus.Registry
	metricsServer      *metricsserver.Server
	healthServer       *healthserver.Server
	kubeletStatsClient *kubernetes.KubeletStatsClient
	sessionManager     *session.SessionManager
	debugServer        *debug.DebugServer
	clientPool         *kubernetes.ClientPool
	handlers           actionHandlers
	printerRegistry    *printers.Registry
}

func buildBaseRuntimeDeps(
	cfg *config.Config,
	clusterManager *kubernetes.ClusterManager,
	instance Instance,
	log *logpkg.Logger,
) (baseRuntimeDeps, error) {
	var deps baseRuntimeDeps
	deps.pools = initPools(cfg, clusterManager, instance, log)
	deps.metricsCollector = newMetricsCollector(cfg, deps.pools, log)
	registry, err := newMetricsRegistry(cfg, deps.metricsCollector, deps.pools, clusterManager)
	if err != nil {
		return baseRuntimeDeps{}, err
	}
	deps.metricsRegistry = registry
	// Names at gather time: the older metrics record the cluster id.
	served := observabilityMetrics.WithClusterNames(registry)
	deps.metricsServer = metricsserver.New(cfg.Metrics.Port, observabilityMetrics.WithRole(served, metricsRoleLabel(cfg, instance)), log)
	// A cluster that left loses its API series (ops.ForgetCluster).
	clusterManager.OnClusterRemoved(ops.ForgetCluster)
	deps.healthServer = healthserver.New(cfg.Health.Port, log)
	deps.kubeletStatsClient = kubernetes.NewKubeletStatsClient(log, &cfg.Lifecycle.KubeletStats)
	log.TypedInfo(logpkg.LogTypeSystem, "KubeletStatsClient initialized")

	deps.sessionManager = session.NewSessionManager()
	deps.sessionManager.ConfigureShutdownTimeout(cfg.Lifecycle.Sessions.ShutdownTimeout)
	deps.sessionManager.ConfigureExecCloseGrace(cfg.Lifecycle.Sessions.ExecCloseGrace)
	deps.debugServer = newDebugServer(
		cfg, deps.pools, clusterManager, deps.kubeletStatsClient, deps.sessionManager,
		deps.metricsCollector, registry, log)

	clientPoolConfig := &kubernetes.ClientPoolConfig{
		MaxIdleTime:          cfg.Lifecycle.ClientPool.MaxIdleTime,
		CleanupInterval:      cfg.Lifecycle.ClientPool.CleanupInterval,
		MaxClientsPerCluster: cfg.Lifecycle.ClientPool.MaxClientsPerCluster,
	}
	deps.clientPool = kubernetes.NewClientPoolWithConfig(clientPoolConfig, log)
	log.TypedInfo(logpkg.LogTypeSystem, "ClientPool initialized")
	clusterManager.SetDependencies(
		deps.clientPool, deps.pools.informerPool, deps.pools.aggregatorPool, deps.sessionManager)
	log.TypedInfo(logpkg.LogTypeKubernetes, "ClusterManager dependencies configured")

	deps.handlers, err = buildActionHandlers(cfg, deps.clientPool, clusterManager, deps.metricsCollector, log)
	if err != nil {
		return baseRuntimeDeps{}, err
	}
	deps.printerRegistry = NewDefaultPrinterRegistry()
	log.TypedInfof(logpkg.LogTypeSystem, "PrinterRegistry initialized with %d extractors", deps.printerRegistry.Count())
	return deps, nil
}

type rpcServiceDeps struct {
	server             *server.GRPCServer
	watchService       *service.WatchService
	sessionService     *service.SessionService
	portForwardRuntime PortForwardRuntime  // the extension's; nil in the free core (app_portforward.go)
	metricsStore       *metricsstore.Store // Cluster Dashboard source (app_metrics_store.go)
	extension          Runtime             // the extension's; nil in the free core (extension.go)
}

// dataServices are the public cluster-facing services every Scout serves.
type dataServices struct {
	cluster       *service.ClusterService
	api           *service.ApiService
	watch         *service.WatchService
	observability *service.ObservabilityService
	session       *service.SessionService
	action        *service.ActionService
	discovery     *service.DiscoveryService
	auth          *service.AuthService
	system        *service.SystemService
	stats         *service.StatsService
	metricsStore  *metricsstore.Store // behind stats.GetClusterUsage; closed on shutdown
}

func newDataServices(
	cfg *config.Config,
	clusterManager *kubernetes.ClusterManager,
	runtimeDeps baseRuntimeDeps,
	log *logpkg.Logger,
) dataServices {
	heartbeat := cfg.Lifecycle.Subscription.HeartbeatInterval
	auth := service.NewAuthService(clusterManager, log, &cfg.Lifecycle.Auth)
	auth.SetAccessRegistry(runtimeDeps.pools.accessRegistry) // nil without one (Server CE)
	stats := service.NewStatsService(clusterManager, runtimeDeps.kubeletStatsClient, log, &cfg.Lifecycle.KubeletStats)
	metricsStore := newMetricsStore(cfg, clusterManager, log)
	stats.SetMetricsStore(metricsStore, runtimeDeps.pools.accessRegistry)
	stats.SetHistoryReadTimeout(cfg.Lifecycle.MetricsStore.History.ReadTimeout)
	api := service.NewApiService(clusterManager, log)
	api.SetResourceSchemaConfig(cfg.Lifecycle.ResourceSchema)
	sessions := service.NewSessionService(runtimeDeps.sessionManager, clusterManager, log)
	sessions.SetEmbedded(cfg.Embedded) // standalone offers remote port-forward only
	return dataServices{
		cluster: service.NewClusterService(
			clusterManager, &cfg.Lifecycle.ClusterManager, heartbeat, runtimeDeps.pools.pollerPool, log),
		api: api,
		watch: service.NewWatchService(
			runtimeDeps.pools.subscriptionManager, runtimeDeps.printerRegistry,
			clusterManager, runtimeDeps.clientPool, heartbeat, log),
		observability: service.NewObservabilityService(
			clusterManager, log, &cfg.Lifecycle.Events, cfg.Lifecycle.Logs,
			eventsRecorderFor(runtimeDeps.metricsCollector)),
		session: sessions,
		action: service.NewActionService(
			runtimeDeps.handlers.operation, runtimeDeps.handlers.workload,
			runtimeDeps.handlers.node, runtimeDeps.handlers.cronJob,
			runtimeDeps.handlers.job, runtimeDeps.handlers.fileCopy,
			runtimeDeps.handlers.uploadSession, phase7MetricsFor(runtimeDeps.metricsCollector), log),
		discovery:    service.NewDiscoveryService(clusterManager, &cfg.Topology, heartbeat, log),
		auth:         auth,
		system:       service.NewSystemService(log, config.CollectExposedFields(cfg)),
		stats:        stats,
		metricsStore: metricsStore,
	}
}

func buildRPCServices(
	cfg *config.Config,
	clusterManager *kubernetes.ClusterManager,
	runtimeDeps baseRuntimeDeps,
	licence Licence,
	ext Extension,
	instance Instance,
	log *logpkg.Logger,
) (rpcServiceDeps, error) {
	metaService := service.NewMetaService(diagnosticsOf(licence), cfg.Embedded, log)
	services := newDataServices(cfg, clusterManager, runtimeDeps, log)
	// Readiness goes to the health server when it runs (SCOUT_HEALTH_PORT), so a
	// probe needs no debug server; otherwise to the debug server, if that runs.
	var readiness ReadinessRegistrar // never a typed nil
	switch {
	case runtimeDeps.healthServer != nil:
		readiness = runtimeDeps.healthServer
	case runtimeDeps.debugServer != nil:
		readiness = runtimeDeps.debugServer
	}
	var metrics prometheus.Registerer // never a typed nil; nil with metrics off
	if runtimeDeps.metricsCollector != nil && runtimeDeps.metricsRegistry != nil {
		metrics = runtimeDeps.metricsRegistry
	}
	portForwardRuntime, err := buildPortForwardRuntime(ext, PortForwardDeps{
		Config: cfg, Sessions: runtimeDeps.sessionManager, SessionService: services.session, Licence: licence,
		Instance: instance, Readiness: readiness, Metrics: metrics, Log: log,
	})
	if err != nil {
		return rpcServiceDeps{}, fmt.Errorf("initialize port-forward runtime: %w", err)
	}
	policy := deploymentPolicyOf(licence)
	links := extensionInterceptors(instance, policy)
	if err := requireAuthentication(cfg, links); err != nil {
		releaseUnstartedRPCDeps(portForwardRuntime)
		return rpcServiceDeps{}, err
	}
	grpcServer := server.NewGRPCServer(
		cfg, log, services.cluster, services.api, services.watch, services.observability,
		services.session, services.action, services.discovery, services.auth, services.system,
		services.stats, metaService, policy, links)
	// Helm releases: added here rather than in NewGRPCServer's fixed list,
	// which serves before any extension; every deployment has it.
	helmService := service.NewHelmService(clusterManager, runtimeDeps.pools.accessRegistry, log,
		service.WithHelmOperationTimeout(cfg.Lifecycle.Helm.OperationTimeout),
		service.WithHelmSources(cfg.Lifecycle.Helm, cfg.Embedded, log))
	if err := grpcServer.RegisterService(&pbv1.HelmService_ServiceDesc, helmService); err != nil {
		releaseUnstartedRPCDeps(portForwardRuntime)
		return rpcServiceDeps{}, fmt.Errorf("register helm service: %w", err)
	}
	// Upgrade readiness (Cluster Dashboard): the same way, in every deployment.
	upgradeService := service.NewUpgradeService(clusterManager, runtimeDeps.pools.accessRegistry, log)
	if err := grpcServer.RegisterService(&pbv1.UpgradeService_ServiceDesc, upgradeService); err != nil {
		releaseUnstartedRPCDeps(portForwardRuntime)
		return rpcServiceDeps{}, fmt.Errorf("register upgrade service: %w", err)
	}
	if licence != nil {
		if err := licence.RegisterServices(grpcServer); err != nil {
			releaseUnstartedRPCDeps(portForwardRuntime)
			return rpcServiceDeps{}, fmt.Errorf("register licence services: %w", err)
		}
	}
	extensionRuntime, err := wireExtension(instance, Wiring{
		Config: cfg, ClusterManager: clusterManager, ClientPool: runtimeDeps.clientPool, InformerPool: runtimeDeps.pools.informerPool,
		AccessRegistry: runtimeDeps.pools.accessRegistry, Sessions: runtimeDeps.sessionManager,
		SessionService: services.session, ClusterService: services.cluster, DiscoveryService: services.discovery,
		HelmService: helmService, Registrar: grpcServer, ExposeConfig: services.system.ExposeConfig, Metrics: extensionMetrics(cfg, runtimeDeps.metricsRegistry), Log: log,
	})
	if err != nil {
		releaseUnstartedRPCDeps(portForwardRuntime)
		return rpcServiceDeps{}, err
	}
	return rpcServiceDeps{
		extension:          extensionRuntime,
		server:             grpcServer,
		watchService:       services.watch,
		sessionService:     services.session,
		portForwardRuntime: portForwardRuntime,
		metricsStore:       services.metricsStore,
	}, nil
}

// extensionInterceptors are the instance's links of the public chain for the
// licence's policy; none without an instance.
func extensionInterceptors(instance Instance, policy server.DeploymentPolicy) server.ExtensionInterceptors {
	if instance == nil {
		return server.ExtensionInterceptors{}
	}
	return instance.Interceptors(policy)
}

// wireExtension attaches the extension's per-App part:
// nil without one. On error Wire has released what it built.
func wireExtension(instance Instance, w Wiring) (Runtime, error) {
	if instance == nil {
		return nil, nil
	}
	return instance.Wire(w)
}

// prepareExtension asks the extension for its per-App part,
// before anything is allocated. nil without an extension or where
// it does not apply.
func prepareExtension(ext Extension, cfg *config.Config, log *logpkg.Logger) (Instance, error) {
	if ext == nil {
		return nil, nil
	}
	return ext.Prepare(PrepareDeps{Config: cfg, Authenticate: AuthenticationRequired(cfg), Log: log})
}

// releaseUnstartedRPCDeps is the construction-error path of buildRPCServices:
// the port-forward runtime holds what its build opened. The extension's
// Wire releases its own on error; what Prepare built newWithConfig releases
// (Instance.Release).
func releaseUnstartedRPCDeps(portForwardRuntime PortForwardRuntime) {
	if portForwardRuntime != nil {
		portForwardRuntime.Stop()
	}
}

func assembleApp(
	cfg *config.Config,
	log *logpkg.Logger,
	clusterManager *kubernetes.ClusterManager,
	runtimeDeps baseRuntimeDeps,
	rpcDeps rpcServiceDeps,
	extensionStartsClusterManager bool,
	licence Licence,
) *App {
	if extensionStartsClusterManager {
		// The extension decides when (and whether) ClusterManager starts, so the
		// health validator may not run in this process: the data-path auth
		// marks it would clear are re-checked here instead.
		clusterManager.EnableAuthMarkRecheck()
	}
	application := &App{
		config:                        cfg,
		logger:                        log,
		server:                        rpcDeps.server,
		debugServer:                   runtimeDeps.debugServer,
		metricsServer:                 runtimeDeps.metricsServer,
		healthServer:                  runtimeDeps.healthServer,
		metricsCollector:              runtimeDeps.metricsCollector,
		clusterManager:                clusterManager,
		informerPool:                  runtimeDeps.pools.informerPool,
		subscriptionManager:           runtimeDeps.pools.subscriptionManager,
		aggregatorPool:                runtimeDeps.pools.aggregatorPool,
		namespaceAggregatorPool:       runtimeDeps.pools.namespaceAggregatorPool,
		workloadAggregatorPool:        runtimeDeps.pools.workloadAggregatorPool,
		accessRegistry:                runtimeDeps.pools.accessRegistry,
		pollerPool:                    runtimeDeps.pools.pollerPool,
		sessionManager:                runtimeDeps.sessionManager,
		clientPool:                    runtimeDeps.clientPool,
		uploadSessionManager:          runtimeDeps.handlers.uploadSession,
		printerRegistry:               runtimeDeps.printerRegistry,
		watchService:                  rpcDeps.watchService,
		sessionService:                rpcDeps.sessionService,
		extension:                     rpcDeps.extension,
		extensionStartsClusterManager: extensionStartsClusterManager,
		licence:                       licence,
		portForwardRuntime:            rpcDeps.portForwardRuntime,
		metricsStore:                  rpcDeps.metricsStore,
	}
	if runtimeDeps.debugServer != nil {
		if store := rpcDeps.metricsStore; store != nil {
			runtimeDeps.debugServer.ConfigureMetricsStore(func() any { return store.Debug() })
		}
	}
	return application
}

func validateAppConstruction(cfg *config.Config, clusterManager *kubernetes.ClusterManager) error {
	if cfg == nil {
		return fmt.Errorf("config is required")
	}
	if cfg.Embedded && !cfg.IsMainRole() {
		return fmt.Errorf("%s process role cannot run in embedded mode", cfg.ProcessRole)
	}
	// The App runs the metrics, health, gRPC and debug servers side by side.
	if err := cfg.ValidateMetricsPortCollisions(); err != nil {
		return err
	}
	if err := cfg.ValidateHealthPortCollisions(); err != nil {
		return err
	}
	// Every setting an extension loads itself is the extension's to validate
	// (Extension.Prepare).
	if clusterManager == nil {
		return fmt.Errorf("cluster manager is required")
	}
	return nil
}

func newMetricsCollector(cfg *config.Config, pools *poolDeps, log *logpkg.Logger) *observabilityMetrics.MetricsCollector {
	if !cfg.Metrics.Enabled {
		return nil
	}
	metricsConfig := &observabilityMetrics.Config{
		Namespace:      cfg.Metrics.Namespace,
		UpdateInterval: cfg.Metrics.UpdateInterval,
		Enabled:        cfg.Metrics.Enabled,
	}
	return observabilityMetrics.NewMetricsCollector(
		pools.informerPool,
		pools.subscriptionManager,
		pools.aggregatorPool,
		log,
		metricsConfig,
	)
}

// newMetricsRegistry builds the process's one registry, served by
// the metrics server and the debug server alike. Level B perf metrics are
// switched before it, so they are registered only when on. The session
// lifecycle hooks report into the application collector registered here.
func newMetricsRegistry(cfg *config.Config, collector *observabilityMetrics.MetricsCollector, pools *poolDeps, clusterManager *kubernetes.ClusterManager) (*prometheus.Registry, error) {
	perf.SetDetail(cfg.Metrics.PerfDetail)
	sources := ops.ClusterSources{Clusters: directClusterStates(clusterManager)}
	if pools.subscriptionManager != nil {
		sources.Subscriptions = pools.subscriptionManager.SubscriptionsByCluster
	}
	if pools.informerPool != nil {
		sources.CacheBytes = pools.informerPool.CacheBytesByCluster
	}
	extra := append(subscription.Collectors(), ops.NewClusterCollector(sources))
	registry, err := observabilityMetrics.NewRegistry(collector, pools.informerPool, extra...)
	if err != nil {
		return nil, fmt.Errorf("build metrics registry: %w", err)
	}
	if collector != nil {
		if sm := collector.GetSessionMetrics(); sm != nil {
			sm.WireSessionHooks()
		}
	}
	return registry, nil
}

func newDebugServer(
	cfg *config.Config,
	pools *poolDeps,
	clusterManager *kubernetes.ClusterManager,
	kubeletStatsClient *kubernetes.KubeletStatsClient,
	sessionManager *session.SessionManager,
	collector *observabilityMetrics.MetricsCollector,
	registry *prometheus.Registry,
	log *logpkg.Logger,
) *debug.DebugServer {
	if !cfg.Debug.Enabled {
		return nil
	}
	debugConfig := &debug.Config{
		Port:         cfg.Debug.Port,
		Enabled:      cfg.Debug.Enabled,
		ReadTimeout:  cfg.Debug.ReadTimeout,
		WriteTimeout: cfg.Debug.WriteTimeout,
		EnableCORS:   cfg.Debug.EnableCORS,
	}
	return debug.NewDebugServer(
		pools.informerPool,
		pools.subscriptionManager,
		log,
		debugConfig,
		pools.pollerPool,
		clusterManager,
		kubeletStatsClient,
		sessionManager,
		collector,
		registry,
	)
}

func eventsRecorderFor(metricsCollector *observabilityMetrics.MetricsCollector) events.Recorder {
	if metricsCollector == nil {
		return nil
	}
	recorder := metricsCollector.GetEventsMetrics()
	if recorder == nil {
		return nil
	}
	return recorder
}

func phase7MetricsFor(metricsCollector *observabilityMetrics.MetricsCollector) *observabilityMetrics.Phase7Metrics {
	if metricsCollector == nil {
		return nil
	}
	return metricsCollector.GetPhase7Metrics()
}
