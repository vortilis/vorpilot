// discovery_populate.go is the fetch/install pair the discovery populator of
// remote clusters drives (an extension's).
//
// The health validator fills kubeconfig clusters in one step
// (updateDiscoveryCache). Remote clusters are not validated by it, so an
// extension's populator fills them — and it must be able to discard
// a fetch that raced a revocation. Hence two steps:
//   - a fetch through a DiscoveryClient built by NewDiscoveryClient returns a
//     detached DiscoverySnapshot. The cache map is not touched. There is no
//     one-shot fetch: a caller that fetches repeatedly holds
//     its client, one that fetches once builds, fetches and closes it.
//   - InstallRemoteDiscovery applies a snapshot only to the installed remote
//     cache and notifies its subscribers. The populator calls it only under
//     its own serialisation, after re-checking the cluster is still served.
//
// TRANSPORT OWNERSHIP. The remote rest.Config of a remote
// cluster may carry a custom Dial (a tunnel dialer), and client-go's global
// tlsTransportCache keys a transport by the DialHolder pointer, which is new on
// every rest.Config → transport conversion. Building a client per fetch would
// therefore add a transport the cache never evicts on every fill — and a fill
// runs on every discovery subscription. NewDiscoveryClient builds a client
// whose transport is private to it (outside the global cache) and released by
// Close, so the populator can hold one client per member and drop it without
// leaving anything behind.
//
// Direct and remote discovery have distinct cache owners even for the same
// key. ParseGVR and IsNamespaced select the currently routed owner;
// the public direct cache method never returns a remote snapshot.
package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/transport"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// DiscoveryClient is a reusable discovery client of one cluster. Every Fetch
// goes through the same transport (connections are reused); the transport is
// private to the client and released by Close.
//
// Contract: Fetch and Close are not called concurrently with each other; the
// owner calls Close exactly once when it drops the client (Close is
// idempotent), and never uses the client afterwards.
type DiscoveryClient interface {
	// Fetch fetches the discovery document without touching any cache. ctx is
	// checked before the request; the context-less Discovery GET itself is
	// bounded by SCOUT_DISCOVERY_TIMEOUT through the rest.Config timeout.
	Fetch(ctx context.Context) (*DiscoverySnapshot, error)
	// Close releases the client's idle connections.
	Close()
}

// NewDiscoveryClient builds the reusable discovery client of clusterID through
// the same eager BACKGROUND path as every background consumer
// (GetExecRestConfig → the remote provider for its keys, no browser). ctx and
// SCOUT_DISCOVERY_TIMEOUT bound the rest.Config build; the timeout also bounds
// every Discovery GET of the client.
//
// The client is built for the credential the provider returned now: a rotated
// access credential or a closed tunnel dialer surfaces as a Fetch error, after
// which the owner drops the client and builds a new one.
func (cm *ClusterManager) NewDiscoveryClient(ctx context.Context, clusterID string) (DiscoveryClient, error) {
	buildCtx, cancel := context.WithTimeout(ctx, cm.managerConfig.DiscoveryTimeout)
	defer cancel()
	client, err := cm.buildDiscoveryClient(buildCtx, clusterID)
	if err != nil {
		return nil, err // not the typed nil pointer: callers compare the interface with nil
	}
	return client, nil
}

