// session_pf_resolve_test.go — newPortForwardConfig gives a direct cluster
// whose client certificate is kept in files a resolver that follows a renewal
// on disk, in both port-forward modes, and gives none to other credentials.
// The cluster's host is unroutable: nothing here dials it.
package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	clientcmd "k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// pfClientCert is a self-signed client certificate and key in PEM: real enough
// for tls.X509KeyPair, which the resolver runs on a renewed pair.
func pfClientCert(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "pf-user"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// pfServiceFor loads a kubeconfig with one context named contextName and the
// given user, and returns a SessionService over it.
func pfServiceFor(t *testing.T, contextName string, user *clientcmdapi.AuthInfo) *SessionService {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:1", InsecureSkipTLSVerify: true}
	cfg.AuthInfos[contextName] = user
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	t.Setenv("KUBECONFIG", path)

	cm, err := kubernetes.NewClusterManager(nil, visLogger(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	require.NoError(t, cm.RefreshConfig())
	return NewSessionService(session.NewSessionManager(), cm, visLogger(t))
}

func pfRequest(clusterName string) *pbv1.PortForwardRequest {
	return &pbv1.PortForwardRequest{
		ClusterName: clusterName,
		Namespace:   "default",
		Port:        80,
		Target:      &pbv1.PortForwardRequest_PodName{PodName: "web"},
	}
}

func TestNewPortForwardConfig_FileCertClusterFollowsRenewal(t *testing.T) {
	const clusterName = "pf-file-cert"
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "client.crt"), filepath.Join(dir, "client.key")
	certA, keyA := pfClientCert(t)
	require.NoError(t, os.WriteFile(certPath, certA, 0o600))
	require.NoError(t, os.WriteFile(keyPath, keyA, 0o600))
	svc := pfServiceFor(t, clusterName, &clientcmdapi.AuthInfo{ClientCertificate: certPath, ClientKey: keyPath})

	configs := map[session.Mode]*session.PortForwardConfig{}
	for _, mode := range []session.Mode{session.ModeEmbedded, session.ModeRemote} {
		pfConfig, err := svc.newPortForwardConfig(context.Background(), pfRequest(clusterName), mode)
		require.NoError(t, err)
		require.NotNil(t, pfConfig.ResolveRestConfig, "mode %s: a direct cluster with its certificate in files needs a resolver", mode)
		require.Equal(t, certA, pfConfig.RestConfig.CertData)
		configs[mode] = pfConfig
	}
	// Server stamps the caller's identity on the held config; a renewal keeps it.
	configs[session.ModeRemote].RestConfig.Impersonate = rest.ImpersonationConfig{UserName: "alice"}

	certB, keyB := pfClientCert(t)
	require.NoError(t, os.WriteFile(keyPath, keyB, 0o600))
	require.NoError(t, os.WriteFile(certPath, certB, 0o600))
	for mode, pfConfig := range configs {
		current, err := pfConfig.ResolveRestConfig(context.Background())
		require.NoError(t, err)
		require.Equal(t, certB, current.CertData, "mode %s: the renewed certificate must be presented", mode)
		require.Equal(t, keyB, current.KeyData)
		require.Equal(t, pfConfig.RestConfig.Impersonate, current.Impersonate, "mode %s", mode)
	}
}

func TestNewPortForwardConfig_TokenClusterHasNoResolver(t *testing.T) {
	const clusterName = "pf-token"
	svc := pfServiceFor(t, clusterName, &clientcmdapi.AuthInfo{Token: "static-bearer-token"})

	for _, mode := range []session.Mode{session.ModeEmbedded, session.ModeRemote} {
		pfConfig, err := svc.newPortForwardConfig(context.Background(), pfRequest(clusterName), mode)
		require.NoError(t, err)
		require.Nil(t, pfConfig.ResolveRestConfig, "mode %s: the held config stays as it was opened", mode)
	}
}
