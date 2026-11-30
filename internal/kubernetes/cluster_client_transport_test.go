// cluster_client_transport_test.go — regression guard for the transportProfile
// split in rawRestConfigForContext (cluster_client.go). Proves the three properties the
// fix rests on: a TICK build sets no Dial and reuses ONE cached *http.Transport across
// rebuilds; a tick build inlines file-based client certificates so client-go never sets
// ReloadTLSFiles and never spawns the unstoppable dynamicCertDialer goroutines; and a
// LONG-LIVED build keeps both the explicit TCP keepalive and the cert PATHS so rotation
// survives at handshake.
//
// This file lives in internal/kubernetes on purpose. The package goleak gate
// (main_test.go) does NOT ignore the transport.(*dynamicClientCert) family, so a
// leaking build fails here today — whereas an integration suite that ignores
// exactly those five stacks is blind to this leak by construction.
//
// No build tag and no OIDC import. Cases that drive a real exec plugin are POSIX-only and skip on
// Windows, matching exec_resolve_test.go.
package kubernetes

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"k8s.io/client-go/rest"
	clientcmd "k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/transport"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// fileCertFixture is what writeFileCertKubeconfig hands back: the on-disk cert/key
// paths and their bytes, so a test can rotate the credential or compare inlined
// CertData against what is actually on disk. The kubeconfig path itself is NOT a
// field — the helper points $KUBECONFIG at it, which is the only way every case in
// this file reaches it.
type fileCertFixture struct {
	certPath string
	keyPath  string
	certPEM  []byte
	keyPEM   []byte
}

// fileCertOpts shapes the kubeconfig writeFileCertKubeconfig produces.
type fileCertOpts struct {
	// proxyURL, when non-empty, sets cluster.proxy-url. clientcmd turns it into
	// rest.Config.Proxy (client-go tools/clientcmd/client_config.go), which makes
	// tlsConfigKey return canCache=false (client-go transport/cache.go) — the proxy shape where
	// removing Dial buys nothing and only the cert inlining stops the leak.
	proxyURL string
	// certIsDir points client-certificate at a DIRECTORY instead of a file. os.Open
	// succeeds on a directory, so clientcmd's own validateAuthInfo readability check
	// (client-go tools/clientcmd/validation.go) passes — but os.ReadFile fails with
	// EISDIR. That is the only deterministic way to reach inlineClientCertFiles' read
	// failure, because a merely absent file is rejected earlier by clientcmd.
	certIsDir bool
	// exec, when non-nil, additionally attaches an exec block to the same user.
	// clientcmd permits exec together with a client certificate (validation.go
	// counts only token and basicAuth as competing methods).
	exec *clientcmdapi.ExecConfig
}

