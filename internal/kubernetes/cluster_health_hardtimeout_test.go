// cluster_health_hardtimeout_test.go — gap-closing tests for the
// validateAllClusters hard-timeout wrapper that the base suite left
// uncovered. The base suite (cluster_health_test.go) exercises the DISABLE arm
// (ValidationHardTimeout == 0, direct <-done wait) for the source-fix filter
// and runs HardTimeoutClearsGate as the only wrapped-arm case. This file adds
// the missing WRAPPED-arm coverage (ValidationHardTimeout > 0, select on
// done/passCtx.Done) so the same invariants are proven on BOTH arms:
//
//   - one hung cluster does NOT block fast clusters in the same pass, and a
//     SUBSEQUENT pass still returns promptly (key AC: "blocks forever → next
//     tick proceeds within 60s" — the gate is never permanently wedged);
//   - the abandon-warning log names exactly the stuck clusters (AC);
//   - the source-fix interactive filter applies on the wrapped arm too;
//   - the generation guard drops a late write from an abandoned worker while a
//     fresh pass's write lands — exercised end-to-end through validateAllClusters
//     on the wrapped arm;
//   - a parent-context cancel mid-pass exits the labeled-break dispatch loop and
//     returns without hanging (graceful cancel, not just hard-timeout).
//
// INTENTIONAL bounded goroutine leak: hang tests park a worker forever and
// unblock it in t.Cleanup (close the channel). No goleak assertion here — the
// internal/kubernetes package deliberately has none, and adding one would flag
// these abandoned-worker tests as leaks.
//
// Hung workers in this file return a NON-nil error so the abandoned worker
// skips updateDiscoveryCache (gated on err == nil). That path reads cm.clusters
// without clustersMutex (a pre-existing, out-of-scope concern); steering
// the test away from it keeps -race clean and focused on the hard-timeout logic. Tests
// also never mutate cm.clusters while an abandoned worker may still be running.
package kubernetes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// newFileLoggerCM is like createTestClusterManager but routes the logger to a
// JSON file so a test can read structured log fields back (used to assert the
// abandon-warning's stuck_clusters field). Returns the CM and the log path.
func newFileLoggerCM(t *testing.T, clusters map[string]*Cluster) (*ClusterManager, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "scout-test.log")
	lg, err := logpkg.New(&logpkg.Config{
		Level:     logpkg.LevelWarn, // only the abandon-warning needs capturing
		Format:    "json",
		Output:    logPath,
		Component: "scout-test",
	})
	require.NoError(t, err)

	cm := createTestClusterManager(t, clusters)
	cm.logger = lg
	return cm, logPath
}

// readStuckClustersWarning scans the JSON log file for the abandon-warning line
// and returns its stuck_clusters field (nil if the line is absent).
func readStuckClustersWarning(t *testing.T, logPath string) ([]string, bool) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	for _, line := range splitNonEmptyLines(raw) {
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec["message"] != "validateAllClusters hard-timeout fired, abandoning workers" {
			continue
		}
		rawNames, ok := rec["stuck_clusters"].([]any)
		if !ok {
			return nil, true // warning present but field absent/typed differently
		}
		names := make([]string, 0, len(rawNames))
		for _, v := range rawNames {
			if s, ok := v.(string); ok {
				names = append(names, s)
			}
		}
		return names, true
	}
	return nil, false
}

// readPassClustersCount scans the JSON log file for the hard-timeout warn
// line and returns its clusters_count field. Sibling of
// readStuckClustersWarning; both parse the same record.
func readPassClustersCount(t *testing.T, logPath string) (int, bool) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	for _, line := range splitNonEmptyLines(raw) {
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec["message"] != "validateAllClusters hard-timeout fired, abandoning workers" {
			continue
		}
		// encoding/json decodes numbers into float64.
		n, ok := rec["clusters_count"].(float64)
		if !ok {
			return 0, true // line present but field absent/typed differently
		}
		return int(n), true
	}
	return 0, false
}

