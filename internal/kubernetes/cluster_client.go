// cluster_client.go provides Kubernetes client creation, REST config building,
// health validation, and GVR discovery methods for ClusterManager.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	"vortilis.com/vorpilot/internal/kubernetes/execfork"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ErrClusterContextNotFound distinguishes a removed or unknown cluster from
// transient client-construction failures. Long-lived streams must not retry it.
var ErrClusterContextNotFound = errors.New("cluster context not found")

// NOTE: wrapExecAuthIfBypass (the lazy fork-RT installer) was DELETED.
// All credential resolution now flows through the eager GetExecRestConfig
// (exec_resolve.go), which disarms ExecProvider + injects creds into native
// rest.Config fields via the engine's GetCredsEager. The bypass predicate
// shouldBypassBuiltinAuth + buildAuthCluster survive — GetExecRestConfig's M6
// short-circuit uses shouldBypassBuiltinAuth, and the eager single-flight uses
// buildAuthCluster.

// IsSignInExpired reports whether err signifies an exec-auth sign-in expiry —
// EITHER the package-internal errSignInExpired sentinel (joined by MapAuthFailure
// / ValidateClusterHealth on a native 401/403 / timeout-kill), OR the raw fork
// no-acquire sentinel execfork.ErrAcquireDisallowed (which surfaces directly on
// the informer/watch List/Watch path BEFORE any Scout-layer join). Matching both
// makes this the ONE convergence predicate the informer + subscription packages
// route on, WITHOUT exporting or touching the errSignInExpired var itself
// (do-not-touch guard on cluster_health.go). Survives %w wrap via errors.Is.
func IsSignInExpired(err error) bool {
	return errors.Is(err, errSignInExpired) || errors.Is(err, execfork.ErrAcquireDisallowed)
}

// NewSignInExpiredError returns an error carrying the package-internal
// errSignInExpired sentinel, so callers in OTHER packages (the informer pool's
// soft-hold hook) can drive RecordProbeResult → processValidationResult →
// signInExpiredMessage WITHOUT exporting or touching the errSignInExpired var
// (do-not-touch guard, cluster_health.go). errors.Is(out, <sentinel>) holds
// inside this package; IsSignInExpired(out) holds everywhere.
func NewSignInExpiredError() error {
	return fmt.Errorf("cluster sign-in expired: %w", errSignInExpired)
}

// MapAuthFailure is the compatibility adapter for callers that do not yet carry
// construction-time AuthRequestInfo. It performs a disarm-safe profile inspection
// and returns the shared classifier's error. New request-client callers should use
// ClassifyAuthFailure with AuthRequestInfoFromConfig(actualConfig), then act on Kind.
func (cm *ClusterManager) MapAuthFailure(err error, clusterID string) error {
	if err == nil || cm == nil {
		return err
	}
	requestInfo, _ := cm.InspectAuthRequestInfo(clusterID)
	return cm.ClassifyAuthFailure(err, clusterID, requestInfo).Err
}

// isConnectivityError reports whether err is a clear data-plane network-connectivity
// failure (dial timeout / connection refused / reset / no route / request canceled) —
// as opposed to an auth failure. Such an error must NOT become
// sign-in-expiry. Connectivity strings plus a net.Error timeout
// check. Deliberately does NOT
// match a bare "timeout" substring (a token-endpoint auth timeout could legitimately
// be a re-auth wait — that ambiguous case stays clause (c)).
func isConnectivityError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "no route to host") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "dial tcp")
}

// ValidateAllClusters checks the reachability of all clusters.
func (cm *ClusterManager) ValidateAllClusters(ctx context.Context) {
	for clusterID := range cm.clusters {
		if err := cm.ValidateClusterHealth(ctx, clusterID); err != nil {
			// Log the error but do not abort validation of the other clusters
			cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster_id": clusterID,
				"error":      err.Error(),
			}).Warn("Failed to validate cluster health")
		}
	}
}

// ValidateCluster checks the health of a cluster.
func (cm *ClusterManager) ValidateCluster(ctx context.Context, name string) (bool, error) {
	err := cm.ValidateClusterHealth(ctx, name)
	return err == nil, err
}