// writeFileCertKubeconfig writes a kubeconfig whose user carries a FILE-BASED client
// certificate (paths, not inline data), points $KUBECONFIG at it, and returns the paths.
// The keypair is a real self-signed ECDSA cert from genSelfSignedClientCert
// (exec_resolve_test.go) — placeholder PEM is not enough here, because these tests reach
// transport.TLSConfigFor, which calls tls.X509KeyPair on the bytes.
func writeFileCertKubeconfig(t *testing.T, contextName, server string, opts fileCertOpts) fileCertFixture {
	t.Helper()

	dir := t.TempDir()
	certPEM, keyPEM := genSelfSignedClientCert(t)

	certPath := filepath.Join(dir, "client.crt")
	if opts.certIsDir {
		certPath = filepath.Join(dir, "client-cert-dir")
		require.NoError(t, os.MkdirAll(certPath, 0o700))
	} else {
		require.NoError(t, os.WriteFile(certPath, certPEM, 0o600))
	}
	keyPath := filepath.Join(dir, "client.key")
	require.NoError(t, os.WriteFile(keyPath, keyPEM, 0o600))

	cfg := clientcmdapi.NewConfig()
	cluster := &clientcmdapi.Cluster{
		Server:                forceHTTPS(server),
		InsecureSkipTLSVerify: true,
	}
	if opts.proxyURL != "" {
		cluster.ProxyURL = opts.proxyURL
	}
	cfg.Clusters[contextName] = cluster
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{
		ClientCertificate: certPath,
		ClientKey:         keyPath,
		Exec:              opts.exec,
	}
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName

	path := filepath.Join(dir, "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	t.Setenv("KUBECONFIG", path)

	return fileCertFixture{
		certPath: certPath,
		keyPath:  keyPath,
		certPEM:  certPEM,
		keyPEM:   keyPEM,
	}
}

// newProfileTestCM seeds a ClusterManager with one cluster and a NON-ZERO TCPKeepAlive.
// The non-zero value is load-bearing: createTestClusterManager leaves it at zero, which
// would make the profileLongLived arm a silent no-op and every long-lived assertion in
// this file vacuously true.
func newProfileTestCM(t *testing.T, clusterID string) *ClusterManager {
	t.Helper()
	cm := createTestClusterManager(t, map[string]*Cluster{
		clusterID: mockCluster(clusterID, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	})
	cm.managerConfig.TCPKeepAlive = 3 * time.Second
	return cm
}

// baseTransport returns the CACHED base *http.Transport client-go would use for rc,
// unwrapped. rest.TransportFor → transport.New → tlsCache.get, then
// HTTPWrappersForConfig (transport/round_trippers.go:41-71). It works by neutering
// every layer that function would add: with WrapTransport nil, UserAgent empty, no
// bearer/basic auth and no impersonation, it returns the cached transport unchanged,
// so pointer identity across two builds is a direct read of whether tlsTransportCache
// hit. rc itself is not mutated — the probe is a shallow copy.
//
// One layer is NOT neuterable from here: DebugWrappers (round_trippers.go:46) wraps rt
// in a DebuggingRoundTripper when klog verbosity is >= 6 (round_trippers.go:80). At the
// default verbosity it is an identity function, which is why the identity assertions
// hold. If these tests are ever run with klog -v=6, require.Same/NotSame on
// baseTransport will compare debug wrappers rather than cached transports and the
// results become meaningless — unset the flag rather than weakening the assertion.
func baseTransport(t *testing.T, rc *rest.Config) http.RoundTripper {
	t.Helper()
	probe := *rc
	probe.WrapTransport = nil
	probe.UserAgent = ""
	rt, err := rest.TransportFor(&probe)
	require.NoError(t, err)
	return rt
}

// reloadTLSFiles reports client-go's ReloadTLSFiles verdict for rc. The flag is set by
// loadTLSFiles (transport/transport.go:213-232) only when CertFile and KeyFile are set
// AND both Data fields are empty, and it is what decides whether transport/cache.go
// reaches `go dynamicCertDialer.run(DialerStopCh)`. TLSConfigFor is what populates it.
func reloadTLSFiles(t *testing.T, rc *rest.Config) bool {
	t.Helper()
	tc, err := rc.TransportConfig()
	require.NoError(t, err)
	_, err = transport.TLSConfigFor(tc)
	require.NoError(t, err)
	return tc.TLS.ReloadTLSFiles
}

// TestTickProfile_NoDialAndTransportIsReused is the core fix: two consecutive tick
// builds for one context must produce ONE cached *http.Transport. Pre-#488 the
// unconditional restConfig.Dial made client-go allocate a fresh DialHolder per call
// (rest/transport.go:114-116), which enters tlsCacheKey by POINTER
// (transport/cache.go:163-171) — a permanent miss, i.e. a new transport per tick.
func TestTickProfile_NoDialAndTransportIsReused(t *testing.T) {
	const id = "tick-reuse"
	cm := newProfileTestCM(t, id)
	writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})

	rc1, err := cm.rawRestConfigForContext(id, profileTick)
	require.NoError(t, err)
	require.Nil(t, rc1.Dial, "profileTick must NOT set Dial")

	rc2, err := cm.rawRestConfigForContext(id, profileTick)
	require.NoError(t, err)
	require.Nil(t, rc2.Dial)

	require.Same(t, baseTransport(t, rc1), baseTransport(t, rc2),
		"two tick builds for one context must share ONE cached transport")
}

