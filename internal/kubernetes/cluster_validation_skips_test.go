// cluster_validation_skips_test.go — unit coverage for the skip
// accounting: the clusters a validation pass does NOT dispatch, the one Info
// record that names them, and the `skipped` counter that now rides the
// VALIDATION_PROGRESS stream beside `total`.
//
// WHY THIS FILE EXISTS AT ALL. The IsBackgroundPaused arm of the bucket sort was
// a bare `continue`: a cluster dropped there produced no log line, and the pass
// then reported its four-bucket sum under the SAME field name RunValidationAll
// had already used for the registered count. Nine gke clusters could therefore
// fall out of every pass for two hours with nothing to observe but a progress
// denominator that had silently shrunk (49 of 58). These cases pin the
// observability that closes that gap.
//
// THE FIXTURE IS THE PRODUCTION SHAPE, NOT A CONVENIENT ONE. The fifth cluster
// carries a Silent exec plugin (gke-gcloud-auth-plugin), owner status HEALTHY and
// an armed cooldown — the exact combination that walks past arms 1-3 of the
// first-match sort and lands on arm 4. withCooldownSilentCluster asserts all
// three of those preconditions, because a fixture that stopped modelling the bug
// would leave every case below passing while covering nothing.
//
// ⚠️ EVERY CASE HERE IS MUTATION-VERIFIED — see the note on each. A green run
// against correct code proves nothing on its own; this file exists because the
// previous state of the code was "looks right, observes nothing".
package kubernetes

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
)

// skipFixtureCtx is the cluster that must end up skipped: Silent plugin, HEALTHY
// owner, armed cooldown.
const skipFixtureCtx = "silent-cooldown-ctx"

// skipRecordMessage is the message logPassSkips emits. Kept as a constant so a
// rename in production breaks compilation of these tests rather than silently
// making them read nothing.
const skipRecordMessage = "Validation pass skipped clusters"

// fourBucketsPlusSkipped is fourBucketClusters() plus the one cluster that the
// sort refuses. Registered == 5, dispatched == 4, skipped == 1.
func fourBucketsPlusSkipped() map[string]*Cluster {
	clusters := fourBucketClusters()
	clusters[skipFixtureCtx] = &Cluster{
		ID: skipFixtureCtx, Name: skipFixtureCtx, Context: skipFixtureCtx,
		Server: "https://10.0.0.5:6443",
		Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
	}
	return clusters
}

// withCooldownSilentCluster wires skipFixtureCtx into a CM already prepared by
// wireFourBuckets (which installs cm.config wholesale — hence the ordering) and
// arms its cooldown.
//
// The engine is shut down via t.Cleanup: the package goleak gate (main_test.go)
// flags its goroutines otherwise, which is the same trap wireFourBuckets
// documents for the NeedsAuth revalidation goroutine.
func withCooldownSilentCluster(t *testing.T, cm *ClusterManager) {
	t.Helper()

	cm.config.Contexts[skipFixtureCtx] = &clientcmdapi.Context{AuthInfo: "silent-user"}
	cm.config.AuthInfos["silent-user"] = &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{
		Command:    "gke-gcloud-auth-plugin",
		APIVersion: "client.authentication.k8s.io/v1",
	}}

	cm.execAuthEngine = execauth.NewEngine(context.Background(), 30*time.Second, 30*time.Second, time.Second, nil)
	t.Cleanup(cm.execAuthEngine.Shutdown)
	cm.execAuthEngine.ArmCooldownForTest(skipFixtureCtx)

	assertSkipFixtureStillModelsTheBug(t, cm)
}

