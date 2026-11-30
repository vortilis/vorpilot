// Package kubernetes — cluster_validation_progress.go houses the pass-scoped
// progress accounting for ONE validateAllClusters sweep: the
// done/total summary streamed to WatchClusters subscribers as
// ClusterUpdate_VALIDATION_PROGRESS events.
//
// WHAT LIVES HERE: the passProgress value, its per-work-item mark (markDone)
// and its single terminal emission (finish); plus passSkips —
// the mirror-image accounting for the clusters the bucket sort did NOT dispatch,
// and the one log record that names them. Nothing else. It is a sibling file
// rather than more lines in cluster_health.go for the same reason
// cluster_reachability.go is one: cluster_health.go is already
// inside the file-size warning band.
//
// WHAT DELIBERATELY STAYS INLINE IN validateAllClusters: the four-bucket sort,
// the labeled dispatch arms, the semaphore, the WaitGroup, passCtx and the pass
// generation. Those close over the worker pool and are not standalone — the same
// rule cluster_reachability.go states for its own extraction. The progress
// object follows the pass-local convention of gen / semaphore / wg / completed
// (cluster_health.go): it is captured by the worker closures and dies
// with the pass. It is NEVER stored on ClusterManager, so it is unreachable from
// any watcher-side path — see the lock-order note below.
//
// EMISSION DESIGN IS FIXED: counting and sending happen inline in the
// deferred markDone. There is NO emitter goroutine, NO ticker, NO sampling
// interval and NO ENV knob for emission. Do not reintroduce them.
//
// TWO GUARDS:
//
//	Monotonicity. The done increment and the NotifyWatchers fan-out happen
//	    under ONE held mutex. NotifyWatchers takes watchersMutex.RLock (shared,
//	    cluster_notify.go), so two concurrent senders can otherwise reach the
//	    same watcher out of order and a client would see done go backwards.
//
//	Post-terminal muting. finish() sets closed under the same mutex; every
//	    later markDone returns without emitting. Armed inside finish() itself so
//	    the single `defer prog.finish()` in validateAllClusters covers ALL THREE
//	    exits (empty buckets, hard timeout, normal), not just the hard-timeout
//	    branch. A worker abandoned by the hard timeout can return tens of seconds
//	    later — possibly while the NEXT pass is live — and must stay silent.
//
// A KNOWN EXCEPTION, TAKEN KNOWINGLY: the usual rule is not to take
// s.mutex.RLock() around a `select { case ch <- event: }` on a hot path. The monotonicity guard
// holds mu across NotifyWatchers, which does exactly that. Four reasons it is
// correct here:
//
//  1. Ordering correctness outranks contention. A monotonic `done` is required;
//     releasing the lock before the send reopens exactly the
//     reordering the monotonicity guard exists to close.
//  2. The sends are NON-BLOCKING (select/default in cluster_notify.go), so
//     the lock is never held across a slow consumer.
//  3. Contention is bounded above by maxWorkers.
//  4. The lock order mu → watchersMutex is one-way and PASS-LOCAL: this object
//     is captured by worker closures and reachable from no watcher-side path, so
//     the reverse acquisition (watchersMutex held → progress read) is not merely
//     unwritten but unreachable. Storing the handle on ClusterManager would make
//     it reachable — that is precisely why that variant was rejected.
//
// Note: the RLock-around-select-send shape already exists in NotifyWatchers
// today. This file does not introduce it; the only novelty is
// the outer nesting of mu over it.
//
// Also the muting flag is a plain `closed bool` under the SAME mutex as
// the counter, NOT an atomic.Bool. An atomic flag beside mutex-guarded counter
// fields is a known anti-pattern. The muting meaning is preserved in full.
package kubernetes