// TestTickProfile_InlinesCertSoReloadTLSFilesIsFalse locks the mechanism behind the
// goroutine half of the fix: with CertData populated, loadTLSFiles never sets
// ReloadTLSFiles (transport/transport.go:221-222), so the gate at transport/cache.go:119
// never opens and transport/cache.go:126 (`go dynamicCertDialer.run(DialerStopCh)`) is
// unreachable.
func TestTickProfile_InlinesCertSoReloadTLSFilesIsFalse(t *testing.T) {
	const id = "tick-inline"
	cm := newProfileTestCM(t, id)
	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})

	rc, err := cm.rawRestConfigForContext(id, profileTick)
	require.NoError(t, err)
	require.Equal(t, fx.certPEM, rc.TLSClientConfig.CertData, "cert bytes must come from the file on disk")
	require.Equal(t, fx.keyPEM, rc.TLSClientConfig.KeyData)
	require.Equal(t, fx.certPath, rc.TLSClientConfig.CertFile, "the PATH is deliberately left in place; CertData takes precedence")
	require.False(t, reloadTLSFiles(t, rc), "ReloadTLSFiles must stay false on the tick profile")
}

// TestTickProfile_FileCertBuildLeaksNoGoroutines is the guard proper:
// five tick builds against a file-cert kubeconfig, each taken all the way to a real
// transport, must leave zero goroutines behind. This is what fails before the fix and
// passes after it, and it bites here because the package goleak gate does not ignore
// the dynamicClientCert family.
func TestTickProfile_FileCertBuildLeaksNoGoroutines(t *testing.T) {
	const id = "tick-goleak"
	cm := newProfileTestCM(t, id)
	writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})

	baseline := goleak.IgnoreCurrent()

	for i := 0; i < 5; i++ {
		rc, err := cm.rawRestConfigForContext(id, profileTick)
		require.NoError(t, err)
		require.NotNil(t, baseTransport(t, rc))
	}

	goleak.VerifyNone(t, baseline,
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*loggingT).flushDaemon"),
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*flushDaemon).run"),
	)
}

// TestTickProfile_RotatedCertYieldsDifferentTransport proves rotation is not lost by
// the inlining: with ReloadTLSFiles false the cache key carries cert CONTENT
// (transport/cache.go:173-179), so replacing the file on disk produces a DIFFERENT
// key and a fresh transport carrying the fresh credential — rather than staling on
// the old one.
func TestTickProfile_RotatedCertYieldsDifferentTransport(t *testing.T) {
	const id = "tick-rotate"
	cm := newProfileTestCM(t, id)
	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})

	rc1, err := cm.rawRestConfigForContext(id, profileTick)
	require.NoError(t, err)
	rt1 := baseTransport(t, rc1)

	rotatedCert, rotatedKey := genSelfSignedClientCert(t)
	require.NoError(t, os.WriteFile(fx.certPath, rotatedCert, 0o600))
	require.NoError(t, os.WriteFile(fx.keyPath, rotatedKey, 0o600))

	rc2, err := cm.rawRestConfigForContext(id, profileTick)
	require.NoError(t, err)
	require.Equal(t, rotatedCert, rc2.TLSClientConfig.CertData, "the rebuild must pick up the rotated bytes")
	require.NotSame(t, rt1, baseTransport(t, rc2), "a rotated credential must yield a fresh transport, not a stale cached one")
}

// TestTickProfile_UnreadableCertWarnsWithPathAndFailsBuild covers the unreadable-cert case.
// client-certificate points at a DIRECTORY: clientcmd's own readability check does an
// os.Open (validation.go:289-296), which SUCCEEDS on a directory, so the config build
// gets as far as inlineClientCertFiles — where os.ReadFile fails with EISDIR. That is
// the TOCTOU window the path-naming rule exists for. The build must fail with the path in the error,
// and the WARN record must name the path too, because rawRestConfigForContext logs
// nothing otherwise.
func TestTickProfile_UnreadableCertWarnsWithPathAndFailsBuild(t *testing.T) {
	const id = "tick-unreadable"
	cm := newProfileTestCM(t, id)
	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{certIsDir: true})

	logPath := filepath.Join(t.TempDir(), "warn.log")
	logCfg := logpkg.DefaultConfig()
	logCfg.Output = logPath
	logCfg.Level = logpkg.LevelWarn
	lg, err := logpkg.New(logCfg)
	require.NoError(t, err)
	cm.logger = lg

	rc, err := cm.rawRestConfigForContext(id, profileTick)
	require.Error(t, err, "an unreadable client certificate must fail the build")
	require.Nil(t, rc)
	require.Contains(t, err.Error(), fx.certPath, "the build error must name the offending path")

	logged, readErr := os.ReadFile(logPath)
	require.NoError(t, readErr)
	require.Contains(t, string(logged), fx.certPath, "the WARN record must name the offending path")
	require.Contains(t, string(logged), "K8S", "the record must carry LogTypeKubernetes")
}

