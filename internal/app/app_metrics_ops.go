// app_metrics_ops.go wires the operational metrics (package ops) that need
// the App's parts: the role label of the process, the clusters scout_clusters
// counts by default, and the cluster size sampler of the free core.
package app

import (
	"context"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	observabilityMetrics "vortilis.com/vorpilot/internal/observability/metrics"
	"vortilis.com/vorpilot/internal/observability/ops"
)

// clusterSizeTimeout bounds one count: a LIST with limit=1 answers fast, a
// cluster that does not is skipped this pass.
const clusterSizeTimeout = 30 * time.Second

// MetricsRoleLabeler is implemented by an Instance whose process role has a
// role label of its own (the core labels the main Scout "main" and another
// role by its name).
type MetricsRoleLabeler interface {
	MetricsRoleLabel() string
}

// metricsRoleLabel is the role label every metric of this process carries.
func metricsRoleLabel(cfg *config.Config, instance Instance) string {
	if cfg.ProcessRole == "" || cfg.ProcessRole == config.ProcessRoleDefault {
		return observabilityMetrics.MainRole
	}
	if labeler, ok := instance.(MetricsRoleLabeler); ok && labeler.MetricsRoleLabel() != "" {
		return labeler.MetricsRoleLabel()
	}
	return string(cfg.ProcessRole)
}

// extensionMetrics is the registry an extension registers its collectors in:
// the process registry when the process serves metrics, nil otherwise (never a
// typed nil).
func extensionMetrics(cfg *config.Config, registry *prometheus.Registry) prometheus.Registerer {
	if cfg.Metrics.Port == 0 || registry == nil {
		return nil
	}
	return registry
}

// directClusterStates lists the kubeconfig clusters for scout_clusters:
// kind direct, status the health check's (healthy, unhealthy, …).
func directClusterStates(clusterManager *kubernetes.ClusterManager) ops.ClusterLister {
	if clusterManager == nil {
		return nil
	}
	return func() []ops.ClusterState {
		clusters := clusterManager.ListClusters()
		states := make([]ops.ClusterState, 0, len(clusters))
		for _, cluster := range clusters {
			states = append(states, ops.ClusterState{Kind: "direct", Status: ClusterStatusLabel(cluster.Status.String())})
		}
		return states
	}
}

// ClusterStatusLabel is the label value of a cluster status enum name:
// CLUSTER_STATUS_HEALTHY → healthy.
func ClusterStatusLabel(name string) string {
	return strings.ToLower(strings.TrimPrefix(name, "CLUSTER_STATUS_"))
}

// startClusterSizeSampler samples cluster sizes in the free core's process
// (Server CE: one replica, no extension) while ctx lives. Never embedded: a
// Desktop would LIST every context of the user's kubeconfig on a timer. An
// extension runs the sampler where it decides (its leader).
func (a *App) startClusterSizeSampler(ctx context.Context) {
	if a.extension != nil || a.config.Embedded || a.config.Metrics.Port == 0 {
		return
	}
	sampler := ops.NewClusterSizeSampler(a.config.Metrics.ClusterSizeInterval, clusterSizeTimeout,
		func() []string {
			clusters := a.clusterManager.ListClusters()
			ids := make([]string, 0, len(clusters))
			for _, cluster := range clusters {
				ids = append(ids, cluster.ID)
			}
			return ids
		}, a.clusterManager.CountResource, a.logger)
	go sampler.Run(ctx)
}