// assertSkipFixtureStillModelsTheBug pins the three preconditions that place the
// cluster on arm 4 of the first-match sort and nowhere else. If a future dispatch
// reorder moved it into a reachability bucket, `skipped` would go to 0 and every
// case below would still be "green" — proving nothing.
func assertSkipFixtureStillModelsTheBug(t *testing.T, cm *ClusterManager) {
	t.Helper()
	require.False(t, cm.IsNeedsAuth(skipFixtureCtx),
		"fixture: a Silent-class cluster never owns NeedsAuth — arm 2 must not catch it")
	require.False(t, cm.clusterRequiresInteractiveAuth(cm.config, skipFixtureCtx),
		"fixture: gke-gcloud-auth-plugin classifies Silent — arm 3 must not catch it")
	require.True(t, cm.IsBackgroundPaused(skipFixtureCtx),
		"fixture: the armed cooldown is what makes arm 4 catch it")
}

// readSkipRecord returns the LAST skip record in the log, or ok=false if
// the pass emitted none.
func readSkipRecord(t *testing.T, logPath string) (map[string]any, bool) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)

	var found map[string]any
	for _, line := range splitNonEmptyLines(raw) {
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec["message"] == skipRecordMessage {
			found = rec
		}
	}
	return found, found != nil
}

// newSkipFixtureCM builds the five-cluster fixture on a DEBUG file logger and
// returns everything the cases need. The Info skip record is captured by a Debug
// logger too — the level only has to be low enough.
func newSkipFixtureCM(t *testing.T) (cm *ClusterManager, logPath string, assertRouting func()) {
	t.Helper()
	cm, logPath = newDebugFileLoggerCM(t, fourBucketsPlusSkipped())
	assertRouting = wireFourBuckets(t, cm)
	withCooldownSilentCluster(t, cm)
	return cm, logPath, assertRouting
}

