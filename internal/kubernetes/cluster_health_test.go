package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// createTestClusterManager creates a ClusterManager for tests.
func createTestClusterManager(t *testing.T, clusters map[string]*Cluster) *ClusterManager {
	t.Helper()

	logger, err := logpkg.New(logpkg.DefaultConfig())
	require.NoError(t, err)

	cfg := &config.ClusterManagerConfig{
		ValidationInterval:       100 * time.Millisecond, // Fast interval for tests
		ValidationTimeout:        50 * time.Millisecond,
		ValidationWorkers:        2,
		InitialValidationWorkers: 2,
		DebounceInterval:         100 * time.Millisecond,
		RetryAttempts:            3,
		WatcherBufferSize:        10,
	}

	ctx, cancel := context.WithCancel(context.Background())

	cm := &ClusterManager{
		clusters:                   clusters,
		clustersMutex:              sync.RWMutex{},
		logger:                     logger,
		managerConfig:              cfg,
		ctx:                        ctx,
		cancel:                     cancel,
		healthValidatorDone:        make(chan struct{}),
		fileWatcherDone:            make(chan struct{}),
		initialValidationKick:      make(chan struct{}, 1), // both prod constructors set this
		watchers:                   make([]chan<- *pbv1.ClusterUpdate, 0),
		watchersMutex:              sync.RWMutex{},
		discoveryCache:             make(map[string]*DiscoveryCache),
		discoveryCacheMutex:        sync.RWMutex{},
		invalidationCallbacks:      make(map[string][]InvalidationCallback),
		invalidationCallbacksMutex: sync.RWMutex{},
		changeCh:                   make(chan struct{}, 1),
	}

	return cm
}

// mockCluster creates a mock cluster for tests.
func mockCluster(context string, status pbv1.ClusterStatus) *Cluster {
	return &Cluster{
		Context: context,
		Name:    "test-" + context,
		Server:  "https://" + context + ".example.com",
		Status:  status,
	}
}

func TestInitialValidation(t *testing.T) {
	t.Run("validates all clusters", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
			"cluster2": mockCluster("cluster2", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
			"cluster3": mockCluster("cluster3", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		}

		cm := createTestClusterManager(t, clusters)

		// The initial validation updates the statuses.
		// Since the clusters do not exist, all will be UNAVAILABLE
		ctx := context.Background()
		cm.validateAllClusters(ctx, cm.managerConfig.InitialValidationWorkers,
			pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

		// Check that the statuses were updated (not Unknown)
		cm.clustersMutex.RLock()
		defer cm.clustersMutex.RUnlock()

		for _, cluster := range cm.clusters {
			// In practice it will be UNAVAILABLE (mock clusters do not exist)
			assert.NotEqual(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, cluster.Status,
				"Cluster %s status should be updated", cluster.Context)
		}
	})

	t.Run("handles context cancellation", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		}

		cm := createTestClusterManager(t, clusters)

		// Cancel the context immediately
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		// Should finish quickly (no hang)
		done := make(chan struct{})
		go func() {
			cm.validateAllClusters(ctx, cm.managerConfig.InitialValidationWorkers,
				pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)
			close(done)
		}()

		select {
		case <-done:
			// OK, it finished
		case <-time.After(1 * time.Second):
			t.Fatal("validateAllClusters did not respect context cancellation")
		}
	})

	t.Run("updates cluster statuses", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
			"cluster2": mockCluster("cluster2", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		}

		cm := createTestClusterManager(t, clusters)
		ctx := context.Background()

		cm.validateAllClusters(ctx, cm.managerConfig.InitialValidationWorkers,
			pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

		// All statuses should be updated
		cm.clustersMutex.RLock()
		allUpdated := true
		for _, cluster := range cm.clusters {
			if cluster.Status == pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN {
				allUpdated = false
				break
			}
		}
		cm.clustersMutex.RUnlock()

		assert.True(t, allUpdated, "All cluster statuses should be updated")
	})
}

func TestStartHealthValidator(t *testing.T) {
	t.Run("runs periodic validation", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		}

		cm := createTestClusterManager(t, clusters)
		cm.managerConfig.ValidationInterval = 50 * time.Millisecond // Fast interval

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// Start the validator
		go cm.startHealthValidator(ctx)

		// Wait for several validation cycles
		time.Sleep(150 * time.Millisecond)

		// Cancel and check the graceful shutdown
		cancel()

		select {
		case <-cm.healthValidatorDone:
			// OK, it finished
		case <-time.After(200 * time.Millisecond):
			t.Fatal("Health validator did not stop gracefully")
		}
	})

	t.Run("stops on context cancellation", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		start := time.Now()
		cm.startHealthValidator(ctx)
		duration := time.Since(start)

		// Should finish in about 100ms (context timeout)
		assert.Less(t, duration, 200*time.Millisecond,
			"Health validator should stop quickly on context cancellation")
	})

	t.Run("closes done channel on exit", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Cancel immediately

		cm.startHealthValidator(ctx)

		// healthValidatorDone should be closed
		select {
		case <-cm.healthValidatorDone:
			// OK
		default:
			t.Fatal("healthValidatorDone channel should be closed")
		}
	})
}

// waitForFirstPass polls until a validation pass has completed (lastValidation is
// stamped only then), or the deadline passes.
func waitForFirstPass(cm *ClusterManager, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if _, last := cm.GetValidationState(); !last.IsZero() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, last := cm.GetValidationState()
	return !last.IsZero()
}

// TestStartHealthValidator_OnDemandInitialValidation covers this: on a desktop the
// first pass and the app window compete for the same cores and the pass wins, so the
// host that owns a UI decides when it runs. Everything here is about the FIRST pass;
// periodic ones are untouched.
func TestStartHealthValidator_OnDemandInitialValidation(t *testing.T) {
	t.Run("no pass until the host asks", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))
		cm.managerConfig.InitialValidationOnDemand = true
		cm.managerConfig.ValidationInterval = time.Hour // keep the backstop out of it

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go cm.startHealthValidator(ctx)

		time.Sleep(100 * time.Millisecond)
		if _, last := cm.GetValidationState(); !last.IsZero() {
			t.Fatalf("a pass ran without anyone asking — on-demand did nothing")
		}

		if kicked, _ := cm.KickInitialValidation(); !kicked {
			t.Fatalf("the first kick must be accepted while the pass is still pending")
		}
		if !waitForFirstPass(cm, 3*time.Second) {
			t.Fatalf("the kick must actually start the first pass")
		}
	})

	t.Run("the periodic tick is the backstop when nobody asks", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))
		cm.managerConfig.InitialValidationOnDemand = true
		cm.managerConfig.ValidationInterval = 80 * time.Millisecond

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go cm.startHealthValidator(ctx)

		// No kick at all. A host that never asks — an older frontend, a crash before
		// first paint, a headless embedder — must not be left unvalidated forever.
		if !waitForFirstPass(cm, 3*time.Second) {
			t.Fatalf("without a kick the periodic tick must still run the first pass")
		}
	})

	t.Run("a kick after the fact is a no-op", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))
		cm.managerConfig.InitialValidationOnDemand = true
		cm.managerConfig.ValidationInterval = time.Hour

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go cm.startHealthValidator(ctx)

		if kicked, _ := cm.KickInitialValidation(); !kicked {
			t.Fatalf("the first kick must be accepted")
		}
		if !waitForFirstPass(cm, 3*time.Second) {
			t.Fatalf("the kick must start the first pass")
		}
		// Once the pass has happened the caller must fall through to the ordinary
		// force-revalidate path instead of kicking a pass that no longer exists.
		if kicked, _ := cm.KickInitialValidation(); kicked {
			t.Errorf("KickInitialValidation must report false once the first pass is done")
		}
	})

	t.Run("with the mode off there is nothing to kick", func(t *testing.T) {
		// A ForceRevalidate racing the startup pass must keep answering the way it
		// always has, so the kick branch must not engage at all in the default mode.
		cm := createTestClusterManager(t, make(map[string]*Cluster))
		if kicked, _ := cm.KickInitialValidation(); kicked {
			t.Errorf("KickInitialValidation must report false when on-demand is off")
		}
	})

	t.Run("exec clusters are marked UNVERIFIED before any pass", func(t *testing.T) {
		// The reason this matters: markUnverifiedClusters is what keeps a sweep from
		// spawning an interactive plugin, and the periodic tick does NOT call it. If it
		// were deferred along with the first pass, the backstop tick would drive
		// interactive exec clusters through full validation and pop browser sign-in
		// windows at the user.
		cm := createTestClusterManager(t, map[string]*Cluster{
			"interactive-ctx": {ID: "interactive-ctx", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
		})
		cm.appConfig = &config.Config{Embedded: true} // defer-exec-auth-probe on
		cm.config = buildKubeconfigWithExec("interactive-ctx", "user-int")
		cm.managerConfig.InitialValidationOnDemand = true
		cm.managerConfig.ValidationInterval = time.Hour // no pass may run at all here

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go cm.startHealthValidator(ctx)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cm.clustersMutex.RLock()
			st := cm.clusters["interactive-ctx"].Status
			cm.clustersMutex.RUnlock()
			if st == pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED {
				// And nothing validated: the marking is not a side effect of a pass.
				if _, last := cm.GetValidationState(); !last.IsZero() {
					t.Errorf("no validation pass may have run in on-demand mode")
				}
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("interactive exec clusters must be marked UNVERIFIED at validator start, pass or no pass")
	})
}

func TestValidateAllClusters(t *testing.T) {
	t.Run("validates all clusters with bounded parallelism", func(t *testing.T) {
		// Create several clusters
		clusters := make(map[string]*Cluster)
		numClusters := 10
		for i := 0; i < numClusters; i++ {
			contextName := fmt.Sprintf("cluster%d", i)
			clusters[contextName] = mockCluster(contextName, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN)
		}

		cm := createTestClusterManager(t, clusters)

		ctx := context.Background()
		start := time.Now()
		cm.validateAllClusters(ctx, 3, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC) // Limit the workers
		duration := time.Since(start)

		t.Logf("Validated %d clusters in %v", numClusters, duration)

		// Check that the validation finished
		// All clusters should have an updated status
		cm.clustersMutex.RLock()
		defer cm.clustersMutex.RUnlock()

		for _, cluster := range cm.clusters {
			assert.NotEqual(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, cluster.Status,
				"Cluster %s should have updated status", cluster.Context)
		}
	})

	t.Run("handles empty cluster list", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))

		ctx := context.Background()
		// Must not panic
		cm.validateAllClusters(ctx, 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
	})

	t.Run("respects context cancellation", func(t *testing.T) {
		clusters := make(map[string]*Cluster)
		for i := 0; i < 5; i++ {
			contextName := fmt.Sprintf("cluster%d", i)
			clusters[contextName] = mockCluster(contextName, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN)
		}

		cm := createTestClusterManager(t, clusters)

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Cancel immediately

		start := time.Now()
		cm.validateAllClusters(ctx, 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		duration := time.Since(start)

		// Should finish quickly
		assert.Less(t, duration, 500*time.Millisecond,
			"validateAllClusters should return quickly on context cancellation")
	})
}