// TestLongLivedProfile_KeepsDialAndCertPaths is the other half of the split: informers
// and unbounded streams keep the explicitly configured OS keepalive AND keep
// CertFile/KeyFile as paths, so client-go's cachingCertificateLoader picks up a rotated
// credential at handshake (transport/transport.go:145-146, :186-188).
func TestLongLivedProfile_KeepsDialAndCertPaths(t *testing.T) {
	const id = "longlived-shape"
	cm := newProfileTestCM(t, id)
	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})

	rc, err := cm.rawRestConfigForContext(id, profileLongLived)
	require.NoError(t, err)
	require.NotNil(t, rc.Dial, "the long-lived profile must keep the explicit TCP keepalive")
	require.Equal(t, fx.certPath, rc.TLSClientConfig.CertFile)
	require.Empty(t, rc.TLSClientConfig.CertData, "the long-lived profile must NOT inline the certificate")
	require.True(t, reloadTLSFiles(t, rc), "file certs on the long-lived profile keep ReloadTLSFiles, which is what makes rotation survive")
}

// TestInspectProfile_PerformsNoCertFileReads is the regression guard for the cert-read hazard
// that ruled out an earlier design. The cert path is a DIRECTORY: readable via os.Open (so
// clientcmd is happy) but not via os.ReadFile. Any cert I/O sneaking onto this path
// would surface as an error, and both class readers — which map ANY error to false —
// would silently answer wrong.
func TestInspectProfile_PerformsNoCertFileReads(t *testing.T) {
	const id = "inspect-no-io"
	cm := newProfileTestCM(t, id)
	writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{certIsDir: true})

	rc, err := cm.rawRestConfigForContext(id, profileInspect)
	require.NoError(t, err, "profileInspect must not read the cert file at all")
	require.Nil(t, rc.Dial)
	require.Empty(t, rc.TLSClientConfig.CertData)

	require.False(t, cm.IsSilentClass(id), "a static-cred cluster is not Silent")
	require.True(t, cm.isStaticCredCluster(id),
		"a client-certificate cluster with no exec and no auth-provider IS static-cred; an unreadable cert file must not flip this to false")
}

// TestEmbeddedContext_ConcurrentTickBuildsDoNotMutateSharedConfig covers the shared embedded config.
// The embedded early-return hands back the SHARED cm.embeddedRestConfig pointer, and
// exec_resolve.go:265-274 documents that mutating it already raced under
// processClusterChangesParallel. profileTick mutates in place, so the placement of the
// profile switch AFTER that early return is what keeps this safe. Run under -race.
func TestEmbeddedContext_ConcurrentTickBuildsDoNotMutateSharedConfig(t *testing.T) {
	shared := &rest.Config{Host: "https://embedded", Timeout: 7 * time.Second}
	shared.TLSClientConfig.CertFile = filepath.Join(t.TempDir(), "never-read.crt")
	shared.TLSClientConfig.KeyFile = filepath.Join(t.TempDir(), "never-read.key")

	manager, err := NewClusterManagerWithConfig(shared, "embedded-ctx")
	require.NoError(t, err)
	defer manager.Stop()

	manager.clustersMutex.Lock()
	manager.clusters["embedded-ctx"] = &Cluster{ID: "embedded-ctx", Name: "embedded-ctx", Server: "https://embedded"}
	manager.clustersMutex.Unlock()

	before := manager.embeddedRestConfig.TLSClientConfig

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			if _, buildErr := manager.rawRestConfigForContext("embedded-ctx", profileTick); buildErr != nil {
				t.Errorf("embedded tick build failed: %v", buildErr)
			}
		}()
	}
	wg.Wait()

	require.Equal(t, before, manager.embeddedRestConfig.TLSClientConfig,
		"the embedded early-return must hand the shared config back UNMUTATED — the tick inlining must never reach it")
	require.Nil(t, manager.embeddedRestConfig.Dial, "embedded builds never carried Dial and must not start now")
}