// NOTE: GetClientConfig, GetClientForContext, GetClientForContextNoTimeout
// and GetClientForContextWithTimeout (the lazy fork-RT clientset builders) were
// DELETED — every consumer migrated to the eager GetExecRestConfig path.
// Read-side consumers reach impersonation via the now-eager GetCallerRestConfig;
// the probe builds via GetExecRestConfig(ExecIntentProbe). The health/discovery
// validators build via GetExecRestConfig(ExecIntentBackground).

// clusterExists reports whether a cluster with the given context name is
// currently registered, reading cm.clusters under clustersMutex.RLock.
//
// Data-race fix: the client / rest-config constructors below
// previously read cm.clusters[name] without the lock, racing RefreshConfig's
// `cm.clusters = make(...)` map swap (cluster.go). A concurrent map
// read+write is a fatal Go runtime error, not merely a benign data race.
// The hard-timeout abandons workers that keep calling these constructors
// via updateDiscoveryCache after a validation pass returns, widening the race
// window — so the previously-unlocked existence check is promoted to a guarded
// read here. The expensive client construction stays outside the lock.
func (cm *ClusterManager) clusterExists(contextName string) bool {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	_, exists := cm.clusters[contextName]
	return exists
}

// probeExecInteractive decides how the explicit ProbeCluster path treats an exec
// plugin. For any plugin that may need an interactive acquire it returns
// interactive=true and does NOT force InteractiveMode=Never, so the probe shares
// the data-path Authenticator (same fork cache key) and reuses the token the
// click obtains via the browser login. Without this the probe got a
// credential-less Never-keyed Authenticator and reported "sign-in failed" while
// subscriptions worked (the fork cache key includes
// InteractiveMode, unlike the retired Scout cache).
//
// "May need an interactive acquire" is the SAME predicate as the no-acquire
// gate (execRequiresInteractiveAcquire: LikelyInteractive or Unknown — the latter
// now also covers the former cache plugins) — MUST agree with it: a cluster the
// background gate refuses (acquireAllowed=false) is EXACTLY one the explicit click
// must keep interactive so it CAN re-auth. The earlier Unknown→forceNever split left
// nebius (Unknown) gated in the background but un-re-authable by the click — its
// probe Authenticator was Never-keyed (≠ the data-path's), so discovery stayed
// "sign-in required" forever. Only definitely-silent plugins (and the no-exec
// case) keep Never (fast, no browser — the probe intent; silent plugins
// mint without a prompt regardless of InteractiveMode).
func (cm *ClusterManager) probeExecInteractive(exec *clientcmdapi.ExecConfig) (forceNever, interactive bool) {
	if exec == nil {
		return false, false
	}
	interactive = cm.execRequiresInteractiveAcquire(exec)
	return !interactive, interactive
}

// NOTE: GetClientForContextNonInteractive (the lazy probe builder) was
// DELETED — runProbeAttempt now builds via GetExecRestConfig(ExecIntentProbe)
// (service/cluster.go). probeExecInteractive survives: the ExecIntentProbe arm in
// gateForIntent (exec_resolve.go) reuses it to force interactive=false for Silent
// classes.

// GetMetricsClient creates a metrics clientset for the given cluster.
//
// Used to access the metrics.k8s.io API (PodMetrics, NodeMetrics).
// It returns an error if the context is not found or the client cannot be created.
//
// release frees the client's transport on a remote cluster
// (BackgroundRestConfig); the caller calls it when the poll is done. Never nil
// on success.
func (cm *ClusterManager) GetMetricsClient(clusterName string) (metricsclient.Interface, func(), error) {
	// Get the rest.Config through the eager Background path: credentials are in native
	// fields plus a context-aware wrap; the fork round-tripper is no longer installed. Metrics are a
	// background poller with no per-RPC OIDC identity, hence context.Background().
	// The caller (poller.go) keeps its fresh client per poll; the refcount is untouched.
	restConfig, release, err := cm.BackgroundRestConfig(context.Background(), clusterName)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get rest config for cluster %q: %w", clusterName, err)
	}

	// Create the metrics clientset
	metricsClient, err := metricsclient.NewForConfig(restConfig)
	if err != nil {
		release()
		return nil, nil, fmt.Errorf("failed to create metrics client for cluster %q: %w", clusterName, err)
	}

	return metricsClient, release, nil
}

