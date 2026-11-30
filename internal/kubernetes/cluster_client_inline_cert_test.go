// cluster_client_inline_cert_test.go — AUGMENTED coverage, on top of the
// baseline contract cases in cluster_client_transport_test.go. It exists as a SEPARATE
// file on purpose: the baseline file is closed to additions and augmentation goes here.
//
// What it closes, measured with `go test ./... -coverprofile`: the only
// in-scope statements of the fix that no baseline case reaches.
//
//  1. inlineClientCertFiles' PRE-POPULATED-DATA guard (cluster_client.go). The
//     baseline TestExecCertMode_EagerCertDataSurvivesTickInlining asserts the same
//     invariant END-TO-END, but it cannot execute this branch: the eager exec path
//     writes CertData DOWNSTREAM of the raw builder (exec_resolve.go), so by
//     the time the guard would matter the helper has already run with empty Data.
//     The guard is what makes that ordering safe if the two ever swap, and it was
//     never executed by any test.
//  2. inlineClientCertFiles' KEY-file read failure (cluster_client.go). The
//     baseline covers the CERT-file failure only; the key arm has its own WARN with a
//     different field name (key_file) and its own error text, and the rule that the WARN must
//     name the offending path applies to it identically.
//
// Both are driven by calling the unexported helper DIRECTLY. That is deliberate: the
// pre-populated-data branch is unreachable through rawRestConfigForContext (clientcmd
// rejects a kubeconfig carrying client-certificate and client-certificate-data at
// once), and unit tests are scoped to internal functions.
//
// No goleak concern here: no case in this file builds a transport from a config that
// keeps cert PATHS, which is what would spawn the immortal dynamicCertDialer stacks
// the package gate (main_test.go) refuses to ignore.
package kubernetes

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// warnCapturingCM returns a ClusterManager whose logger writes WARN records to a file,
// plus a reader for what was logged. Mirrors the pattern the baseline file uses inline
// (cluster_client_transport_test.go, the unreadable-cert case) — factored out here
// because two cases in this file need it.
func warnCapturingCM(t *testing.T, clusterID string) (*ClusterManager, func() string) {
	t.Helper()
	cm := newProfileTestCM(t, clusterID)

	logPath := filepath.Join(t.TempDir(), "warn.log")
	logCfg := logpkg.DefaultConfig()
	logCfg.Output = logPath
	logCfg.Level = logpkg.LevelWarn
	lg, err := logpkg.New(logCfg)
	require.NoError(t, err)
	cm.logger = lg

	return cm, func() string {
		t.Helper()
		logged, readErr := os.ReadFile(logPath)
		require.NoError(t, readErr)
		return string(logged)
	}
}

// TestInlineClientCertFiles_GuardBranches pins the two early returns that make the
// inlining safe to place anywhere in the build order.
//
// The pre-populated arms are the load-bearing ones. They assert the helper returns
// WITHOUT READING THE FILES — proven by requiring the OTHER Data field to stay empty
// even though both paths point at perfectly readable files. If the guard were dropped,
// the helper would overwrite an already-injected credential (the exec cert-mode
// eager write) with kubeconfig bytes.
func TestInlineClientCertFiles_GuardBranches(t *testing.T) {
	certPEM, keyPEM := genSelfSignedClientCert(t)
	writeBoth := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		certPath := filepath.Join(dir, "client.crt")
		keyPath := filepath.Join(dir, "client.key")
		require.NoError(t, os.WriteFile(certPath, certPEM, 0o600))
		require.NoError(t, os.WriteFile(keyPath, keyPEM, 0o600))
		return certPath, keyPath
	}

	t.Run("no_cert_path_is_noop", func(t *testing.T) {
		cm := newProfileTestCM(t, "guard-no-cert")
		_, keyPath := writeBoth(t)
		rc := &rest.Config{}
		rc.TLSClientConfig.KeyFile = keyPath

		require.NoError(t, cm.inlineClientCertFiles("guard-no-cert", rc))
		require.Empty(t, rc.TLSClientConfig.CertData, "a bare KeyFile must not trigger any read")
		require.Empty(t, rc.TLSClientConfig.KeyData)
	})

	t.Run("no_key_path_is_noop", func(t *testing.T) {
		cm := newProfileTestCM(t, "guard-no-key")
		certPath, _ := writeBoth(t)
		rc := &rest.Config{}
		rc.TLSClientConfig.CertFile = certPath

		require.NoError(t, cm.inlineClientCertFiles("guard-no-key", rc))
		require.Empty(t, rc.TLSClientConfig.CertData, "a bare CertFile must not trigger any read — the pair is all-or-nothing")
		require.Empty(t, rc.TLSClientConfig.KeyData)
	})

	t.Run("prepopulated_certdata_wins_and_no_file_is_read", func(t *testing.T) {
		cm := newProfileTestCM(t, "guard-certdata")
		certPath, keyPath := writeBoth(t)
		sentinel := []byte("-----BEGIN CERTIFICATE-----\nEAGER-EXEC-CREDENTIAL\n-----END CERTIFICATE-----\n")
		rc := &rest.Config{}
		rc.TLSClientConfig.CertFile = certPath
		rc.TLSClientConfig.KeyFile = keyPath
		rc.TLSClientConfig.CertData = sentinel

		require.NoError(t, cm.inlineClientCertFiles("guard-certdata", rc))
		require.Equal(t, sentinel, rc.TLSClientConfig.CertData,
			"an already-injected credential must never be overwritten with kubeconfig file bytes")
		require.Empty(t, rc.TLSClientConfig.KeyData,
			"the guard must return BEFORE any read — a populated KeyData here would prove the files were touched")
	})

	t.Run("prepopulated_keydata_also_short_circuits", func(t *testing.T) {
		cm := newProfileTestCM(t, "guard-keydata")
		certPath, keyPath := writeBoth(t)
		sentinel := []byte("-----BEGIN EC PRIVATE KEY-----\nEAGER-EXEC-KEY\n-----END EC PRIVATE KEY-----\n")
		rc := &rest.Config{}
		rc.TLSClientConfig.CertFile = certPath
		rc.TLSClientConfig.KeyFile = keyPath
		rc.TLSClientConfig.KeyData = sentinel

		require.NoError(t, cm.inlineClientCertFiles("guard-keydata", rc))
		require.Equal(t, sentinel, rc.TLSClientConfig.KeyData)
		require.Empty(t, rc.TLSClientConfig.CertData,
			"the OR arm must short-circuit on KeyData alone — a half-inlined pair is worse than none")
	})

	t.Run("both_empty_inlines_the_pair", func(t *testing.T) {
		cm := newProfileTestCM(t, "guard-inline")
		certPath, keyPath := writeBoth(t)
		rc := &rest.Config{}
		rc.TLSClientConfig.CertFile = certPath
		rc.TLSClientConfig.KeyFile = keyPath

		require.NoError(t, cm.inlineClientCertFiles("guard-inline", rc))
		require.Equal(t, certPEM, rc.TLSClientConfig.CertData)
		require.Equal(t, keyPEM, rc.TLSClientConfig.KeyData)
		require.Equal(t, certPath, rc.TLSClientConfig.CertFile, "paths are deliberately left in place; Data takes precedence")
		require.Equal(t, keyPath, rc.TLSClientConfig.KeyFile)
	})
}