func TestProcessValidationResult(t *testing.T) {
	t.Run("updates status on validation success", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		// Validation succeeded (err = nil) → AVAILABLE
		cm.processValidationResult("cluster1", nil, false)

		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		reason := cm.clusters["cluster1"].Reason
		cm.clustersMutex.RUnlock()

		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
			"Status should be AVAILABLE after successful validation")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
			"healthy cluster must carry no reason")
	})

	t.Run("updates status on validation failure", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		// Validation failed (err != nil) → UNAVAILABLE
		cm.processValidationResult("cluster1", fmt.Errorf("connection failed"), false)

		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()

		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
			"Status should be UNAVAILABLE after failed validation")
	})

	t.Run("handles non-existent cluster", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))

		// Must not panic
		cm.processValidationResult("non-existent", nil, false)
	})

	t.Run("detects status change", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		// First call: UNAVAILABLE → AVAILABLE (a change)
		cm.processValidationResult("cluster1", nil, false)

		cm.clustersMutex.RLock()
		firstStatus := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()

		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, firstStatus)

		// Second call: AVAILABLE → AVAILABLE (no change)
		cm.processValidationResult("cluster1", nil, false)

		cm.clustersMutex.RLock()
		secondStatus := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()

		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, secondStatus)
	})

	t.Run("suppressNotification prevents notification", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		// Setup watcher to count notifications
		watcherCh := make(chan *pbv1.ClusterUpdate, 10)
		cm.RegisterWatcher(watcherCh)
		defer cm.UnregisterWatcher(watcherCh)

		// Call with suppressNotification=true
		cm.processValidationResult("cluster1", nil, true) // suppress

		// Status should be updated
		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status)

		// But no notification should be sent
		select {
		case update := <-watcherCh:
			t.Errorf("Expected no notification when suppressed, got: %v", update)
		default:
			// Expected: no notification
		}

		// Now call without suppression - should notify
		cm.clusters["cluster1"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY // reset
		cm.processValidationResult("cluster1", nil, false)                           // don't suppress

		select {
		case update := <-watcherCh:
			assert.Equal(t, pbv1.ClusterUpdate_MODIFIED, update.Action)
			assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY, update.ChangeType)
		default:
			t.Error("Expected notification when not suppressed")
		}
	})

	t.Run("persistent unhealthy re-notification", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		watcherCh := make(chan *pbv1.ClusterUpdate, 10)
		cm.RegisterWatcher(watcherCh)
		defer cm.UnregisterWatcher(watcherCh)

		// UNHEALTHY → UNHEALTHY: must send a re-notification
		cm.processValidationResult("cluster1", fmt.Errorf("still broken"), false)

		select {
		case update := <-watcherCh:
			assert.Equal(t, pbv1.ClusterUpdate_MODIFIED, update.Action)
			assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY, update.ChangeType)
			assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, update.Cluster.Status)
		default:
			t.Error("Expected re-notification for persistent UNHEALTHY cluster")
		}
	})

	t.Run("healthy no spam", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		watcherCh := make(chan *pbv1.ClusterUpdate, 10)
		cm.RegisterWatcher(watcherCh)
		defer cm.UnregisterWatcher(watcherCh)

		// HEALTHY → HEALTHY: must NOT send a notification
		cm.processValidationResult("cluster1", nil, false)

		select {
		case update := <-watcherCh:
			t.Errorf("Expected no notification for persistent HEALTHY, got: %v", update)
		default:
			// Expected: no notification
		}
	})

	t.Run("persistent unhealthy updates last_check", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		watcherCh := make(chan *pbv1.ClusterUpdate, 10)
		cm.RegisterWatcher(watcherCh)
		defer cm.UnregisterWatcher(watcherCh)

		// First call
		cm.processValidationResult("cluster1", fmt.Errorf("error one"), false)

		var firstUpdate *pbv1.ClusterUpdate
		select {
		case firstUpdate = <-watcherCh:
			assert.Equal(t, "error one", firstUpdate.Cluster.ErrorMessage)
		default:
			t.Fatal("Expected first re-notification")
		}

		// Pause so last_check differs
		time.Sleep(10 * time.Millisecond)

		// Second call with a different error
		cm.processValidationResult("cluster1", fmt.Errorf("error two"), false)

		var secondUpdate *pbv1.ClusterUpdate
		select {
		case secondUpdate = <-watcherCh:
			assert.Equal(t, "error two", secondUpdate.Cluster.ErrorMessage)
		default:
			t.Fatal("Expected second re-notification")
		}

		// last_check should be updated
		assert.True(t, secondUpdate.Cluster.LastCheck.AsTime().After(firstUpdate.Cluster.LastCheck.AsTime()),
			"Second notification should have later last_check")
	})

	t.Run("persistent unhealthy suppress notification", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
		}

		cm := createTestClusterManager(t, clusters)

		watcherCh := make(chan *pbv1.ClusterUpdate, 10)
		cm.RegisterWatcher(watcherCh)
		defer cm.UnregisterWatcher(watcherCh)

		// UNHEALTHY → UNHEALTHY with suppress: the status is updated, but no notification is sent
		cm.processValidationResult("cluster1", fmt.Errorf("still broken"), true)

		// The status and error_message should be updated
		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		errMsg := cm.clusters["cluster1"].ErrorMessage
		cm.clustersMutex.RUnlock()

		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status)
		assert.Equal(t, "still broken", errMsg)

		// But no notification should be sent
		select {
		case update := <-watcherCh:
			t.Errorf("Expected no notification when suppressed, got: %v", update)
		default:
			// Expected: no notification
		}
	})

	// --- error classification ---

	t.Run("context.Canceled is transient — status unchanged", func(t *testing.T) {
		// A HEALTHY cluster whose validation is cancelled (probe cancel OR
		// engine Shutdown / CM teardown) must NOT flip UNHEALTHY.
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)

		cm.processValidationResult("cluster1", fmt.Errorf("probe aborted: %w", context.Canceled), false)

		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
			"context.Canceled must be transient — HEALTHY status preserved")
	})

	t.Run("engine Shutdown (ErrCancelled+Canceled) is transient", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)

		// Engine Shutdown maps to errors.Join(ErrCancelled, context.Canceled).
		shutdownErr := errors.Join(execauth.ErrCancelled, context.Canceled)
		cm.processValidationResult("cluster1", shutdownErr, false)

		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
			"engine Shutdown cancel must be transient — not a health signal")
	})

	// With the bare-DeadlineExceeded → NEEDS_AUTH arm removed, a
	// GENUINE interactive timeout-kill must STILL converge on NEEDS_AUTH — via the
	// realistic engine-marker → MapAuthFailure path (c) → errSignInExpired sentinel
	// flow, NOT a bare deadline. Drive that flow end-to-end through the funnel.
	t.Run("genuine timeout-kill (engine marker → sentinel) → UNHEALTHY + NEEDS_AUTH (keeper via realistic marker path)", func(t *testing.T) {
		const id = "cluster1"
		// REAL engine with the per-cluster timeout-kill marker ARMED for id.
		cm := newTestCMWithArmedKill(t, id)
		cm.clusters = map[string]*Cluster{id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)}

		// The kill surfaces as a bare timeout-kill error with NO connectivity wording;
		// MapAuthFailure clause (c) joins errSignInExpired because the marker is armed
		// (consume-on-read).
		//
		// ⚠️ CORRECTNESS: the kill error MUST NOT be (or wrap)
		// context.DeadlineExceeded. context.DeadlineExceeded implements net.Error with
		// Timeout()==true, so isConnectivityError (cluster_client.go:118-121) returns true
		// → MapAuthFailure's Option-X connectivity short-circuit (cluster_client.go:88-97)
		// fires, DRAINS the marker, and returns the error UNCHANGED → IsSignInExpired==false,
		// clause (c) never runs, and this assertion would FAIL. This is exactly what the
		// branch test TestMapAuthFailure_ConnectivityErrorIsNotSignInExpired/net_error_timeout
		// pins. To reach clause (c) the error must be a sentinel-less, NON-net.Error error
		// with no connectivity substring — the proven branch pattern used by that file's
		// `bare_timeout_kill_no_connectivity_still_signin` subcase
		// (map_auth_failure_test.go:122-128).
		killErr := errors.New("context deadline exceeded")
		mapped := cm.MapAuthFailure(killErr, id)
		require.True(t, IsSignInExpired(mapped),
			"armed timeout-kill with no connectivity wording must map to errSignInExpired (clause c)")

		cm.processValidationResult(id, mapped, false)

		cm.clustersMutex.RLock()
		status := cm.clusters[id].Status
		errMsg := cm.clusters[id].ErrorMessage
		reason := cm.clusters[id].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
			"genuine timeout-kill (sentinel) must mark UNHEALTHY")
		assert.Equal(t, signInExpiredMessage, errMsg,
			"sentinel must carry the user-actionable sign-in message")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason,
			"genuine timeout-kill must STILL set reason=NEEDS_AUTH via the sentinel keeper path")
	})

	// A sentinel-less BARE deadline (no armed marker, no connectivity
	// wording, no 401/403) now reds by connectivity for a non-Silent cluster — the
	// bare-deadline → NEEDS_AUTH belt-and-braces is gone.
	t.Run("bare DeadlineExceeded (no sentinel) → UNHEALTHY + UNSPECIFIED (red-by-connectivity)", func(t *testing.T) {
		const id = "cluster1"
		clusters := map[string]*Cluster{id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)}
		cm := createTestClusterManager(t, clusters)

		cm.processValidationResult(id, context.DeadlineExceeded, false)

		cm.clustersMutex.RLock()
		status := cm.clusters[id].Status
		reason := cm.clusters[id].Reason
		errMsg := cm.clusters[id].ErrorMessage
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
			"bare deadline must red by connectivity (UNHEALTHY)")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
			"bare deadline reason must be UNSPECIFIED (no longer NEEDS_AUTH)")
		assert.NotEqual(t, signInExpiredMessage, errMsg,
			"bare deadline ErrorMessage must be the raw connectivity error, not signInExpiredMessage")
	})

	// The engine timeout-kill no longer surfaces
	// DeadlineExceeded (the fork rebuilds the SIGKILLed plugin error into a plain
	// string). ValidateClusterHealth joins errSignInExpired when the per-cluster
	// marker fired; processValidationResult must flip UNHEALTHY+signInExpired on
	// that sentinel (surviving the %w wrap).
	t.Run("errSignInExpired sentinel (timeout-kill marker) → UNHEALTHY with sign-in message", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)

		// Shape produced by ValidateClusterHealth on a timeout-kill marker hit:
		// fmt.Errorf("... sign-in expired: %w", errors.Join(errSignInExpired, raw)).
		raw := fmt.Errorf("getting credentials: exec: executable failed with exit code -1")
		wrapped := fmt.Errorf("cluster %q sign-in expired: %w", "cluster1", errors.Join(errSignInExpired, raw))
		cm.processValidationResult("cluster1", wrapped, false)

		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		errMsg := cm.clusters["cluster1"].ErrorMessage
		reason := cm.clusters["cluster1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
			"errSignInExpired sentinel must mark UNHEALTHY")
		assert.Equal(t, signInExpiredMessage, errMsg,
			"errSignInExpired must carry the user-actionable sign-in message (survives %w wrap)")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason,
			"errSignInExpired sentinel must set reason=NEEDS_AUTH")
	})

	// A native kube-API 401 (the plugin succeeded but the token
	// was rejected) is an apierrors.StatusError → IsUnauthorized → sign-in message.
	t.Run("native 401 (apierrors.IsUnauthorized) → UNHEALTHY with sign-in message", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)

		unauthorized := apierrors.NewUnauthorized("token rejected")
		cm.processValidationResult("cluster1", fmt.Errorf("cluster %q is unavailable: %w", "cluster1", unauthorized), false)

		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		errMsg := cm.clusters["cluster1"].ErrorMessage
		reason := cm.clusters["cluster1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
			"native 401 must mark UNHEALTHY")
		assert.Equal(t, signInExpiredMessage, errMsg,
			"IsUnauthorized must carry the sign-in message (belt-and-braces apierror arm)")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason,
			"native 401 must set reason=NEEDS_AUTH")
	})

	// A plain runtime error (not a sign-in shape) keeps the RAW message.
	t.Run("plain runtime error → UNHEALTHY with raw message (not sign-in)", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)

		cm.processValidationResult("cluster1", fmt.Errorf("connection refused"), false)

		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		errMsg := cm.clusters["cluster1"].ErrorMessage
		reason := cm.clusters["cluster1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status, "plain error → UNHEALTHY")
		assert.Equal(t, "connection refused", errMsg, "plain error must keep its raw message (not sign-in)")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
			"a plain (non-sign-in) failure must leave reason UNSPECIFIED")
	})

	// The typed reason must reach the live UI through the WatchClusters
	// stream — i.e. survive processValidationResult → mapClusterToProto → the
	// emitted ClusterUpdate. Deterministic end-to-end coverage of the stream path.
	t.Run("stream ClusterUpdate carries reason=NEEDS_AUTH on sign-in expiry", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)

		watcherCh := make(chan *pbv1.ClusterUpdate, 10)
		cm.RegisterWatcher(watcherCh)
		defer cm.UnregisterWatcher(watcherCh)

		// NEEDS_AUTH comes from the errSignInExpired sentinel (the genuine
		// keeper path), NOT a bare DeadlineExceeded (whose NEEDS_AUTH arm was removed).
		killErr := fmt.Errorf("cluster %q sign-in expired: %w", "cluster1", errors.Join(errSignInExpired, fmt.Errorf("raw")))
		cm.processValidationResult("cluster1", killErr, false)

		select {
		case update := <-watcherCh:
			assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, update.Cluster.Status)
			assert.Equal(t, signInExpiredMessage, update.Cluster.ErrorMessage)
			assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, update.Cluster.Reason,
				"streamed Cluster.reason must be NEEDS_AUTH so the UI renders gray need-auth")
		default:
			t.Fatal("Expected a MODIFIED notification on sign-in expiry")
		}
	})

	// A successful re-validation (e.g. ProbeCluster success) must auto-clear
	// the reason back to UNSPECIFIED — reason is orthogonal but tracks the verdict.
	t.Run("reason clears to UNSPECIFIED on HEALTHY re-sync", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)

		// NEEDS_AUTH precondition via the errSignInExpired sentinel (genuine keeper
		// path), NOT a bare DeadlineExceeded (whose NEEDS_AUTH arm was removed).
		killErr := fmt.Errorf("cluster %q sign-in expired: %w", "cluster1", errors.Join(errSignInExpired, fmt.Errorf("raw")))
		cm.processValidationResult("cluster1", killErr, false)
		cm.clustersMutex.RLock()
		reasonAfterFail := cm.clusters["cluster1"].Reason
		cm.clustersMutex.RUnlock()
		require.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reasonAfterFail,
			"precondition: sign-in expiry sets NEEDS_AUTH")

		cm.processValidationResult("cluster1", nil, false)
		cm.clustersMutex.RLock()
		status := cm.clusters["cluster1"].Status
		reasonAfterOK := cm.clusters["cluster1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status)
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reasonAfterOK,
			"a HEALTHY re-sync must clear reason back to UNSPECIFIED")
	})
}