// transportProfile selects how rawRestConfigForContext shapes the TRANSPORT half
// of a *rest.Config. It is the ONE axis introduced here, and the axis is
// CONSUMER LIFETIME — not auth policy (that axis is ExecIntent, exec_resolve.go).
//
// The zero value is profileInspect on purpose: the cheapest, most side-effect-free
// shape. A future consumer that does not think about its profile LOSES KEEPALIVE
// (bounded, observable) instead of LEAKING transports and goroutines (unbounded,
// invisible) — the inverse of the earlier polarity, and the whole reason this is
// acceptable. Positive whitelist, never a negation (see exec_resolve.go).
//
// ONE SHAPE ESCAPES THAT POLARITY — read the paragraph above as "almost always",
// not "always": a cluster carrying proxy-url TOGETHER with a file-based client
// certificate. There tlsConfigKey answers canCache=false (client-go transport/cache.go)
// while the dynamicCertDialer spawn still fires, so a profile that skips the
// inlining leaks five goroutines PER BUILD on that shape.
// TestProxyURLFileCertTickBuild_LeaksNoGoroutines pins it. Consequence for a future
// consumer: a config REBUILT on a cadence must name profileTick explicitly and must
// not lean on the zero value, which is safe only for readers that never build a
// transport at all.
type transportProfile int

const (
	// profileInspect — metadata-only readers that never build a client and never
	// dial: the disarm-safe class readers in cluster_auth_detect.go (classSilent,
	// IsSilentClass, isStaticCredCluster). No Dial and NO cert-file I/O:
	// all three map ANY error to false, so a transient cert-file read failure on
	// their path would silently misclassify a cluster during exactly the credential
	// episodes they exist to handle.
	profileInspect transportProfile = iota
	// profileTick — short-lived configs rebuilt on a cadence: health validation,
	// discovery refresh, metrics polling, resource listing, topology crawl. No Dial,
	// so DialHolder stays nil and the config is eligible for client-go's
	// tlsTransportCache instead of minting a fresh *http.Transport per call. File-based
	// client certificates are inlined so ReloadTLSFiles stays false and the
	// per-build dynamicCertDialer goroutines are never spawned.
	profileTick
	// profileLongLived — informers and unbounded streams. Keeps the explicitly
	// configured OS keepalive AND keeps CertFile/KeyFile as PATHS so client-go's
	// cachingCertificateLoader picks up a rotated credential at handshake. Cost: such
	// a config is never tlsTransportCache-cacheable. Exactly TWO production consumers:
	// informer/pool_informer.go (buildSharedInformer, shared by create and revive) and
	// caller_credential.go (GetCallerClientNoTimeout).
	profileLongLived
)

