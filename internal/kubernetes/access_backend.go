// access_backend.go — the ClusterManager side of the access scope:
// an adapter that satisfies access.Backend (structurally — this package does
// not import access), and the listeners told when a cluster leaves the
// kubeconfig. Whether a registry exists at all, and for which deployment, is
// decided by the app from its config, not here; an extension that builds a
// registry over the callers it acts as wraps this adapter (ClientForWithInfo
// tells it whom a client acts as).
package kubernetes

import (
	"context"
	"fmt"
	"time"

	"k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// accessReviewTimeout bounds one review client's requests; each review also
// carries its own deadline (access.Config.SingleTimeout).
const accessReviewTimeout = 10 * time.Second

// accessQPSPerReview: the request rate an access-scope client may reach per
// review its evaluation runs at once. An evaluation sends two
// requests per candidate (rules, then the namespace) from up to concurrency
// reviews at a time; client-go's default of 5 per second (and API group) made
// a hundred candidates take twenty seconds. The ceiling still bounds what one
// evaluation can send to a fast API server.
const accessQPSPerReview = 10

// defaultAccessConcurrency is SCOUT_AUTH_CONCURRENCY_LIMIT's default, for a
// backend built without one.
const defaultAccessConcurrency = 10

// OnClusterRemoved registers fn, called after a cluster left the kubeconfig and
// its caches were invalidated.
func (cm *ClusterManager) OnClusterRemoved(fn func(clusterID string)) {
	if cm == nil || fn == nil {
		return
	}
	cm.clusterRemovedListenersMu.Lock()
	cm.clusterRemovedListeners = append(cm.clusterRemovedListeners, fn)
	cm.clusterRemovedListenersMu.Unlock()
}

func (cm *ClusterManager) notifyClusterRemoved(clusterID string) {
	cm.clusterRemovedListenersMu.Lock()
	listeners := append([]func(string){}, cm.clusterRemovedListeners...)
	cm.clusterRemovedListenersMu.Unlock()
	for _, listener := range listeners {
		listener(clusterID)
	}
}

// AccessBackend adapts a ClusterManager to access.Backend.
// Its clients are rate-limited at qps / burst (accessQPSPerReview).
type AccessBackend struct {
	cm    *ClusterManager
	qps   float32
	burst int
}

// NewAccessBackend wraps cm; concurrency is how many reviews an evaluation runs
// at once (SCOUT_AUTH_CONCURRENCY_LIMIT), which sets its clients' request rate.
func NewAccessBackend(cm *ClusterManager, concurrency int) AccessBackend {
	if concurrency <= 0 {
		concurrency = defaultAccessConcurrency
	}
	qps := accessQPSPerReview * concurrency
	return AccessBackend{cm: cm, qps: float32(qps), burst: 2 * qps}
}

// ClientForWithInfo builds a bounded request client acting as the caller in
// ctx, at the backend's request rate, and the authentication snapshot of its
// config — whom it impersonates, for a caller that must not review with
// Scout's own rights.
func (b AccessBackend) ClientForWithInfo(ctx context.Context, clusterID string) (kubernetes.Interface, AuthRequestInfo, error) {
	cfg, err := b.cm.GetCallerRestConfig(ctx, clusterID)
	if err != nil {
		return nil, AuthRequestInfo{}, err
	}
	cfg.Timeout = accessReviewTimeout
	cfg.QPS, cfg.Burst = b.qps, b.burst
	info := AuthRequestInfoFromConfig(cfg)
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, AuthRequestInfo{}, fmt.Errorf("failed to create access client for context %q: %w", clusterID, err)
	}
	return client, info, nil
}

// HasCluster reports whether clusterID is a cluster this Scout serves now: a
// kubeconfig cluster, or a remote cluster. For a remote one the key shape is
// the answer — its credential is resolved lazily, so a cache check would refuse
// a cluster nobody has read yet. A removed or revoked remote cluster keeps no
// live scope: the extension resets the scopes when its credential ends, an
// evaluation then fails on the missing credential, and idle scopes expire (a
// remote cluster registers no invalidation callback that could outlive it).
func (b AccessBackend) HasCluster(clusterID string) bool {
	if b.cm.IsRemoteCluster(clusterID) {
		return true
	}
	cluster, err := b.cm.GetCluster(clusterID)
	return err == nil && cluster != nil
}

// IsRemoteCluster reports a remote cluster (for an extension's
// access.ReviewBackend wrapped around this adapter).
func (b AccessBackend) IsRemoteCluster(clusterID string) bool { return b.cm.IsRemoteCluster(clusterID) }

// ClientFor returns a client acting as the caller in ctx (on Desktop: the
// kubeconfig user; elsewhere: whomever the caller credential acts as).
func (b AccessBackend) ClientFor(ctx context.Context, clusterID string) (kubernetes.Interface, error) {
	client, _, err := b.ClientForWithInfo(ctx, clusterID)
	return client, err
}

// ContextNamespace is the kubeconfig context's namespace ("default" when unset).
func (b AccessBackend) ContextNamespace(clusterID string) string {
	cluster, err := b.cm.GetCluster(clusterID)
	if err != nil || cluster == nil {
		return ""
	}
	return cluster.Namespace
}

// RegisterInvalidation runs fn before the cluster's caches are invalidated
// (credentials or endpoint changed). fn must be fast: the call is synchronous.
func (b AccessBackend) RegisterInvalidation(clusterID, callbackID string, fn func()) {
	b.cm.RegisterInvalidationCallback(clusterID, callbackID, func(pbv1.ClusterUpdate_ChangeType, string) { fn() })
}

// UnregisterInvalidation removes the callback registered under callbackID.
func (b AccessBackend) UnregisterInvalidation(clusterID, callbackID string) {
	b.cm.UnregisterInvalidationCallback(clusterID, callbackID)
}
