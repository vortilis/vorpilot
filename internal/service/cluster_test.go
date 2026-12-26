// Package service provides gRPC service implementations for Scout.
// This file contains unit tests for ClusterService.
package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/pkg/logger"
)

const (
	clusterServiceTestContext      = "cluster-service-fixture"
	clusterServiceTestAuthProvider = "scout-cluster-service-test"
)

var (
	registerClusterServiceAuthOnce sync.Once
	registerClusterServiceAuthErr  error
)

type clusterServiceAuthProvider struct{}

func (clusterServiceAuthProvider) WrapTransport(transport http.RoundTripper) http.RoundTripper {
	return transport
}

func (clusterServiceAuthProvider) Login() error { return nil }

// A stream's buffer follows SCOUT_CLUSTER_WATCHER_BUFFER_SIZE.
func TestWatchClusters_BufferFromTheConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		config *config.ClusterManagerConfig
		want   int
	}{
		"configured": {&config.ClusterManagerConfig{WatcherBufferSize: 7}, 7},
		"not set":    {&config.ClusterManagerConfig{}, 100},
		"no config":  {nil, 100},
	} {
		svc := NewClusterService(nil, tc.config, time.Second, nil, nil)
		assert.Equal(t, tc.want, svc.watcherBuffer(), name)
	}
}

// MockWatchClustersServer implements pbv1.ClusterService_WatchClustersServer for tests
type MockWatchClustersServer struct {
	grpc.ServerStream
	ctx     context.Context
	updates []*pbv1.ClusterUpdate
}

func (m *MockWatchClustersServer) Context() context.Context {
	return m.ctx
}

func (m *MockWatchClustersServer) Send(update *pbv1.ClusterUpdate) error {
	m.updates = append(m.updates, update)
	return nil
}

func (m *MockWatchClustersServer) SetHeader(metadata.MD) error  { return nil }
func (m *MockWatchClustersServer) SendHeader(metadata.MD) error { return nil }
func (m *MockWatchClustersServer) SetTrailer(metadata.MD)       {}
func (m *MockWatchClustersServer) SendMsg(interface{}) error    { return nil }
func (m *MockWatchClustersServer) RecvMsg(interface{}) error    { return nil }

// createTestClusterService creates a ClusterService backed by an isolated
// single-context kubeconfig and an in-process Kubernetes discovery endpoint.
func createTestClusterService(t *testing.T) (*ClusterService, *kubernetes.ClusterManager) {
	t.Helper()
	return createTestClusterServiceWithContext(t, clusterServiceTestContext)
}

// createTestClusterServiceWithContext is createTestClusterService with a
// chosen kubeconfig context name (e.g. a direct context named like a remote key).
func createTestClusterServiceWithContext(t *testing.T, contextName string) (*ClusterService, *kubernetes.ClusterManager) {
	t.Helper()
	return createTestClusterServiceWithContexts(t, contextName)
}

// createTestClusterServiceWithContexts is createTestClusterService with several
// kubeconfig contexts, all served by the same in-process endpoint; the first
// one is the current context.
func createTestClusterServiceWithContexts(t *testing.T, contextNames ...string) (*ClusterService, *kubernetes.ClusterManager) {
	t.Helper()
	require.NotEmpty(t, contextNames)
	contextName := contextNames[0]
	registerClusterServiceAuthOnce.Do(func() {
		registerClusterServiceAuthErr = rest.RegisterAuthProviderPlugin(
			clusterServiceTestAuthProvider,
			func(string, map[string]string, rest.AuthProviderConfigPersister) (rest.AuthProvider, error) {
				return clusterServiceAuthProvider{}, nil
			},
		)
	})
	require.NoError(t, registerClusterServiceAuthErr)

	apiServer := httptest.NewTLSServer(http.HandlerFunc(clusterServiceTestAPI))
	t.Cleanup(apiServer.Close)
	kubeconfig := clientcmdapi.NewConfig()
	for _, name := range contextNames {
		kubeconfig.Clusters[name] = &clientcmdapi.Cluster{
			Server:                apiServer.URL,
			InsecureSkipTLSVerify: true,
		}
		kubeconfig.AuthInfos[name] = &clientcmdapi.AuthInfo{
			AuthProvider: &clientcmdapi.AuthProviderConfig{Name: clusterServiceTestAuthProvider},
		}
		kubeconfig.Contexts[name] = &clientcmdapi.Context{
			Cluster:  name,
			AuthInfo: name,
		}
	}
	kubeconfig.CurrentContext = contextName
	kubeconfigPath := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*kubeconfig, kubeconfigPath))
	t.Setenv("KUBECONFIG", kubeconfigPath)

	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, testLogger.Close()) })

	cm, err := kubernetes.NewClusterManager(nil, testLogger)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, cm.Stop()) })
	require.Len(t, cm.ListClusters(), len(contextNames), "isolated fixture must provide exactly the given contexts")
	restConfig, err := cm.GetExecRestConfig(
		context.Background(), contextName, kubernetes.ExecIntentProbe,
	)
	require.NoError(t, err)
	require.NotNil(t, restConfig.AuthProvider, "fixture auth mechanism must be non-static")

	svc := NewClusterService(cm, nil, 30*time.Second, nil, testLogger) // nil kicker (nil-safe)
	return svc, cm
}

func clusterServiceTestAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/version":
		_, _ = w.Write([]byte(`{"major":"1","minor":"29","gitVersion":"v1.29.0"}`))
	case "/api":
		_, _ = w.Write([]byte(`{"kind":"APIVersions","apiVersion":"v1","versions":["v1"]}`))
	case "/apis":
		_, _ = w.Write([]byte(`{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`))
	case "/api/v1":
		_, _ = w.Write([]byte(`{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"v1","resources":[]}`))
	default:
		http.NotFound(w, r)
	}
}

func testClusterName(t *testing.T, cm *kubernetes.ClusterManager) string {
	t.Helper()
	clusters := cm.ListClusters()
	require.Len(t, clusters, 1)
	return clusters[0].Context
}

func waitForClusterStatus(
	t *testing.T,
	cm *kubernetes.ClusterManager,
	clusterName string,
	want pbv1.ClusterStatus,
) {
	t.Helper()
	require.Eventually(t, func() bool {
		cluster, ok := cm.GetClusterByName(clusterName)
		return ok && kubernetes.EffectiveStatus(cluster) == want
	}, 2*time.Second, 10*time.Millisecond)
}

func waitForProbeResult(
	t *testing.T,
	cm *kubernetes.ClusterManager,
	clusterName string,
	after time.Time,
) {
	t.Helper()
	require.Eventually(t, func() bool {
		cluster, ok := cm.GetClusterByName(clusterName)
		return ok && cluster.LastCheck.After(after)
	}, 2*time.Second, 10*time.Millisecond)
}

func waitForDiscoveryUpdate(t *testing.T, cm *kubernetes.ClusterManager, clusterName string) {
	t.Helper()
	cache := cm.GetOrCreateDiscoveryCache(clusterName)
	require.Eventually(t, func() bool {
		return !cache.LastUpdated().IsZero()
	}, 2*time.Second, 10*time.Millisecond)
}

func waitForForcedValidation(t *testing.T, cm *kubernetes.ClusterManager) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, lastValidation := cm.GetValidationState()
		return !lastValidation.IsZero()
	}, 2*time.Second, 10*time.Millisecond)
}

func TestClusterService_HeartbeatInterval(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	tests := []struct {
		name     string
		interval time.Duration
	}{
		{
			name:     "Default 30s interval",
			interval: 30 * time.Second,
		},
		{
			name:     "Custom 10s interval",
			interval: 10 * time.Second,
		},
		{
			name:     "Custom 1m interval",
			interval: 1 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewClusterService(nil, nil, tt.interval, nil, testLogger) // nil kicker (nil-safe)
			if svc.heartbeatInterval != tt.interval {
				t.Errorf("heartbeatInterval = %v, want %v", svc.heartbeatInterval, tt.interval)
			}
		})
	}
}

func TestClusterService_HeartbeatAction(t *testing.T) {
	// Verify HEARTBEAT action exists in proto
	action := pbv1.ClusterUpdate_HEARTBEAT
	if action.String() != "HEARTBEAT" {
		t.Errorf("HEARTBEAT action string = %v, want HEARTBEAT", action.String())
	}
	if int32(action) != 3 {
		t.Errorf("HEARTBEAT action value = %v, want 3", int32(action))
	}
}

// ============================================================================
// ForceRevalidate handler tests
// ============================================================================