// rawRestConfigForContext builds the PRE-bypass *rest.Config for a context: the
// kubeconfig-derived config (or the embedded cached config) with TCP keepalive +
// the NewContextualTransport WrapTransport applied, but WITHOUT the
// wrapExecAuthIfBypass exec-auth bake. It is the shared raw source for BOTH
// GetRestConfigForContext (which then applies the background-tagged bypass)
// and the eager resolver GetExecRestConfig (exec_resolve.go),
// which sources RAW so server-TLS survives and ExecProvider is still present for
// buildAuthCluster + the classifier short-circuit. The background tag is
// NOT applied here — the eager path threads intent at the session call sites,
// not via the background seam.
func (cm *ClusterManager) rawRestConfigForContext(contextName string, profile transportProfile) (*rest.Config, error) {
	if !cm.clusterExists(contextName) {
		return nil, fmt.Errorf("context %q not found: %w", contextName, ErrClusterContextNotFound)
	}

	// Embedded mode: return the cached buffconn-derived restConfig as-is.
	// Invariant: embeddedRestConfig never carries ExecProvider (buffconn does not
	// use exec-credential auth) — the eager resolver's M6 short-circuit treats it
	// as a non-exec no-op.
	//
	// 🔴 This early return hands back a SHARED pointer and it
	// fires BEFORE the profile switch below BY CONSTRUCTION. Never move profile
	// handling above this line — profileTick mutates restConfig IN PLACE, and
	// exec_resolve.go documents that handing this shared pointer to a
	// mutating caller already produced a -race failure under
	// processClusterChangesParallel.
	if cm.embeddedRestConfig != nil {
		return cm.embeddedRestConfig, nil
	}

	// The files are read anew for every build: one broken since the last
	// reload fails here, and this error becomes the cluster's message in the
	// UI. So the loader describes it instead of quoting the files
	// (KubeconfigLoadError), told in a fixed frame the UI recognises
	// ("kubeconfig does not load for context"); and a validation refusal,
	// which may quote a proxy-url, loses its user and password.
	configOverrides := &clientcmd.ConfigOverrides{
		CurrentContext: contextName,
	}
	clientConfig := newKubeconfigClientConfig(configOverrides)
	restConfig, err := clientConfig.ClientConfig()
	if err != nil {
		var unloadable *KubeconfigLoadError
		if errors.As(err, &unloadable) {
			return nil, fmt.Errorf("kubeconfig does not load for context %q: %w", contextName, err)
		}
		// The files loaded, so this is the merged config the refusal is about.
		raw, rawErr := clientConfig.RawConfig()
		var config *clientcmdapi.Config
		if rawErr == nil {
			config = &raw
		}
		return nil, fmt.Errorf("failed to create rest config for context %q: %w", contextName, redactCredentials(err, config))
	}

	// The ONE place that decides the transport shape, keyed on consumer
	// lifetime. Applied AFTER the clientcmd build above (see the embedded note).
	//
	// 🔴 INVARIANT — never call CloseIdleConnections() on a transport built from a
	// config produced here. client-go's tlsTransportCache shares ONE *http.Transport
	// across every byte-identical TLS config, so closing idle connections for one
	// cluster would close them for every other cluster whose TLS config hashes equal
	// (notably every insecure-skip-tls-verify cluster). Connection pools inside
	// http.Transport are keyed by (scheme, host, proxy), so there is no cross-cluster
	// CONNECTION leakage — only an explicit close is dangerous. There are ZERO
	// production call sites today; keep it that way.
	switch profile {
	case profileLongLived:
		// TCP keepalive for early detection of half-open connections (silent network
		// drops) on informers and unbounded streams. Setting Dial makes client-go
		// allocate a fresh DialHolder per call (client-go rest/transport.go), which is a
		// permanent tlsTransportCache miss — accepted HERE AND ONLY HERE, because these
		// consumers build once and hold the client for the whole session.
		if cm.managerConfig.TCPKeepAlive > 0 {
			keepAlive := cm.managerConfig.TCPKeepAlive
			restConfig.Dial = (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: keepAlive,
			}).DialContext
		}
	case profileTick:
		// No Dial: DialHolder stays nil, so tlsConfigKey is stable across calls and the
		// cache HITS instead of growing. Keepalive is not lost — client-go substitutes
		// its own dialer with KeepAlive 30s (client-go transport/cache.go) — and the real
		// half-open detector here is the HTTP/2 connection health check client-go
		// configures unconditionally (ReadIdleTimeout 30s + PingTimeout 15s ⇒ ~45s).
		if inlineErr := cm.inlineClientCertFiles(contextName, restConfig); inlineErr != nil {
			return nil, inlineErr
		}
	case profileInspect:
		// No Dial, no cert-file I/O. Deliberately empty — see the profileInspect doc.
	}

	// Wrap HTTP transport with cluster context for error logging.
	restConfig.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		return NewContextualTransport(rt, contextName, cm.logger)
	}

	return restConfig, nil
}