import (
	"sort"
	"strconv"
	"strings"
	"sync"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// passSkips accumulates the clusters ONE bucket sort refused to dispatch, and
// why. Pass-local like passProgress, and single-goroutine by
// construction: it is written only from inside the sort loop, which runs under
// clustersMutex.RLock before any worker is spawned. No mutex on purpose — adding
// one would imply a concurrency that does not exist.
//
// WHY THIS EXISTS. The IsBackgroundPaused arm used to be a bare `continue`: a
// cluster dropped there produced no log line at all, and the pass then reported
// its four-bucket sum under the same field name (`clusters_count`) that
// RunValidationAll had already used for the REGISTERED count. Two different
// numbers, one key, two records — so nine gke clusters could fall out of every
// pass for two hours and the only trace was a progress denominator that had
// silently shrunk (49 of 58). That is exactly the kind of failure that went
// unfixed: the mechanism was there, and there was nothing to observe it with.
type passSkips struct {
	ids     []string
	reasons map[string]int
}

func newPassSkips() *passSkips {
	return &passSkips{reasons: map[string]int{}}
}

// add records one skipped cluster. An EMPTY reason is normalised to
// pauseReasonOther rather than logged as blank — see the constant's note in
// cluster_auth_state.go: that is how a future third pause condition that forgot
// to name itself becomes visible instead of silent.
func (s *passSkips) add(clusterID, reason string) {
	if reason == "" {
		reason = pauseReasonOther
	}
	s.ids = append(s.ids, clusterID)
	s.reasons[reason]++
}

func (s *passSkips) len() int { return len(s.ids) }

// reasonSummary renders the per-reason tally as a single stable field value,
// e.g. "cooldown=9". Sorted by reason so the string is deterministic — a log
// line that reorders itself between passes is one a human stops diffing.
func (s *passSkips) reasonSummary() string {
	if len(s.reasons) == 0 {
		return ""
	}
	keys := make([]string, 0, len(s.reasons))
	for k := range s.reasons {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+strconv.Itoa(s.reasons[k]))
	}
	return strings.Join(parts, ",")
}

// logPassSkips emits THE one aggregated record about clusters this pass did not
// take. Called once per pass, right after the bucket sort and
// BEFORE the empty-bucket early return, so it fires from every exit.
//
// INFO, not Debug: a cluster silently missing from validation is the failure this
// record exists to make visible, and a server deployment running at Info would
// otherwise see the announced count (RunValidationAll) with nothing to compare it
// against. ONLY when skipped > 0 — a healthy pass adds no lines at all, which is
// what keeps a 60s tick from producing 1440 lines a day for nothing.
//
// ONE record per pass, not one per cluster: at ValidationInterval=60s a stuck set
// of nine would otherwise write ~540 lines an hour and drown the signal it is.
//
// ⚠️ skipped_count AND skipped_listed ARE COMPUTED BY DIFFERENT ROUTES ON PURPOSE.
// skipped_count is derived (registered - dispatched) and is therefore always the
// truth about how many clusters the pass did not take, however many skip arms
// exist. skipped_listed is the length of what this accounting actually collected.
// Today they must agree. A future FIFTH skip arm that forgets to call skips.add
// makes them disagree — that divergence is the only automatic way such an arm
// gets caught, so both fields must stay in the record.
func (cm *ClusterManager) logPassSkips(kind pbv1.ValidationPassKind, registered, total int, skips *passSkips) {
	skipped := registered - total
	if skipped <= 0 && skips.len() == 0 {
		return
	}
	// Sorted for the same reason reasonSummary is: the ids arrive in Go map-iteration
	// order, so two consecutive passes over the SAME stuck set print the same names in
	// a different order. Measured on a live run — three passes, three different leading
	// clusters — which makes the lines impossible to compare by eye and makes a diff of
	// two snapshots report a change that did not happen. In place: skips is pass-local
	// and nothing reads ids after this.
	sort.Strings(skips.ids)
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pass_kind":         kind.String(),
		"registered_count":  registered,
		"dispatched_count":  total,
		"skipped_count":     skipped,
		"skipped_listed":    skips.len(),
		"skipped_clusters":  skips.ids,
		"skipped_by_reason": skips.reasonSummary(),
	}).Info("Validation pass skipped clusters")
}