func TestForceRevalidate_SingleCluster_NotFound(t *testing.T) {
	svc, _ := createTestClusterService(t)

	resp, err := svc.ForceRevalidate(context.Background(), &pbv1.ForceRevalidateRequest{
		ClusterName: "nonexistent-cluster-that-does-not-exist",
	})

	require.Error(t, err)
	assert.Nil(t, resp)

	st, ok := status.FromError(err)
	require.True(t, ok)
	assert.Equal(t, codes.NotFound, st.Code())
}

func TestForceRevalidate_SingleCluster_Success(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)

	resp, err := svc.ForceRevalidate(context.Background(), &pbv1.ForceRevalidateRequest{
		ClusterName: clusterName,
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.ValidationTriggered)
	assert.Equal(t, int32(1), resp.ClustersCount)
	waitForDiscoveryUpdate(t, cm, clusterName)
}

func TestForceRevalidate_AllClusters_Success(t *testing.T) {
	svc, cm := createTestClusterService(t)

	clusters := cm.ListClusters()
	require.Len(t, clusters, 1)

	resp, err := svc.ForceRevalidate(context.Background(), &pbv1.ForceRevalidateRequest{})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.ValidationTriggered)
	assert.Equal(t, int32(len(clusters)), resp.ClustersCount)

	waitForForcedValidation(t, cm)
}

func TestForceRevalidate_AllClusters_AlreadyInProgress(t *testing.T) {
	svc, cm := createTestClusterService(t)

	// Acquire gate first
	acquired, _ := cm.TryAcquireValidationGate()
	require.True(t, acquired, "should acquire gate for test setup")

	// Now ForceRevalidate should see gate busy
	resp, err := svc.ForceRevalidate(context.Background(), &pbv1.ForceRevalidateRequest{})

	require.NoError(t, err, "should not return error, just triggered=false")
	require.NotNil(t, resp)
	assert.False(t, resp.ValidationTriggered)
	assert.Equal(t, int32(0), resp.ClustersCount)

	// Cleanup: release the gate and deterministically drain validation.
	cm.RunValidationAll()
}

// ============================================================================
// ProbeCluster handler tests
// ============================================================================

// TestProbeCluster_InvalidArgument verifies empty cluster_name → gRPC
// InvalidArgument. No ClusterManager state is touched.
func TestProbeCluster_InvalidArgument(t *testing.T) {
	svc, _ := createTestClusterService(t)

	resp, err := svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{
		ClusterName: "",
	})

	require.Error(t, err)
	assert.Nil(t, resp)

	st, ok := status.FromError(err)
	require.True(t, ok)
	assert.Equal(t, codes.InvalidArgument, st.Code())
}

// TestProbeCluster_NotFound verifies unknown cluster_name → gRPC NotFound.
// Existence check happens before any client-construction work.
func TestProbeCluster_NotFound(t *testing.T) {
	svc, _ := createTestClusterService(t)

	resp, err := svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{
		ClusterName: "definitely-does-not-exist-318",
	})

	require.Error(t, err)
	assert.Nil(t, resp)

	st, ok := status.FromError(err)
	require.True(t, ok)
	assert.Equal(t, codes.NotFound, st.Code())
}

// TestProbeCluster_ExistingCluster_ReturnsImmediatelyUnverified verifies the
// ASYNC contract: for a non-green existing cluster the handler does
// NOT block on the exec plugin — it returns FAST with UNVERIFIED + empty
// error_message, and the eventual HEALTHY/UNHEALTHY verdict is delivered
// out-of-band via the WatchClusters stream. A regression to the synchronous probe
// would block here (on getCreds / ServerVersion) and blow the 2s deadline.
//
// The deeper acquire / kill-old / supersede matrix (which needs a real plugin) is
// covered in the integration test which builds an in-memory kubeconfig with a
// controlled exec script. Here we only verify the immediate-accept contract.
func TestProbeCluster_ExistingCluster_ReturnsImmediatelyUnverified(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)

	done := make(chan struct{})
	var resp *pbv1.ProbeClusterResponse
	var err error
	go func() {
		defer close(done)
		resp, err = svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{
			ClusterName: clusterName,
		})
	}()

	select {
	case <-done:
		// fine — the handler returned immediately (async).
	case <-time.After(2 * time.Second):
		t.Fatalf("ProbeCluster must return immediately (async) — it blocked >2s; regression to the synchronous probe?")
	}

	// Handler must NOT return a gRPC error for an existing cluster.
	require.NoError(t, err, "ProbeCluster should not return gRPC error for existing cluster")
	require.NotNil(t, resp)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, resp.Status,
		"async ProbeCluster must return UNVERIFIED immediately; HEALTHY/UNHEALTHY arrives via the watch")
	assert.Empty(t, resp.ErrorMessage, "the immediate accept response carries no error_message")
	waitForClusterStatus(t, cm, clusterName, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
}