// TestProcessValidationResult_SilentDeadlineIsConnectivityNotNeedsAuth pins that the central status-projection funnel must NOT stamp NEEDS_AUTH for a
// SILENT cluster on a BARE context.DeadlineExceeded (no auth sentinel). It reds by
// connectivity (UNHEALTHY, reason UNSPECIFIED, raw message) — NOT needs-auth.
// Cross-platform (no build tag / no skipOnWindows — covers Windows too).
func TestProcessValidationResult_SilentDeadlineIsConnectivityNotNeedsAuth(t *testing.T) {
	const id = "silent-cluster"
	clusters := map[string]*Cluster{
		id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	// Silent KUBECONFIG (shared builder) so cm.IsSilentClass(id)==true.
	writeSilentExecKubeconfigShared(t, id, "https://10.255.255.1:443")

	cm.processValidationResult(id, context.DeadlineExceeded, false)

	cm.clustersMutex.RLock()
	status, reason, msg := cm.clusters[id].Status, cm.clusters[id].Reason, cm.clusters[id].ErrorMessage
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
		"Silent deadline must red by connectivity (UNHEALTHY)")
	assert.NotEqual(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason,
		"Silent deadline must NOT stamp NEEDS_AUTH — the gate suppresses it (reason stays UNSPECIFIED)")
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
		"Silent deadline reason must be UNSPECIFIED (connectivity)")
	assert.NotEqual(t, signInExpiredMessage, msg,
		"Silent deadline ErrorMessage must be the raw connectivity error, not signInExpiredMessage")
}

// TestProcessValidationResult_NonSilentDeadlineIsConnectivityNotNeedsAuth is the
// inverted contract: an Interactive (and separately Unknown) cluster on a bare
// DeadlineExceeded reds BY CONNECTIVITY (UNHEALTHY / UNSPECIFIED), NOT NEEDS_AUTH.
// There is no bare-deadline belt-and-braces; genuine auth-kills converge on
// NEEDS_AUTH via the errSignInExpired sentinel (see the marker-path test), not a
// bare deadline.
func TestProcessValidationResult_NonSilentDeadlineIsConnectivityNotNeedsAuth(t *testing.T) {
	cases := []struct {
		name  string
		write func(t *testing.T, ctx, server string) string
	}{
		{"interactive", writeInteractiveExecKubeconfigShared},
		{"unknown", writeUnknownExecKubeconfigShared},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const id = "non-silent-cluster"
			clusters := map[string]*Cluster{
				id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
			}
			cm := createTestClusterManager(t, clusters)
			tc.write(t, id, "https://10.255.255.1:443")

			cm.processValidationResult(id, context.DeadlineExceeded, false)

			cm.clustersMutex.RLock()
			reason := cm.clusters[id].Reason
			cm.clustersMutex.RUnlock()
			assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
				"%s bare deadline must red by connectivity (UNSPECIFIED), NOT NEEDS_AUTH (no belt-and-braces)", tc.name)
		})
	}
}

// TestProcessValidationResult_GenuineAuthSignalNeedsAuthAnyClass proves the
// explicit-auth disjuncts stay UNGATED: a genuine errSignInExpired sentinel (and
// separately a 401 / 403 apierror) → NEEDS_AUTH even on a Silent cluster (do-not-weaken
// genuine-auth detection).
func TestProcessValidationResult_GenuineAuthSignalNeedsAuthAnyClass(t *testing.T) {
	const id = "silent-cluster"
	cases := []struct {
		name string
		err  error
	}{
		{"errSignInExpired_sentinel", fmt.Errorf("cluster %q sign-in expired: %w", id, errors.Join(errSignInExpired, fmt.Errorf("raw")))},
		{"native_401", fmt.Errorf("unavailable: %w", apierrors.NewUnauthorized("token rejected"))},
		{"native_403", fmt.Errorf("unavailable: %w", apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "x", fmt.Errorf("denied")))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clusters := map[string]*Cluster{
				id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
			}
			cm := createTestClusterManager(t, clusters)
			// Silent KUBECONFIG: prove the explicit-auth disjuncts are NOT gated even for Silent.
			writeSilentExecKubeconfigShared(t, id, "https://10.255.255.1:443")

			cm.processValidationResult(id, tc.err, false)

			cm.clustersMutex.RLock()
			reason := cm.clusters[id].Reason
			cm.clustersMutex.RUnlock()
			assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason,
				"%s must map NEEDS_AUTH for ANY class incl. Silent (explicit-auth disjuncts ungated)", tc.name)
		})
	}
}

// TestProcessValidationResult_StaticCred401IsNotNeedsAuth is the core regression
// guard for the static-cred fix. A POSITIVELY-static cluster
// (client-cert or static bearer-token — no exec, no OIDC auth-provider) that the
// server rejects must red by CREDENTIALS, NOT by needs-auth: status UNHEALTHY,
// reason UNSPECIFIED (so the frontend shows no "needs sign-in" banner and no dead
// Reconnect button), and the REAL error surfaces (not the generic signInExpiredMessage).
// Covers every auth-shaped failure shape across both static credential kinds.
func TestProcessValidationResult_StaticCred401IsNotNeedsAuth(t *testing.T) {
	const id = "static-cluster"
	writers := []struct {
		name  string
		write func(t *testing.T, ctx, server string) string
	}{
		{"client_cert", writeClientCertKubeconfigShared},
		{"static_token", writeTokenKubeconfigShared},
	}
	unauthorized := apierrors.NewUnauthorized("the server has asked for the client to provide credentials")
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "x", fmt.Errorf("denied"))
	errCases := []struct {
		name string
		err  error
	}{
		{"native_401", fmt.Errorf("cluster %q is unavailable: %w", id, unauthorized)},
		{"native_403", fmt.Errorf("cluster %q is unavailable: %w", id, forbidden)},
		{"errSignInExpired_sentinel", fmt.Errorf("sign-in expired: %w", errors.Join(errSignInExpired, fmt.Errorf("raw")))},
		{"deadline", fmt.Errorf("probe: %w", context.DeadlineExceeded)},
	}
	for _, w := range writers {
		for _, ec := range errCases {
			t.Run(w.name+"/"+ec.name, func(t *testing.T) {
				clusters := map[string]*Cluster{
					id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
				}
				cm := createTestClusterManager(t, clusters)
				w.write(t, id, "https://10.255.255.1:443")

				cm.processValidationResult(id, ec.err, false)

				cm.clustersMutex.RLock()
				status := cm.clusters[id].Status
				reason := cm.clusters[id].Reason
				msg := cm.clusters[id].ErrorMessage
				cm.clustersMutex.RUnlock()

				assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
					"static-cred rejection must still be UNHEALTHY")
				assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
					"static cred (no exec / no auth-provider) must NOT be NEEDS_AUTH — there is no in-app re-auth")
				assert.Equal(t, ec.err.Error(), msg,
					"the real error must surface, not the generic signInExpiredMessage")
				assert.NotEqual(t, signInExpiredMessage, msg)
			})
		}
	}
}

// TestProcessValidationResult_OIDCAuthProvider401StillNeedsAuth guards the deferred
// decision: an `auth-provider: oidc` cluster IS app-driven (AuthProvider != nil →
// isStaticCredCluster false), so a genuine 401 STILL maps to NEEDS_AUTH (unchanged).
func TestProcessValidationResult_OIDCAuthProvider401StillNeedsAuth(t *testing.T) {
	const id = "oidc-provider-cluster"
	clusters := map[string]*Cluster{
		id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	writeOIDCAuthProviderKubeconfigShared(t, id, "https://10.255.255.1:443")

	unauthorized := apierrors.NewUnauthorized("token rejected")
	cm.processValidationResult(id, fmt.Errorf("unavailable: %w", unauthorized), false)

	cm.clustersMutex.RLock()
	reason := cm.clusters[id].Reason
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason,
		"auth-provider:oidc is app-driven (AuthProvider != nil) → 401 still NEEDS_AUTH (deferred decision)")
}

// TestProcessValidationResult_OIDCAuthProviderDeadlineIsConnectivity is the literal
// regression pin: an `auth-provider: oidc` cluster (AuthProvider != nil,
// ExecProvider == nil) on a BARE network DeadlineExceeded — no 401/403, no sentinel —
// must red BY CONNECTIVITY (UNHEALTHY / UNSPECIFIED / raw message), NOT NEEDS_AUTH.
// It used to hit the (deadline && !isSilent) arm and false-flag
// NEEDS_AUTH (the reconnect-then-silently-dies smoke defect). A genuine 401 still
// maps to NEEDS_AUTH — guarded by OIDCAuthProvider401StillNeedsAuth above.
func TestProcessValidationResult_OIDCAuthProviderDeadlineIsConnectivity(t *testing.T) {
	const id = "oidc-provider-cluster"
	clusters := map[string]*Cluster{
		id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	writeOIDCAuthProviderKubeconfigShared(t, id, "https://10.255.255.1:443")

	cm.processValidationResult(id, context.DeadlineExceeded, false)

	cm.clustersMutex.RLock()
	status := cm.clusters[id].Status
	reason := cm.clusters[id].Reason
	msg := cm.clusters[id].ErrorMessage
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
		"OIDC auth-provider bare deadline must be UNHEALTHY")
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
		"OIDC auth-provider bare deadline must red by connectivity (UNSPECIFIED), NOT NEEDS_AUTH")
	assert.NotEqual(t, signInExpiredMessage, msg,
		"OIDC auth-provider bare deadline must surface the raw connectivity error, not signInExpiredMessage")
}