// inlineClientCertFiles moves a FILE-based client certificate into CertData/KeyData
// for the tick profile. This is what keeps client-go's loadTLSFiles
// predicate false: it sets ReloadTLSFiles only when CertFile and KeyFile are set AND
// both Data fields are empty (client-go transport/transport.go). With CertData populated
// the predicate never fires, so transport/cache.go never reaches
// `go dynamicCertDialer.run(DialerStopCh)` — five goroutines parked on a package-level
// stop channel with no termination mechanism at all.
//
// It is a strict no-op unless BOTH CertFile and KeyFile are set and NEITHER Data field
// is already populated. That guard is load-bearing: the eager exec cert-mode path
// writes CertData/KeyData itself (exec_resolve.go) and must never be
// overwritten with kubeconfig file bytes.
//
// CertFile/KeyFile are deliberately LEFT in place. CertData takes precedence over
// CertFile (rest.TLSClientConfig), and with ReloadTLSFiles false the cache key carries
// cert CONTENT rather than the paths (client-go transport/cache.go) — so a rotated
// credential yields a fresh transport with the fresh bytes instead of staling.
//
// A read failure is logged with the offending PATH — rawRestConfigForContext logs
// nothing otherwise, so the failure would be invisible at the point it happens — and
// then returned: the caller reds the cluster by connectivity through the existing
// "failed to create client: %w" path. No new
// ClusterStatusReason and no proto change.
func (cm *ClusterManager) inlineClientCertFiles(contextName string, restConfig *rest.Config) error {
	tlsCfg := &restConfig.TLSClientConfig
	if tlsCfg.CertFile == "" || tlsCfg.KeyFile == "" {
		return nil
	}
	if len(tlsCfg.CertData) > 0 || len(tlsCfg.KeyData) > 0 {
		return nil
	}

	certData, err := os.ReadFile(tlsCfg.CertFile)
	if err != nil {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": contextName,
			"cert_file":  tlsCfg.CertFile,
			"error":      err.Error(),
		}).Warn("Failed to read client certificate file")
		return fmt.Errorf("failed to read client certificate %q for context %q: %w", tlsCfg.CertFile, contextName, err)
	}

	keyData, err := os.ReadFile(tlsCfg.KeyFile)
	if err != nil {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": contextName,
			"key_file":   tlsCfg.KeyFile,
			"error":      err.Error(),
		}).Warn("Failed to read client key file")
		return fmt.Errorf("failed to read client key %q for context %q: %w", tlsCfg.KeyFile, contextName, err)
	}

	tlsCfg.CertData = certData
	tlsCfg.KeyData = keyData
	return nil
}

// reachabilityHostPort derives a dial target "host:port" from the cached
// cluster.Server URL. Pure function (no I/O, no locks): url.Parse,
// default to :443 when the URL carries no explicit port, and bracket IPv6 hosts
// via net.JoinHostPort. Returns ("", false) on an empty or unparseable server
// (an edge-skip signal — caller must NOT demote). Exported-shape for unit tests.
func reachabilityHostPort(server string) (string, bool) {
	if server == "" {
		return "", false
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return "", false
	}
	host := u.Hostname()
	if host == "" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(host, port), true // JoinHostPort brackets IPv6
}

