// own_credential_config.go is the ClusterManager surface of a component that
// talks to a cluster's API with the cluster's own credential and adds the
// caller's identity to every request itself (an API proxy that caches one
// transport per cluster). It needs two parts of the eager resolve path
// separately:
//
//   - KubeconfigUserAuth — how a direct cluster authenticates, read from the
//     parsed kubeconfig (no plugin is run) without its secrets, for the
//     component's own policy; cheap enough to ask on every request;
//   - RestConfigOwnCredential — the visibility gate, then the cluster's
//     config with its own credential: no caller credential applied and
//     without the contextual transport.
//
// Which credentials such a component accepts, how it acts as the caller and in
// which order it asks, is its own policy; the core decides nothing here.
package kubernetes

import (
	"context"
	"fmt"

	"k8s.io/client-go/rest"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/observability/ops"
)

// KubeconfigUserAuth tells which credentials a kubeconfig user carries, and
// nothing of their values. The zero value is a context without a user (or one
// naming a user the kubeconfig does not define).
type KubeconfigUserAuth struct {
	// Present: the context names a user the kubeconfig defines.
	Present bool
	// Token / TokenFile: a static bearer token, inline or in a file.
	Token, TokenFile bool
	// ClientCertificate / ClientKey: a client certificate and its key, inline
	// data or files.
	ClientCertificate, ClientKey bool
	// Exec: an exec credential plugin.
	Exec bool
	// AuthProvider: an auth-provider (such as oidc).
	AuthProvider bool
	// BasicAuth: a username or a password.
	BasicAuth bool
}

// kubeconfigUserAuthOf summarizes user; nil is the zero value.
func kubeconfigUserAuthOf(user *clientcmdapi.AuthInfo) KubeconfigUserAuth {
	if user == nil {
		return KubeconfigUserAuth{}
	}
	return KubeconfigUserAuth{
		Present:           true,
		Token:             user.Token != "",
		TokenFile:         user.TokenFile != "",
		ClientCertificate: user.ClientCertificate != "" || len(user.ClientCertificateData) > 0,
		ClientKey:         user.ClientKey != "" || len(user.ClientKeyData) > 0,
		Exec:              user.Exec != nil,
		AuthProvider:      user.AuthProvider != nil,
		BasicAuth:         user.Username != "" || user.Password != "",
	}
}

// KubeconfigUserAuth reports which credentials the kubeconfig user of direct
// context clusterID carries, read from the parsed kubeconfig under the
// clusters' read lock; nothing is copied. ok is false when clusterID is not a
// direct kubeconfig context (a remote cluster, or nothing). It runs no
// credential plugin and does not check visibility: a caller that answers a
// user checks CheckAccess first.
func (cm *ClusterManager) KubeconfigUserAuth(clusterID string) (auth KubeconfigUserAuth, ok bool) {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	if _, direct := cm.clusters[clusterID]; !direct {
		return KubeconfigUserAuth{}, false
	}
	if cm.config == nil {
		return KubeconfigUserAuth{}, true
	}
	kubeContext, found := cm.config.Contexts[clusterID]
	if !found || kubeContext == nil {
		return KubeconfigUserAuth{}, true
	}
	return kubeconfigUserAuthOf(cm.config.AuthInfos[kubeContext.AuthInfo]), true
}

// RestConfigOwnCredential returns clusterID's rest.Config with the cluster's
// own credential — no caller credential applied (a kubeconfig `as:` stays) —
// after the visibility gate for the caller in ctx (a hidden
// cluster is indistinguishable from a missing one). A direct context gets its
// kubeconfig config without the contextual transport, which logs the full URL
// of a failed request — the query of an exec request is the command, secrets
// included; a remote cluster gets its long-lived remote config. Both count in
// the per-cluster API metrics (ops.KubeAPITransport), which log nothing. Building the
// config runs no credential plugin: a caller that must never use one checks
// KubeconfigUserAuth before using the config. The returned config is the
// caller's. The ID is classified once and served by that key (checkAccessKey).
func (cm *ClusterManager) RestConfigOwnCredential(ctx context.Context, clusterID string) (*rest.Config, error) {
	key, member := cm.AccessKey(clusterID)
	if err := cm.checkAccessKey(ctx, clusterID, key, member); err != nil {
		return nil, err
	}
	if !member {
		return nil, fmt.Errorf("context %q not found: %w", clusterID, ErrClusterContextNotFound)
	}
	if !key.Remote {
		config, err := cm.rawRestConfigForContext(clusterID, profileTick)
		if err != nil {
			return nil, err
		}
		clone := rest.CopyConfig(config)
		// Counted in the API metrics, never logged (see above).
		clone.WrapTransport = ops.KubeAPITransport(clusterID)
		return clone, nil
	}
	config, handled, err := cm.resolveRemoteRestConfig(ctx, clusterID, profileLongLived)
	if err != nil {
		return nil, err
	}
	if !handled || config == nil {
		return nil, fmt.Errorf("context %q not found: %w", clusterID, ErrClusterContextNotFound)
	}
	clone := rest.CopyConfig(config)
	clone.Wrap(ops.KubeAPITransport(clusterID))
	return clone, nil
}
