// app_metrics_store.go builds the metrics-store source of Cluster Dashboard
// on the ClusterManager: fills read with each cluster's base
// identity (BackgroundRestConfig — Scout's ServiceAccount, a remote cluster's
// own credential, the kubeconfig user), a 401 goes through the cluster layer's
// own auth classification (an expired sign-in), and the cache follows
// the clusters: an invalidation (credential or kubeconfig change) or a removal
// drops the cluster's entry.
package app

import (
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// metricsStoreCallbackID names the store's invalidation callbacks.
const metricsStoreCallbackID = "metrics_store"

func newMetricsStore(cfg *config.Config, clusterManager *kubernetes.ClusterManager, log *logpkg.Logger) *metricsstore.Store {
	storeConfig := cfg.Lifecycle.MetricsStore
	store := metricsstore.NewStore(metricsstore.Options{
		Config: storeConfig,
		Open:   metricsstore.NewKubeOpener(clusterManager.BackgroundRestConfig, storeConfig),
		OnUnauthorized: func(clusterID string, err error) {
			requestInfo, _ := clusterManager.InspectAuthRequestInfo(clusterID)
			clusterManager.ProjectDataPathAuthFailure(clusterID, clusterManager.ClassifyAuthFailure(err, clusterID, requestInfo))
		},
		Watch:  metricsStoreWatch(clusterManager),
		Logger: log,
	})
	clusterManager.OnClusterRemoved(store.Invalidate)
	return store
}

// metricsStoreClusters is what the store's Watch needs from the ClusterManager.
type metricsStoreClusters interface {
	IsRemoteClusterKey(clusterID string) bool
	RegisterInvalidationCallback(clusterID, callbackID string, callback kubernetes.InvalidationCallback)
	UnregisterInvalidationCallback(clusterID, callbackID string)
}

// metricsStoreWatch follows a cluster's invalidations for the store. The
// cluster layer fires invalidation callbacks for kubeconfig clusters only; a
// key of the remote provider's shape (even one a kubeconfig context has now:
// it can switch owners) gets none — a remote cluster's fill builds its client
// anew each time, so a credential rotation needs no reset.
func metricsStoreWatch(clusters metricsStoreClusters) func(clusterID string, invalidate func()) func() {
	return func(clusterID string, invalidate func()) func() {
		if clusters.IsRemoteClusterKey(clusterID) {
			return func() {}
		}
		clusters.RegisterInvalidationCallback(clusterID, metricsStoreCallbackID,
			func(pbv1.ClusterUpdate_ChangeType, string) { invalidate() })
		return func() { clusters.UnregisterInvalidationCallback(clusterID, metricsStoreCallbackID) }
	}
}