func TestHealthValidatorIntegration(t *testing.T) {
	t.Run("full lifecycle start and stop", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
			"cluster2": mockCluster("cluster2", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		}

		cm := createTestClusterManager(t, clusters)
		cm.managerConfig.ValidationInterval = 50 * time.Millisecond

		// Start
		err := cm.Start(cm.ctx)
		require.NoError(t, err)

		// Every status is a verdict of the running validator...
		require.Eventually(t, func() bool {
			cm.clustersMutex.RLock()
			defer cm.clustersMutex.RUnlock()
			for _, cluster := range cm.clusters {
				if cluster.Status == pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN {
					return false
				}
			}
			return true
		}, 5*time.Second, 10*time.Millisecond, "statuses are updated after Start")

		// ...and goes with it: nobody refreshes it after Stop.
		err = cm.Stop()
		require.NoError(t, err)

		cm.clustersMutex.RLock()
		defer cm.clustersMutex.RUnlock()

		for _, cluster := range cm.clusters {
			assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, cluster.Status,
				"Cluster %s status is reset when the validator stops", cluster.Context)
			assert.Empty(t, cluster.ErrorMessage)
		}
	})

	t.Run("stop waits for validator to complete", func(t *testing.T) {
		cm := createTestClusterManager(t, make(map[string]*Cluster))
		cm.managerConfig.ValidationInterval = 50 * time.Millisecond

		err := cm.Start(cm.ctx)
		require.NoError(t, err)

		// Stop should wait for the validator to finish
		start := time.Now()
		err = cm.Stop()
		duration := time.Since(start)

		require.NoError(t, err)

		// Stop should finish quickly (< 200ms)
		assert.Less(t, duration, 200*time.Millisecond,
			"Stop should complete quickly")
	})
}

// TestUpdateDiscoveryCache_ErrorIsolation checks that Discovery errors do not affect the health status.
//
// Discovery integration in the health validator.
func TestUpdateDiscoveryCache_ErrorIsolation(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"test-cluster": {
			ID:      "test-cluster",
			Name:    "test",
			Context: "test-cluster",
			Status:  pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
	})

	// Test: updateDiscoveryCache with a non-existent cluster.
	// The function must NOT panic (graceful error handling)
	ctx := context.Background()
	cm.updateDiscoveryCache(ctx, "non-existent-cluster")

	// Check that the Discovery cache was created (lazy initialization)
	cache := cm.GetOrCreateDiscoveryCache("non-existent-cluster")
	assert.NotNil(t, cache, "Discovery cache should be created")
	assert.True(t, cache.IsEmpty(), "Discovery cache should be empty (update failed)")
}

// TestHealthValidation_UsesBackgroundIntent is the unit guard that:
// updateDiscoveryCache + ValidateClusterHealth migrated to ExecIntentBackground —
// a background health/discovery tick must NEVER open a browser on a LikelyInteractive
// (or Unknown) cluster. The gate is the decision site: ExecIntentBackground must map
// to interactive=false for ALL exec classes (no browser), whereas ExecIntentUser would
// map LikelyInteractive/Unknown to interactive=true (a browser) — which is exactly the
// User intent the health path must NOT use. This pins the hinge: the health path's
// intent is Background, never User.
func TestHealthValidation_UsesBackgroundIntent(t *testing.T) {
	cm := newBypassTestCM(t) // carries a real engine (gateForIntent reads InCooldown)

	classes := map[string]*clientcmdapi.ExecConfig{
		"silent":            silentExecProvider(),
		"likelyinteractive": interactiveExecProvider(),
		"unknown":           unknownExecProvider(),
	}

	for name, exec := range classes {
		// Background intent (the migrated health/discovery path) → NEVER interactive,
		// for EVERY class. A background tick on a LikelyInteractive/Unknown cluster
		// must not pop a browser.
		bgInteractive := cm.gateForIntent("health-"+name, exec, ExecIntentBackground).interactive
		require.False(t, bgInteractive,
			"health-path ExecIntentBackground must be non-interactive (no browser) for class %q", name)
	}

	// Contrast: ExecIntentUser WOULD let a LikelyInteractive cluster open a browser —
	// proving Background (not User) is the correct, browser-safe health-path intent.
	userInteractive := cm.gateForIntent("health-user-contrast", interactiveExecProvider(), ExecIntentUser).interactive
	require.True(t, userInteractive,
		"ExecIntentUser is interactive for LikelyInteractive — exactly the browser the health path must avoid by using Background")
}

// TestUpdateDiscoveryCache_CacheCreation tests the creation of the Discovery cache.
func TestUpdateDiscoveryCache_CacheCreation(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"test-cluster": {
			ID:      "test-cluster",
			Name:    "test",
			Context: "test-cluster",
			Status:  pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
	})

	// Check that the Discovery cache does NOT exist before the call
	cm.discoveryCacheMutex.RLock()
	_, exists := cm.discoveryCache["test-cluster"]
	cm.discoveryCacheMutex.RUnlock()
	assert.False(t, exists, "Discovery cache should not exist initially")

	// Call updateDiscoveryCache (it errors because there is no real cluster)
	ctx := context.Background()
	cm.updateDiscoveryCache(ctx, "test-cluster")

	// Check that the Discovery cache was created (via GetOrCreateDiscoveryCache)
	cache := cm.GetOrCreateDiscoveryCache("test-cluster")
	assert.NotNil(t, cache, "Discovery cache should be created")

	// Check that the notifier was created too (lazy creation in GetOrCreateDiscoveryCache)
	notifier := cache.GetNotifier()
	assert.NotNil(t, notifier, "Notifier should be created")
}

// recordingValidator is a concurrency-safe recorder for the validateClusterFn
// seam — workers run in parallel, so the validated-IDs set must be guarded.
type recordingValidator struct {
	mu  sync.Mutex
	ids map[string]struct{}
}

func newRecordingValidator() *recordingValidator {
	return &recordingValidator{ids: make(map[string]struct{})}
}

func (r *recordingValidator) fn(_ context.Context, clusterID string) error {
	r.mu.Lock()
	r.ids[clusterID] = struct{}{}
	r.mu.Unlock()
	return nil
}

func (r *recordingValidator) validated(clusterID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.ids[clusterID]
	return ok
}

// TestValidateAllClusters_SkipsInteractive verifies that a
// cluster whose kubeconfig user has a LikelyInteractive exec plugin is NEVER
// dispatched to a validation worker, regardless of its status, while a Silent
// (non-interactive) cluster IS validated. The interactive cluster re-enters
// only via an explicit ProbeCluster RPC, not through periodic/force-all.
func TestValidateAllClusters_SkipsInteractive(t *testing.T) {
	statuses := []pbv1.ClusterStatus{
		pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY,
		pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
	}

	for _, status := range statuses {
		t.Run(status.String(), func(t *testing.T) {
			// Map keys MUST equal the kubeconfig context names (that key is what
			// clusterRequiresInteractiveAuth looks up).
			clusters := map[string]*Cluster{
				"interactive-ctx": {ID: "interactive-ctx", Name: "interactive", Context: "interactive-ctx", Status: status},
				"silent-ctx":      {ID: "silent-ctx", Name: "silent", Context: "silent-ctx", Status: status},
			}
			cm := createTestClusterManager(t, clusters)

			// Build a kubeconfig with one LikelyInteractive user (kubelogin
			// --login=interactive) and one Silent user (aws eks get-token).
			cm.config = &clientcmdapi.Config{
				Contexts: map[string]*clientcmdapi.Context{
					"interactive-ctx": {AuthInfo: "interactive-user", Cluster: "c1"},
					"silent-ctx":      {AuthInfo: "silent-user", Cluster: "c2"},
				},
				AuthInfos: map[string]*clientcmdapi.AuthInfo{
					"interactive-user": {Exec: &clientcmdapi.ExecConfig{
						Command:    "kubelogin",
						Args:       []string{"--login=interactive"},
						APIVersion: "client.authentication.k8s.io/v1",
					}},
					"silent-user": {Exec: &clientcmdapi.ExecConfig{
						Command:    "aws",
						Args:       []string{"eks", "get-token", "--cluster-name", "prod"},
						APIVersion: "client.authentication.k8s.io/v1",
					}},
				},
			}

			rec := newRecordingValidator()
			cm.validateClusterFn = rec.fn

			cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

			assert.False(t, rec.validated("interactive-ctx"),
				"LikelyInteractive cluster must NOT be validated in periodic/force-all")
			assert.True(t, rec.validated("silent-ctx"),
				"Silent (non-interactive) cluster must be validated")
		})
	}
}

// TestValidateAllClusters_HardTimeoutClearsGate verifies the liveness
// guarantee: when a validation worker blocks forever, the outer hard-timeout
// fires, validateAllClusters returns (abandoning the worker), and the simulated
// periodic gate (validatingNow) is released so the NEXT pass is not wedged.
//
// Intentional bounded goroutine leak: the hung worker is unblocked in
// t.Cleanup. No goleak assertion here (package internal/kubernetes has none).
func TestValidateAllClusters_HardTimeoutClearsGate(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	// MUST set the hard-timeout explicitly — createTestClusterManager leaves it
	// 0, which the <=0 disable-guard would treat as "no hard timeout".
	cm.managerConfig.ValidationHardTimeout = 50 * time.Millisecond
	// Keep per-worker timeout large so the WORKER does not self-cancel before
	// the hard-timeout fires (we want the hard-timeout to be what unblocks us).
	cm.managerConfig.ValidationTimeout = 10 * time.Second

	block := make(chan struct{})
	t.Cleanup(func() { close(block) }) // unblock the abandoned worker at test end
	cm.validateClusterFn = func(ctx context.Context, _ string) error {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil
	}

	// Simulate the periodic gate exactly as startHealthValidator does.
	require.True(t, cm.validatingNow.CompareAndSwap(false, true), "gate must be free initially")

	done := make(chan struct{})
	start := time.Now()
	go func() {
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		cm.validatingNow.Store(false) // caller releases the gate (periodic :119)
		close(done)
	}()

	select {
	case <-done:
		require.Less(t, time.Since(start), 1*time.Second,
			"validateAllClusters must return shortly after the hard-timeout, not block on the hung worker")
	case <-time.After(2 * time.Second):
		t.Fatal("validateAllClusters did not return after hard-timeout — gate would be wedged")
	}

	// The next tick must be able to acquire the gate again.
	require.True(t, cm.validatingNow.CompareAndSwap(false, true),
		"gate must be released after the hard-timeout so the next pass proceeds")
	cm.validatingNow.Store(false)
}

// TestProcessValidationResultGen_DropsStale verifies the generation guard:
// a write tagged with an older generation (an abandoned worker returning after
// a newer pass started) is dropped, while a write tagged with the current
// generation is applied.
func TestProcessValidationResultGen_DropsStale(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	staleGen := cm.validationGen.Add(1)   // capture gen N
	currentGen := cm.validationGen.Add(1) // pass N+1 starts → current gen

	// Stale write (gen N) must be dropped — status stays HEALTHY.
	cm.processValidationResultGen("cluster1", assertErr("stale verdict"), false, staleGen)
	cm.clustersMutex.RLock()
	statusAfterStale := cm.clusters["cluster1"].Status
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, statusAfterStale,
		"stale-generation write must NOT change cluster status")

	// Current write (gen N+1) must be applied — status flips to UNHEALTHY.
	cm.processValidationResultGen("cluster1", assertErr("fresh verdict"), false, currentGen)
	cm.clustersMutex.RLock()
	statusAfterCurrent := cm.clusters["cluster1"].Status
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, statusAfterCurrent,
		"current-generation write must update cluster status")
}