// probeReachability performs an AUTH-FREE TCP reachability check against the
// cached cluster.Server for a NeedsAuth cluster.
//
// INVARIANT: this NEVER builds a clientset, NEVER calls
// ServerVersion, NEVER launches the exec plugin. It is a bare net.DialTimeout +
// immediate Close — a TCP handshake only — so it cannot re-introduce the browser-launch
// storm.
//
// Edge skips (skip=true → caller leaves the cluster as-is, stays NEEDS_AUTH):
//   - embedded mode (cm.embeddedRestConfig != nil) — a dial to cluster.Server is
//     meaningless for buffconn (no real host).
//   - hasProxy — a direct TCP dial bypassing the proxy is not a trustworthy
//     reachability signal.
//   - empty/unparseable cluster.Server host.
//
// Returns: reachable (dial succeeded), skip (edge-skip — do not demote/restore),
// dialErr (the underlying dial error when unreachable — the caller stamps it via
// processValidationResult, where a non-auth error reds the cluster by
// connectivity: UNHEALTHY, reason UNSPECIFIED).
func (cm *ClusterManager) probeReachability(clusterID string) (reachable bool, skip bool, dialErr error) {
	// Embedded short-circuit FIRST — buffconn has no real host.
	if cm.embeddedRestConfig != nil {
		return false, true, nil
	}

	// Locked snapshot of just the two cached fields we need. NOT GetCluster()
	// (its Clone path historically dropped hasProxy; we read the live fields here
	// to be explicit and avoid an allocation per probe).
	cm.clustersMutex.RLock()
	cluster, exists := cm.clusters[clusterID]
	if !exists {
		cm.clustersMutex.RUnlock()
		return false, true, nil // unknown cluster → skip (no demote)
	}
	server := cluster.Server
	hasProxy := cluster.hasProxy
	cm.clustersMutex.RUnlock()

	if hasProxy {
		return false, true, nil // proxy → untrustworthy direct dial
	}

	addr, ok := reachabilityHostPort(server)
	if !ok {
		return false, true, nil // empty/unparseable host
	}

	dial := cm.reachabilityDialFn
	if dial == nil {
		dial = net.DialTimeout
	}
	conn, err := dial("tcp", addr, cm.managerConfig.ReachabilityProbeTimeout)
	if err != nil {
		return false, false, err // unreachable → caller reds by connectivity
	}
	_ = conn.Close() // close immediately — handshake only, never a GET
	return true, false, nil
}

// GetRestConfigForContext creates a rest.Config for the given context.
//
// The lazy fork-RT bake (wrapExecAuthIfBypass) was REMOVED from this
// builder — every production consumer migrated to the eager GetExecRestConfig path.
// This thin builder survives only to satisfy the DiscoveryCacheProvider interface
// contract (testability seam); it returns the RAW *rest.Config (kubeconfig/embedded
// + keepalive + contextual log wrap, via rawRestConfigForContext) with NO exec-auth
// bake. An exec-plugin cluster reached through THIS path would carry an unkillable
// built-in authenticator, so production code MUST use GetExecRestConfig instead;
// there are no production callers of this method.
func (cm *ClusterManager) GetRestConfigForContext(contextName string) (*rest.Config, error) {
	return cm.rawRestConfigForContext(contextName, profileTick)
}

// GetClientForContextBackground builds a typed clientset over the BACKGROUND
// data-path rest config (GetRestConfigForContext: interactive=false + the behavioral
// backgroundAcquireAllowed) with the given request timeout. Used by the
// on-demand Discovery (Tier 3) path so a cache-plugin cluster's custom-CRD lookup
// shares the informer's Never-keyed Authenticator and silently re-mints while the
// session is alive — instead of the interactive=true GetClientForContextWithTimeout,
// which gates non-Silent plugins (acquireAllowed=false) and would risk a 300s
// browser. GetRestConfigForContext returns a FRESH *rest.Config per call, so setting
// Timeout here does not affect the informer.
func (cm *ClusterManager) GetClientForContextBackground(contextName string, timeout time.Duration) (*kubernetes.Clientset, error) {
	// Eager Background build: off the lazy GetRestConfigForContext fork-RT.
	// ctx-less builder → context.Background() (Tier-3 discovery is detached; no per-RPC
	// OIDC identity to thread, consistent with the prior background-seam build).
	restConfig, err := cm.GetExecRestConfig(context.Background(), contextName, ExecIntentBackground)
	if err != nil {
		return nil, err
	}
	if timeout > 0 {
		restConfig.Timeout = timeout
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create background clientset for context %q: %w", contextName, err)
	}
	return clientset, nil
}

// ValidateClusterHealth checks the reachability of a cluster.
//
// IMPORTANT: this function only checks and returns an error.
// The status update happens in processValidationResult under the mutex!
//
// Known limitations: see cluster.go header comment for false positive scenarios.
func (cm *ClusterManager) ValidateClusterHealth(ctx context.Context, clusterID string) error {
	return cm.validateClusterHealthWithIntent(ctx, clusterID, ExecIntentBackground)
}

