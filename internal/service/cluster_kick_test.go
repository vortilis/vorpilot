// cluster_kick_test.go — unit tests for the ProbeCluster→Kicker resume seam.
//
// Covers two cases:
//  1. A successful runProbeAttempt calls the injected Kicker.Kick(clusterName)
//     exactly once in the success branch.
//  2. A failed probe (build-client / ServerVersion failure path) does NOT call
//     the Kicker — the kick is strictly a success-branch action.
//
// Unit test: no //go:build integration tag, no OIDC import. The success path is
// driven against a real ClusterManager whose KUBECONFIG points at an in-process
// httptest server that serves /version — so Discovery().ServerVersion() succeeds
// without any external cluster. The failure path points at an unreachable
// endpoint so ServerVersion() fails. runProbeAttempt is driven directly with
// gen 0 (probeGen map empty → isProbeGenCurrent true), so the attempt is never
// treated as superseded.
package service

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	clientcmd "k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/pkg/logger"
)

// mockKicker records Kick(clusterID) calls — satisfies service.Kicker.
type mockKicker struct {
	calls atomic.Int32
	last  atomic.Value // string
}

func (m *mockKicker) Kick(clusterID string) {
	m.calls.Add(1)
	m.last.Store(clusterID)
}

func kickTestLogger(t *testing.T) *logger.Logger {
	t.Helper()
	l, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	return l
}

// writeKubeconfig writes a single-context kubeconfig pointing at server with a
// static bearer token (no exec) and returns its path.
func writeKubeconfig(t *testing.T, contextName, server string) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{
		Server:                server,
		InsecureSkipTLSVerify: true,
	}
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{
		Token: "test-token",
	}
	cfg.Contexts[contextName] = &clientcmdapi.Context{
		Cluster:  contextName,
		AuthInfo: contextName,
	}
	cfg.CurrentContext = contextName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	return path
}

// newClusterManagerFor builds a ClusterManager that has loaded contextName from
// a kubeconfig pointing at server.
func newClusterManagerFor(t *testing.T, contextName, server string) *kubernetes.ClusterManager {
	t.Helper()
	kubeconfigPath := writeKubeconfig(t, contextName, server)
	t.Setenv("KUBECONFIG", kubeconfigPath)

	cm, err := kubernetes.NewClusterManager(nil, kickTestLogger(t))
	if err != nil {
		t.Fatalf("NewClusterManager: %v", err)
	}
	if err := cm.RefreshConfig(); err != nil {
		t.Fatalf("RefreshConfig: %v", err)
	}
	return cm
}

func TestProbeClusterKick_SuccessInvokesKicker(t *testing.T) {
	const ctxName = "kick-success-ctx"

	// In-process API server: /version returns a valid k8s version payload so
	// Discovery().ServerVersion() succeeds.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"major":"1","minor":"29","gitVersion":"v1.29.0"}`))
	}))
	defer srv.Close()

	cm := newClusterManagerFor(t, ctxName, srv.URL)
	mk := &mockKicker{}
	svc := NewClusterService(cm, nil, 30*time.Second, mk, kickTestLogger(t))

	// Drive the detached worker synchronously with gen 0 (probeGen empty →
	// isProbeGenCurrent true so the attempt is not treated as superseded).
	svc.runProbeAttempt(ctxName, 0)

	if got := mk.calls.Load(); got != 1 {
		t.Fatalf("Kicker.Kick called %d times on success, want 1", got)
	}
	if last, _ := mk.last.Load().(string); last != ctxName {
		t.Errorf("Kicker.Kick called with %q, want %q", last, ctxName)
	}
}

func TestProbeClusterKick_FailurePathDoesNotKick(t *testing.T) {
	const ctxName = "kick-failure-ctx"

	// Point at a closed/unreachable endpoint so ServerVersion() (or client build)
	// fails → the failure branch returns before the kick.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	srv.Close() // immediately closed → connection refused

	cm := newClusterManagerFor(t, ctxName, srv.URL)
	mk := &mockKicker{}
	svc := NewClusterService(cm, nil, 30*time.Second, mk, kickTestLogger(t))

	svc.runProbeAttempt(ctxName, 0)

	if got := mk.calls.Load(); got != 0 {
		t.Errorf("Kicker.Kick called %d times on a failed probe, want 0", got)
	}
}

// A successful probe with a NIL Kicker is a clean no-op (no panic).
// Covers the `if s.kicker != nil` guard — the server/standalone
// and not-yet-wired path where no metrics pool is injected. Without the guard
// this would nil-panic in the success branch.
func TestProbeClusterKick_NilKickerSuccessIsNoOp(t *testing.T) {
	const ctxName = "kick-nil-ctx"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"major":"1","minor":"29","gitVersion":"v1.29.0"}`))
	}))
	defer srv.Close()

	cm := newClusterManagerFor(t, ctxName, srv.URL)
	// Inject a nil Kicker (server/standalone or pre-wiring) — the success branch
	// must skip the kick without panicking.
	svc := NewClusterService(cm, nil, 30*time.Second, nil, kickTestLogger(t))

	// Must not panic; a panic here fails the test goroutine.
	svc.runProbeAttempt(ctxName, 0)
}
