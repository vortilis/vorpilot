// Package kubernetes — exec_launch_gate.go: the TCP reachability check that runs
// before a background validation may launch an exec credential plugin, and the
// environment-proxy rule that decides when such a check means nothing.
//
// Why: a full validation resolves credentials first and only then sends
// GET /version. For a kubeconfig with a hundred exec clusters behind a VPN that is
// down, every pass launched a hundred plugin processes (gke-gcloud-auth-plugin
// starts gcloud, a Python interpreter) whose tokens could never be used — the
// server cannot be reached anyway. One TCP handshake answers that question for
// a fraction of the cost, so an unreachable server gets the same verdict the
// failed GET would have given, without the launch.
package kubernetes

import (
	"context"
	"fmt"
	"net/url"

	"golang.org/x/net/http/httpproxy"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// execLaunchGate returns a non-nil error, worded like the failed GET of
// ValidateClusterHealth, when a background validation of clusterID would launch
// an exec plugin for a server that does not answer a TCP handshake. nil means
// "go on and validate as before": the cluster has no exec plugin, the probe was
// skipped (embedded mode, a proxy, no parseable host) or the server answered.
//
// The gate runs whether or not a cached token exists: with the server unreachable
// the GET would fail on that token too, and the probe's timeout is shorter than
// the validation's. The explicit click (ProbeCluster) is never gated — it is the
// user's intent and reports its own error.
//
// Reads only the in-memory kubeconfig, never the files; takes no lock across the
// dial.
func (cm *ClusterManager) execLaunchGate(clusterID string) error {
	if !cm.resolvesExecCredentials(clusterID) {
		return nil
	}
	reachable, skip, dialErr := cm.probeReachability(clusterID)
	if skip || reachable {
		return nil
	}
	return fmt.Errorf("cluster %q is unavailable: %w", clusterID, dialErr)
}

// validateBehindExecGate is ValidateClusterHealth behind the exec launch gate,
// for the kubeconfig-change path: contexts added in bulk while the VPN is down
// (a cloud wizard, a get-credentials loop, a kubeconfig that loads again) would
// otherwise launch one plugin each, the same storm as a pass.
func (cm *ClusterManager) validateBehindExecGate(ctx context.Context, clusterID string) error {
	if err := cm.execLaunchGate(clusterID); err != nil {
		return err
	}
	return cm.ValidateClusterHealth(ctx, clusterID)
}

// resolvesExecCredentials reports whether GetExecRestConfig would hand this
// cluster to the exec engine: the predicate of execRestConfig's short-circuit,
// applied to the user's exec block in the parsed kubeconfig.
//
// It reads the in-memory config (cm.config, under clustersMutex) — the same
// snapshot cluster.Server, the address the probe dials, was parsed from —
// rather than rebuilding a rest.Config: that build reloads every kubeconfig file,
// a few milliseconds and megabytes per cluster on every pass. A remote cluster
// has no context in cm.config and an embedded config carries no exec block, so
// neither is ever gated.
func (cm *ClusterManager) resolvesExecCredentials(clusterID string) bool {
	if cm.embeddedRestConfig != nil {
		return false
	}
	cm.clustersMutex.RLock()
	exec := execConfigForContext(cm.config, clusterID)
	cm.clustersMutex.RUnlock()
	return exec != nil && shouldBypassBuiltinAuth(ClassifyExecPlugin(exec))
}

// execConfigForContext returns the exec block of the user a context names, or
// nil when the context, its user or the block is missing.
func execConfigForContext(cfg *clientcmdapi.Config, contextName string) *clientcmdapi.ExecConfig {
	if cfg == nil {
		return nil
	}
	kctx, ok := cfg.Contexts[contextName]
	if !ok || kctx == nil || kctx.AuthInfo == "" {
		return nil
	}
	user, ok := cfg.AuthInfos[kctx.AuthInfo]
	if !ok || user == nil {
		return nil
	}
	return user.Exec
}

// envProxyApplies reports whether the process environment routes requests to
// server through a proxy (HTTPS_PROXY for an https server, HTTP_PROXY for an
// http one, minus NO_PROXY and loopback). client-go
// then dials the proxy, not the server, so a direct dial to the server says
// nothing about whether requests would succeed — the probe must step aside, as it
// does for a kubeconfig proxy-url.
//
// The rule is x/net's httpproxy, the one behind net/http.ProxyFromEnvironment
// that client-go uses, read fresh on each call rather than cached for the life of
// the process. An unparseable server or proxy setting counts as "no proxy": the
// probe then behaves as it did before this check existed.
func (cm *ClusterManager) envProxyApplies(server string) bool {
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return false
	}
	proxyFn := cm.envProxyFn
	if proxyFn == nil {
		proxyFn = httpproxy.FromEnvironment().ProxyFunc()
	}
	proxy, err := proxyFn(u)
	return err == nil && proxy != nil
}
