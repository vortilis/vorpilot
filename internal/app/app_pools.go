// Package app - app_pools.go
//
// Pool initialization and shutdown for the Scout application.
// Contains creation of InformerPool, PollerPool, MetricsAggregatorPool,
// NamespaceMetricsAggregatorPool, SubscriptionManager, and their graceful shutdown logic.
//
// Extracted from app.go to keep file sizes under 700-line limit.
package app

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// poolDeps holds pool-related dependencies created during initialization.
type poolDeps struct {
	informerPool            *informer.InformerPool
	pollerPool              *metrics.MetricsPollerPool
	aggregatorPool          *metrics.MetricsAggregatorPool
	namespaceAggregatorPool *metrics.NamespaceMetricsAggregatorPool
	workloadAggregatorPool  *metrics.WorkloadMetricsAggregatorPool
	subscriptionManager     *subscription.SubscriptionManager
	// accessRegistry is the access scope: Desktop's, or the one the
	// extension's instance built; nil elsewhere.
	accessRegistry *access.Registry
}

// podMetricsGVR is what a pod-metrics poll lists.
var podMetricsGVR = schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}

// newAccessRegistry creates the access registry: the core's own
// Desktop one in the embedded deployment; elsewhere the one the extension's
// instance builds (AccessRegistryProvider), if any. nil keeps every
// subscription on its cluster-wide path — the free core's Server CE, which
// never impersonates. Decided from cfg (NewEmbedded sets Embedded first), not
// from the ClusterManager's config: the registry must not depend on whether
// SetAppConfig (wireClusterManager) has run yet.
func newAccessRegistry(cfg *config.Config, clusterManager *kubernetes.ClusterManager, pool *informer.InformerPool,
	instance Instance, log *logpkg.Logger) *access.Registry {
	if cfg == nil {
		return nil
	}
	scope := cfg.Lifecycle.AccessScope
	accessConfig := access.Config{
		MaxNamespaces: scope.MaxNamespaces, MaxCandidates: scope.MaxCandidates, RefreshTTL: scope.RefreshTTL,
		ConcurrencyLimit: cfg.Lifecycle.Auth.ConcurrencyLimit, SingleTimeout: cfg.Lifecycle.Auth.SingleTimeout,
	}
	backend := kubernetes.NewAccessBackend(clusterManager, accessConfig.ConcurrencyLimit)
	var registry *access.Registry
	if cfg.Embedded {
		registry = access.NewRegistry(backend, accessConfig, log)
	} else if provider, ok := instance.(AccessRegistryProvider); ok {
		registry = provider.AccessRegistry(AccessRegistryDeps{Config: accessConfig, Backend: backend, Pool: pool, Log: log})
	}
	if registry == nil {
		return nil
	}
	clusterManager.OnClusterRemoved(registry.Forget)
	return registry
}

// initPools creates InformerPool, MetricsPollerPool, MetricsAggregatorPool,
// and SubscriptionManager with the given configuration and dependencies;
// instance is the extension's per-App part (nil without one), asked for the
// access registry.
func initPools(
	cfg *config.Config,
	clusterManager *kubernetes.ClusterManager,
	instance Instance,
	log *logpkg.Logger,
) *poolDeps {
	// Create the InformerPool with the TTL configuration
	informerPool := informer.NewInformerPool(&cfg.Lifecycle.InformerPool, clusterManager, log)

	// Create the MetricsPollerPool with the TTL and cleanup interval configuration
	pollerPool := metrics.NewMetricsPollerPool(&cfg.Lifecycle.PollerPool, log)
	pollerPool.Start(context.Background())

	// Create the MetricsAggregatorPool with the TTL configuration (BEFORE SM — NodeMetricsEnricher needs it)
	aggregatorPool := metrics.NewMetricsAggregatorPool(&cfg.Lifecycle.AggregatorPool, informerPool, clusterManager, pollerPool, log)

	// Create the NamespaceMetricsAggregatorPool (BEFORE SM — NamespaceMetricsEnricher needs it)
	// Pool config: TTL + StartTimeout from lifecycle config (same as MetricsAggregatorPool).
	// DebounceInterval passed through pool config → forwarded to NamespaceMetricsAggregatorConfig at creation.
	namespaceAggregatorPool := metrics.NewNamespaceMetricsAggregatorPool(
		&metrics.NamespaceMetricsAggregatorPoolConfig{
			TTL:              cfg.Lifecycle.AggregatorPool.TTL,
			StartTimeout:     cfg.Lifecycle.AggregatorPool.StartTimeout,
			DebounceInterval: cfg.Lifecycle.Subscription.NamespaceMetricsAggregatorDebounce,
		},
		informerPool, clusterManager, pollerPool, log,
	)

	// Create the WorkloadMetricsAggregatorPool (BEFORE SM — WorkloadMetricsEnricher needs it)
	workloadAggregatorPool := metrics.NewWorkloadMetricsAggregatorPool(
		&metrics.WorkloadMetricsAggregatorPoolConfig{
			TTL:              cfg.Lifecycle.AggregatorPool.TTL,
			StartTimeout:     cfg.Lifecycle.AggregatorPool.StartTimeout,
			DebounceInterval: cfg.Lifecycle.Subscription.WorkloadMetricsAggregatorDebounce,
		},
		informerPool, clusterManager, pollerPool, log,
	)

	// Create the SubscriptionManager with MetricsPollerPool, AggregatorPool, NamespaceAggregatorPool, WorkloadAggregatorPool
	subscriptionManager := subscription.NewSubscriptionManager(informerPool, pollerPool, aggregatorPool, namespaceAggregatorPool, workloadAggregatorPool, log)

	accessRegistry := newAccessRegistry(cfg, clusterManager, informerPool, instance, log)
	subscriptionManager.SetAccessRegistry(accessRegistry)
	if accessRegistry != nil && !accessRegistry.ForCallers() {
		// Desktop only, explicitly: there Scout's own
		// credential is the kubeconfig user's. On Server the background readers
		// read as Scout's ServiceAccount and never consult a scope.
		// Pollers read pod metrics per accessible namespace when the
		// Desktop user may not list them across the cluster.
		pollerPool.SetPodNamespacesProvider(func(ctx context.Context, clusterID string) ([]string, bool, error) {
			return accessRegistry.LimitedNamespaces(ctx, clusterID, podMetricsGVR)
		})
		// …and the workload and namespace aggregators read pods from the
		// namespaces it may read instead of a refused cluster-wide informer.
		namespaceAggregatorPool.SetLimitedSource(accessRegistry.LimitedSource)
		workloadAggregatorPool.SetLimitedSource(accessRegistry.LimitedSource)
	}

	return &poolDeps{
		informerPool:            informerPool,
		pollerPool:              pollerPool,
		aggregatorPool:          aggregatorPool,
		namespaceAggregatorPool: namespaceAggregatorPool,
		workloadAggregatorPool:  workloadAggregatorPool,
		subscriptionManager:     subscriptionManager,
		accessRegistry:          accessRegistry,
	}
}