// splitNonEmptyLines splits a byte buffer on '\n', dropping empty trailing lines.
func splitNonEmptyLines(b []byte) [][]byte {
	var out [][]byte
	start := 0
	for i, c := range b {
		if c == '\n' {
			if i > start {
				out = append(out, b[start:i])
			}
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, b[start:])
	}
	return out
}

// TestValidateAllClusters_WrappedArm_OneHungDoesNotBlockOthers proves the AC
// "other clusters in the same tick are not blocked by one stuck cluster" on the
// WRAPPED arm: with ValidationHardTimeout > 0, a worker that blocks forever does
// not prevent fast workers from completing. It then runs a SECOND pass (hung
// worker still parked) and proves that pass ALSO returns promptly — the gate is
// never permanently wedged (the key liveness property). The hung worker returns an
// error to keep it off the unguarded updateDiscoveryCache path.
func TestValidateAllClusters_WrappedArm_OneHungDoesNotBlockOthers(t *testing.T) {
	clusters := map[string]*Cluster{
		"hung-ctx": mockCluster("hung-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"fast-ctx": mockCluster("fast-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	// Wrapped arm. Hard-timeout generous vs the fast worker but short for the test.
	cm.managerConfig.ValidationHardTimeout = 150 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second // worker must not self-cancel first
	cm.managerConfig.ValidationWorkers = 4

	block := make(chan struct{})
	t.Cleanup(func() { close(block) }) // unblock the abandoned worker at test end

	var fastValidated sync.WaitGroup
	fastValidated.Add(1)
	var fastDone sync.Once
	cm.validateClusterFn = func(ctx context.Context, id string) error {
		if id == "hung-ctx" {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return assertErr("hung worker") // error → skips updateDiscoveryCache
		}
		// fast-ctx returns immediately. Error to avoid the discovery path too.
		fastDone.Do(fastValidated.Done)
		return assertErr("fast worker done")
	}

	start := time.Now()
	cm.validateAllClusters(context.Background(), 4, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)
	elapsed := time.Since(start)

	// Returned via hard-timeout, not blocked on the hung worker.
	assert.Less(t, elapsed, 1*time.Second,
		"wrapped arm must return shortly after hard-timeout, not block on hung worker")

	// The fast worker did complete within this pass (was not starved).
	waitWG(t, &fastValidated, 1*time.Second, "fast worker should have completed despite hung peer")

	// KEY AC: the NEXT pass also proceeds (returns promptly) — the gate is not
	// permanently wedged by the still-parked worker. Run a second pass on the
	// same CM (hung worker remains parked) and assert it too returns within ~the
	// hard-timeout.
	start2 := time.Now()
	cm.validateAllClusters(context.Background(), 4, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)
	elapsed2 := time.Since(start2)
	assert.Less(t, elapsed2, 1*time.Second,
		"a subsequent pass must still return promptly — the gate is never permanently wedged")
}

// TestValidateAllClusters_WrappedArm_WarningNamesStuckClusters proves the AC
// "log warning includes cluster name when a worker is abandoned to hard timeout":
// the abandon-warning's stuck_clusters field names exactly the hung cluster and
// NOT the fast one.
func TestValidateAllClusters_WrappedArm_WarningNamesStuckClusters(t *testing.T) {
	clusters := map[string]*Cluster{
		"hung-ctx": mockCluster("hung-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"fast-ctx": mockCluster("fast-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm, logPath := newFileLoggerCM(t, clusters)
	cm.managerConfig.ValidationHardTimeout = 120 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second
	cm.managerConfig.ValidationWorkers = 4

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	fastDoneCh := make(chan struct{}, 1)
	cm.validateClusterFn = func(ctx context.Context, id string) error {
		if id == "hung-ctx" {
			// Truly stuck: deaf to its context too. A worker that returned on
			// the hard-timeout's cancel would mark itself completed in a race
			// with the warning, and the warning would then rightly omit it.
			<-block
			return assertErr("hung worker")
		}
		select {
		case fastDoneCh <- struct{}{}:
		default:
		}
		return assertErr("fast worker done")
	}

	cm.validateAllClusters(context.Background(), 4, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	// Make sure the fast worker actually ran before we inspect the warning.
	select {
	case <-fastDoneCh:
	case <-time.After(1 * time.Second):
		t.Fatal("fast worker did not run")
	}

	names, found := readStuckClustersWarning(t, logPath)
	require.True(t, found, "abandon-warning must be emitted on hard-timeout")
	assert.Contains(t, names, "hung-ctx", "stuck_clusters must name the hung cluster")
	assert.NotContains(t, names, "fast-ctx", "stuck_clusters must NOT name the completed cluster")
}

// TestValidateAllClusters_WrappedArm_SkipsInteractive proves the source-fix
// interactive filter applies on the WRAPPED arm too (the base SkipsInteractive
// test runs the disable arm with ValidationHardTimeout == 0). A LikelyInteractive
// cluster is never dispatched; a Silent one is.
func TestValidateAllClusters_WrappedArm_SkipsInteractive(t *testing.T) {
	clusters := map[string]*Cluster{
		"interactive-ctx": {ID: "interactive-ctx", Name: "interactive", Context: "interactive-ctx", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
		"silent-ctx":      {ID: "silent-ctx", Name: "silent", Context: "silent-ctx", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
	}
	cm := createTestClusterManager(t, clusters)
	cm.managerConfig.ValidationHardTimeout = 2 * time.Second // wrapped arm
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

	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	assert.False(t, rec.validated("interactive-ctx"),
		"LikelyInteractive cluster must NOT be validated on the wrapped arm either")
	assert.True(t, rec.validated("silent-ctx"),
		"Silent cluster must be validated on the wrapped arm")
}

// TestValidateAllClusters_WrappedArm_StaleWriteDropped proves the generation
// guard END-TO-END through validateAllClusters on the wrapped arm: a worker
// abandoned by the hard-timeout returns AFTER a newer pass bumped the generation,
// so its late processValidationResultGen write is dropped and cannot clobber the
// fresh status. Complements the unit-level TestProcessValidationResultGen_DropsStale.
func TestValidateAllClusters_WrappedArm_StaleWriteDropped(t *testing.T) {
	clusters := map[string]*Cluster{
		"hung-ctx": mockCluster("hung-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	cm.managerConfig.ValidationHardTimeout = 80 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second
	cm.managerConfig.ValidationWorkers = 2

	// release lets the parked worker proceed to its (stale) write on demand.
	release := make(chan struct{})
	reached := make(chan struct{}, 1) // signals the worker is parked
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(closeRelease)

	cm.validateClusterFn = func(ctx context.Context, _ string) error {
		select {
		case reached <- struct{}{}:
		default:
		}
		// Park until the test releases us (NOT on ctx.Done — we WANT to outlive
		// the abandoning pass and attempt a stale write afterwards). Returns an
		// error so a non-guarded write would flip HEALTHY → UNHEALTHY (and the
		// error also keeps the worker off the unguarded discovery path).
		<-release
		return assertErr("stale verdict from abandoned worker")
	}

	// Pass 1 (gen N): worker parks, hard-timeout abandons it, pass returns.
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	// Confirm the worker is parked before we move the generation forward.
	select {
	case <-reached:
	case <-time.After(1 * time.Second):
		t.Fatal("abandoned worker never started")
	}

	// Pass 2 (gen N+1) starts and finishes with a healthy verdict for the same
	// cluster. Swap in a fast healthy validator for this pass.
	cm.validateClusterFn = func(_ context.Context, _ string) error { return nil }
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	cm.clustersMutex.RLock()
	statusAfterFresh := cm.clusters["hung-ctx"].Status
	cm.clustersMutex.RUnlock()
	require.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, statusAfterFresh,
		"fresh pass must have set HEALTHY")

	// Now release the abandoned (gen N) worker. Its late UNHEALTHY write must be
	// DROPPED by the generation guard — status stays HEALTHY.
	closeRelease()

	// Poll briefly: we cannot synchronize on a dropped write, so assert the
	// status never regresses across a short bounded window.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		cm.clustersMutex.RLock()
		s := cm.clusters["hung-ctx"].Status
		cm.clustersMutex.RUnlock()
		require.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, s,
			"stale-generation write from abandoned worker must NOT regress status")
		time.Sleep(20 * time.Millisecond)
	}
}

// TestValidateAllClusters_HardTimeoutRetiresGeneration pins the fix at the
// generation counter itself, with no timing assumptions at all: the abandonment
// arm must retire the pass generation, so an abandoned pass consumes TWO
// generations (one at launch, one at abandonment) while a normally-completing
// pass consumes exactly ONE.
//
// This is the guard against someone "simplifying" the second bump away, or
// hoisting it out of the passCtx.Done() arm into the shared tail — where it
// would fire on normal completion too and silently drop the last worker's
// legitimate verdict.
func TestValidateAllClusters_HardTimeoutRetiresGeneration(t *testing.T) {
	t.Run("normal completion consumes exactly one generation", func(t *testing.T) {
		cm := createTestClusterManager(t, map[string]*Cluster{
			"fast": mockCluster("fast", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		})
		cm.managerConfig.ValidationHardTimeout = 5 * time.Second // generous: must NOT fire
		cm.managerConfig.ValidationTimeout = 5 * time.Second
		cm.validateClusterFn = func(_ context.Context, _ string) error { return nil }

		before := cm.validationGen.Load()
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		require.Equal(t, before+1, cm.validationGen.Load(),
			"a pass that completes normally must consume ONE generation — a second bump here "+
				"would drop the final worker's legitimate verdict")
	})

	t.Run("hard-timeout abandonment retires the generation", func(t *testing.T) {
		cm := createTestClusterManager(t, map[string]*Cluster{
			"hung": mockCluster("hung", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		})
		cm.managerConfig.ValidationHardTimeout = 80 * time.Millisecond
		cm.managerConfig.ValidationTimeout = 10 * time.Second

		release := make(chan struct{})
		t.Cleanup(func() { close(release) }) // unblock the abandoned worker at test end
		cm.validateClusterFn = func(_ context.Context, _ string) error {
			<-release
			return assertErr("verdict from abandoned worker")
		}

		before := cm.validationGen.Load()
		cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

		require.Equal(t, before+2, cm.validationGen.Load(),
			"an abandoning pass must consume TWO generations (launch + abandonment) so its own "+
				"stragglers are stale on return")
	})
}

// TestValidateAllClusters_HardTimeoutStragglerDoesNotRedCluster is the
// behavioural case, and the gap its sibling StaleWriteDropped leaves open:
// that test only proves the guard works once a SECOND pass has moved the
// generation forward. Here NO second pass ever runs — which is the real
// post-sleep shape, where the abandoned pass's stragglers trickle back over
// the whole window before the next tick.
//
// The straggler returns context.DeadlineExceeded, deliberately: passCtx is
// deadline-based, and processValidationResult treats DeadlineExceeded as a
// HEALTH VERDICT (only Canceled-and-not-Deadline is transient). So before the
// fix this test reds a cluster off a verdict the pass had already abandoned.
func TestValidateAllClusters_HardTimeoutStragglerDoesNotRedCluster(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"straggler": mockCluster("straggler", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	})
	cm.managerConfig.ValidationHardTimeout = 80 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second
	cm.managerConfig.ValidationWorkers = 2

	release := make(chan struct{})
	returning := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(closeRelease)

	cm.validateClusterFn = func(_ context.Context, _ string) error {
		// Park past the hard-timeout, then hand back the error an abandoned
		// worker really produces. NOT parked on ctx.Done(): we want to outlive
		// the pass and attempt the write afterwards.
		<-release
		close(returning)
		return context.DeadlineExceeded
	}

	// The only pass in this test. It abandons the worker and returns.
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	require.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, statusOf(t, cm, "straggler"),
		"precondition: the abandoning pass itself must not have changed the status")

	// Let the straggler return. Non-vacuity: wait until it has actually handed
	// its verdict back, so the poll below observes a real dropped write and not
	// a worker that never resumed.
	closeRelease()
	select {
	case <-returning:
	case <-time.After(2 * time.Second):
		t.Fatal("straggler never resumed — the assertion below would be vacuous")
	}

	// A dropped write cannot be synchronized on, so assert the status never
	// regresses across a bounded window (same technique as StaleWriteDropped).
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		require.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, statusOf(t, cm, "straggler"),
			"a straggler from the ABANDONED pass must not red the cluster with no newer pass "+
				"having run — its DeadlineExceeded is not a health verdict")
		time.Sleep(20 * time.Millisecond)
	}
}

// statusOf reads one cluster's status under the manager's mutex.
func statusOf(t *testing.T, cm *ClusterManager, id string) pbv1.ClusterStatus {
	t.Helper()
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	return cm.clusters[id].Status
}

// TestValidateAllClusters_WrappedArm_ParentCancelReturns proves the labeled-break
// / graceful-cancel path: a parent-context cancel mid-pass (NOT the hard-timeout)
// makes the dispatch loop break, close(done) is reached, and validateAllClusters
// returns without hanging on a still-parked worker.
func TestValidateAllClusters_WrappedArm_ParentCancelReturns(t *testing.T) {
	clusters := map[string]*Cluster{
		"hung-ctx": mockCluster("hung-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	// Large hard-timeout so it is the PARENT cancel (not the hard-timeout) that
	// unblocks the select arm — exercises the passCtx.Done() = parent-cancel leg.
	cm.managerConfig.ValidationHardTimeout = 30 * time.Second
	cm.managerConfig.ValidationTimeout = 30 * time.Second

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	started := make(chan struct{}, 1)
	cm.validateClusterFn = func(ctx context.Context, _ string) error {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-block:
		case <-ctx.Done():
		}
		return assertErr("cancelled worker")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	start := time.Now()
	go func() {
		cm.validateAllClusters(ctx, 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)
		close(done)
	}()

	// Wait until the worker is parked, then cancel the parent.
	select {
	case <-started:
	case <-time.After(1 * time.Second):
		t.Fatal("worker never started")
	}
	cancel()

	select {
	case <-done:
		assert.Less(t, time.Since(start), 2*time.Second,
			"parent cancel must unblock validateAllClusters well before the 30s hard-timeout")
	case <-time.After(3 * time.Second):
		t.Fatal("validateAllClusters did not return after parent cancel — labeled break / select regression")
	}
}

// TestValidateAllClusters_WrappedArm_AllFastNormalCompletion proves the wrapped
// arm's NORMAL-completion leg (the `case <-done` of the select, not the timeout
// leg): with a generous hard-timeout and only fast workers, the pass completes
// via <-done and writes every status, never tripping the abandon-warning.
func TestValidateAllClusters_WrappedArm_AllFastNormalCompletion(t *testing.T) {
	clusters := map[string]*Cluster{
		"a": mockCluster("a", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"b": mockCluster("b", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"c": mockCluster("c", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	}
	cm, logPath := newFileLoggerCM(t, clusters)
	cm.managerConfig.ValidationHardTimeout = 5 * time.Second // generous
	cm.managerConfig.ValidationTimeout = 5 * time.Second

	rec := newRecordingValidator()
	cm.validateClusterFn = rec.fn

	start := time.Now()
	cm.validateAllClusters(context.Background(), 3, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)
	assert.Less(t, time.Since(start), cm.managerConfig.ValidationHardTimeout,
		"all-fast pass must complete via <-done well within the hard-timeout")

	for _, id := range []string{"a", "b", "c"} {
		assert.True(t, rec.validated(id), "fast cluster %s must be validated", id)
		cm.clustersMutex.RLock()
		s := cm.clusters[id].Status
		cm.clustersMutex.RUnlock()
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, s,
			"cluster %s must be HEALTHY after a successful fast validation", id)
	}

	// Normal completion must NOT emit the abandon-warning.
	_, found := readStuckClustersWarning(t, logPath)
	assert.False(t, found, "normal completion must not log the abandon-warning")
}

// TestValidationProgress_HardTimeoutExit_TerminalWithDoneLessThanTotal covers
// issue acceptance criterion #2. Deliberately parks the hung worker on a bare
// channel receive with NO ctx arm: the worker's ctx descends from passCtx
// (cluster_health.go:442), so a `case <-ctx.Done()` arm would release it AT the
// hard timeout and this would no longer test the abandoned-pass terminal.
func TestValidationProgress_HardTimeoutExit_TerminalWithDoneLessThanTotal(t *testing.T) {
	clusters := map[string]*Cluster{
		"hung-ctx": mockCluster("hung-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"fast-ctx": mockCluster("fast-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	cm.managerConfig.ValidationHardTimeout = 150 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second // worker must not self-cancel first

	block := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(block) }) }
	t.Cleanup(release) // MANDATORY: the package goleak gate (main_test.go) fails otherwise

	var fastDone sync.WaitGroup
	fastDone.Add(1)
	var fastOnce sync.Once
	cm.validateClusterFn = func(_ context.Context, id string) error {
		if id == "hung-ctx" {
			<-block // NO ctx arm — genuinely parked past the hard timeout
			return assertErr("hung worker")
		}
		fastOnce.Do(fastDone.Done)
		return assertErr("fast worker done") // error → skips updateDiscoveryCache
	}

	drain := captureProgress(cm)
	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)
	waitWG(t, &fastDone, 1*time.Second, "fast worker should have completed despite hung peer")

	events := drain()
	require.NotEmpty(t, events, "an abandoned pass must still emit a terminal")
	terminal := events[len(events)-1]
	require.True(t, terminal.Progress.Finished,
		"acceptance criterion #2: the hard-timeout exit emits finished=true")
	assert.Equal(t, int32(2), terminal.Progress.Total)
	assert.Less(t, terminal.Progress.Done, terminal.Progress.Total,
		"done < total on an abandoned pass — which is exactly why `finished` is its own field")
}

// TestValidationProgress_G2_PostTerminalEmissionMuted covers post-terminal muting in its
// REALISTIC shape: a worker abandoned by the hard timeout returns later, while
// the NEXT pass is live, and the closed flag armed inside finish() must
// mute it.
//
// ⚠️ This case must SYNCHRONISE on the released
// workers, not on a timing window. The obvious shape
//
//	release()
//	assert.Eventually(t, func() bool { return len(drain()) == 0 }, time.Second, 25*time.Millisecond)
//	assert.Empty(t, drain())
//
// passes VACUOUSLY: `len(drain()) == 0` is already true when Eventually first
// evaluates it (one tick ≈ 25 ms after release), so Eventually returns at once
// and the final assert runs ~25 ms after release() — before the released workers
// are guaranteed to have run markDone at all. On a loaded machine the emission
// lands after the assertion and nothing is checked. That is the SAME vacuity
// class of vacuity of the ctx-arm harness: asserting silence about a
// worker that has not spoken yet.
//
// The fix is a positive signal: the fake validateClusterFn Done()s a WaitGroup
// AFTER `<-block` returns, so waitWG proves both parked workers actually
// resumed. Their markDone runs in the LAST-registered defer, i.e. immediately
// after the function returns and before wg.Done() — so a short bounded settle
// after waitWG is sufficient, and the silence assertion then means something.
//
// NOTE ON WHAT THE DETERMINISTIC MUTING CONTRACT IS. This case is the realistic
// corroboration; the deterministic guard is
// TestValidationProgress_MutedPathStillStoresCompleted below, which drives
// finish() then markDone() on a hand-built passProgress with NO concurrency and
// therefore no timing assumption whatsoever. Read the two together: that one
// pins the contract, this one proves the contract holds in the shape production
// actually produces.
func TestValidationProgress_G2_PostTerminalEmissionMuted(t *testing.T) {
	clusters := map[string]*Cluster{
		"hung-ctx": mockCluster("hung-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"fast-ctx": mockCluster("fast-ctx", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	cm.managerConfig.ValidationHardTimeout = 150 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second

	block := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(block) }) }
	t.Cleanup(release)

	// The positive signal that makes the later silence assertion mean
	// something. Both passes park a hung-ctx worker on `block`; each Done()s
	// AFTER it resumes, so waitWG below proves they genuinely came back rather
	// than assuming they did within a 25 ms tick.
	var resumed sync.WaitGroup
	resumed.Add(2) // one parked worker per pass

	cm.validateClusterFn = func(_ context.Context, id string) error {
		if id == "hung-ctx" {
			<-block
			resumed.Done() // resumed AFTER the terminal; markDone runs in the defer below
			return assertErr("hung worker")
		}
		return assertErr("fast worker done")
	}

	drain := captureProgress(cm)

	// Pass 1: abandons hung-ctx, emits its terminal.
	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)
	pass1 := drain()
	require.NotEmpty(t, pass1)
	require.True(t, pass1[len(pass1)-1].Progress.Finished, "pass 1 terminal fired")

	// Pass 2 runs on the same CM while pass 1's worker is STILL parked.
	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
	pass2 := drain()
	require.NotEmpty(t, pass2)
	require.True(t, pass2[len(pass2)-1].Progress.Finished, "pass 2 terminal fired")
	for i, e := range pass2 {
		assert.Equal(t, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC, e.Progress.Kind,
			"no pass-1 event leaks into pass 2's stream (event %d)", i)
	}

	// Release BOTH abandoned workers. Every progress object is closed, so nothing
	// may be emitted — not a late increment, not a second terminal.
	//
	// Synchronise on the workers, NOT on a timer. waitWG proves both
	// parked workers actually resumed; markDone is their LAST-registered defer so
	// it has run (or been muted) by the time wg-internal bookkeeping settles.
	// Only then is asserting silence meaningful. A bare
	// assert.Eventually(len(drain()) == 0) here would pass on its first tick
	// without the workers having spoken at all.
	release()
	waitWG(t, &resumed, 2*time.Second,
		"both abandoned workers must actually resume before silence can be asserted")

	// Bounded settle for the three defers that run after validateClusterFn
	// returns (markDone → semaphore release → wg.Done). This is a settle, not the
	// synchronisation — the synchronisation is waitWG above.
	assert.Never(t, func() bool { return len(drain()) > 0 },
		500*time.Millisecond, 25*time.Millisecond,
		"a worker returning after its pass terminal emits NOTHING")
	assert.Empty(t, drain(), "still silent after the released workers have fully drained")
}

// TestValidationProgress_MutedPathStillStoresCompleted covers directly on the
// passProgress unit that the bookkeeping Store runs unconditionally and
// FIRST, even when the pass is closed, so the stuck-worker scan
// (cluster_health.go) never mis-names a worker that actually returned.
//
// Lives here rather than in cluster_validation_progress_test.go because it is the
// same concern as the two cases above — what a pass does AFTER its terminal.
func TestValidationProgress_MutedPathStillStoresCompleted(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	drain := captureProgress(cm)

	var completed sync.Map
	prog := newPassProgress(cm, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL, 3, 0, &completed)

	prog.finish() // terminal out, muting armed
	require.Len(t, drain(), 1, "finish() emits exactly one terminal")

	prog.markDone("late-cluster") // the muted path

	_, stored := completed.Load("late-cluster")
	assert.True(t, stored,
		"completed.Store runs unconditionally on the muted path — the stuck-scan reads this map")
	assert.Empty(t, drain(), "…but nothing is emitted after the terminal")

	prog.finish() // idempotent
	assert.Empty(t, drain(), "finish() is idempotent — never a second terminal")
}

// waitWG waits for a WaitGroup with a timeout, failing the test on expiry.
func waitWG(t *testing.T, wg *sync.WaitGroup, d time.Duration, msg string) {
	t.Helper()
	ch := make(chan struct{})
	go func() { wg.Wait(); close(ch) }()
	select {
	case <-ch:
	case <-time.After(d):
		t.Fatal(msg)
	}
}