// TestPassSkips_SkippedClusterIsNamedWithReason is the case the whole issue is
// about: the pass that drops a cluster now says WHICH cluster and WHY, in one
// record, at Info.
//
// ⚠️ MUTATION-VERIFIED. Mutation: delete `skips.add(clusterID, reason)` from the
// IsBackgroundPaused arm (cluster_health.go) — skipped_clusters comes back empty
// and skipped_listed 0, so this case FAILS while the pass still "works". Both
// reverted afterwards.
func TestPassSkips_SkippedClusterIsNamedWithReason(t *testing.T) {
	cm, logPath, assertRouting := newSkipFixtureCM(t)

	cm.validateAllClusters(context.Background(), 5,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	assertRouting() // the four dispatched clusters really did span four buckets

	rec, ok := readSkipRecord(t, logPath)
	require.True(t, ok, "a pass that skipped a cluster MUST leave the skip record")

	assert.Equal(t, float64(5), rec["registered_count"], "five clusters are registered")
	assert.Equal(t, float64(4), rec["dispatched_count"], "four of them reached a bucket")
	assert.Equal(t, float64(1), rec["skipped_count"], "the fifth did not")
	assert.Equal(t, float64(1), rec["skipped_listed"], "and the accounting collected it by name")
	assert.Equal(t, []any{skipFixtureCtx}, rec["skipped_clusters"],
		"the record NAMES the cluster — a count alone is what made this take two hours to attribute")
	assert.Equal(t, "cooldown=1", rec["skipped_by_reason"],
		"and the reason comes from the evaluation that decided the pause, not a second racy read")
	assert.Equal(t, "VALIDATION_PASS_KIND_PERIODIC", rec["pass_kind"])
}

// TestPassSkips_DerivedCountAndNamedListAgree pins the identity that makes a
// FUTURE fifth skip arm detectable: skipped_count is derived (registered minus
// dispatched) and is therefore always right, while skipped_listed only counts
// what the accounting was actually told about. A new `continue` that forgets
// skips.add makes them disagree.
//
// ⚠️ MUTATION-VERIFIED, and the mutation is deliberately NOT the one used above —
// otherwise this case would only be a second reading of the same defect.
// Mutation: add a fifth, unaccounted arm to the sort,
// `if clusterID == "full-ctx" { continue }`, just before the IsBackgroundPaused
// arm. Result: registered 5, dispatched 3, skipped_count 2, skipped_listed 1 →
// this case FAILS on the identity. Measured, and stated honestly: it takes three
// of its siblings down with it (Named / ReachesTheWire / HealthyPassEmitsNoRecord
// all fail too, because a cluster vanishing from the dispatch changes what they
// read as well) — the point of this case is not that it fails ALONE, it is that
// it fails on the ONE property that a silently-added skip arm violates by
// construction, without needing a fixture that anticipates the new arm. Reverted
// afterwards.
func TestPassSkips_DerivedCountAndNamedListAgree(t *testing.T) {
	cm, logPath, _ := newSkipFixtureCM(t)

	cm.validateAllClusters(context.Background(), 5,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	rec, ok := readSkipRecord(t, logPath)
	require.True(t, ok)

	registered, _ := rec["registered_count"].(float64)
	dispatched, _ := rec["dispatched_count"].(float64)
	derived, _ := rec["skipped_count"].(float64)
	listed, _ := rec["skipped_listed"].(float64)

	assert.Equal(t, registered, dispatched+listed,
		"every registered cluster either reached a bucket or was NAMED as skipped — a skip arm that reports neither is exactly what this asserts against")
	assert.Equal(t, derived, listed,
		"the two counts are computed by different routes ON PURPOSE; today they must agree")
}

// TestPassSkips_SkippedReachesTheWire covers the client half: before this field a
// pass that skipped clusters and a pass that had fewer clusters were
// indistinguishable on the stream — both just carried a smaller `total`.
//
// ⚠️ MUTATION-VERIFIED. Mutation: pass a literal 0 instead of registered-total
// into newPassProgress (cluster_health.go) — every event carries Skipped 0, so
// this case and EverythingSkippedStillReports fail while the three log-reading
// cases stay GREEN. That split is the point: the record and the stream are two
// independent claims and neither one covers the other. Reverted afterwards.
func TestPassSkips_SkippedReachesTheWire(t *testing.T) {
	cm, _, _ := newSkipFixtureCM(t)
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 5,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	events := drain()
	require.NotEmpty(t, events)
	for i, e := range events {
		require.NotNil(t, e.Progress, "event %d carries a Progress payload", i)
		assert.Equal(t, int32(4), e.Progress.Total, "total stays the four-bucket sum (event %d)", i)
		assert.Equal(t, int32(1), e.Progress.Skipped,
			"skipped is constant for the pass, like total (event %d)", i)
	}

	terminal := events[len(events)-1]
	require.True(t, terminal.Progress.Finished)
	assert.Equal(t, int32(5), terminal.Progress.Total+terminal.Progress.Skipped,
		"total + skipped restores the registered count on the wire — the client needs no extra field")
}

// TestPassSkips_HealthyPassEmitsNoRecord pins the quiet half of the design
// decision: the record is Info and Info is loud, so a pass that skipped nothing
// must add NO line at all. At a 60s tick the alternative is 1440 lines a day
// saying nothing happened.
//
// ⚠️ MUTATION-VERIFIED. Mutation: drop the `if skipped <= 0 && skips.len() == 0`
// guard from logPassSkips — the healthy pass starts emitting and this case FAILS.
// Reverted afterwards.
func TestPassSkips_HealthyPassEmitsNoRecord(t *testing.T) {
	cm, logPath := newDebugFileLoggerCM(t, fourBucketClusters())
	assertRouting := wireFourBuckets(t, cm)
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 4,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	assertRouting()

	_, ok := readSkipRecord(t, logPath)
	assert.False(t, ok, "a pass that dispatched everything writes no skip record")

	events := drain()
	require.NotEmpty(t, events)
	assert.Equal(t, int32(0), events[len(events)-1].Progress.Skipped,
		"and the wire says zero rather than omitting the fact")
}

// TestPassSkips_ClusterListIsSorted pins that the names come out in a stable
// order. They are collected in Go map-iteration order, so without a sort two
// consecutive passes over the SAME stuck set print the same nine clusters
// starting from a different one — measured on a live run (three passes, three
// different leading names). That makes the lines impossible to compare by eye and
// makes a diff of two snapshots report a change that did not happen.
//
// Drives passSkips directly rather than through a pass: a fixture with two skipped
// clusters would only catch an unsorted implementation about half the time, and a
// guard that passes half the time is not a guard.
//
// ⚠️ MUTATION-VERIFIED. Mutation: remove `sort.Strings(skips.ids)` from
// logPassSkips — this case FAILS deterministically (insertion order preserved:
// z-ctx before a-ctx). Reverted afterwards.
func TestPassSkips_ClusterListIsSorted(t *testing.T) {
	cm, logPath := newDebugFileLoggerCM(t, map[string]*Cluster{})

	skips := newPassSkips()
	skips.add("z-ctx", pauseReasonCooldown)
	skips.add("a-ctx", pauseReasonNeedsAuth)
	skips.add("m-ctx", pauseReasonCooldown)
	cm.logPassSkips(pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC, 3, 0, skips)

	rec, ok := readSkipRecord(t, logPath)
	require.True(t, ok)
	assert.Equal(t, []any{"a-ctx", "m-ctx", "z-ctx"}, rec["skipped_clusters"],
		"names are sorted, so the same stuck set prints the same line every pass")
	assert.Equal(t, "cooldown=2,needs_auth=1", rec["skipped_by_reason"],
		"and the per-reason tally is sorted by reason for the same reason")
}

// TestPassSkips_EverythingSkippedStillReports covers the exit that reports
// EARLIEST and used to report least: when every registered cluster is skipped the
// four-bucket total is 0, validateAllClusters takes its empty-bucket early return
// — and that is precisely the pass most worth a line. The record is emitted
// BEFORE that return for this reason.
//
// ⚠️ MUTATION-VERIFIED. Mutation: move the cm.logPassSkips call below the
// `if total == 0 { return }` early return — the record disappears entirely for a
// fully-locked-out cluster set and this case FAILS, while all four cases above
// stay GREEN because their fixtures always dispatch something. Reverted
// afterwards.
//
// ⚠️ THIS CASE WAS MOVED FROM KIND_FORCED TO KIND_PERIODIC, and it is NOT deleted.
// A FORCED pass now DISPATCHES a cooldown-paused cluster instead of skipping it,
// so the total=0 / skipped=1 shape asserted below no longer occurs on FORCED at all:
// left there, this case would invert. It is also the ONLY case in this file that
// exercised the four-buckets-empty early return, so deleting it would leave that return
// with no cover whatsoever. PERIODIC is where the shape still occurs, and the early
// return is kind-agnostic, so the case keeps testing exactly what it was written for.
func TestPassSkips_EverythingSkippedStillReports(t *testing.T) {
	only := map[string]*Cluster{
		skipFixtureCtx: {
			ID: skipFixtureCtx, Name: skipFixtureCtx, Context: skipFixtureCtx,
			Server: "https://10.0.0.5:6443",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
	}
	cm, logPath := newDebugFileLoggerCM(t, only)
	cm.config = &clientcmdapi.Config{
		Contexts:  map[string]*clientcmdapi.Context{},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{},
	}
	withCooldownSilentCluster(t, cm)
	drain := captureProgress(cm)

	cm.validateAllClusters(context.Background(), 2,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	rec, ok := readSkipRecord(t, logPath)
	require.True(t, ok, "the empty-bucket exit must still report what it skipped")
	assert.Equal(t, float64(1), rec["registered_count"])
	assert.Equal(t, float64(0), rec["dispatched_count"])
	assert.Equal(t, float64(1), rec["skipped_count"])
	assert.Equal(t, []any{skipFixtureCtx}, rec["skipped_clusters"])

	events := drain()
	require.Len(t, events, 1, "the empty-bucket exit emits the terminal and nothing else")
	assert.True(t, events[0].Progress.Finished)
	assert.Equal(t, int32(0), events[0].Progress.Total)
	assert.Equal(t, int32(1), events[0].Progress.Skipped,
		"0 of 0 with 1 skipped — the shape a client must be able to tell from an empty kubeconfig")
}

// TestPassSkips_ForcedPassDispatchesCooldownCluster covers the forced-pass arm from the outside:
// a Silent cluster whose gate is shut is DISPATCHED by a FORCED pass rather than
// recorded as a skip. This is the half a user feels — an explicit ForceRevalidate
// must not have to wait out a TTL.
//
// ⚠️ MUTATION-VERIFIED. Mutation: drop the `kind == FORCED || kind == INITIAL` condition
// from arm 4 so every pass skips again. skipped_count goes back to 1 and this case
// FAILS, while the PERIODIC case below stays GREEN. Reverted.
func TestPassSkips_ForcedPassDispatchesCooldownCluster(t *testing.T) {
	cm, logPath, _ := newSkipFixtureCM(t)

	// ANTI-VACUITY PIN. assertRouting() is deliberately NOT used here: it asserts the
	// PRE-O2 routing ("only full-ctx may be full-validated"), and the whole point of
	// this case is that skipFixtureCtx now joins the full bucket on a FORCED pass — so
	// it fails by construction on a correct implementation. The property that actually
	// needs pinning is that the fixture still places the cluster on arm 4 and nowhere
	// else, which is exactly assertSkipFixtureStillModelsTheBug. Without it,
	// skipped_count==0 could mean "the fixture stopped modelling the bug".
	assertSkipFixtureStillModelsTheBug(t, cm)

	cm.validateAllClusters(context.Background(), 2,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED)

	rec, ok := readSkipRecord(t, logPath)
	if ok {
		assert.Equal(t, float64(0), rec["skipped_count"],
			"a FORCED pass must dispatch the cooldown-paused cluster, not skip it")
	}
}

// TestPassSkips_InitialPassDispatchesCooldownCluster is the same contract for the
// INITIAL pass. INITIAL is in the user-intent set — the first pass after startup
// or a kubeconfig reload — so KickInitialValidation must not be the odd route out that
// still returns a red verdict for a cooldown-locked cluster.
func TestPassSkips_InitialPassDispatchesCooldownCluster(t *testing.T) {
	cm, logPath, _ := newSkipFixtureCM(t)

	// Same anti-vacuity pin, same reason as the FORCED case above.
	assertSkipFixtureStillModelsTheBug(t, cm)

	cm.validateAllClusters(context.Background(), 2,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	rec, ok := readSkipRecord(t, logPath)
	if ok {
		assert.Equal(t, float64(0), rec["skipped_count"],
			"an INITIAL pass must dispatch the cooldown-paused cluster, not skip it")
	}
}

// TestPassSkips_PeriodicPassStillSkipsCooldownCluster is what makes the kind split
// FALSIFIABLE. Without it, an implementation that dispatched on EVERY kind would pass
// both cases above and would silently be variant B — no limiter at all on the expiry
// path. PERIODIC is the background cadence and its full-skip behaviour is unchanged.
func TestPassSkips_PeriodicPassStillSkipsCooldownCluster(t *testing.T) {
	cm, logPath, assertRouting := newSkipFixtureCM(t)

	cm.validateAllClusters(context.Background(), 2,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

	assertRouting()

	rec, ok := readSkipRecord(t, logPath)
	require.True(t, ok, "a PERIODIC pass must still record the skip")
	assert.Equal(t, float64(1), rec["skipped_count"],
		"PERIODIC keeps today's full skip — the kind split must be real, not a blanket dispatch")
	assert.Equal(t, []any{skipFixtureCtx}, rec["skipped_clusters"])
}
