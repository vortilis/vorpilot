// background_clients.go — the rest.Config of background clients that are built
// per use (metrics poll, metrics-server discovery check), with a release that
// frees their transport on a remote cluster.
//
// On a kubeconfig cluster such a client takes client-go's shared transport, as
// before. The rest.Config of a remote cluster carries its provider's Dial,
// and a transport built from it is never shared or evicted (see
// discovery_populate.go TRANSPORT OWNERSHIP): a client per poll would add one
// transport and keep an idle connection open each time. Remote clusters are
// polled too, so their config gets a private transport and the release closes
// its idle connections — one dial per use, nothing left behind.
package kubernetes

import (
	"context"

	"k8s.io/client-go/rest"
)

// BackgroundRestConfig returns the eager Background rest.Config of clusterName
// (no impersonation: ctx must not carry a caller identity) and release, to call
// once every client built from it is done. release is never nil on success.
func (cm *ClusterManager) BackgroundRestConfig(ctx context.Context, clusterName string) (*rest.Config, func(), error) {
	restConfig, err := cm.GetExecRestConfig(ctx, clusterName, ExecIntentBackground)
	if err != nil {
		return nil, nil, err
	}
	if !cm.IsRemoteCluster(clusterName) {
		return restConfig, func() {}, nil
	}
	// Race-safe: GetExecRestConfig returns a per-call copy.
	return restConfig, privateTransportConfig(restConfig).closeIdle, nil
}
