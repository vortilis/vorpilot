// cluster_validation_progress_test.go — unit coverage for the pass-scoped
// progress accumulator: monotonicity, the exact normal-exit
// terminal, the empty-bucket exit, IsBackgroundPaused exclusion, kind
// propagation from the production triggers, and the Cluster-less event shape.
//
// The post-terminal muting guard and the hard-timeout terminal live in
// cluster_health_hardtimeout_test.go, next to the harness that abandons workers.
//
// AUGMENTED COVERAGE, all of it MULTI-BUCKET. The six baseline
// cases above drive the FULL bucket only (mockCluster → clusterIDs), which is
// the weakness of the identity test: a single-bucket
// fixture cannot see a dropped bucket, because every candidate sum over one
// bucket agrees. The three cases at the bottom of this file close that:
//
//	AllFourBucketsCountedAndMarked  — total spans all four dispatch buckets and
//	                                  every bucket's markDone defer fires;
//	TotalMatchesCompletionLogAcrossBuckets
//	                                — the identity (streamed total == the
//	                                  pass log's clusters_count) asserted on a
//	                                  fixture where a dropped bucket is VISIBLE,
//	                                  on the normal exit rather than the
//	                                  timing-sensitive hard-timeout branch;
//	EarlyReturningWorkerStillCounts — a work item that returns before the end of
//	                                  its body is still counted, i.e. markDone
//	                                  must stay a DEFER, not a tail call.
//
// Each was mutation-verified against broken production code (see the ⚠️ note on
// each case) — a green run alone does not make a guard.
package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// captureProgress registers a buffered watcher and returns a drain func yielding
// ONLY the VALIDATION_PROGRESS updates — the mirror image of the filter the
// cluster-notify suites use (cluster_health_test.go captureNotifies). Buffer is
// deliberately large: NotifyWatchers DROPS on a full channel
// (cluster_notify.go:92), and a pass emits N+1 progress events.
func captureProgress(cm *ClusterManager) func() []*pbv1.ClusterUpdate {
	ch := make(chan *pbv1.ClusterUpdate, 256)
	cm.watchersMutex.Lock()
	cm.watchers = append(cm.watchers, ch)
	cm.watchersMutex.Unlock()
	return func() []*pbv1.ClusterUpdate {
		var out []*pbv1.ClusterUpdate
		for {
			select {
			case u := <-ch:
				if u.Action == pbv1.ClusterUpdate_VALIDATION_PROGRESS {
					out = append(out, u)
				}
			default:
				return out
			}
		}
	}
}