// TestProbeCluster_SkipGreen verifies an already-HEALTHY cluster short-circuits to
// an immediate HEALTHY response WITHOUT spawning a probe goroutine/plugin.
func TestProbeCluster_SkipGreen(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)

	// Force the cluster HEALTHY via the exported probe-result wrapper.
	cm.RecordProbeResult(clusterName, nil)

	resp, err := svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{
		ClusterName: clusterName,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, resp.Status,
		"a HEALTHY cluster must short-circuit to HEALTHY (skip-green)")
	assert.Empty(t, resp.ErrorMessage)
}

// TestProbeCluster_HealthyNoOverlay_skipGreen: a genuinely-green
// HEALTHY cluster (no connectivity overlay) still short-circuits to HEALTHY without
// launching a plugin — the skip-green widen to EffectiveStatus must NOT regress the
// happy path. Mirrors TestProbeCluster_SkipGreen.
func TestProbeCluster_HealthyNoOverlay_skipGreen(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)
	cm.RecordProbeResult(clusterName, nil) // → HEALTHY, no overlay

	resp, err := svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{ClusterName: clusterName})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, resp.Status,
		"genuinely-green HEALTHY (no overlay) must skip-green")
}

// TestProbeCluster_HealthyOverlay_fallsThroughToRunProbeAttempt:
// a HEALTHY cluster carrying the connectivity overlay (visible UNHEALTHY) must NOT
// skip-green — ProbeCluster proceeds to runProbeAttempt and returns the async-accept
// UNVERIFIED shape. The overlay is realized via the exported
// SetUnreachableOverlayForTest seam (package service cannot set the unexported
// kubernetes.Cluster.unreachableOverlay directly).
func TestProbeCluster_HealthyOverlay_fallsThroughToRunProbeAttempt(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)
	cm.RecordProbeResult(clusterName, nil)             // → HEALTHY owner
	cm.SetUnreachableOverlayForTest(clusterName, true) // → HEALTHY+overlay (visible UNHEALTHY)

	// Sanity: the projected (visible) status the guard reads is UNHEALTHY, so the
	// click must fall through (not skip-green).
	c, ok := cm.GetClusterByName(clusterName)
	require.True(t, ok)
	require.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, kubernetes.EffectiveStatus(c),
		"fixture must realize a true HEALTHY+overlay visible-UNHEALTHY state")

	resp, err := svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{ClusterName: clusterName})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, resp.Status,
		"HEALTHY-overlay (visible UNHEALTHY) must fall through to runProbeAttempt → async UNVERIFIED accept")
	waitForProbeResult(t, cm, clusterName, c.LastCheck)
}

// TestClusterService_ProbeGen covers the per-cluster sign-in generation counter
// (the supersede guard): monotonic per cluster, independent across
// clusters, and isProbeGenCurrent true only for the latest generation.
func TestClusterService_ProbeGen(t *testing.T) {
	svc, _ := createTestClusterService(t)

	g1 := svc.nextProbeGen("a")
	g2 := svc.nextProbeGen("a")
	assert.Equal(t, g1+1, g2, "nextProbeGen must be monotonic per cluster")
	assert.True(t, svc.isProbeGenCurrent("a", g2), "the latest gen is current")
	assert.False(t, svc.isProbeGenCurrent("a", g1), "a superseded gen is NOT current")

	// Independent across clusters: a fresh cluster starts at 1 and bumping it
	// does not disturb another cluster's current generation.
	gb := svc.nextProbeGen("b")
	assert.Equal(t, uint64(1), gb, "a fresh cluster's first generation is 1")
	assert.True(t, svc.isProbeGenCurrent("a", g2), "bumping cluster b must not affect cluster a")

	// Unknown cluster / gen mismatch → not current.
	assert.False(t, svc.isProbeGenCurrent("never-probed", 1))
}