// TestInlineClientCertFiles_UnreadableKeyWarnsWithPathAndFails covers the KEY
// arm. The cert reads fine and the key is a DIRECTORY — os.ReadFile fails with EISDIR
// while clientcmd's own os.Open-based readability check would have passed, which is the
// TOCTOU shape the path-naming rule exists for. The failure must name the KEY path (not the cert path)
// in both the returned error and the WARN record, otherwise the operator greps for the
// wrong file.
func TestInlineClientCertFiles_UnreadableKeyWarnsWithPathAndFails(t *testing.T) {
	const id = "key-unreadable"
	cm, logged := warnCapturingCM(t, id)

	dir := t.TempDir()
	certPEM, _ := genSelfSignedClientCert(t)
	certPath := filepath.Join(dir, "client.crt")
	require.NoError(t, os.WriteFile(certPath, certPEM, 0o600))
	keyPath := filepath.Join(dir, "client-key-dir")
	require.NoError(t, os.MkdirAll(keyPath, 0o700))

	rc := &rest.Config{}
	rc.TLSClientConfig.CertFile = certPath
	rc.TLSClientConfig.KeyFile = keyPath

	err := cm.inlineClientCertFiles(id, rc)
	require.Error(t, err, "an unreadable client key must fail the build")
	require.Contains(t, err.Error(), keyPath, "the error must name the KEY path")

	out := logged()
	require.Contains(t, out, keyPath, "the WARN record must name the offending key path")
	require.Contains(t, out, "K8S", "the record must carry LogTypeKubernetes")

	require.Empty(t, rc.TLSClientConfig.KeyData, "a failed read must leave KeyData empty")
	require.Empty(t, rc.TLSClientConfig.CertData,
		"a half-inlined pair must never be published: CertData is assigned only after BOTH reads succeed")
}

// TestGetCallerClientNoTimeout_BuildsClientsetAndPropagatesError covers the
// long-lived consumer 2 of 2 (caller_credential.go), which was rewritten: it no longer
// delegates to GetCallerClientWithTimeout (that helper also serves BOUNDED
// callers, which must stay on the tick profile) and builds the clientset itself.
// Neither arm of the rewritten body was executed by any test.
//
// The PROFILE binding of this entry point is asserted behaviourally by the baseline
// inventory case through the unexported seam, because a *kubernetes.Clientset does not
// expose its rest.Config. What is asserted here is what the rewrite itself can break:
// that the function still returns a usable clientset, and that a builder failure is
// propagated rather than swallowed.
//
// The fixture is a TOKEN kubeconfig, not a file-cert one, on purpose: this case is the
// only one in this test set that actually CONSTRUCTS a transport from a long-lived
// config, and a long-lived config keeps cert PATHS → ReloadTLSFiles → the five immortal
// dynamicCertDialer goroutines the package goleak gate does not ignore. A token cluster
// exercises the same two arms with no cert loader in play.
func TestGetCallerClientNoTimeout_BuildsClientsetAndPropagatesError(t *testing.T) {
	const id = "longlived-impersonated"
	cm := newProfileTestCM(t, id)
	writeTokenKubeconfigShared(t, id, "https://10.255.255.1:443")
	ctx := context.Background()

	clientset, err := cm.GetCallerClientNoTimeout(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, clientset, "the long-lived impersonated consumer must still get a clientset")

	missing, err := cm.GetCallerClientNoTimeout(ctx, "not-seeded")
	require.Error(t, err, "a config-build failure must propagate, not yield a half-built client")
	require.ErrorIs(t, err, ErrClusterContextNotFound)
	require.Nil(t, missing)
}