// buildDiscoveryClient is NewDiscoveryClient with the build bounded by ctx
// alone. The direct clusters' fill uses it (fetchDirectDiscovery): their
// credential path never had the SCOUT_DISCOVERY_TIMEOUT bound, so an exec
// plugin slower than it still yields its token there; every Discovery GET of
// the client is bounded by the timeout either way.
func (cm *ClusterManager) buildDiscoveryClient(ctx context.Context, clusterID string) (*reusableDiscoveryClient, error) {
	restConfig, err := cm.GetExecRestConfig(ctx, clusterID, ExecIntentBackground)
	if err != nil {
		return nil, fmt.Errorf("build discovery client for %s: %w", clusterID, err)
	}
	if restConfig == nil {
		return nil, fmt.Errorf("build discovery client for %s: no rest config", clusterID)
	}
	// Race-safe: GetExecRestConfig returns a per-call copy; the fields below
	// never reach a shared config.
	restConfig.Timeout = cm.managerConfig.DiscoveryTimeout
	base := privateTransportConfig(restConfig)

	httpClient, err := rest.HTTPClientFor(restConfig)
	if err != nil {
		return nil, fmt.Errorf("create discovery client for %s: %w", clusterID, err)
	}
	client, err := discovery.NewDiscoveryClientForConfigAndClient(restConfig, httpClient)
	if err != nil {
		return nil, fmt.Errorf("create discovery client for %s: %w", clusterID, err)
	}
	built := &reusableDiscoveryClient{clusterID: clusterID, discovery: client, base: base, logger: cm.logger}
	if err := ctx.Err(); err != nil {
		built.Close()
		return nil, err
	}
	return built, nil
}

// capturedTransport records the base transport client-go builds for a
// rest.Config so its owner can close it.
type capturedTransport struct {
	mu sync.Mutex
	rt http.RoundTripper
}

func (c *capturedTransport) closeIdle() {
	c.mu.Lock()
	rt := c.rt
	c.mu.Unlock()
	if closer, ok := rt.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// privateTransportConfig makes the transport client-go builds for restConfig
// private to its client and records it, so closing it affects nobody else:
//   - an explicit Proxy makes the config uncacheable for client-go's global
//     tlsTransportCache (tlsConfigKey: "cannot determine equality for
//     functions"), and ProxyFromEnvironment is exactly what that cache would
//     install for a nil Proxy — the proxy behaviour is unchanged;
//   - the first WrapTransport layer sees the base transport and records it
//     (client-go applies WrapTransport before every other wrapper).
//
// A config with its own Transport is left alone: that transport belongs to
// whoever set it, so nothing is recorded and Close closes nothing.
func privateTransportConfig(restConfig *rest.Config) *capturedTransport {
	captured := &capturedTransport{}
	if restConfig.Transport != nil {
		return captured
	}
	if restConfig.Proxy == nil {
		restConfig.Proxy = http.ProxyFromEnvironment
	}
	restConfig.WrapTransport = transport.Wrappers(func(rt http.RoundTripper) http.RoundTripper {
		captured.mu.Lock()
		captured.rt = rt
		captured.mu.Unlock()
		return rt
	}, restConfig.WrapTransport)
	return captured
}

// CapturePrivateTransport installs a first wrapper that owns only the newly
// built base transport. Call it on a caller-owned, uncacheable rest.Config
// before HTTPClientFor; the returned closer never touches a shared client-go
// transport or depends on outer auth/impersonation wrappers forwarding close.
func CapturePrivateTransport(restConfig *rest.Config) func() {
	return privateTransportConfig(restConfig).closeIdle
}

// reusableDiscoveryClient is the DiscoveryClient built by NewDiscoveryClient.
type reusableDiscoveryClient struct {
	clusterID string
	discovery ServerPreferredResourcesInterface
	base      *capturedTransport
	logger    *logpkg.Logger
	closeOnce sync.Once
}

func (c *reusableDiscoveryClient) Fetch(ctx context.Context) (*DiscoverySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return FetchDiscoverySnapshot(c.clusterID, c.discovery, c.logger)
}

func (c *reusableDiscoveryClient) Close() {
	c.closeOnce.Do(c.base.closeIdle)
}

// InstallRemoteDiscovery applies an extension's snapshot only to the installed
// remote discovery cache. The direct cache with the same key, if any, is never
// touched.
func (cm *ClusterManager) InstallRemoteDiscovery(clusterID string, snapshot *DiscoverySnapshot) *DiscoveryCache {
	cache := cm.getOrCreateDiscoveryCache(clusterID, true)
	if cache.GetNotifier() == nil {
		// Defensive: every cache created by GetOrCreateDiscoveryCache has one.
		cache.SetNotifier(NewDiscoveryNotifier(clusterID, cm.managerConfig.DiscoveryDebounceInterval, cm.logger))
	}
	cache.ApplySnapshot(snapshot)
	return cache
}