// TestListClusters_PropagatesReason verifies the typed ClusterStatusReason
// flows through the ListClusters → ClusterInfo builder: a cluster
// driven to a sign-in-expired verdict must surface reason=NEEDS_AUTH in the
// snapshot RPC. (The live WatchClusters stream path is covered in the kubernetes
// package; this guards the ClusterInfo builder, which has no other unit coverage.)
func TestListClusters_PropagatesReason(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)

	cm.RecordProbeResult(clusterName, kubernetes.NewSignInExpiredError())

	resp, err := svc.ListClusters(context.Background(), &pbv1.ListClustersRequest{})
	require.NoError(t, err)
	require.NotNil(t, resp)

	var found *pbv1.ClusterInfo
	for _, ci := range resp.Clusters {
		if ci.Context == clusterName {
			found = ci
			break
		}
	}
	require.NotNil(t, found, "the driven cluster must appear in ListClusters")
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, found.Status)
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, found.Reason,
		"ListClusters ClusterInfo must carry the typed reason")
}

// TestListClusters_BareDeadlineReasonUnspecified preserves the contract:
// a deadline without an explicit authentication signal is a generic failure.
func TestListClusters_BareDeadlineReasonUnspecified(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)
	cm.RecordProbeResult(clusterName, context.DeadlineExceeded)

	resp, err := svc.ListClusters(context.Background(), &pbv1.ListClustersRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Clusters, 1)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, resp.Clusters[0].Status)
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, resp.Clusters[0].Reason)
}

// TestProbeCluster_EagerProbeNotSelfKilled is the unit guard: after
// migrating runProbeAttempt to the eager GetExecRestConfig(ExecIntentProbe) path, the
// probe became an execResolveSF.Do consumer keyed by clusterName — the SAME key
// ProbeCluster's synchronous pre-spawn CancelAllSignIn (kill → execResolveSF.Forget)
// operates on. The probe's OWN Do is created INSIDE runProbeAttempt (after the
// pre-spawn CancelAllSignIn), and Forget breaks the dying singleflight, so the fresh Do
// must NOT inherit a context.Canceled self-kill. This test drives the exact
// CancelAllSignIn → runProbeAttempt ordering ProbeCluster uses and asserts the probe
// runs to a RECORDED verdict (it was not self-killed into a context.Canceled hole).
func TestProbeCluster_EagerProbeNotSelfKilled(t *testing.T) {
	svc, cm := createTestClusterService(t)
	clusterName := testClusterName(t, cm)

	// Reproduce ProbeCluster's pre-spawn ordering EXACTLY: bump gen, then run
	// CancelAllSignIn SYNCHRONOUSLY (kill in-flight launches + Forget the SF) BEFORE
	// the probe attempt — mirroring ProbeCluster. The probe's fresh Do is
	// created only inside runProbeAttempt, strictly after this Forget.
	gen := svc.nextProbeGen(clusterName)
	cm.CancelAllSignIn(clusterName)

	// Run the probe attempt synchronously (the production path spawns it in a
	// goroutine; running it inline here lets us assert it completes + records a
	// verdict rather than hanging on a self-killed Do).
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runProbeAttempt(clusterName, gen)
	}()
	select {
	case <-done:
		// The probe ran to completion — it was NOT wedged by a self-kill.
	case <-time.After(10 * time.Second):
		t.Fatal("runProbeAttempt did not complete — eager probe appears self-killed/wedged by the pre-spawn CancelAllSignIn (regression)")
	}

	// The verdict landed via RecordProbeResult: the cluster is no longer stuck in a
	// pre-verdict state, and the recorded reason is a genuine probe outcome — NOT a
	// context.Canceled self-kill (which would have been swallowed without a verdict).
	resp, err := svc.ListClusters(context.Background(), &pbv1.ListClustersRequest{})
	require.NoError(t, err)
	var found *pbv1.ClusterInfo
	for _, ci := range resp.Clusters {
		if ci.Context == clusterName {
			found = ci
			break
		}
	}
	require.NotNil(t, found, "the probed cluster must appear in ListClusters with a recorded verdict")
	assert.NotEqual(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, found.Status,
		"a self-killed probe would leave the cluster UNVERIFIED with no verdict; the eager probe must record a terminal status")
}
