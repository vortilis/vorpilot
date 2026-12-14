// client_cert_refresh_test.go — ClientCertificateRefresher (client_cert_refresh.go):
// which clusters get a resolver, that a held config follows a renewal of the files
// on disk without losing anything else it carries, that a pair which does not load
// is never taken, and that the configs it returns build transports without
// client-go's cert-rotation goroutines.
package kubernetes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"k8s.io/client-go/rest"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// heldTickConfig is what a port-forward session holds for a direct cluster: the
// config GetExecRestConfig resolved when it was opened.
func heldTickConfig(t *testing.T, cm *ClusterManager, id string) *rest.Config {
	t.Helper()
	held, err := cm.GetExecRestConfig(context.Background(), id, ExecIntentUser)
	require.NoError(t, err)
	return held
}

func rotateClientCert(t *testing.T, fx fileCertFixture) (certPEM, keyPEM []byte) {
	t.Helper()
	certPEM, keyPEM = genSelfSignedClientCert(t)
	require.NoError(t, os.WriteFile(fx.certPath, certPEM, 0o600))
	require.NoError(t, os.WriteFile(fx.keyPath, keyPEM, 0o600))
	return certPEM, keyPEM
}

func TestClientCertificateRefresher_FollowsRenewedFiles(t *testing.T) {
	const id = "refresh-follow"
	cm := newProfileTestCM(t, id)
	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})
	held := heldTickConfig(t, cm, id)
	// What the caller credential adds on Server; it must survive a renewal.
	held.Impersonate = rest.ImpersonationConfig{UserName: "alice", Groups: []string{"vorpilot:dev"}}

	refresh := cm.ClientCertificateRefresher(id, held)
	require.NotNil(t, refresh, "a direct cluster with its client certificate in files gets a resolver")

	unchanged, err := refresh(context.Background())
	require.NoError(t, err)
	require.Same(t, held, unchanged, "unchanged files hand back the held config itself")

	certPEM, keyPEM := rotateClientCert(t, fx)
	renewed, err := refresh(context.Background())
	require.NoError(t, err)
	require.NotSame(t, held, renewed)
	require.Equal(t, certPEM, renewed.CertData, "the renewed certificate must be presented")
	require.Equal(t, keyPEM, renewed.KeyData)
	require.Equal(t, held.Host, renewed.Host)
	require.Equal(t, held.Impersonate, renewed.Impersonate, "the caller's impersonation must be kept")
	require.Equal(t, fx.certPEM, held.CertData, "the held config itself must not be mutated")
	require.False(t, reloadTLSFiles(t, renewed), "the bytes stay inline, so ReloadTLSFiles stays false")

	again, err := refresh(context.Background())
	require.NoError(t, err)
	require.Same(t, renewed, again, "files unchanged since the renewal hand back the renewed config")
}

func TestClientCertificateRefresher_KeepsLastPairThatLoads(t *testing.T) {
	const id = "refresh-half-written"
	cm := newProfileTestCM(t, id)
	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{})
	logPath := filepath.Join(t.TempDir(), "warn.log")
	logCfg := logpkg.DefaultConfig()
	logCfg.Output = logPath
	logCfg.Level = logpkg.LevelWarn
	lg, err := logpkg.New(logCfg)
	require.NoError(t, err)
	cm.logger = lg
	held := heldTickConfig(t, cm, id)
	refresh := cm.ClientCertificateRefresher(id, held)
	require.NotNil(t, refresh)

	// A renewal that has written the certificate but not yet the key.
	certPEM, keyPEM := genSelfSignedClientCert(t)
	require.NoError(t, os.WriteFile(fx.certPath, certPEM, 0o600))
	for i := 0; i < 2; i++ {
		got, err := refresh(context.Background())
		require.NoError(t, err)
		require.Same(t, held, got, "a pair that does not load must not be taken")
	}
	logged, err := os.ReadFile(logPath)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(logged), "Client certificate on disk is unusable"),
		"a lasting failure is logged once")

	require.NoError(t, os.WriteFile(fx.keyPath, keyPEM, 0o600))
	got, err := refresh(context.Background())
	require.NoError(t, err)
	require.Equal(t, certPEM, got.CertData, "the completed pair is taken")

	// A file gone for a moment keeps the last pair that loaded.
	require.NoError(t, os.Remove(fx.certPath))
	kept, err := refresh(context.Background())
	require.NoError(t, err)
	require.Same(t, got, kept)
}