// validateClusterHealthForcedPass is ValidateClusterHealth for the forced
// route: an explicit ForceRevalidate (all-clusters or single-cluster) and the INITIAL
// pass. It resolves with ExecIntentForcedPass, which is class-aware but NOT
// cooldown-gated, so a Silent cluster whose gate is still shut can actually re-acquire
// instead of returning a red verdict from the dead token it already has.
//
// Signature-compatible with ValidateClusterHealth on purpose: the dispatch worker in
// validateAllClusters swaps one for the other by pass kind, and TriggerSingleValidation
// calls it directly.
func (cm *ClusterManager) validateClusterHealthForcedPass(ctx context.Context, clusterID string) error {
	return cm.validateClusterHealthWithIntent(ctx, clusterID, ExecIntentForcedPass)
}

// validateClusterHealthWithIntent is ValidateClusterHealth parameterized by the
// eager-resolve intent. The default health/discovery validators pass
// ExecIntentBackground (browserless, cooldown-gated). The silent revalidation
// passes ExecIntentSilentReval (Probe cache-key to hit the click's cached token,
// acquireAllowed=false so a miss never launches a browser, no cooldown gate).
func (cm *ClusterManager) validateClusterHealthWithIntent(ctx context.Context, clusterID string, intent ExecIntent) error {
	// Background health validation must NOT pop a browser (same hinge
	// as updateDiscoveryCache). Build eager — NOT the interactive=true
	// GetClientForContextWithTimeout. ValidationTimeout bounds the eager getCreds + GET.
	restConfig, err := cm.GetExecRestConfig(ctx, clusterID, intent)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}
	if cm.managerConfig.ValidationTimeout > 0 {
		restConfig.Timeout = cm.managerConfig.ValidationTimeout
	}
	// What the server says about a refusal (server_warnings.go): client-go
	// keeps only a generic text of it.
	warnings := &serverWarnings{}
	restConfig.WarningHandler = warnings
	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}

	// TODO: add a /readyz check once OIDC auth is sorted out (401 on OIDC clusters)

	// /version — reachability check + metadata
	serverVersion, err := client.Discovery().ServerVersion()
	if err != nil {
		failure := cm.ClassifyAuthFailure(err, clusterID, AuthRequestInfoFromConfig(restConfig))
		switch failure.Kind {
		case AuthFailureSignInExpired, AuthFailureBaseCredentials:
			return warnings.annotate(failure.Err)
		case AuthFailureRequestForbidden:
			return markRequestForbiddenForValidation(warnings.annotate(failure.Err))
		}
		return warnings.annotate(fmt.Errorf("cluster %q is unavailable: %w", clusterID, err))
	}

	// Update the version if needed (cached for 1 hour)
	cm.updateClusterVersionIfNeeded(clusterID, serverVersion.GitVersion)

	return nil
}

// updateClusterVersionIfNeeded updates the cluster version if:
// - There is no version yet (empty string)
// - An hour has passed since the last update
//
// Parameters:
//   - clusterID: cluster ID
//   - version: the new version (for example "v1.28.3")
func (cm *ClusterManager) updateClusterVersionIfNeeded(clusterID, version string) {
	cm.clustersMutex.Lock()
	defer cm.clustersMutex.Unlock()

	cluster, exists := cm.clusters[clusterID]
	if !exists {
		return
	}

	// Check whether an update is needed
	now := time.Now()
	versionCacheDuration := 1 * time.Hour

	shouldUpdate := cluster.Version == "" || // no version yet
		now.Sub(cluster.VersionLastUpdate) > versionCacheDuration // cache expired

	if shouldUpdate && version != "" {
		cluster.Version = version
		cluster.VersionLastUpdate = now

		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"version":    version,
		}).Debug("Updated cluster Kubernetes version")
	}
}

// GetOrCreateDiscoveryCache returns the direct/kubeconfig discovery cache.
// Remote snapshots are installed by an extension in a separate map and never
// share this cache, even if a remote key is also a kubeconfig context.
func (cm *ClusterManager) GetOrCreateDiscoveryCache(clusterID string) *DiscoveryCache {
	return cm.getOrCreateDiscoveryCache(clusterID, false)
}

