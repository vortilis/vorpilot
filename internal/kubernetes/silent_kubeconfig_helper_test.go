// silent_kubeconfig_helper_test.go — shared test helpers that write a
// single-context kubeconfig whose user carries a Silent / LikelyInteractive /
// Unknown exec block, set $KUBECONFIG to it, and return the path. Factored ONCE
// for the package-internal tests that drive the disarm-safe class read
// (rawRestConfigForContext → ClassifyExecPlugin) without invoking the live exec
// plugin: the SoftHoldOnSignInExpired Silent gate, the IsSilentClass
// guard, and the processValidationResult central funnel. No build tag, no skipOnWindows:
// the read is config-only (no token acquire), so it is cross-platform (the gap
// a POSIX-only integration sweep leaves open).
package kubernetes

import (
	"path/filepath"
	"strings"
	"testing"

	clientcmd "k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	// OIDC auth-provider registration — required so clientcmd can
	// resolve an `auth-provider: oidc` kubeconfig (writeOIDCAuthProviderKubeconfigShared)
	// without "no Auth Provider found for name 'oidc'". The config-build read never
	// constructs the provider transport, so no network is touched.
	_ "k8s.io/client-go/plugin/pkg/client/auth/oidc"
)

// forceHTTPS rewrites a plain http:// server to https:// — client-go attaches an
// ExecProvider ONLY for an HTTPS server (exec-credential auth requires TLS), so a
// synthetic https:// host is required for the class seam to read the exec block.
// The class read never dials, so the synthetic host is safe.
func forceHTTPS(server string) string {
	if strings.HasPrefix(server, "http://") {
		return "https://" + strings.TrimPrefix(server, "http://")
	}
	if !strings.HasPrefix(server, "https://") {
		return "https://" + server
	}
	return server
}

// writeExecKubeconfigShared writes a single-context kubeconfig with the given exec
// block, sets $KUBECONFIG to it, and returns the path. The context name equals
// contextName so rawRestConfigForContext (CurrentContext override) resolves it.
func writeExecKubeconfigShared(t *testing.T, contextName, server string, exec *clientcmdapi.ExecConfig) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{Server: forceHTTPS(server), InsecureSkipTLSVerify: true}
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{Exec: exec}
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	t.Setenv("KUBECONFIG", path)
	return path
}

// writeSilentExecKubeconfigShared writes a Silent-class exec kubeconfig
// (`aws eks get-token` — classifier row 1, no I/O prompt) and points $KUBECONFIG
// at it. ClassifyExecPlugin(...) == Silent → IsSilentClass true.
func writeSilentExecKubeconfigShared(t *testing.T, contextName, server string) string {
	t.Helper()
	return writeExecKubeconfigShared(t, contextName, server, &clientcmdapi.ExecConfig{
		APIVersion:      "client.authentication.k8s.io/v1",
		Command:         "aws",
		Args:            []string{"eks", "get-token", "--cluster-name", "x"},
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	})
}

// writeInteractiveExecKubeconfigShared writes a LikelyInteractive exec kubeconfig
// (kubelogin --login=interactive — classifier row 10, browser sign-in). It must NOT
// classify Silent → IsSilentClass false.
func writeInteractiveExecKubeconfigShared(t *testing.T, contextName, server string) string {
	t.Helper()
	return writeExecKubeconfigShared(t, contextName, server, &clientcmdapi.ExecConfig{
		APIVersion:      "client.authentication.k8s.io/v1",
		Command:         "kubelogin",
		Args:            []string{"--login=interactive"},
		InteractiveMode: clientcmdapi.IfAvailableExecInteractiveMode,
	})
}

// writeUnknownExecKubeconfigShared writes an Unknown-class exec kubeconfig (a
// command name not in execPatternTable). It must NOT classify Silent → IsSilentClass
// false (Unknown is treated conservatively interactive on the gate).
func writeUnknownExecKubeconfigShared(t *testing.T, contextName, server string) string {
	t.Helper()
	return writeExecKubeconfigShared(t, contextName, server, &clientcmdapi.ExecConfig{
		APIVersion:      "client.authentication.k8s.io/v1",
		Command:         "some-unrecognized-plugin",
		Args:            []string{"get-token"},
		InteractiveMode: clientcmdapi.IfAvailableExecInteractiveMode,
	})
}

// writeTokenKubeconfigShared writes a NON-exec (static bearer-token) kubeconfig and
// points $KUBECONFIG at it. The resolved rest.Config carries NO ExecProvider, so the
// disarm-safe class read sees a nil ExecProvider → IsSilentClass false (the
// non-exec / embedded / server pod-SA branch — exercised explicitly by the
// IsSilentClass edge-branch augmentation).
func writeTokenKubeconfigShared(t *testing.T, contextName, server string) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{Server: forceHTTPS(server), InsecureSkipTLSVerify: true}
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{Token: "static-bearer-token"}
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	t.Setenv("KUBECONFIG", path)
	return path
}

// writeClientCertKubeconfigShared writes a NON-exec, NON-auth-provider (static
// client-certificate) kubeconfig and points $KUBECONFIG at it. The resolved
// rest.Config carries NO ExecProvider AND NO AuthProvider → isStaticCredCluster true.
// This is the dev@spoke shape (a static admin cert the server can reject with 401).
// The cert/key bytes are PEM-shaped placeholders: clientcmd.ClientConfig() copies
// them onto rest.Config without parsing (the X509 keypair load happens only at TLS
// handshake, which the disarm-safe config read never reaches).
func writeClientCertKubeconfigShared(t *testing.T, contextName, server string) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{Server: forceHTTPS(server), InsecureSkipTLSVerify: true}
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{
		ClientCertificateData: []byte("-----BEGIN CERTIFICATE-----\nMIIBfake\n-----END CERTIFICATE-----\n"),
		ClientKeyData:         []byte("-----BEGIN EC PRIVATE KEY-----\nMHcfake\n-----END EC PRIVATE KEY-----\n"),
	}
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	t.Setenv("KUBECONFIG", path)
	return path
}

// writeOIDCAuthProviderKubeconfigShared writes a NON-exec kubeconfig whose user uses
// the legacy `auth-provider: oidc` (transparent client-go refresh-token flow) and
// points $KUBECONFIG at it. The resolved rest.Config carries NO ExecProvider but a
// non-nil AuthProvider → isStaticCredCluster FALSE (app-driven, NEEDS_AUTH preserved —
// the deferred-decision guard). ClientConfig() copies the AuthProvider stanza; it does
// NOT construct the provider (no network), so the read is safe.
func writeOIDCAuthProviderKubeconfigShared(t *testing.T, contextName, server string) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{Server: forceHTTPS(server), InsecureSkipTLSVerify: true}
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{
		AuthProvider: &clientcmdapi.AuthProviderConfig{
			Name: "oidc",
			Config: map[string]string{
				"idp-issuer-url": "https://dex.example.invalid",
				"client-id":      "test-client-id",
				"id-token":       "header.payload.sig",
			},
		},
	}
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	t.Setenv("KUBECONFIG", path)
	return path
}