// assertErr is a tiny error constructor for test verdicts.
func assertErr(msg string) error { return fmt.Errorf("%s", msg) }

// --- reachability dispatch tests ---

// reachTestCM builds a dispatch-test CM with one registered NeedsAuth-eligible
// cluster (real Server URL so reachabilityHostPort succeeds) and a non-zero
// ReachabilityProbeTimeout. The dialer is injected per-case via cm.reachabilityDialFn.
func reachTestCM(t *testing.T) *ClusterManager {
	t.Helper()
	cm := createTestClusterManager(t, map[string]*Cluster{
		"c1": {ID: "c1", Name: "c1", Context: "c1", Server: "https://10.0.0.1:6443",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
	})
	cm.managerConfig.ReachabilityProbeTimeout = time.Second
	return cm
}

// dialFail returns a reachabilityDialFn that always fails with a connectivity error.
func dialFail() func(network, addr string, timeout time.Duration) (net.Conn, error) {
	return func(_, addr string, _ time.Duration) (net.Conn, error) {
		return nil, fmt.Errorf("dial tcp %s: i/o timeout", addr)
	}
}

// dialOK returns a reachabilityDialFn that succeeds with one end of a net.Pipe()
// (the probe closes it immediately — harmless).
func dialOK() func(network, addr string, timeout time.Duration) (net.Conn, error) {
	return func(_, _ string, _ time.Duration) (net.Conn, error) {
		c, _ := net.Pipe()
		return c, nil
	}
}

func TestReachabilityDispatch(t *testing.T) {
	t.Run("reachability demote: NeedsAuth + dial fails → RED connectivity (UNSPECIFIED)", func(t *testing.T) {
		cm := reachTestCM(t)
		cm.OnAuthFailure("c1", true, false)
		require.True(t, cm.IsNeedsAuth("c1"))
		cm.reachabilityDialFn = dialFail()

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		cm.clustersMutex.RLock()
		status, reason := cm.clusters["c1"].Status, cm.clusters["c1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status, "unreachable → demote UNHEALTHY")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason, "connectivity-red, not NEEDS_AUTH")

		// A1 invariant: owner authState UNCHANGED.
		cm.authStatesMu.RLock()
		phase := cm.authStates["c1"].phase
		cm.authStatesMu.RUnlock()
		assert.Equal(t, authNeedsAuth, phase, "owner authState must be untouched (A1)")
	})

	t.Run("reachability restore: NeedsAuth + dial succeeds → NEEDS_AUTH restored", func(t *testing.T) {
		cm := reachTestCM(t)
		cm.OnAuthFailure("c1", true, false)
		// Start from a demoted (connectivity-red) status so the restore is a transition.
		cm.clustersMutex.Lock()
		cm.clusters["c1"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
		cm.clusters["c1"].Reason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
		cm.clustersMutex.Unlock()
		cm.reachabilityDialFn = dialOK()

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		cm.clustersMutex.RLock()
		status, reason := cm.clusters["c1"].Status, cm.clusters["c1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status)
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason, "reachable again → restore NEEDS_AUTH")

		cm.authStatesMu.RLock()
		phase := cm.authStates["c1"].phase
		cm.authStatesMu.RUnlock()
		assert.Equal(t, authNeedsAuth, phase, "owner authState must be untouched (A1)")
	})

	t.Run("transition-only: stable RED status does not re-stamp / re-notify", func(t *testing.T) {
		cm := reachTestCM(t)
		cm.OnAuthFailure("c1", true, false)
		cm.reachabilityDialFn = dialFail()

		// First pass: demote to UNHEALTHY/UNSPECIFIED.
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		cm.clustersMutex.RLock()
		firstCheck := cm.clusters["c1"].LastCheck
		cm.clustersMutex.RUnlock()

		// Register a watcher and run a SECOND pass with the same failing dialer.
		ch := make(chan *pbv1.ClusterUpdate, 8)
		cm.watchersMutex.Lock()
		cm.watchers = append(cm.watchers, ch)
		cm.watchersMutex.Unlock()

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		quiet := time.After(50 * time.Millisecond)
	guard1:
		for {
			select {
			case u := <-ch:
				// Ignore progress; the guard is about CLUSTER notifies.
				if u.Action == pbv1.ClusterUpdate_VALIDATION_PROGRESS {
					continue
				}
				t.Fatal("stable RED cluster must NOT re-notify on a no-transition pass")
			case <-quiet:
				break guard1
			}
		}
		cm.clustersMutex.RLock()
		secondCheck := cm.clusters["c1"].LastCheck
		status := cm.clusters["c1"].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status)
		assert.Equal(t, firstCheck, secondCheck, "no re-stamp on a no-transition pass (LastCheck unchanged)")
	})

	t.Run("owner-recheck race: owner flips to OK mid-dial → stamp skipped (demote)", func(t *testing.T) {
		cm := reachTestCM(t)
		cm.OnAuthFailure("c1", true, false)
		// Dialer greens the owner mid-dial, then reports unreachable. The owner re-check must
		// then skip the demote stamp (status stays HEALTHY, not forced UNHEALTHY).
		cm.reachabilityDialFn = func(_, addr string, _ time.Duration) (net.Conn, error) {
			cm.OnSuccess("c1")
			return nil, fmt.Errorf("dial tcp %s: i/o timeout", addr)
		}

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		cm.clustersMutex.RLock()
		status := cm.clusters["c1"].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
			"owner greened mid-dial → reachability stamp must be skipped")
		assert.False(t, cm.IsNeedsAuth("c1"), "owner is OK after the mid-dial OnSuccess")
	})

	t.Run("owner-recheck race: owner flips to OK mid-dial → stamp skipped (restore)", func(t *testing.T) {
		cm := reachTestCM(t)
		cm.OnAuthFailure("c1", true, false)
		cm.clustersMutex.Lock()
		cm.clusters["c1"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
		cm.clusters["c1"].Reason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
		cm.clustersMutex.Unlock()
		// Dialer greens the owner mid-dial, then reports reachable. The owner re-check must
		// skip the restore stamp, leaving the cluster as-is (still UNSPECIFIED).
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
			cm.OnSuccess("c1")
			c, _ := net.Pipe()
			return c, nil
		}

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		cm.clustersMutex.RLock()
		reason := cm.clusters["c1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
			"owner greened mid-dial → restore stamp must be skipped")
	})

	t.Run("gen-guard: stale-gen reachability write is dropped", func(t *testing.T) {
		cm := reachTestCM(t)
		cm.OnAuthFailure("c1", true, false)

		staleGen := cm.validationGen.Add(1) // capture gen N
		cm.validationGen.Add(1)             // pass N+1 starts → current gen
		// A stale-gen restore stamp must be dropped — status unchanged (HEALTHY).
		cm.processValidationResultGen("c1", NewSignInExpiredError(), false, staleGen)

		cm.clustersMutex.RLock()
		status := cm.clusters["c1"].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
			"stale-generation reachability write must be dropped")
	})

	t.Run("Cooldown-only cluster is NOT demoted", func(t *testing.T) {
		cm := reachTestCM(t)
		// Real engine so IsBackgroundPaused can read InCooldown; cluster stays authOK.
		log, err := logpkg.New(logpkg.DefaultConfig())
		require.NoError(t, err)
		cm.execAuthEngine = execauth.NewEngine(context.Background(),
			execauth.InteractiveTimeout(), execauth.NonInteractiveTimeout(), execauth.KillGrace(), log)
		cm.execAuthEngine.ArmCooldownForTest("c1")
		require.True(t, cm.IsBackgroundPaused("c1"))
		require.False(t, cm.IsNeedsAuth("c1"), "cooldown-only is NOT NeedsAuth")

		dialed := false
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
			dialed = true
			return nil, fmt.Errorf("should not be dialed")
		}

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		assert.False(t, dialed, "cooldown-only cluster must full-skip — never enters the reachability bucket")
		cm.clustersMutex.RLock()
		status := cm.clusters["c1"].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status, "cooldown-only cluster not demoted")
	})

	// Regression: a POSITIVELY-static-cred (client-cert / static
	// bearer) NeedsAuth cluster that becomes reachable must NOT re-stamp/re-notify
	// every tick. processValidationResult suppresses NEEDS_AUTH for static creds
	// (reds by connectivity → reason UNSPECIFIED), so reachabilityStampNeeded's
	// desired model MUST also resolve to UNSPECIFIED on the reachable branch for
	// such a cluster — otherwise desired==NEEDS_AUTH ≠ written UNSPECIFIED forever
	// re-fires the re-notify storm. The kubeconfig context name MUST equal the cluster
	// ID, because rawRestConfigForContext overrides CurrentContext with it.
	t.Run("static-cred restore: reachable static-cred NeedsAuth does NOT re-notify", func(t *testing.T) {
		cm := reachTestCM(t)
		writeClientCertKubeconfigShared(t, "c1", "https://10.0.0.1:6443") // isStaticCredCluster("c1") → true
		require.True(t, cm.isStaticCredCluster("c1"), "client-cert kubeconfig must classify static")
		cm.OnAuthFailure("c1", true, false)
		require.True(t, cm.IsNeedsAuth("c1"))
		// Seed a demoted (connectivity-red) baseline so the first reachable pass is a transition.
		cm.clustersMutex.Lock()
		cm.clusters["c1"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
		cm.clusters["c1"].Reason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
		cm.clustersMutex.Unlock()
		cm.reachabilityDialFn = dialOK()

		// First reachable pass: static-cred → stamp lands UNSPECIFIED (NEEDS_AUTH
		// suppressed). With the fix, desired==current==UNSPECIFIED, so this is
		// already a no-transition pass — no stamp, no notify.
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		cm.clustersMutex.RLock()
		reason := cm.clusters["c1"].Reason
		firstCheck := cm.clusters["c1"].LastCheck
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
			"static-cred reachable cluster reds by connectivity, not NEEDS_AUTH (matches processValidationResult)")

		// Second reachable pass with a watcher attached: must NOT re-notify.
		ch := make(chan *pbv1.ClusterUpdate, 8)
		cm.watchersMutex.Lock()
		cm.watchers = append(cm.watchers, ch)
		cm.watchersMutex.Unlock()

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		quiet := time.After(50 * time.Millisecond)
	guard2:
		for {
			select {
			case u := <-ch:
				if u.Action == pbv1.ClusterUpdate_VALIDATION_PROGRESS {
					continue
				}
				t.Fatal("static-cred reachable NeedsAuth cluster must NOT re-notify every tick (storm)")
			case <-quiet:
				break guard2
			}
		}
		cm.clustersMutex.RLock()
		secondCheck := cm.clusters["c1"].LastCheck
		cm.clustersMutex.RUnlock()
		assert.Equal(t, firstCheck, secondCheck, "no re-stamp on a stable static-cred reachable pass (LastCheck unchanged)")
	})
}