// passProgress accumulates done/total for one validateAllClusters pass and
// streams it to watchers. Constructed once, right after the bucket-sort RUnlock
// (cluster_health.go) where `total` becomes final; terminated by exactly one
// `defer prog.finish()` registered at the same place.
//
// Pass-LOCAL by design: no ClusterManager field holds it, so there is nothing to
// rebind and nothing for an atomic-pointer pattern to protect.
type passProgress struct {
	cm    *ClusterManager
	kind  pbv1.ValidationPassKind
	total int

	// skipped is how many REGISTERED clusters this pass did not take at all
	// Constant for the pass, like total: both are fixed by the
	// bucket sort before the first worker starts. Streamed so a client can tell
	// "49 of 58, 9 skipped" from "49 of 49" — before this field the two were
	// indistinguishable on the wire and the denominator just silently shrank.
	skipped int

	// completed is the pass's bookkeeping map, owned by
	// validateAllClusters and shared by reference. markDone writes it
	// UNCONDITIONALLY — the stuck-worker scan reads it.
	completed *sync.Map

	// mu guards BOTH done and closed, and is held across the NotifyWatchers
	// fan-out. See the exception in the file header.
	mu     sync.Mutex
	done   int
	closed bool
}

// newPassProgress builds the accumulator for one pass. total is the four-bucket
// sum computed ONCE by the caller and shared with the pass logs:
// the streamed total and the logged clusters_count must be an identity, not a
// coincidence two independent sums happen to agree on.
//
// skipped is the rest of the registered set — registered - total.
// The two together restore the whole picture on the wire: within one pass
// registered == total + skipped, because every cluster the sort visits either
// lands in a bucket or is dropped by the IsBackgroundPaused arm.
func newPassProgress(cm *ClusterManager, kind pbv1.ValidationPassKind, total, skipped int, completed *sync.Map) *passProgress {
	return &passProgress{cm: cm, kind: kind, total: total, skipped: skipped, completed: completed}
}

// markDone records one finished work item and emits the running done/total.
//
// MUST be registered as the LAST defer in a worker, so LIFO runs it FIRST —
// before the semaphore release and before wg.Done(). That ordering is what makes
// wg.Wait() unable to return with a mark still pending, and therefore what makes
// the normal-exit terminal EXACT. Do not move it.
func (p *passProgress) markDone(clusterID string) {
	// The bookkeeping store runs FIRST and UNCONDITIONALLY, even when
	// the pass is already closed. The stuck-worker scan
	// (cluster_health.go) names clusters absent from this map, and the
	// logged completed_count is derived from it by subtraction — skipping the store
	// on the muted path would mis-name a worker that actually returned.
	p.completed.Store(clusterID, struct{}{})

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return // muted: the terminal already went out; stay silent.
	}
	p.done++
	// Emit while STILL HOLDING mu. The fan-out itself is non-blocking.
	//
	// STATED HONESTLY: "no logging inside the locked region" would be false. THIS file adds no log call of its
	// own, but NotifyWatchers does: its first act inside watchersMutex.RLock is to
	// build and emit a structured Debug record, and that record is ALLOCATED
	// before any level check. So the real critical section is
	//   increment + build event + one structured record + non-blocking fan-out,
	// not "a few channel sends". It is free only on the no-watchers path.
	// That cost is an ACCEPTED one — it
	// is capped by the worker-pool size (reason 3 in the header) and never spans a
	// slow consumer. Do not read this note as a licence to move the fan-out out of
	// the lock: reason 1 in the header is why it stays.
	p.cm.NotifyWatchers(p.updateLocked(false))
}

// finish emits the pass terminal exactly once and mutes everything after it.
//
// Registered as a single `defer prog.finish()` immediately after the bucket-sort
// RUnlock, which is what makes it fire from all three exits of
// validateAllClusters — the empty-bucket early return, the hard-timeout return
// and the normal fall-through — and from any early return added later.
//
// On the hard-timeout exit done < total; that is why `finished` is its own field
// rather than being inferred from done == total.
func (p *passProgress) finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return // idempotent: a second call is a no-op, never a second terminal.
	}
	p.closed = true
	p.cm.NotifyWatchers(p.updateLocked(true))
}

// updateLocked builds the wire event. CALLER MUST HOLD p.mu — it reads p.done.
func (p *passProgress) updateLocked(finished bool) *pbv1.ClusterUpdate {
	return &pbv1.ClusterUpdate{
		Action: pbv1.ClusterUpdate_VALIDATION_PROGRESS,
		// Cluster stays nil — a progress event carries no cluster data, exactly
		// like HEARTBEAT (internal/service/cluster.go). An old client that
		// does not know the Action ignores it.
		Progress: &pbv1.ValidationProgress{
			Done:     int32(p.done),
			Total:    int32(p.total),
			Kind:     p.kind,
			Finished: finished,
			Skipped:  int32(p.skipped),
		},
	}
}