func (cm *ClusterManager) getOrCreateDiscoveryCache(clusterID string, remote bool) *DiscoveryCache {
	// Fast path: read lock
	cm.discoveryCacheMutex.RLock()
	caches := cm.discoveryCache
	if remote {
		caches = cm.remoteDiscoveryCache
	}
	cache, exists := caches[clusterID]
	cm.discoveryCacheMutex.RUnlock()

	if exists {
		return cache
	}

	// Slow path: write lock (create cache)
	cm.discoveryCacheMutex.Lock()
	defer cm.discoveryCacheMutex.Unlock()
	caches = cm.discoveryCache
	if remote {
		caches = cm.remoteDiscoveryCache
	}

	// Double-check (another goroutine may have created it)
	cache, exists = caches[clusterID]
	if exists {
		return cache
	}

	// Create new cache
	cache = NewDiscoveryCache(clusterID, cm.logger)
	if caches == nil {
		caches = make(map[string]*DiscoveryCache)
		if remote {
			cm.remoteDiscoveryCache = caches
		} else {
			cm.discoveryCache = caches
		}
	}
	caches[clusterID] = cache

	// Lazy notifier creation
	// Create the notifier for WatchApiDiscovery subscriptions
	notifier := NewDiscoveryNotifier(
		clusterID,
		cm.managerConfig.DiscoveryDebounceInterval,
		cm.logger,
	)
	cache.SetNotifier(notifier)

	cm.logger.TypedDebugf(logpkg.LogTypeKubernetes,
		"Created Discovery cache with notifier for cluster: %s", clusterID)

	return cache
}

// LookupDiscoveryCache reads only direct discovery without creating a cache.
func (cm *ClusterManager) LookupDiscoveryCache(clusterID string) (*DiscoveryCache, bool) {
	return cm.lookupDiscoveryCache(clusterID, false)
}

// LookupRemoteDiscoveryCache reads the installed remote discovery cache (the
// extension's populator fills it) without creating one: a stream late to a
// revocation must not resurrect the cache the populator removed.
func (cm *ClusterManager) LookupRemoteDiscoveryCache(clusterID string) (*DiscoveryCache, bool) {
	return cm.lookupDiscoveryCache(clusterID, true)
}

func (cm *ClusterManager) lookupDiscoveryCache(clusterID string, remote bool) (*DiscoveryCache, bool) {
	cm.discoveryCacheMutex.RLock()
	defer cm.discoveryCacheMutex.RUnlock()
	caches := cm.discoveryCache
	if remote {
		caches = cm.remoteDiscoveryCache
	}
	cache, exists := caches[clusterID]
	return cache, exists
}

// RemoveDiscoveryCache removes only direct discovery (kubeconfig lifecycle).
func (cm *ClusterManager) RemoveDiscoveryCache(clusterID string) {
	cm.removeDiscoveryCache(clusterID, false)
}

// RemoveRemoteDiscoveryCache removes only the INSTALLED remote discovery cache
// (the extension ends its fill); this replica's resolver snapshot goes with
// InvalidateRemoteDiscovery.
func (cm *ClusterManager) RemoveRemoteDiscoveryCache(clusterID string) {
	cm.removeDiscoveryCache(clusterID, true)
}

// removeDiscoveryCache stops the notifier before removing its owner-scoped
// cache. The other owner's notifier and any attached streams are untouched.
func (cm *ClusterManager) removeDiscoveryCache(clusterID string, remote bool) {
	cm.discoveryCacheMutex.Lock()
	defer cm.discoveryCacheMutex.Unlock()
	caches := cm.discoveryCache
	if remote {
		caches = cm.remoteDiscoveryCache
	}

	if cache, exists := caches[clusterID]; exists {
		if notifier := cache.GetNotifier(); notifier != nil {
			notifier.Stop()
		}
	}

	delete(caches, clusterID)

	cm.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Removed Discovery cache for cluster: %s", clusterID)
}

// ParseGVR / IsNamespaced and their tiers live in gvr_resolve.go.