// TestUnverifiedReachability covers the UNVERIFIED reachability worker arm:
// demote (overlay set → effective UNHEALTHY + one notify), restore (overlay
// cleared → effective UNVERIFIED, not green), transition-only (stable RED → no
// second notify), edge-skip (hasProxy → stays UNVERIFIED, no notify), no-exec
// invariant (only reachabilityDialFn used), owner-change race (greened mid-dial →
// no stale overlay), and RefreshConfig-drop (reload clears overlay; next failing
// tick re-demotes). Clones the TestReachabilityDispatch harness.
func TestUnverifiedReachability(t *testing.T) {
	makeUnverified := func() map[string]*Cluster {
		return map[string]*Cluster{
			"cluster1": {ID: "cluster1", Name: "cluster1", Context: "cluster1",
				Server: "https://10.0.0.1:6443",
				Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
		}
	}
	// newCM builds a CM seeded with the given clusters and a non-zero reachability
	// probe timeout (so reachabilityHostPort/probeReachability run, like reachTestCM).
	newCM := func(t *testing.T, clusters map[string]*Cluster) *ClusterManager {
		cm := createTestClusterManager(t, clusters)
		cm.managerConfig.ReachabilityProbeTimeout = time.Second
		return cm
	}
	// captureNotifies registers a buffered watcher channel and returns a drain func
	// that collects all NotifyWatchers payloads emitted during the pass. validateAllClusters
	// is synchronous on the normal path (workers finish before it returns), so draining
	// after the call captures every notify.
	captureNotifies := func(cm *ClusterManager) func() []*pbv1.ClusterUpdate {
		ch := make(chan *pbv1.ClusterUpdate, 16)
		cm.watchersMutex.Lock()
		cm.watchers = append(cm.watchers, ch)
		cm.watchersMutex.Unlock()
		return func() []*pbv1.ClusterUpdate {
			var out []*pbv1.ClusterUpdate
			for {
				select {
				case u := <-ch:
					// VALIDATION_PROGRESS events ride the SAME NotifyWatchers
					// fan-out as cluster status updates. This suite counts CLUSTER
					// notifies — the transition-only / no-storm contracts of the
					// reachability arms — so progress is filtered OUT here rather
					// than by relaxing any Equal to a GreaterOrEqual.
					// Filtering also keeps lastStatus() off the Cluster-less terminal.
					if u.Action == pbv1.ClusterUpdate_VALIDATION_PROGRESS {
						continue
					}
					out = append(out, u)
				default:
					return out
				}
			}
		}
	}
	lastStatus := func(ups []*pbv1.ClusterUpdate) pbv1.ClusterStatus {
		if len(ups) == 0 || ups[len(ups)-1].Cluster == nil {
			return pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN
		}
		return ups[len(ups)-1].Cluster.Status
	}

	t.Run("unreachable → overlay set, effective UNHEALTHY, one notify", func(t *testing.T) {
		cm := newCM(t, makeUnverified())
		cm.reachabilityDialFn = dialFail()
		drain := captureNotifies(cm)
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		notifies := drain()
		cm.clustersMutex.RLock()
		overlay := cm.clusters["cluster1"].unreachableOverlay
		status := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()
		assert.True(t, overlay, "overlay set on unreachable")
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, status, "owner-truth Status stays UNVERIFIED")
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, lastStatus(notifies), "emitted proto status is UNHEALTHY (the snapshot carried the overlay)")
		assert.Equal(t, 1, len(notifies), "exactly one NotifyWatchers on the flip")
	})

	t.Run("reachable again → overlay cleared, restore UNVERIFIED not green", func(t *testing.T) {
		clusters := makeUnverified()
		clusters["cluster1"].unreachableOverlay = true // already demoted
		cm := newCM(t, clusters)
		cm.reachabilityDialFn = dialOK()
		drain := captureNotifies(cm)
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		notifies := drain()
		cm.clustersMutex.RLock()
		overlay := cm.clusters["cluster1"].unreachableOverlay
		cm.clustersMutex.RUnlock()
		assert.False(t, overlay, "overlay cleared on reachable")
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, lastStatus(notifies), "restores to UNVERIFIED, NOT HEALTHY/NEEDS_AUTH")
	})

	t.Run("stable unreachable → no second notify (transition-only)", func(t *testing.T) {
		clusters := makeUnverified()
		clusters["cluster1"].unreachableOverlay = true // already RED
		cm := newCM(t, clusters)
		cm.reachabilityDialFn = dialFail()
		drain := captureNotifies(cm)
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		notifies := drain()
		assert.Equal(t, 0, len(notifies), "no re-notify on a stable RED cluster")
	})

	t.Run("edge-skip (hasProxy) → stays UNVERIFIED, no notify", func(t *testing.T) {
		clusters := makeUnverified()
		clusters["cluster1"].hasProxy = true // probeReachability returns skip=true
		cm := newCM(t, clusters)
		cm.reachabilityDialFn = dialFail()
		drain := captureNotifies(cm)
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		notifies := drain()
		cm.clustersMutex.RLock()
		overlay := cm.clusters["cluster1"].unreachableOverlay
		cm.clustersMutex.RUnlock()
		assert.False(t, overlay, "skip → overlay untouched")
		assert.Equal(t, 0, len(notifies), "skip → no notify")
	})

	t.Run("edge-skip (empty/unparseable Server) → stays UNVERIFIED, no notify", func(t *testing.T) {
		// Augmented: a second edge-skip variant beyond hasProxy — an
		// empty/unparseable cluster.Server makes reachabilityHostPort return
		// ok=false, so probeReachability skips and the overlay is untouched even
		// though the dial fn would fail. Pins the "empty host" branch.
		clusters := makeUnverified()
		clusters["cluster1"].Server = "" // reachabilityHostPort → ("", false) → skip
		cm := newCM(t, clusters)
		dialed := false
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
			dialed = true
			return nil, assert.AnError
		}
		drain := captureNotifies(cm)
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		notifies := drain()
		cm.clustersMutex.RLock()
		overlay := cm.clusters["cluster1"].unreachableOverlay
		status := cm.clusters["cluster1"].Status
		cm.clustersMutex.RUnlock()
		assert.False(t, dialed, "empty Server → reachabilityHostPort skips before any dial")
		assert.False(t, overlay, "skip → overlay untouched")
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, status, "stays UNVERIFIED")
		assert.Equal(t, 0, len(notifies), "skip → no notify")
	})

	t.Run("no exec or clientset on UNVERIFIED probe", func(t *testing.T) {
		cm := newCM(t, makeUnverified())
		dialed := false
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) { dialed = true; return nil, assert.AnError }
		cm.validateClusterFn = func(context.Context, string) error {
			t.Fatal("full validation (clientset/exec) must NOT run for UNVERIFIED bucket")
			return nil
		}
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		assert.True(t, dialed, "only the auth-free dial ran (invariant)")
	})

	t.Run("owner-change race moved off overlay-eligible mid-dial → no stale overlay", func(t *testing.T) {
		clusters := makeUnverified()
		cm := newCM(t, clusters)
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
			// Simulate the owner moving OUT of the overlay-eligible set (UNVERIFIED|
			// HEALTHY) mid-dial. isOverlayEligible includes HEALTHY, so
			// the race must flip to a NON-eligible owner (UNHEALTHY) to still test
			// "left the eligible bucket → do not touch the overlay". A mid-dial move to
			// HEALTHY is now a legitimate overlay target (covered by the HEALTHY
			// demote tests), not a race-abort.
			cm.clustersMutex.Lock()
			cm.clusters["cluster1"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
			cm.clustersMutex.Unlock()
			return nil, assert.AnError
		}
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		cm.clustersMutex.RLock()
		overlay := cm.clusters["cluster1"].unreachableOverlay
		cm.clustersMutex.RUnlock()
		assert.False(t, overlay, "left the overlay-eligible bucket before bit-apply → no overlay")
	})

	t.Run("RefreshConfig drops overlay then next tick re-demotes", func(t *testing.T) {
		clusters := makeUnverified()
		clusters["cluster1"].unreachableOverlay = true
		cm := newCM(t, clusters)
		// model the RefreshConfig field-preservation: preserveHealthData drops the overlay
		fresh := &Cluster{ID: "cluster1", Name: "cluster1", Context: "cluster1",
			Server: "https://10.0.0.1:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED}
		preserveHealthData(fresh, cm.clusters["cluster1"])
		assert.False(t, fresh.unreachableOverlay, "reload drops overlay")
		cm.clusters["cluster1"] = fresh
		cm.reachabilityDialFn = dialFail()
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		cm.clustersMutex.RLock()
		overlay := cm.clusters["cluster1"].unreachableOverlay
		cm.clustersMutex.RUnlock()
		assert.True(t, overlay, "next failing tick re-demotes → RED restored (accepted tradeoff)")
	})
}

// --- HEALTHY-interactive reachability dispatch tests ---

// reachTestCMWithExec is reachTestCM + a real Exec block wired into cm.config so
// clusterRequiresInteractiveAuth("c1") returns TRUE (the prod-realistic shape that
// reachTestCM deliberately lacks — that exec-less fixture is what masked the NeedsAuth
// shadow). The cluster Status is set by the caller per scenario. The kubeconfig
// context name MUST equal the cluster ID ("c1"), because clusterRequiresInteractiveAuth
// looks the user up by context name.
func reachTestCMWithExec(t *testing.T, status pbv1.ClusterStatus) *ClusterManager {
	t.Helper()
	cm := createTestClusterManager(t, map[string]*Cluster{
		"c1": {ID: "c1", Name: "c1", Context: "c1", Server: "https://10.0.0.1:6443",
			Status: status},
	})
	cm.managerConfig.ReachabilityProbeTimeout = time.Second
	// Exec block → clusterRequiresInteractiveAuth(cm.config, "c1") == true (Unknown class).
	cm.config = &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			"c1": {AuthInfo: "c1-user", Cluster: "c1"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			"c1-user": {Exec: &clientcmdapi.ExecConfig{
				Command:    "kubelogin",
				Args:       []string{"get-token"},
				APIVersion: "client.authentication.k8s.io/v1",
			}},
		},
	}
	return cm
}

// (1) MANDATORY anti-shadow regression: NeedsAuth + a REAL Exec
// block. Under the OLD order this NeedsAuth+exec cluster continue'd at the
// interactive-skip and never reached the NeedsAuth arm; under the reorder it routes to
// pausedIDs and demotes. The exec-less reachTestCM does NOT catch this shadow.
func TestReachabilityDispatch_AntiShadow408_NeedsAuthWithExecBlock_demotesAndRestores(t *testing.T) {
	t.Run("dial fails → RED connectivity (UNSPECIFIED)", func(t *testing.T) {
		cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		cm.OnAuthFailure("c1", true, false) // classSilent=false → NeedsAuth
		require.True(t, cm.IsNeedsAuth("c1"))
		require.True(t, cm.clusterRequiresInteractiveAuth(cm.config, "c1"),
			"fixture MUST be exec-interactive — else it does not exercise the de-shadow")
		cm.reachabilityDialFn = dialFail()

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		cm.clustersMutex.RLock()
		status, reason := cm.clusters["c1"].Status, cm.clusters["c1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
			"NeedsAuth+exec must reach the NeedsAuth arm under the reorder and demote (de-shadow)")
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
			"connectivity-red, not NEEDS_AUTH")
	})

	t.Run("dial ok → restore NEEDS_AUTH", func(t *testing.T) {
		cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		cm.OnAuthFailure("c1", true, false)
		cm.clustersMutex.Lock()
		cm.clusters["c1"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
		cm.clusters["c1"].Reason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
		cm.clustersMutex.Unlock()
		cm.reachabilityDialFn = dialOK()

		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		cm.clustersMutex.RLock()
		reason := cm.clusters["c1"].Reason
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason,
			"reachable again → restore NEEDS_AUTH (stamp path, now reachable)")
	})
}

