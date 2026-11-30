// process_parts.go exports the core's parts that a process an extension builds
// itself (RoleRunner) reuses, so it wires ClusterManager exactly as an App
// does; whether it must verify every caller is AuthenticationRequired
// (app_oidc.go). They are the same functions the App calls, not copies.
package app

import (
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// WireClusterManager attaches the deployment config to clusterManager, as an
// App does; the process installs its caller credential itself
// (ClusterManager.SetCallerCredential). Call it before clusterManager serves
// anything.
func WireClusterManager(cfg *config.Config, clusterManager *kubernetes.ClusterManager) {
	wireClusterManager(cfg, clusterManager)
}
