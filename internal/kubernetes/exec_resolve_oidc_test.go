// exec_resolve_oidc_test.go verifies the gated caller credential on non-exec
// configs: applied on both transport profiles over the backend credential, on a
// copy of a cached config, and never where the core does not ask it.
package kubernetes

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
)

type nonExecConfigShape int

const (
	nonExecToken nonExecConfigShape = iota
	nonExecCertificate
)

func TestNonExecOIDCImpersonation_ProfilesPreserveBackendCredentials(t *testing.T) {
	tests := []struct {
		name      string
		shape     nonExecConfigShape
		longLived bool
	}{
		{name: "token_tick", shape: nonExecToken},
		{name: "token_long_lived", shape: nonExecToken, longLived: true},
		{name: "certificate_tick", shape: nonExecCertificate},
		{name: "certificate_long_lived", shape: nonExecCertificate, longLived: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			const clusterID = "non-exec-oidc"
			cm := newProfileTestCM(t, clusterID)
			fixture := writeNonExecProfileKubeconfig(t, clusterID, test.shape)
			configureLicensedStandalone(cm)
			ctx := identity.ContextWithIdentity(
				context.Background(),
				"verified@example.com",
				[]string{"team-a", "team-b"},
			)

			build := func() (*rest.Config, error) {
				if test.longLived {
					return cm.GetExecRestConfigLongLived(ctx, clusterID, ExecIntentBackground)
				}
				return cm.GetExecRestConfig(ctx, clusterID, ExecIntentBackground)
			}
			got, err := build()
			require.NoError(t, err)
			assertVerifiedImpersonation(t, got)
			assertNonExecProfile(t, got, fixture, test.shape, test.longLived)

			// A caller may tune scalar fields on the returned config. A fresh build
			// must still come from the original backend credential/profile state.
			got.Timeout = 99 * time.Second
			got.BearerToken = "caller-mutated"
			got.TLSClientConfig.CertData = []byte("caller-mutated")
			got.Impersonate.UserName = "caller-mutated"
			fresh, err := build()
			require.NoError(t, err)
			assertVerifiedImpersonation(t, fresh)
			assertNonExecProfile(t, fresh, fixture, test.shape, test.longLived)
		})
	}
}

func TestNonExecOIDCImpersonation_CachedConfigCloneSafety(t *testing.T) {
	for _, entrypoint := range []struct {
		name  string
		build func(*ClusterManager, context.Context) (*rest.Config, error)
	}{
		{
			name: "tick",
			build: func(cm *ClusterManager, ctx context.Context) (*rest.Config, error) {
				return cm.GetExecRestConfig(ctx, "cached", ExecIntentBackground)
			},
		},
		{
			name: "long_lived",
			build: func(cm *ClusterManager, ctx context.Context) (*rest.Config, error) {
				return cm.GetExecRestConfigLongLived(ctx, "cached", ExecIntentBackground)
			},
		},
	} {
		t.Run(entrypoint.name, func(t *testing.T) {
			shared := &rest.Config{
				Host:        "https://cached.test",
				BearerToken: "backend-token",
				TLSClientConfig: rest.TLSClientConfig{
					CertData: []byte("backend-cert"),
					KeyData:  []byte("backend-key"),
				},
			}
			cm := newCachedNonExecManager(t, "cached", shared)
			configureLicensedStandalone(cm)
			ctx := identity.ContextWithIdentity(context.Background(), "verified@example.com", []string{"team-a", "team-b"})

			got, err := entrypoint.build(cm, ctx)
			require.NoError(t, err)
			require.NotSame(t, shared, got)
			assertVerifiedImpersonation(t, got)

			got.Timeout = time.Minute
			got.BearerToken = "caller-mutated"
			got.TLSClientConfig.CertData = []byte("caller-mutated")
			got.Impersonate.UserName = "caller-mutated"
			require.Zero(t, shared.Timeout)
			require.Equal(t, "backend-token", shared.BearerToken)
			require.Equal(t, []byte("backend-cert"), shared.TLSClientConfig.CertData)
			require.Empty(t, shared.Impersonate.UserName)
		})
	}
}