// shutdownPools performs graceful shutdown of all pools in the correct order.
// Order: SubscriptionManager → AggregatorPool → NamespaceAggregatorPool → PollerPool → InformerPool.
func (a *App) shutdownPools() {
	// Stop the SubscriptionManager
	if err := a.subscriptionManager.Stop(); err != nil {
		a.logger.TypedErrorf(logpkg.LogTypeSystem, "Failed to stop subscription manager: %v", err)
	}
	a.accessRegistry.Stop() // nil-safe
	a.stopMetricsAggregatorPool()
	a.stopNamespaceAggregatorPool()
	a.stopWorkloadAggregatorPool()
	a.stopMetricsPollerPool()
	a.stopInformerPool()
}

func (a *App) stopMetricsAggregatorPool() {
	// Stop the MetricsAggregatorPool
	// IMPORTANT: do this BEFORE pollerPool, to release the refs on pollers
	if a.aggregatorPool == nil {
		return
	}
	if err := a.aggregatorPool.Stop(30 * time.Second); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{"error": err.Error()}).Error("Failed to stop aggregator pool")
		return
	}
	a.logger.TypedInfo(logpkg.LogTypeSystem, "MetricsAggregatorPool stopped")
}

func (a *App) stopNamespaceAggregatorPool() {
	// Stop the NamespaceMetricsAggregatorPool
	// IMPORTANT: do this AFTER aggregatorPool and BEFORE pollerPool
	if a.namespaceAggregatorPool == nil {
		return
	}
	if err := a.namespaceAggregatorPool.Stop(30 * time.Second); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{"error": err.Error()}).Error("Failed to stop namespace aggregator pool")
		return
	}
	a.logger.TypedInfo(logpkg.LogTypeSystem, "NamespaceMetricsAggregatorPool stopped")
}

func (a *App) stopWorkloadAggregatorPool() {
	// Stop the WorkloadMetricsAggregatorPool
	// IMPORTANT: do this AFTER namespaceAggregatorPool and BEFORE pollerPool
	if a.workloadAggregatorPool == nil {
		return
	}
	if err := a.workloadAggregatorPool.Stop(30 * time.Second); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{"error": err.Error()}).Error("Failed to stop workload aggregator pool")
		return
	}
	a.logger.TypedInfo(logpkg.LogTypeSystem, "WorkloadMetricsAggregatorPool stopped")
}

func (a *App) stopMetricsPollerPool() {
	// Stop the MetricsPollerPool
	// IMPORTANT: do this AFTER aggregatorPool/namespaceAggregatorPool/workloadAggregatorPool (which release refs) and BEFORE informerPool
	if a.pollerPool == nil {
		return
	}
	if err := a.pollerPool.Stop(); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{"error": err.Error()}).Error("Failed to stop poller pool")
		return
	}
	a.logger.TypedInfo(logpkg.LogTypeMetrics, "MetricsPollerPool stopped")
}

func (a *App) stopInformerPool() {
	// Stop the InformerPool
	// IMPORTANT: do this AFTER subscriptionManager and aggregatorPool have released their refs
	if a.informerPool == nil {
		return
	}
	if err := a.informerPool.Stop(30 * time.Second); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"error": err.Error()}).Error("Failed to stop informer pool")
		return
	}
	a.logger.TypedInfo(logpkg.LogTypeKubernetes, "InformerPool stopped")
}