// (2) HEALTHY demote: HEALTHY + exec → healthyReachIDs; dial-fail sets
// overlay; effectiveStatus → UNHEALTHY; owner Status stays HEALTHY; Reason UNSPECIFIED.
func TestReachabilityDispatch_HealthyInteractive_demotesOverlay_onDialFail(t *testing.T) {
	cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
	cm.reachabilityDialFn = dialFail()

	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	cm.clustersMutex.RLock()
	c := cm.clusters["c1"]
	ownerStatus, reason := c.Status, c.Reason
	visible := effectiveStatus(c)
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, ownerStatus, "owner-truth stays HEALTHY")
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, visible, "overlay → visible UNHEALTHY")
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
		"HEALTHY overlay arm must NOT stamp a Reason")
}

// (3) HEALTHY restore: after demote, dial-ok clears overlay; visible HEALTHY.
func TestReachabilityDispatch_HealthyInteractive_clearsOverlay_onDialOK_restoresGreen(t *testing.T) {
	cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
	cm.reachabilityDialFn = dialFail()
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC) // demote

	cm.reachabilityDialFn = dialOK()
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC) // restore

	cm.clustersMutex.RLock()
	visible := effectiveStatus(cm.clusters["c1"])
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, visible, "overlay cleared → visible HEALTHY (green)")
}

// (3b) HEALTHY arm transition-only notify (no storm): the HEALTHY
// overlay arm shares the overlayTransitionNeeded gate, so a demote emits
// EXACTLY ONE NotifyWatchers carrying the projected UNHEALTHY proto status, and a
// second tick on a still-RED HEALTHY cluster emits NO further notify (no storm).
// The UNVERIFIED arm asserts this via TestReachabilityDispatch's local
// captureNotifies closure; the HEALTHY arm had no equivalent assertion — this
// fills the notify-count clause of the demote contract for the HEALTHY owner.
func TestReachabilityDispatch_HealthyArm_transitionOnlyNotify_noStorm(t *testing.T) {
	captureNotifies := func(cm *ClusterManager) func() []*pbv1.ClusterUpdate {
		ch := make(chan *pbv1.ClusterUpdate, 16)
		cm.watchersMutex.Lock()
		cm.watchers = append(cm.watchers, ch)
		cm.watchersMutex.Unlock()
		return func() []*pbv1.ClusterUpdate {
			var out []*pbv1.ClusterUpdate
			for {
				select {
				case u := <-ch:
					// VALIDATION_PROGRESS events ride the SAME NotifyWatchers
					// fan-out as cluster status updates. This suite counts CLUSTER
					// notifies — the transition-only / no-storm contracts of the
					// reachability arms — so progress is filtered OUT here rather
					// than by relaxing any Equal to a GreaterOrEqual.
					// Filtering also keeps lastStatus() off the Cluster-less terminal.
					if u.Action == pbv1.ClusterUpdate_VALIDATION_PROGRESS {
						continue
					}
					out = append(out, u)
				default:
					return out
				}
			}
		}
	}

	t.Run("demote → exactly one notify, proto status UNHEALTHY", func(t *testing.T) {
		cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		cm.reachabilityDialFn = dialFail()
		drain := captureNotifies(cm)
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		notifies := drain()
		require.Equal(t, 1, len(notifies), "HEALTHY demote → exactly one NotifyWatchers on the overlay flip (transition-only)")
		require.NotNil(t, notifies[0].Cluster)
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, notifies[0].Cluster.Status,
			"emitted proto status carries the overlay → visible UNHEALTHY")
	})

	t.Run("stable RED HEALTHY → no second notify (no storm)", func(t *testing.T) {
		cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		cm.reachabilityDialFn = dialFail()
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC) // first tick: demote (notify)
		drain := captureNotifies(cm)
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC) // second tick: still RED
		notifies := drain()
		assert.Equal(t, 0, len(notifies), "no re-notify on a stable RED HEALTHY cluster (overlayTransitionNeeded, no storm)")
	})
}

// (4) HEALTHY + cooldown still demotes: the HEALTHY arm intercepts
// BEFORE the IsBackgroundPaused full-skip, so a green+cooldown cluster still reds.
// Cooldown is armed via the engine seam (NOT OnAuthFailure, which would flip the
// owner to NeedsAuth and change the bucket).
func TestReachabilityDispatch_HealthyInteractive_inCooldown_stillDemotes(t *testing.T) {
	cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
	// Real engine so IsBackgroundPaused can read InCooldown; owner stays authOK/HEALTHY.
	log, err := logpkg.New(logpkg.DefaultConfig())
	require.NoError(t, err)
	cm.execAuthEngine = execauth.NewEngine(context.Background(),
		execauth.InteractiveTimeout(), execauth.NonInteractiveTimeout(), execauth.KillGrace(), log)
	cm.execAuthEngine.ArmCooldownForTest("c1")
	require.True(t, cm.IsBackgroundPaused("c1"), "fixture must put c1 in cooldown (visible-HEALTHY + paused)")
	require.False(t, cm.IsNeedsAuth("c1"), "cooldown-only is NOT NeedsAuth")
	cm.reachabilityDialFn = dialFail()

	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	cm.clustersMutex.RLock()
	visible := effectiveStatus(cm.clusters["c1"])
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, visible,
		"HEALTHY+cooldown must route to the HEALTHY arm (not the full-skip) and still demote")
}

// (5) Pinned dispatch-bucket order: assert each owner lands in its bucket
// under the reordered loop, and IsNeedsAuth is strictly before IsBackgroundPaused.
// Uses recording seams to observe routing: validateClusterFn records the
// full-validation bucket; reachabilityDialFn records the reachability buckets.
func TestReachabilityDispatch_DispatchBuckets_pinnedOrder(t *testing.T) {
	clusters := map[string]*Cluster{
		"unverified-ctx": {ID: "unverified-ctx", Name: "unverified-ctx", Context: "unverified-ctx",
			Server: "https://10.0.0.1:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
		"needsauth-ctx": {ID: "needsauth-ctx", Name: "needsauth-ctx", Context: "needsauth-ctx",
			Server: "https://10.0.0.2:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
		"healthy-ctx": {ID: "healthy-ctx", Name: "healthy-ctx", Context: "healthy-ctx",
			Server: "https://10.0.0.3:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
		"plain-ctx": {ID: "plain-ctx", Name: "plain-ctx", Context: "plain-ctx",
			Server: "https://10.0.0.5:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
	}
	cm := createTestClusterManager(t, clusters)
	cm.managerConfig.ReachabilityProbeTimeout = time.Second
	execBlock := func() *clientcmdapi.AuthInfo {
		return &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token"},
			APIVersion: "client.authentication.k8s.io/v1",
		}}
	}
	cm.config = &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			"needsauth-ctx": {AuthInfo: "needsauth-user"},
			"healthy-ctx":   {AuthInfo: "healthy-user"},
			"plain-ctx":     {AuthInfo: "plain-user"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			"needsauth-user": execBlock(),
			"healthy-user":   execBlock(),
			"plain-user":     {Token: "static-bearer"}, // non-exec → full validation bucket
		},
	}
	cm.OnAuthFailure("needsauth-ctx", true, false) // → NeedsAuth
	require.True(t, cm.IsNeedsAuth("needsauth-ctx"))
	require.False(t, cm.IsBackgroundPaused("plain-ctx"))

	// Record which clusters were dial-probed (reachability buckets) vs full-validated.
	var mu sync.Mutex
	dialed := map[string]struct{}{}
	cm.reachabilityDialFn = func(_, addr string, _ time.Duration) (net.Conn, error) {
		mu.Lock()
		switch addr {
		case "10.0.0.1:6443":
			dialed["unverified-ctx"] = struct{}{}
		case "10.0.0.2:6443":
			dialed["needsauth-ctx"] = struct{}{}
		case "10.0.0.3:6443":
			dialed["healthy-ctx"] = struct{}{}
		}
		mu.Unlock()
		return nil, fmt.Errorf("dial tcp %s: i/o timeout", addr)
	}
	rec := newRecordingValidator()
	cm.validateClusterFn = rec.fn

	cm.validateAllClusters(context.Background(), 4, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	mu.Lock()
	_, unverifiedDialed := dialed["unverified-ctx"]
	_, needsauthDialed := dialed["needsauth-ctx"]
	_, healthyDialed := dialed["healthy-ctx"]
	mu.Unlock()
	assert.True(t, unverifiedDialed, "UNVERIFIED → reachability bucket (dial-probed)")
	assert.True(t, needsauthDialed, "NeedsAuth+exec → pausedIDs reachability bucket (NOT full-skip)")
	assert.True(t, healthyDialed, "HEALTHY+exec → healthyReachIDs reachability bucket")
	assert.True(t, rec.validated("plain-ctx"), "plain non-exec HEALTHY → full validation bucket (/version)")
	assert.False(t, rec.validated("needsauth-ctx"),
		"NeedsAuth must NOT be full-validated — IsNeedsAuth strictly before IsBackgroundPaused")
	assert.False(t, rec.validated("healthy-ctx"), "HEALTHY interactive must NOT be full-validated")
	assert.False(t, rec.validated("unverified-ctx"), "UNVERIFIED must NOT be full-validated")
}

// (6) HEALTHY edge-skip: empty Server → probeReachability skip=true →
// HEALTHY arm leaves owner-status, no overlay flip.
func TestReachabilityDispatch_HealthyArm_edgeSkip_noDemote(t *testing.T) {
	cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
	cm.clustersMutex.Lock()
	cm.clusters["c1"].Server = "" // empty Server → reachabilityHostPort fails → skip=true
	cm.clustersMutex.Unlock()
	dialed := false
	cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
		dialed = true
		return nil, assert.AnError
	}

	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	cm.clustersMutex.RLock()
	c := cm.clusters["c1"]
	visible := effectiveStatus(c)
	overlay := c.unreachableOverlay
	cm.clustersMutex.RUnlock()
	assert.False(t, dialed, "empty Server → reachabilityHostPort skips before any dial")
	assert.False(t, overlay, "edge-skip → overlay untouched")
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, visible,
		"edge-skip → no overlay flip, stays visible HEALTHY")
}

// (7) effectiveStatus HEALTHY widen + UNVERIFIED unregressed.
func TestEffectiveStatus_HealthyOverlay_projectsUnhealthy(t *testing.T) {
	healthyOverlay := &Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, unreachableOverlay: true}
	healthyClean := &Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, unreachableOverlay: false}
	unverifiedOverlay := &Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, unreachableOverlay: true}
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, effectiveStatus(healthyOverlay), "HEALTHY+overlay → UNHEALTHY")
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, effectiveStatus(healthyClean), "HEALTHY no-overlay → HEALTHY")
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, effectiveStatus(unverifiedOverlay), "UNVERIFIED+overlay unregressed")
}