func TestClientCertificateRefresher_NilForOtherCredentials(t *testing.T) {
	const server = "https://10.255.255.1:443"
	t.Run("exec plugin beside the files", func(t *testing.T) {
		const id = "refresh-exec"
		cm := newProfileTestCM(t, id)
		writeFileCertKubeconfig(t, id, server, fileCertOpts{exec: &clientcmdapi.ExecConfig{
			APIVersion:      eagerExecAPIV1,
			Command:         "sh",
			InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
		}})
		held, err := cm.rawRestConfigForContext(id, profileTick)
		require.NoError(t, err)
		require.Nil(t, cm.ClientCertificateRefresher(id, held),
			"an exec cluster's certificate comes from its plugin, never from the files")
	})
	t.Run("inline data", func(t *testing.T) {
		const id = "refresh-inline"
		cm := newProfileTestCM(t, id)
		writeClientCertKubeconfigShared(t, id, server)
		held, err := cm.rawRestConfigForContext(id, profileInspect)
		require.NoError(t, err)
		require.Nil(t, cm.ClientCertificateRefresher(id, held))
	})
	t.Run("token", func(t *testing.T) {
		const id = "refresh-token"
		cm := newProfileTestCM(t, id)
		writeTokenKubeconfigShared(t, id, server)
		held, err := cm.rawRestConfigForContext(id, profileInspect)
		require.NoError(t, err)
		require.Nil(t, cm.ClientCertificateRefresher(id, held))
	})
	t.Run("held config not inlined from the files", func(t *testing.T) {
		const id = "refresh-foreign"
		cm := newProfileTestCM(t, id)
		writeFileCertKubeconfig(t, id, server, fileCertOpts{})
		require.Nil(t, cm.ClientCertificateRefresher(id, &rest.Config{Host: server}))
		require.Nil(t, cm.ClientCertificateRefresher(id, nil))
	})
	t.Run("unknown cluster", func(t *testing.T) {
		cm := newProfileTestCM(t, "known")
		writeFileCertKubeconfig(t, "known", server, fileCertOpts{})
		require.Nil(t, cm.ClientCertificateRefresher("unknown", &rest.Config{Host: server}))
		var none *ClusterManager
		require.Nil(t, none.ClientCertificateRefresher("known", &rest.Config{Host: server}))
	})
}

// Each renewal hands back an inline config, so building a transport from it never
// reaches client-go's dynamicCertDialer — on the proxy-url shape too, where
// tlsConfigKey answers canCache=false and every build is a new transport (see
// transportProfile). The package goleak gate does not ignore that family.
func TestClientCertificateRefresher_BuildsLeakNoGoroutines(t *testing.T) {
	const id = "refresh-goleak"
	cm := newProfileTestCM(t, id)
	fx := writeFileCertKubeconfig(t, id, "https://10.255.255.1:443", fileCertOpts{proxyURL: "http://127.0.0.1:3128"})
	held := heldTickConfig(t, cm, id)
	refresh := cm.ClientCertificateRefresher(id, held)
	require.NotNil(t, refresh)

	baseline := goleak.IgnoreCurrent()
	for i := 0; i < 3; i++ {
		rotateClientCert(t, fx)
		renewed, err := refresh(context.Background())
		require.NoError(t, err)
		require.NotNil(t, baseTransport(t, renewed))
	}
	goleak.VerifyNone(t, baseline,
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*loggingT).flushDaemon"),
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*flushDaemon).run"),
	)
}