// TestExecCertMode_EagerCertDataSurvivesTickInlining is the ordering guard. The eager
// exec cert-mode path writes CertData/KeyData at exec_resolve.go:357-358, DOWNSTREAM of
// the raw builder. The kubeconfig here carries BOTH an exec block and a file-based
// client certificate, so if the inlining were ever moved below the eager write it would
// clobber the plugin credential with kubeconfig bytes. POSIX-only (sh-based fake plugin).
func TestExecCertMode_EagerCertDataSurvivesTickInlining(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based fake exec plugin is POSIX-only")
	}
	const id = "exec-cert-order"
	cm := newProfileTestCM(t, id)
	// newProfileTestCM builds on createTestClusterManager, which leaves execAuthEngine
	// nil — fine for every other case in this file, none of which runs a plugin. This is
	// the only case that drives the EAGER exec path, so it needs an engine; without one
	// GetCredsEager is invoked on a nil receiver. The four constructor arguments below
	// are the same ones writeExecKubeconfig passes (exec_resolve_test.go), but NOT
	// its fifth: execauth.WithRemintInterval(time.Hour) is deliberately omitted, because
	// the remint apparatus is inert at a zero interval and this case asserts only
	// the cert-mode WRITE ORDER — turning remint on here would add a moving part the
	// assertion does not want.
	cm.execAuthEngine = execauth.NewEngine(
		context.Background(),
		execauth.InteractiveTimeout(),
		execauth.NonInteractiveTimeout(),
		execauth.KillGrace(),
		cm.logger,
	)
	t.Cleanup(cm.execAuthEngine.Shutdown)

	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{
		exec: &clientcmdapi.ExecConfig{
			APIVersion:      eagerExecAPIV1,
			Command:         "sh",
			Args:            []string{"-c", certPluginScript(t)},
			InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
		},
	})

	rc, err := cm.GetExecRestConfig(context.Background(), id, ExecIntentBackground)
	require.NoError(t, err)
	require.NotEmpty(t, rc.TLSClientConfig.CertData)
	require.NotEqual(t, fx.certPEM, rc.TLSClientConfig.CertData,
		"the eager plugin credential must win over the kubeconfig file bytes, not the other way round")
}

// TestProxyURLFileCertTickBuild_LeaksNoGoroutines is the fact that justifies
// the cert inlining existing SEPARATELY from the Dial removal, and therefore the one case whose absence
// would let a future refactor drop the inlining while every other test stays green.
//
// With proxy-url set, clientcmd populates rest.Config.Proxy
// (client-go tools/clientcmd/client_config.go) and tlsConfigKey returns canCache=false
// (client-go transport/cache.go). Removing Dial buys NOTHING here — the config never reuses and
// never inserts — yet it still reaches the ReloadTLSFiles branch and leaks. Only the
// inlining stops it. Measured in an isolated module: proxy + file-cert
// WITHOUT Dial = +25 goroutines over 5 builds; proxy + inline-cert WITHOUT Dial = +0.
//
// Assert goroutines ONLY, deliberately NOT transport identity: an uncacheable config
// legitimately yields a fresh transport on every build.
func TestProxyURLFileCertTickBuild_LeaksNoGoroutines(t *testing.T) {
	const id = "proxy-tick-goleak"
	cm := newProfileTestCM(t, id)
	writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{proxyURL: "http://127.0.0.1:1"})

	rc, err := cm.rawRestConfigForContext(id, profileTick)
	require.NoError(t, err)
	require.NotNil(t, rc.Proxy, "the fixture must actually reach the uncacheable branch")
	require.False(t, reloadTLSFiles(t, rc), "the inlining is the ONLY thing preventing the leak on a proxy cluster")

	baseline := goleak.IgnoreCurrent()

	for i := 0; i < 5; i++ {
		build, buildErr := cm.rawRestConfigForContext(id, profileTick)
		require.NoError(t, buildErr)
		require.NotNil(t, baseTransport(t, build))
	}

	goleak.VerifyNone(t, baseline,
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*loggingT).flushDaemon"),
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*flushDaemon).run"),
	)
}