// (8) MANDATORY Clone-overlay-copy (footgun): Clone of a HEALTHY cluster with
// unreachableOverlay=true preserves the bit on the copy.
func TestClone_copiesUnreachableOverlay_healthyOwner(t *testing.T) {
	c := &Cluster{ID: "c1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, unreachableOverlay: true}
	clone := c.Clone()
	assert.True(t, clone.unreachableOverlay, "Clone() must carry unreachableOverlay for a HEALTHY owner (notify snapshot + List/Get copies depend on it)")
}

// -----------------------------------------------------------------------------
// Silent (non-interactive) revalidation on the NeedsAuth down→up edge.
// Stamp-then-override: the inline NEEDS_AUTH stamp lands synchronously
// on the up-edge; a DETACHED goroutine then revalidates via a Background
// ServerVersion (forced here through the cm.validateClusterFn seam) and, on a
// confirmed valid token, overrides to green via ResumeOnSilentSuccess.
// -----------------------------------------------------------------------------

// silentRevalCM builds a NeedsAuth cluster demoted to connectivity-RED so that a
// dialOK() pass is a genuine down→up transition (reachabilityStampNeeded fires),
// wires a resumeTrackPool, and installs a validateClusterFn stub returning
// validateErr (nil → silent success / auto-green; non-nil → stays NEEDS_AUTH).
func silentRevalCM(t *testing.T, validateErr error, calls *int32) (*ClusterManager, *resumeTrackPool) {
	t.Helper()
	cm := reachTestCM(t) // cluster "c1", HEALTHY
	pool := &resumeTrackPool{}
	cm.informerPool = pool
	cm.OnAuthFailure("c1", true, false) // owner → NeedsAuth
	cm.clustersMutex.Lock()             // start demoted (RED-connectivity) so dialOK is an up-edge
	cm.clusters["c1"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	cm.clusters["c1"].Reason = pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
	cm.clustersMutex.Unlock()
	cm.reachabilityDialFn = dialOK()
	cm.validateClusterFn = func(_ context.Context, _ string) error {
		atomic.AddInt32(calls, 1)
		return validateErr // nil → silent success (auto-green); non-nil → stays NEEDS_AUTH
	}
	return cm, pool
}

// Case 1 — headline (best-effort): valid cached token → auto-green.
func TestSilentReval_DownUpEdge_ValidCachedToken_AutoGreens(t *testing.T) {
	var calls int32
	cm, pool := silentRevalCM(t, nil, &calls) // validateClusterFn → nil = valid token

	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	require.Eventually(t, func() bool {
		cm.clustersMutex.RLock()
		status := cm.clusters["c1"].Status
		reason := cm.clusters["c1"].Reason
		cm.clustersMutex.RUnlock()
		return status == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY &&
			reason == pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
	}, 2*time.Second, 10*time.Millisecond, "silent reval should auto-green via OnSuccess")

	cm.authStatesMu.RLock()
	phase := cm.authStates["c1"].phase
	cm.authStatesMu.RUnlock()
	assert.Equal(t, authOK, phase, "NeedsAuth owner cleared by OnSuccess")
	assert.GreaterOrEqual(t, pool.resumeCalls["c1"], 1, "informers resumed (ResumeSuspendedInformers)")
}

// Case 2 — HARD guarantee: dead session → stays NEEDS_AUTH (no false-green).
func TestSilentReval_DownUpEdge_DeadSession_StaysNeedsAuth(t *testing.T) {
	var calls int32
	cm, _ := silentRevalCM(t, NewSignInExpiredError(), &calls) // dead session

	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	// Allow the detached goroutine to run, then assert NO flip to green.
	require.Eventually(t, func() bool { return atomic.LoadInt32(&calls) >= 1 },
		2*time.Second, 10*time.Millisecond, "silent reval goroutine must have run")
	time.Sleep(50 * time.Millisecond) // settle any (forbidden) green write

	cm.clustersMutex.RLock()
	reason := cm.clusters["c1"].Reason
	cm.clustersMutex.RUnlock()
	cm.authStatesMu.RLock()
	phase := cm.authStates["c1"].phase
	cm.authStatesMu.RUnlock()
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, reason, "stays NEEDS_AUTH — no false-green")
	assert.Equal(t, authNeedsAuth, phase, "owner still NeedsAuth")
}

// Case 3 — the silent revalidation runs OFF the bounded reachability worker
// pool. Block the validateClusterFn stub on a channel; the bounded validateAllClusters
// pass must RETURN while the silent fn is still in-flight (it is not awaited by the
// pool's wg/semaphore). If it were inline, validateAllClusters would block on the
// channel and this test would time out.
func TestSilentReval_RunsDetached_NotInlineInReachabilityWorker(t *testing.T) {
	var calls int32
	cm, _ := silentRevalCM(t, nil, &calls)

	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	cm.validateClusterFn = func(_ context.Context, _ string) error {
		atomic.AddInt32(&calls, 1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release // block until the test releases it
		return nil
	}

	done := make(chan struct{})
	go func() {
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		close(done)
	}()

	// The detached goroutine should have entered the (blocked) stub...
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("silent revalidation goroutine never ran")
	}
	// ...and the bounded pass must have already returned while the stub is blocked
	// (proving off-pool dispatch). If inline, done would not be closed here.
	select {
	case <-done:
		// good: pass returned without waiting on the off-pool goroutine
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("validateAllClusters blocked on the silent revalidation — NOT detached")
	}
	close(release) // let the goroutine finish
}

// Case 4 — transition-only. On a STABLE NEEDS_AUTH cluster (reachabilityStampNeeded
// returns false on the second pass), a subsequent reachable pass does NOT fire the
// silent revalidation again — no re-notify / re-validate storm per tick.
func TestSilentReval_TransitionOnly_NoReNotifyStorm(t *testing.T) {
	var calls int32
	cm, _ := silentRevalCM(t, NewSignInExpiredError(), &calls) // dead session → stays NEEDS_AUTH (no green flip → still an up-edge target only once)

	// First pass: down→up edge → stamp fires → one silent kick.
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
	require.Eventually(t, func() bool { return atomic.LoadInt32(&calls) >= 1 },
		2*time.Second, 10*time.Millisecond, "first up-edge must kick the silent reval once")
	time.Sleep(50 * time.Millisecond) // let the (no-op) goroutine settle

	// Cluster is now a STABLE NEEDS_AUTH (UNHEALTHY + NEEDS_AUTH); a second dialOK
	// pass is NOT a transition → reachabilityStampNeeded false → no second kick.
	after := atomic.LoadInt32(&calls)
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
	time.Sleep(100 * time.Millisecond) // window for any (forbidden) second kick

	assert.Equal(t, after, atomic.LoadInt32(&calls),
		"stable NEEDS_AUTH must not re-fire the silent revalidation (transition-only)")
}

// TestValidationProgress_TotalMatchesPassLogClustersCount covers that the
// streamed total and the pass log's clusters_count are the SAME number.
//
// Asserted on the hard-timeout WARN line because newFileLoggerCM builds its
// logger at LevelWarn (cluster_health_hardtimeout_test.go:56); the normal-exit
// completion line is Debug. Both sites read one variable, so
// proving the identity at one site proves it at both.
//
// ⚠️ WHAT THIS DOES NOT COVER. This is NOT a drift guard for a newly added
// bucket, and it cannot be one:
//
//   - the actual property is STRUCTURAL — one `total` variable, read by
//     the stream and by both log sites. Nothing about that is observable at
//     runtime, so no test asserts it. It is held by review.
//   - if a fifth bucket is added and left out of `total`, BOTH readers
//     under-count by the same amount and the identity below still holds.
//   - even a re-introduced INDEPENDENT sum is invisible to this fixture:
//     all three clusters land in the FULL bucket, so any two sums over the
//     bucket lengths agree regardless. Measured — replacing the log's `total`
//     with `len(clusterIDs)+len(pausedIDs)+len(unverifiedReachIDs)` (a fourth
//     bucket dropped) leaves this test passing 10/10.
//
// To make the identity assertion able to see a dropped bucket, the fixture would
// have to span at least two buckets (e.g. one UNVERIFIED cluster with
// reachabilityDialFn + ReachabilityProbeTimeout set). That is a deliberate
// non-goal here — this case is timing-sensitive enough already, being driven
// through the hard-timeout branch.
func TestValidationProgress_TotalMatchesPassLogClustersCount(t *testing.T) {
	clusters := map[string]*Cluster{
		"hung-ctx":  mockCluster("hung-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"fast-ctx":  mockCluster("fast-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"fast2-ctx": mockCluster("fast2-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm, logPath := newFileLoggerCM(t, clusters)
	cm.managerConfig.ValidationHardTimeout = 150 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second

	block := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(block) }) })

	cm.validateClusterFn = func(_ context.Context, id string) error {
		if id == "hung-ctx" {
			<-block // parked past the hard timeout (no ctx arm) → the warn line fires
			return assertErr("hung worker")
		}
		return assertErr("fast worker done")
	}

	drain := captureProgress(cm)
	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	events := drain()
	require.NotEmpty(t, events)
	terminal := events[len(events)-1]
	require.True(t, terminal.Progress.Finished)

	logged, found := readPassClustersCount(t, logPath)
	require.True(t, found, "the hard-timeout warn line must be present")
	assert.Equal(t, int32(logged), terminal.Progress.Total,
		"streamed total == the pass log's clusters_count (ONE shared variable)")
	assert.Equal(t, int32(3), terminal.Progress.Total, "and it is the four-bucket sum, here 3 FULL-bucket clusters")
}

// TestForcedPass_DoesNotArmThePriorityBypass covers a gap that had no test. The concurrent-launch cap is bypassed inside
// GetCredsEager on `reqInteractive || !cool.RespectCooldown`, so expressing the forced
// pass as respectCooldown=false would let every cluster in a 58-wide pass skip the cap
// at once — precisely the storm the cap was added for.
//
// Asserted structurally, on the gate the resolver produces for each cluster, rather
// than by counting concurrent launches: the bypass is a per-launch decision, and a
// timing-based concurrency count over a multi-cluster fixture with real plugin launches
// would be a flake generator rather than a guard. What is pinned is the exact property
// the bypass reads.
//
// ⚠️ MUTATION-VERIFIED. Mutation: set respectCooldown: false on the ExecIntentForcedPass
// arm of gateForIntent. Every cluster in the pass then arms the priority bypass and this
// case FAILS. Reverted.
func TestForcedPass_DoesNotArmThePriorityBypass(t *testing.T) {
	cm := newBypassTestCM(t)

	for _, ctxName := range []string{"silent-a", "silent-b", "silent-c"} {
		cm.execAuthEngine.ArmCooldownForTest(ctxName)
		g := cm.gateForIntent(ctxName, silentExecProvider(), ExecIntentForcedPass)
		if !g.respectCooldown {
			t.Fatalf("%s: respectCooldown=false arms the priority bypass for the whole pass", ctxName)
		}
		if g.interactive {
			t.Fatalf("%s: an interactive forced pass would open a browser per cluster", ctxName)
		}
		if !g.acquireAllowed {
			t.Fatalf("%s: the forced pass must be able to acquire despite the armed cooldown", ctxName)
		}
	}
}

// TestTriggerSingleValidation_UsesForcedPassIntent pins that the per-cluster
// ForceRevalidate route resolves with ExecIntentForcedPass, not ExecIntentBackground.
//
// A Silent cluster in cooldown is routed to the full bucket (arm 4: FORCED never pauses)
// and validated with this intent; left on Background it would validate with the dead token
// the cluster already has and return a RED verdict instead of a cure. What is asserted
// here is the discriminator: for the same cooldown-armed Silent cluster, Background
// refuses the acquire and ForcedPass permits it.
//
// ⚠️ THIS IS THE FALLBACK SHAPE, and its limit is stated rather than glossed. The
// end-to-end assertion (drive TriggerSingleValidation, assert the resulting
// cluster.Status) is NOT reachable from newBypassTestCM: the validator builds a real
// client against a real API server, which this fixture has none of. So this case pins
// the MECHANISM (the two intents produce different gates) and not the OUTCOME, and the
// mutation "revert TriggerSingleValidation to cm.ValidateClusterHealth" does NOT reach
// it. The outcome is covered by integration tests against a real cluster.
func TestTriggerSingleValidation_UsesForcedPassIntent(t *testing.T) {
	cm := newBypassTestCM(t)
	const ctxName = "single-cooled"
	cm.execAuthEngine.ArmCooldownForTest(ctxName)

	bg := cm.gateForIntent(ctxName, silentExecProvider(), ExecIntentBackground)
	if bg.acquireAllowed {
		t.Fatalf("precondition: ExecIntentBackground must refuse an armed cooldown — " +
			"if it does not, this case cannot distinguish the two intents")
	}

	fp := cm.gateForIntent(ctxName, silentExecProvider(), ExecIntentForcedPass)
	if !fp.acquireAllowed {
		t.Fatalf("the per-cluster click must resolve with the forced-pass intent, which " +
			"is not cooldown-gated — otherwise the click returns a red verdict, not a cure")
	}
}