func TestNonExecOIDCImpersonation_NegativeGates(t *testing.T) {
	tests := []struct {
		name       string
		appConfig  *config.Config
		credential CallerCredential
		identity   bool
	}{
		{
			name: "embedded", appConfig: &config.Config{Embedded: true},
			credential: stampingCredential{}, identity: true,
		},
		{
			name: "unknown_deployment", appConfig: nil,
			credential: stampingCredential{}, identity: true,
		},
		// Server CE is the free core: no caller credential is installed at all.
		{name: "missing_credential (Server CE)", appConfig: &config.Config{}, identity: true},
		{
			name: "credential_declines", appConfig: &config.Config{},
			credential: decliningCredential{}, identity: true,
		},
		{
			name: "missing_identity", appConfig: &config.Config{},
			credential: stampingCredential{},
		},
	}
	entrypoints := []struct {
		name  string
		build func(*ClusterManager, context.Context) (*rest.Config, error)
	}{
		{
			name: "tick",
			build: func(cm *ClusterManager, ctx context.Context) (*rest.Config, error) {
				return cm.GetExecRestConfig(ctx, "negative", ExecIntentBackground)
			},
		},
		{
			name: "long_lived",
			build: func(cm *ClusterManager, ctx context.Context) (*rest.Config, error) {
				return cm.GetExecRestConfigLongLived(ctx, "negative", ExecIntentBackground)
			},
		},
	}
	for _, test := range tests {
		for _, entrypoint := range entrypoints {
			t.Run(test.name+"/"+entrypoint.name, func(t *testing.T) {
				shared := &rest.Config{Host: "https://cached.test", BearerToken: "backend-token"}
				cm := newCachedNonExecManager(t, "negative", shared)
				cm.SetAppConfig(test.appConfig)
				cm.SetCallerCredential(test.credential)
				ctx := context.Background()
				if test.identity {
					ctx = identity.ContextWithIdentity(ctx, "verified@example.com", []string{"team-a"})
				}

				got, err := entrypoint.build(cm, ctx)
				require.NoError(t, err)
				require.NotSame(t, shared, got)
				require.Empty(t, got.Impersonate.UserName)
				require.Empty(t, got.Impersonate.Groups)
				require.Equal(t, "backend-token", got.BearerToken)
			})
		}
	}
}

type nonExecProfileFixture struct {
	token    string
	certFile string
	keyFile  string
	certData []byte
	keyData  []byte
}

func writeNonExecProfileKubeconfig(
	t *testing.T,
	clusterID string,
	shape nonExecConfigShape,
) nonExecProfileFixture {
	t.Helper()
	if shape == nonExecCertificate {
		fixture := writeFileCertKubeconfig(t, clusterID, "https://127.0.0.1:1", fileCertOpts{})
		return nonExecProfileFixture{
			certFile: fixture.certPath,
			keyFile:  fixture.keyPath,
			certData: fixture.certPEM,
			keyData:  fixture.keyPEM,
		}
	}

	const token = "synthetic-backend-token"
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[clusterID] = &clientcmdapi.Cluster{
		Server:                "https://127.0.0.1:1",
		InsecureSkipTLSVerify: true,
	}
	cfg.AuthInfos[clusterID] = &clientcmdapi.AuthInfo{Token: token}
	cfg.Contexts[clusterID] = &clientcmdapi.Context{Cluster: clusterID, AuthInfo: clusterID}
	cfg.CurrentContext = clusterID
	path := filepath.Join(t.TempDir(), "kubeconfig-token")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	t.Setenv("KUBECONFIG", path)
	return nonExecProfileFixture{token: token}
}

func assertNonExecProfile(
	t *testing.T,
	got *rest.Config,
	fixture nonExecProfileFixture,
	shape nonExecConfigShape,
	longLived bool,
) {
	t.Helper()
	require.Nil(t, got.ExecProvider)
	require.NotNil(t, got.WrapTransport)
	if longLived {
		require.NotNil(t, got.Dial)
	} else {
		require.Nil(t, got.Dial)
	}
	if shape == nonExecToken {
		require.Equal(t, fixture.token, got.BearerToken)
		return
	}
	if longLived {
		require.Equal(t, fixture.certFile, got.TLSClientConfig.CertFile)
		require.Equal(t, fixture.keyFile, got.TLSClientConfig.KeyFile)
		require.Empty(t, got.TLSClientConfig.CertData)
		require.Empty(t, got.TLSClientConfig.KeyData)
		return
	}
	require.Equal(t, fixture.certData, got.TLSClientConfig.CertData)
	require.Equal(t, fixture.keyData, got.TLSClientConfig.KeyData)
}

func assertVerifiedImpersonation(t *testing.T, got *rest.Config) {
	t.Helper()
	require.Equal(t, "verified@example.com", got.Impersonate.UserName)
	require.Equal(t, []string{"team-a", "team-b"}, got.Impersonate.Groups)
}

// configureLicensedStandalone sets what a licensed standalone deployment
// installs: a standalone config and a caller credential of the verified
// caller without a group prefix.
func configureLicensedStandalone(cm *ClusterManager) {
	cm.SetAppConfig(&config.Config{})
	cm.SetCallerCredential(stampingCredential{})
}

func newCachedNonExecManager(t *testing.T, clusterID string, shared *rest.Config) *ClusterManager {
	t.Helper()
	cm, err := NewClusterManagerWithConfig(shared, clusterID)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Stop()) })
	return cm
}