// TestTransportProfileInventory_EnumeratedSitesKeepTheirProfile is the mitigation for a missed opt-in,
// table-shaped and behaviour-driven — explicitly NOT an AST inventory test (no precedent
// in this repo).
//
// SCOPE OF THE CLAIM, stated so the name cannot be read as more than it asserts. This
// test pins that the ENUMERATED entry points keep their profile: the two long-lived ones
// keep Dial and cert paths, the tick-class funnels do not. It does NOT and cannot assert
// EXHAUSTIVENESS — a THIRD long-lived site appearing tomorrow would not turn this test
// red. That is the accepted shape: the failure direction of a missed opt-in is
// benign (lose keepalive, bounded and observable) rather than leaky, and an exhaustive
// check would need an AST inventory test, which is out of scope.
//
// The table rows name ENTRY POINTS, not call sites, because a test in package kubernetes
// cannot reach package internal/kubernetes/informer. The site→entry-point binding is
// carried by review, not by this test:
//   - informer/pool_informer.go
//   - caller_credential.go GetCallerClientNoTimeout
func TestTransportProfileInventory_EnumeratedSitesKeepTheirProfile(t *testing.T) {
	const id = "inventory"
	cm := newProfileTestCM(t, id)
	writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})
	ctx := context.Background()

	longLived := []struct {
		site  string
		build func() (*rest.Config, error)
	}{
		{"entry point GetExecRestConfigLongLived (site pinned by grep: informer/pool_informer.go)", func() (*rest.Config, error) {
			return cm.GetExecRestConfigLongLived(ctx, id, ExecIntentBackground)
		}},
		{"entry point callerRestConfigLongLived (site pinned by grep: caller_credential.go GetCallerClientNoTimeout)", func() (*rest.Config, error) {
			return cm.callerRestConfigLongLived(ctx, id)
		}},
	}
	for _, tc := range longLived {
		t.Run("longlived/"+tc.site, func(t *testing.T) {
			rc, err := tc.build()
			require.NoError(t, err)
			require.NotNil(t, rc.Dial, "a long-lived site must keep the explicit keepalive")
			require.NotEmpty(t, rc.TLSClientConfig.CertFile, "a long-lived site must keep cert PATHS so rotation survives")
			require.Empty(t, rc.TLSClientConfig.CertData)
		})
	}

	tickClass := []struct {
		site  string
		build func() (*rest.Config, error)
	}{
		{"entry point GetExecRestConfig — the funnel every tick-class consumer reaches (health, discovery, metrics, crawler, api, watch, sessions, operations)", func() (*rest.Config, error) {
			return cm.GetExecRestConfig(ctx, id, ExecIntentBackground)
		}},
		{"entry point GetRestConfigForContext — the DiscoveryCacheProvider seam", func() (*rest.Config, error) {
			return cm.GetRestConfigForContext(id)
		}},
		{"entry point GetCallerRestConfig — the bounded impersonated consumers", func() (*rest.Config, error) {
			return cm.GetCallerRestConfig(ctx, id)
		}},
	}
	for _, tc := range tickClass {
		t.Run("tick/"+tc.site, func(t *testing.T) {
			rc, err := tc.build()
			require.NoError(t, err)
			require.Nil(t, rc.Dial, "a tick-class site must NOT set Dial — that is the cache miss the issue is about")
			require.NotEmpty(t, rc.TLSClientConfig.CertData, "a tick-class site must inline the certificate")
		})
	}

	inspect, err := cm.rawRestConfigForContext(id, profileInspect)
	require.NoError(t, err)
	require.Nil(t, inspect.Dial)
	require.Empty(t, inspect.TLSClientConfig.CertData, "the class readers must stay free of both Dial and cert I/O")
}