// TestValidationProgress_NormalPass_MonotonicConstantTotalOneTerminal covers
// monotonic done, constant total, exactly one
// finished=true.
//
// SCOPE OF THE MONOTONICITY CLAIM (do not overstate this):
// if the mutex is released before the NotifyWatchers fan-out, concurrent workers
// CAN deliver out of order and `done` goes backwards — but only when they
// interleave inside a window of a few instructions. With 3 workers over 3
// clusters that is a PROBABILISTIC detector, not a guarantee, even at -count=5.
// The DETERMINISTIC monotonicity guard is structural and is enforced in review:
// every p.mu.Unlock() in cluster_validation_progress.go must be a
// DEFERRED one, so a hand-placed Unlock() before the send fails review rather
// than flaking here. This test is the runtime corroboration, not the contract.
func TestValidationProgress_NormalPass_MonotonicConstantTotalOneTerminal(t *testing.T) {
	clusters := map[string]*Cluster{
		"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"c2": mockCluster("c2", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"c3": mockCluster("c3", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	}
	cm := createTestClusterManager(t, clusters)
	// Error return keeps the worker off the unguarded updateDiscoveryCache path.
	cm.validateClusterFn = func(context.Context, string) error { return assertErr("validated") }
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 3,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	events := drain()
	require.Len(t, events, 4, "3 work items + 1 terminal")

	finished, prev := 0, int32(0)
	for i, e := range events {
		require.NotNil(t, e.Progress, "every VALIDATION_PROGRESS event carries a Progress payload")
		assert.Equal(t, int32(3), e.Progress.Total, "total is constant for the whole pass (event %d)", i)
		assert.GreaterOrEqual(t, e.Progress.Done, prev, "done never decreases (event %d)", i)
		prev = e.Progress.Done
		assert.Equal(t, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC, e.Progress.Kind)
		if e.Progress.Finished {
			finished++
		}
	}
	assert.Equal(t, 1, finished, "exactly one finished=true per pass (acceptance criterion #1)")
	assert.True(t, events[len(events)-1].Progress.Finished, "the terminal is the LAST event")
}

// TestValidationProgress_NormalExitTerminalIsExact covers the defer-order invariant: because each
// worker's markDone is the LAST-registered defer, LIFO runs it before wg.Done(),
// so wg.Wait() cannot return with a mark pending and the normal-exit terminal is
// EXACT. Move markDone out of that slot and this test reports done < total.
//
// ⚠️ maxWorkers MUST STAY == len(clusters). The original
// shape passed maxWorkers = 1 on the reasoning that "full serialisation makes a
// mark escaping its defer slot maximally visible". That reasoning is BACKWARDS
// and was measured to be: with maxWorkers = 1 the pass is serialised, only the
// LAST worker's markDone races wg.Wait(), and it wins that race essentially
// always because validateAllClusters does a channel close, a select wake-up and
// a full TypedWithFields Debug record (an allocation) between wg.Wait()
// returning and `defer prog.finish()` firing. Measured against production code
// with markDone moved to the FIRST-registered defer slot: maxWorkers = 1 PASSED
// 50/50 runs (30 plain + 20 -race), i.e. did not guard the invariant at all;
// maxWorkers = 4 FAILED 30/30 on the same mutation and PASSES 150/150 on
// correct code (100 plain + 50 -race). With maxWorkers == len(clusters) every
// worker races wg.Wait(), which is the condition the invariant actually governs.
//
// cluster_health.go names THIS test as the invariant's regression guard, so the value of
// maxWorkers here is load-bearing, not a fixture detail.
func TestValidationProgress_NormalExitTerminalIsExact(t *testing.T) {
	clusters := map[string]*Cluster{
		"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"c2": mockCluster("c2", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"c3": mockCluster("c3", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"c4": mockCluster("c4", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	}
	cm := createTestClusterManager(t, clusters)
	cm.validateClusterFn = func(context.Context, string) error { return assertErr("validated") }
	drain := captureProgress(cm)

	// maxWorkers == len(clusters): all four workers run concurrently, so ALL FOUR
	// marks race wg.Wait() instead of just the last one. See the ⚠️ note above —
	// this number is the difference between a guard and a no-op.
	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	events := drain()
	require.NotEmpty(t, events)
	terminal := events[len(events)-1]
	require.True(t, terminal.Progress.Finished)
	assert.Equal(t, int32(4), terminal.Progress.Total)
	assert.Equal(t, int32(4), terminal.Progress.Done,
		"normal-exit terminal must be EXACT: done == bucket total (markDone must stay the LAST-registered defer)")
}

// TestValidationProgress_EmptyBuckets_StillEmitsTerminal covers exit #1 — the
// bare `return` the single `defer prog.finish()` exists to cover. Without it
// this pass returned silently and a client would wait forever.
func TestValidationProgress_EmptyBuckets_StillEmitsTerminal(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 2,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	events := drain()
	require.Len(t, events, 1, "empty-bucket pass emits exactly the terminal (exit #1)")
	assert.Equal(t, int32(0), events[0].Progress.Done)
	assert.Equal(t, int32(0), events[0].Progress.Total)
	assert.True(t, events[0].Progress.Finished)
	assert.Equal(t, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL, events[0].Progress.Kind)
}

// TestValidationProgress_CooldownSkippedExcludedFromTotal covers that
// clusters the IsBackgroundPaused full-skip drops are NOT
// counted in total. Only a Cooldown-ONLY cluster reaches that skip — NeedsAuth is
// routed to the reachability bucket by the earlier first-match arm, so it WOULD
// be counted.
func TestValidationProgress_CooldownSkippedExcludedFromTotal(t *testing.T) {
	clusters := map[string]*Cluster{
		"live":     mockCluster("live", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"cooldown": mockCluster("cooldown", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	}
	cm := createTestClusterManager(t, clusters)
	cm.execAuthEngine = execauth.NewEngine(context.Background(),
		30*time.Second, 30*time.Second, time.Second, nil)
	// Cooldown keyed by clusterID (== the cm.clusters map key), which is what
	// IsBackgroundPaused reads through to.
	cm.execAuthEngine.ArmCooldownForTest("cooldown")
	cm.validateClusterFn = func(context.Context, string) error { return assertErr("validated") }
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 2,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	events := drain()
	require.NotEmpty(t, events)
	for i, e := range events {
		assert.Equal(t, int32(1), e.Progress.Total,
			"the cooldown-skipped cluster is NOT in total (event %d)", i)
	}
	terminal := events[len(events)-1]
	assert.True(t, terminal.Progress.Finished)
	assert.Equal(t, int32(1), terminal.Progress.Done, "only the live cluster is a work item")
}

// TestValidationProgress_KindMatchesProductionTrigger covers the kind
// wiring. The compiler already forbids omitting the kind, so
// these guard against naming the WRONG one.
//
// HONEST COVERAGE NOTE: INITIAL and FORCED are asserted through their real
// production entry points. The PERIODIC site (cluster_health.go ticker arm) lives
// inside startHealthValidator's select and has no directly callable entry point;
// it is covered by review, not by this test.
func TestValidationProgress_KindMatchesProductionTrigger(t *testing.T) {
	t.Run("runInitialValidation → INITIAL", func(t *testing.T) {
		cm := createTestClusterManager(t, map[string]*Cluster{
			"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		})
		cm.validateClusterFn = func(context.Context, string) error { return assertErr("validated") }
		drain := captureProgress(cm)

		cm.runInitialValidation(context.Background())

		events := drain()
		require.NotEmpty(t, events)
		for _, e := range events {
			assert.Equal(t, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL, e.Progress.Kind)
		}
	})

	t.Run("RunValidationAll → FORCED", func(t *testing.T) {
		cm := createTestClusterManager(t, map[string]*Cluster{
			"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		})
		cm.validateClusterFn = func(context.Context, string) error { return assertErr("validated") }
		drain := captureProgress(cm)

		// RunValidationAll's contract: call only after the gate is taken; it
		// releases it via defer (cluster_health.go:1031).
		require.True(t, cm.validatingNow.CompareAndSwap(false, true), "gate must be free")
		cm.RunValidationAll()

		events := drain()
		require.NotEmpty(t, events)
		for _, e := range events {
			assert.Equal(t, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED, e.Progress.Kind)
		}
	})
}

// TestValidationProgress_EventCarriesNoClusterPayload covers acceptance criterion
// #5: the event is Cluster-less, exactly like HEARTBEAT, so an old client that
// does not know the Action ignores it instead of mis-rendering a cluster.
func TestValidationProgress_EventCarriesNoClusterPayload(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	})
	cm.validateClusterFn = func(context.Context, string) error { return assertErr("validated") }
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 1,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED)

	events := drain()
	require.NotEmpty(t, events)
	for i, e := range events {
		assert.Nil(t, e.Cluster, "progress events carry no cluster data (event %d)", i)
		assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED, e.ChangeType,
			"change_type is meaningless for progress and must stay unset (event %d)", i)
		// The nil-receiver guard the two production log lines rely on.
		assert.Equal(t, "", e.Cluster.GetId(), "GetId() on a nil Cluster is safe (event %d)", i)
	}
}

// -----------------------------------------------------------------------------
// AUGMENTED — multi-bucket coverage
// -----------------------------------------------------------------------------

// fourBucketClusters returns four clusters, one per validateAllClusters dispatch
// bucket. Servers are distinct so wireFourBuckets can attribute a dial to a
// cluster by host:port, the way TestReachabilityDispatch_DispatchBuckets_pinnedOrder
// (cluster_health_test.go) does.
//
//	full-ctx       → clusterIDs          (full validation — non-exec user)
//	needsauth-ctx  → pausedIDs           (reachability-only)
//	unverified-ctx → unverifiedReachIDs  (reachability-only)
//	healthy-ctx    → healthyReachIDs     (reachability-only)
func fourBucketClusters() map[string]*Cluster {
	return map[string]*Cluster{
		"full-ctx": {ID: "full-ctx", Name: "full-ctx", Context: "full-ctx",
			Server: "https://10.0.0.1:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
		"needsauth-ctx": {ID: "needsauth-ctx", Name: "needsauth-ctx", Context: "needsauth-ctx",
			Server: "https://10.0.0.2:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
		"unverified-ctx": {ID: "unverified-ctx", Name: "unverified-ctx", Context: "unverified-ctx",
			Server: "https://10.0.0.3:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
		"healthy-ctx": {ID: "healthy-ctx", Name: "healthy-ctx", Context: "healthy-ctx",
			Server: "https://10.0.0.4:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
	}
}

// wireFourBuckets installs the kubeconfig, the auth state, the failing dialer and
// the recording validateClusterFn that put each fourBucketClusters() entry in its
// own bucket, and returns readers for what was actually dialed / full-validated.
//
// ⚠️ THE ROUTING ASSERTIONS ARE MANDATORY, NOT DECORATION. If a future dispatch
// reorder collapsed all four clusters into one bucket, `total` would still be 4
// and a bare total-is-4 assertion would keep passing while covering nothing —
// the same class of fake guard. assertRouting() below proves
// the fixture still spans four buckets before any progress claim is made.
//
// dialFail (never dialOK) on purpose: a REACHABLE NeedsAuth cluster is an up-edge
// and the NeedsAuth arm then spawns a detached silentRevalidateNeedsAuth goroutine,
// which the package goleak gate (main_test.go) would flag.
func wireFourBuckets(t *testing.T, cm *ClusterManager) (assertRouting func()) {
	t.Helper()
	cm.managerConfig.ReachabilityProbeTimeout = time.Second

	execBlock := func() *clientcmdapi.AuthInfo {
		return &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token"},
			APIVersion: "client.authentication.k8s.io/v1",
		}}
	}
	cm.config = &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			"full-ctx":       {AuthInfo: "full-user"},
			"needsauth-ctx":  {AuthInfo: "needsauth-user"},
			"unverified-ctx": {AuthInfo: "unverified-user"},
			"healthy-ctx":    {AuthInfo: "healthy-user"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			"full-user":       {Token: "static-bearer"}, // non-exec → full bucket
			"needsauth-user":  execBlock(),
			"unverified-user": execBlock(),
			"healthy-user":    execBlock(),
		},
	}
	cm.OnAuthFailure("needsauth-ctx", true, false) // classSilent=false → NeedsAuth
	require.True(t, cm.IsNeedsAuth("needsauth-ctx"), "fixture: needsauth-ctx must own NeedsAuth")
	require.False(t, cm.IsBackgroundPaused("full-ctx"), "fixture: full-ctx must not be paused")

	var mu sync.Mutex
	dialed := map[string]struct{}{}
	byAddr := map[string]string{
		"10.0.0.2:6443": "needsauth-ctx",
		"10.0.0.3:6443": "unverified-ctx",
		"10.0.0.4:6443": "healthy-ctx",
	}
	cm.reachabilityDialFn = func(_, addr string, _ time.Duration) (net.Conn, error) {
		mu.Lock()
		if id, ok := byAddr[addr]; ok {
			dialed[id] = struct{}{}
		}
		mu.Unlock()
		return nil, fmt.Errorf("dial tcp %s: i/o timeout", addr)
	}

	validated := map[string]struct{}{}
	cm.validateClusterFn = func(_ context.Context, id string) error {
		mu.Lock()
		validated[id] = struct{}{}
		mu.Unlock()
		// Non-nil keeps the worker off the unguarded updateDiscoveryCache path.
		return assertErr("validated")
	}

	return func() {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		for _, id := range []string{"needsauth-ctx", "unverified-ctx", "healthy-ctx"} {
			_, ok := dialed[id]
			require.True(t, ok,
				"fixture must still route %s to a reachability bucket — else this case spans fewer than four buckets", id)
		}
		_, ok := validated["full-ctx"]
		require.True(t, ok, "fixture must still route full-ctx to the FULL validation bucket")
		require.Len(t, validated, 1, "only full-ctx may be full-validated (reachability buckets never are)")
	}
}

// TestValidationProgress_AllFourBucketsCountedAndMarked proves the pass total is
// the sum over ALL FOUR dispatch buckets and that EVERY bucket's worker marks
// itself — the four `defer prog.markDone(id)` registrations at
// cluster_health.go:434 / :482 / :549 / :616. The six baseline cases only ever
// drive the FULL bucket, so before this case three of those four defers had no
// progress coverage at all, and a bucket missing from `total` was invisible.
//
// Runs on the WRAPPED arm (ValidationHardTimeout > 0, the select at
// cluster_health.go:669) — production is clamped to ≥30s, and the baseline cases
// all run on the DISABLED arm because createTestClusterManager leaves
// ValidationHardTimeout at zero. No worker blocks, so `case <-done` is taken
// deterministically; the 30s bound only has to outlast four instant workers.
//
// maxWorkers == len(clusters) for the same reason as
// TestValidationProgress_NormalExitTerminalIsExact: every
// worker must race wg.Wait() for done == total to mean anything.
//
// ⚠️ MUTATION-VERIFIED against broken production code (three separate mutations,
// each reverted afterwards). None of the ten baseline cases went red on any of
// them:
//   - `total` with len(unverifiedReachIDs) dropped → FAILS (total 3, want 4);
//   - `defer prog.markDone(id)` deleted from the UNVERIFIED arm → FAILS (4 events, want 5);
//   - `defer prog.markDone(id)` deleted from the HEALTHY arm → FAILS (4 events, want 5).
//
// Green against correct code: 40/40 plain + 15/15 -race.
func TestValidationProgress_AllFourBucketsCountedAndMarked(t *testing.T) {
	cm := createTestClusterManager(t, fourBucketClusters())
	cm.managerConfig.ValidationHardTimeout = 30 * time.Second // wrapped arm, normal completion
	assertRouting := wireFourBuckets(t, cm)
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	assertRouting() // the fixture really does span four buckets — see wireFourBuckets

	events := drain()
	require.Len(t, events, 5, "4 work items (one per bucket) + 1 terminal")

	finished, prev := 0, int32(0)
	for i, e := range events {
		require.NotNil(t, e.Progress, "event %d carries a Progress payload", i)
		assert.Equal(t, int32(4), e.Progress.Total,
			"total is the sum over ALL FOUR buckets, constant for the pass (event %d)", i)
		assert.GreaterOrEqual(t, e.Progress.Done, prev, "done never decreases (event %d)", i)
		prev = e.Progress.Done
		if e.Progress.Finished {
			finished++
		}
	}
	assert.Equal(t, 1, finished, "exactly one finished=true per pass")

	terminal := events[len(events)-1]
	require.True(t, terminal.Progress.Finished, "the terminal is the LAST event")
	assert.Equal(t, int32(4), terminal.Progress.Done,
		"every bucket's worker marks itself: the reachability arms carry the same LAST-registered markDone defer as the full arm")
}

// newDebugFileLoggerCM is newFileLoggerCM (cluster_health_hardtimeout_test.go:53)
// at DEBUG rather than WARN, so a test can read back the NORMAL-exit
// "Cluster validation batch completed" record. That line is Debug, which is why
// the baseline identity case had to assert on the hard-timeout WARN line instead.
func newDebugFileLoggerCM(t *testing.T, clusters map[string]*Cluster) (*ClusterManager, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "scout-test-debug.log")
	lg, err := logpkg.New(&logpkg.Config{
		Level:     logpkg.LevelDebug, // the completion line is Debug, not Warn
		Format:    "json",
		Output:    logPath,
		Component: "scout-test",
	})
	require.NoError(t, err)

	cm := createTestClusterManager(t, clusters)
	cm.logger = lg
	return cm, logPath
}

// readCompletionClustersCount is readPassClustersCount's sibling for the
// NORMAL-exit completion record (cluster_health.go:731-739).
func readCompletionClustersCount(t *testing.T, logPath string) (int, bool) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	for _, line := range splitNonEmptyLines(raw) {
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec["message"] != "Cluster validation batch completed" {
			continue
		}
		n, ok := rec["clusters_count"].(float64) // encoding/json → float64
		if !ok {
			return 0, true // line present, field absent or differently typed
		}
		return int(n), true
	}
	return 0, false
}

// TestValidationProgress_TotalMatchesCompletionLogAcrossBuckets is the
// identity assertion WITH TEETH, and exists because the
// baseline one has none: its fixture is three FULL-bucket clusters, so any two
// sums over the bucket lengths agree and a dropped bucket stays invisible
// (measured there: 10/10 green against a four-term sum with a term removed).
//
// Two things differ here, both deliberate:
//  1. FOUR BUCKETS, one cluster each — so the streamed total and the logged
//     clusters_count disagree the moment either stops being the shared `total`
//     from cluster_health.go:347.
//  2. THE NORMAL EXIT, read off the completion Debug line, instead of the
//     hard-timeout WARN line. No worker is parked, nothing waits on a deadline,
//     so this case carries none of the timing sensitivity that made the baseline
//     one decline a wider fixture.
//
// It still does NOT assert the structural property (ONE variable read by three
// sites) — that is unobservable at runtime and stays with review plus the [grep]
// criteria in tasks/phase-4-progress-integration.md. What it does assert is the
// consequence a re-introduced INDEPENDENT sum would violate.
//
// ⚠️ MUTATION-VERIFIED. Mutation:
// replace `clusters_count: total` with the independent sum
// `len(clusterIDs)+len(pausedIDs)+len(unverifiedReachIDs)` (one bucket dropped)
// at BOTH log sites — the completion Debug line this case reads and the
// hard-timeout WARN line the baseline case reads. Measured over 5 runs each:
//
//	this case                                     → FAILED 5/5 (3 != 4)
//	TestValidationProgress_TotalMatchesPassLogClustersCount → PASSED 5/5
//
// i.e. the baseline identity test does not detect a dropped bucket even at its
// own log site, because all three of its clusters land in the FULL bucket. Both
// mutations reverted afterwards.
func TestValidationProgress_TotalMatchesCompletionLogAcrossBuckets(t *testing.T) {
	cm, logPath := newDebugFileLoggerCM(t, fourBucketClusters())
	assertRouting := wireFourBuckets(t, cm)
	drain := captureProgress(cm)

	// ValidationHardTimeout stays 0 (createTestClusterManager's default) → the
	// disabled arm's plain `<-done` wait, i.e. the normal fall-through that emits
	// the completion record.
	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	assertRouting()

	events := drain()
	require.NotEmpty(t, events)
	terminal := events[len(events)-1]
	require.True(t, terminal.Progress.Finished)

	logged, found := readCompletionClustersCount(t, logPath)
	require.True(t, found, "the normal-completion Debug line must be present")
	assert.Equal(t, int32(logged), terminal.Progress.Total,
		"streamed total == the pass log's clusters_count (ONE shared variable)")
	assert.Equal(t, int32(4), terminal.Progress.Total,
		"and the shared value spans all four buckets — a dropped bucket breaks the line above, unlike a single-bucket fixture")
}

// TestValidationProgress_EarlyReturningWorkerStillCounts pins that a work item
// which returns from the MIDDLE of its body is still counted. Every reachability
// arm has such a path — probeReachability's skip=true (embedded / hasProxy / bad
// host) returns before any stamp — and an empty Server reaches it without a dial
// (cluster_health_test.go TestReachabilityDispatch_HealthyArm_edgeSkip_noDemote).
//
// This is the second half of the ordering invariant. The first is about the defer SLOT (last
// registered, so LIFO runs it before wg.Done); this is about markDone being a
// DEFER AT ALL. Rewrite it as a tail call at the bottom of a worker body — a
// natural-looking simplification, since the happy path reaches the bottom — and
// every early-return work item silently stops counting: the terminal reports
// done < total forever on a kubeconfig with any skip-eligible cluster.
//
// ⚠️ MUTATION-VERIFIED: `defer prog.markDone(id)` in the HEALTHY arm replaced by a
// `prog.markDone(id)` tail call at the end of the worker body → FAILS here
// (done 1, want 2) while every baseline case AND
// TestValidationProgress_AllFourBucketsCountedAndMarked stay green — none of
// them drives a work item that returns before the bottom of its body, so the two
// multi-bucket cases are complementary rather than redundant. Reverted
// afterwards.
func TestValidationProgress_EarlyReturningWorkerStillCounts(t *testing.T) {
	clusters := map[string]*Cluster{
		// Empty Server → reachabilityHostPort fails → skip=true → the HEALTHY worker
		// returns from the middle of its body, before any dial.
		"skip-ctx": {ID: "skip-ctx", Name: "skip-ctx", Context: "skip-ctx",
			Server: "", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
		"full-ctx": {ID: "full-ctx", Name: "full-ctx", Context: "full-ctx",
			Server: "https://10.0.0.1:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
	}
	cm := createTestClusterManager(t, clusters)
	cm.managerConfig.ReachabilityProbeTimeout = time.Second
	cm.config = &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			"skip-ctx": {AuthInfo: "skip-user"},
			"full-ctx": {AuthInfo: "full-user"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			// Exec → clusterRequiresInteractiveAuth → healthyReachIDs.
			"skip-user": {Exec: &clientcmdapi.ExecConfig{
				Command: "kubelogin", Args: []string{"get-token"},
				APIVersion: "client.authentication.k8s.io/v1",
			}},
			"full-user": {Token: "static-bearer"}, // non-exec → full bucket
		},
	}
	require.True(t, cm.clusterRequiresInteractiveAuth(cm.config, "skip-ctx"),
		"fixture: skip-ctx must route to the HEALTHY reachability bucket")

	var dialed int32
	cm.reachabilityDialFn = func(_, addr string, _ time.Duration) (net.Conn, error) {
		atomic.AddInt32(&dialed, 1)
		return nil, fmt.Errorf("dial tcp %s: i/o timeout", addr)
	}
	cm.validateClusterFn = func(context.Context, string) error { return assertErr("validated") }
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 2,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	assert.Equal(t, int32(0), atomic.LoadInt32(&dialed),
		"fixture: an empty Server must skip BEFORE the dial — else this is not the early-return path")

	events := drain()
	require.NotEmpty(t, events)
	terminal := events[len(events)-1]
	require.True(t, terminal.Progress.Finished)
	assert.Equal(t, int32(2), terminal.Progress.Total, "both clusters are work items")
	assert.Equal(t, int32(2), terminal.Progress.Done,
		"a work item that returns early is still counted — markDone must be a DEFER, not a tail call")
}
