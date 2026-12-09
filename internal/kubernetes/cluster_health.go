// Package kubernetes provides cluster health validation.
// It includes background validation of cluster statuses with a bounded worker pool.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// signInExpiredMessage is the user-facing ErrorMessage for a cluster whose
// interactive exec plugin (browser sign-in) was timeout-killed by the execfork
// engine deadline. The honest limitation: re-login is
// user-gated (an explicit reconnect/click), NOT auto-retried — a post-timeout
// browser sign-in would land on a dead callback tab (same as kubectl). The next
// user-driven request / probe spawns a fresh engine refresh + callback server.
const signInExpiredMessage = "sign-in expired — reconnect to re-authenticate"

// errSignInExpired is a stable package sentinel joined onto a validation error
// in ValidateClusterHealth when the failure is an exec-auth sign-in expiry —
// either a native kube-API 401/403 (apierrors) OR an engine timeout-kill (the
// per-cluster LastKillWasTimeout marker). It survives the
// fmt.Errorf("%w") wrap (unlike the apierror TYPE for the timeout-kill case,
// whose identity is lost when the fork rebuilds the *exec.ExitError into a plain
// string), so processValidationResult keys signInExpiredMessage on ONE check
// that covers all sign-in-expiry shapes.
var errSignInExpired = errors.New("sign-in expired")

// startHealthValidator starts the background cluster validation.
//
// A background goroutine that:
// - Runs every ValidationInterval (default: 60s)
// - Validates ALL clusters through a bounded worker pool
// - Updates the statuses in memory
// - Notifies WatchClusters streams when a status changes
//
// It stops on:
// - ctx.Done() - graceful shutdown
// - It closes healthValidatorDone when it finishes
func (cm *ClusterManager) startHealthValidator(ctx context.Context) {
	defer close(cm.healthValidatorDone)

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"validation_interval":         cm.managerConfig.ValidationInterval.String(),
		"validation_timeout":          cm.managerConfig.ValidationTimeout.String(),
		"initial_validation_workers":  cm.managerConfig.InitialValidationWorkers,
		"periodic_validation_workers": cm.managerConfig.ValidationWorkers,
	}).Info("Health validator started")

	// Mark exec-auth clusters as UNVERIFIED — ALWAYS, and before any pass can run.
	// The dispatch filter skips them so an interactive plugin is never spawned by a
	// sweep. Production startup path; RefreshConfig has its own
	// *Locked-variant hook.
	//
	// ⚠️ This must NOT move inside the on-demand branch below. It is the only
	// unconditional caller besides RefreshConfig — the periodic tick does not call it
	// — so deferring it along with the first pass would let the tick 60s later drive
	// interactive exec clusters through full validation and pop browser sign-in
	// windows at the user unprompted. It is pure in-memory bookkeeping over the
	// kubeconfig (no I/O), so there is nothing to gain by delaying it, and clusters
	// get an honest UNVERIFIED instead of UNKNOWN that much sooner.
	cm.markUnverifiedClusters()

	// On a desktop the first pass and the app window compete for the same cores
	// and the pass wins — on the measured 4-core Windows box 31 exec-plugin launches
	// starved the renderer for 9s even with the launch limit armed. Throttling cannot
	// help: the work is fixed, so it only spreads it. So the host that owns a UI gets
	// to say when: it kicks the first pass once it has drawn (ForceRevalidate →
	// KickInitialValidation). Default is off, i.e. every server keeps starting its
	// first pass immediately.
	if !cm.managerConfig.InitialValidationOnDemand {
		cm.runInitialValidation(ctx)
	} else {
		cm.logger.TypedInfo(logpkg.LogTypeKubernetes,
			"Initial cluster validation is on-demand, waiting for the host to request it")
	}

	// ⚠️ The ticker starts HERE, before any wait for the kick — never after it. A host
	// that never asks (an older frontend, a crash before first paint, a headless
	// embedder) must still end up with validated clusters; with the ticker running the
	// worst case is one interval instead of never. It is safe precisely because
	// markUnverifiedClusters above already ran.
	ticker := time.NewTicker(cm.managerConfig.ValidationInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			cm.logger.TypedInfo(logpkg.LogTypeKubernetes, "Health validator stopping")
			return
		case <-cm.initialValidationKick:
			// A kick that arrives after the first pass already happened is a no-op:
			// ForceRevalidate only kicks while the pass is still pending, and anything
			// left in the buffer from a race is stale by definition.
			if cm.initialValidationDone.Load() {
				continue
			}
			cm.runInitialValidation(ctx)
		case <-ticker.C:
			// The backstop: nobody kicked within an interval, so run the FIRST pass
			// here rather than a periodic one — it is the pass that carries the
			// initial worker count and the "initial done" bookkeeping.
			if !cm.initialValidationDone.Load() {
				cm.logger.TypedWarn(logpkg.LogTypeKubernetes,
					"Initial cluster validation was never requested, running it on the periodic tick")
				cm.runInitialValidation(ctx)
				continue
			}
			// Skip if force validation is already running
			if !cm.validatingNow.CompareAndSwap(false, true) {
				cm.logger.TypedDebug(logpkg.LogTypeKubernetes,
					"Skipping periodic validation, another validation in progress")
				continue
			}
			cm.logger.TypedDebug(logpkg.LogTypeKubernetes, "Starting periodic cluster validation")
			cm.validateAllClusters(ctx, cm.managerConfig.ValidationWorkers,
				pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)

			// Update the time of the last validation
			cm.clustersMutex.Lock()
			cm.lastValidation = time.Now()
			cm.clustersMutex.Unlock()
			cm.validatingNow.Store(false)
		}
	}
}

// runInitialValidation runs THE first validation pass — the one that uses
// InitialValidationWorkers and clears the "initial validation in progress" flag the
// ListClusters API reports. Extracted because it now has three possible
// triggers: startup (the historical one), a host kick, and the periodic backstop.
//
// ⚠️ It takes the validation gate with CompareAndSwap rather than the unconditional
// Store(true) it used to. That was only ever safe because the first pass could not
// lose a race it always won by arriving first; once a kick can arrive at any moment,
// an unconditional store would stomp a running pass's flag and put two full sweeps
// over the same clusters in flight, with the first one to finish releasing the gate
// out from under the other.
//
// markUnverifiedClusters is deliberately NOT called here — it runs once,
// unconditionally, at validator start. See the note there.
func (cm *ClusterManager) runInitialValidation(ctx context.Context) {
	if !cm.validatingNow.CompareAndSwap(false, true) {
		// Someone else is mid-pass. Theirs covers the same clusters, so skip ours and
		// let the periodic loop take it from here.
		cm.logger.TypedDebug(logpkg.LogTypeKubernetes,
			"Skipping initial validation, another validation in progress")
		return
	}
	defer cm.validatingNow.Store(false)

	cm.logger.TypedInfo(logpkg.LogTypeKubernetes, "Starting initial cluster validation")
	cm.validateAllClusters(ctx, cm.managerConfig.InitialValidationWorkers,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL)

	// Reset validationInProgress (original API semantics: "initial done")
	// and update lastValidation
	cm.clustersMutex.Lock()
	cm.validationInProgress = false
	cm.lastValidation = time.Now()
	cm.clustersMutex.Unlock()

	// Set LAST: it is what makes a later kick a no-op and stops the periodic backstop
	// from claiming the pass, so it must not be visible before the pass is done.
	cm.initialValidationDone.Store(true)

	cm.logger.TypedInfo(logpkg.LogTypeKubernetes, "Initial validation completed, starting periodic validation")
}

// KickInitialValidation asks the validator to run its pending first pass now.
// Returns false when that pass has already happened, so the caller can fall through
// to the ordinary force-revalidate path.
//
// This exists because the first pass is NOT interchangeable with a forced one: it
// runs at InitialValidationWorkers and clears the initial-validation flag the API
// reports. Having the host run RunValidationAll instead would also skip
// markUnverifiedClusters' effect on worker counts and report the wrong state.
//
// ⚠️ The send MUST stay non-blocking. The caller is a gRPC handler; a blocking send
// would hang the client whenever the validator is busy. The channel is buffered to 1
// and a dropped duplicate is correct: two kicks before the first pass are one kick.
func (cm *ClusterManager) KickInitialValidation() (kicked bool, count int) {
	// Gated on the mode, not merely on "the pass has not happened yet": with the mode
	// off the first pass fires at startup on its own, and a ForceRevalidate racing
	// those first seconds must keep answering the way it always has — "already in
	// progress" — instead of claiming it started something.
	if !cm.managerConfig.InitialValidationOnDemand || cm.initialValidationDone.Load() {
		return false, 0
	}

	cm.clustersMutex.RLock()
	count = len(cm.clusters)
	cm.clustersMutex.RUnlock()

	select {
	case cm.initialValidationKick <- struct{}{}:
	default:
	}
	return true, count
}

// logWorkerDuration records how long ONE cluster's work item took inside a
// validation pass. Shared by all four dispatch arms — the full-validation
// worker and the three auth-free reachability arms — because instrumenting only
// the full arm would leave the picture half-drawn: on a large kubeconfig a large
// share of clusters is routed to a reachability bucket, and those dials ride the
// same semaphore and the same hard timeout.
//
// bucket names the arm ("full" / "reach" / "unverified_reach" / "healthy_reach")
// so a slow pass can be attributed without re-reading the dispatch code. Debug —
// one line per cluster per pass.
func (cm *ClusterManager) logWorkerDuration(clusterID, bucket string, d time.Duration, err error) {
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":  clusterID,
		"bucket":      bucket,
		"duration_ms": d.Milliseconds(),
		"failed":      err != nil,
	}).Debug("Cluster validation work item finished")
}

type validationBuckets struct {
	full            []string
	needsAuth       []string
	unverifiedReach []string
	healthyReach    []string
	registered      int
	skips           *passSkips
}

func (b validationBuckets) total() int {
	return len(b.full) + len(b.needsAuth) + len(b.unverifiedReach) + len(b.healthyReach)
}

func (b validationBuckets) all() [][]string {
	return [][]string{b.full, b.needsAuth, b.unverifiedReach, b.healthyReach}
}

func (cm *ClusterManager) collectValidationBuckets(kind pbv1.ValidationPassKind) validationBuckets {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()

	buckets := validationBuckets{
		full:            make([]string, 0, len(cm.clusters)),
		needsAuth:       make([]string, 0),
		unverifiedReach: make([]string, 0),
		healthyReach:    make([]string, 0),
		registered:      len(cm.clusters),
		skips:           newPassSkips(),
	}
	for clusterID, cluster := range cm.clusters {
		cm.routeValidationCluster(&buckets, clusterID, cluster, kind)
	}
	return buckets
}

func (cm *ClusterManager) routeValidationCluster(
	buckets *validationBuckets,
	clusterID string,
	cluster *Cluster,
	kind pbv1.ValidationPassKind,
) {
	if cluster.Status == pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED {
		buckets.unverifiedReach = append(buckets.unverifiedReach, clusterID)
		return
	}
	if cm.IsNeedsAuth(clusterID) {
		buckets.needsAuth = append(buckets.needsAuth, clusterID)
		return
	}
	if cm.clusterRequiresInteractiveAuth(cm.config, clusterID) {
		buckets.healthyReach = append(buckets.healthyReach, clusterID)
		return
	}
	if paused, reason := cm.backgroundPauseReason(clusterID); paused {
		if kind == pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED ||
			kind == pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL {
			buckets.full = append(buckets.full, clusterID)
			return
		}
		buckets.skips.add(clusterID, reason)
		return
	}
	buckets.full = append(buckets.full, clusterID)
}

type validationDispatcher struct {
	manager   *ClusterManager
	ctx       context.Context
	semaphore chan struct{}
	wg        *sync.WaitGroup
	progress  *passProgress
	gen       uint64
	kind      pbv1.ValidationPassKind
}

func (d *validationDispatcher) dispatch(clusterIDs []string, worker func(string)) {
	for _, clusterID := range clusterIDs {
		select {
		case <-d.ctx.Done():
			return
		default:
		}
		d.wg.Add(1)
		d.semaphore <- struct{}{}
		go func(id string) {
			defer d.wg.Done()
			defer func() { <-d.semaphore }()
			defer d.progress.markDone(id)
			worker(id)
		}(clusterID)
	}
}

func (d *validationDispatcher) runFullValidation(id string) {
	validateFn := d.manager.validateClusterFn
	if validateFn == nil {
		validateFn = d.manager.ValidateClusterHealth
		if d.kind == pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED ||
			d.kind == pbv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL {
			validateFn = d.manager.validateClusterHealthForcedPass
		}
	}
	validationCtx, cancel := context.WithTimeout(d.ctx, d.manager.managerConfig.ValidationTimeout)
	defer cancel()
	workerStart := time.Now()
	err := validateFn(validationCtx, id)
	d.manager.logWorkerDuration(id, "full", time.Since(workerStart), err)
	d.manager.processValidationResultGen(id, err, false, d.gen)
	if err == nil {
		d.manager.updateDiscoveryCache(d.ctx, id)
	}
}

func (d *validationDispatcher) runNeedsAuthReachability(id string) {
	workerStart := time.Now()
	reachable, skip, dialErr := d.manager.probeReachability(id)
	d.manager.logWorkerDuration(id, "reach", time.Since(workerStart), dialErr)
	if skip || !d.manager.IsNeedsAuth(id) {
		return
	}
	stampErr := dialErr
	if reachable {
		stampErr = NewSignInExpiredError()
	}
	if !d.manager.reachabilityStampNeeded(id, reachable) {
		return
	}
	d.manager.processValidationResultGen(id, stampErr, false, d.gen)
	if reachable {
		go d.manager.silentRevalidateNeedsAuth(id)
	}
}

func (d *validationDispatcher) runOverlayReachability(id, bucket, logMessage string) {
	workerStart := time.Now()
	reachable, skip, dialErr := d.manager.probeReachability(id)
	d.manager.logWorkerDuration(id, bucket, time.Since(workerStart), dialErr)
	if skip {
		return
	}
	unreachable := !reachable
	if !d.manager.overlayTransitionNeeded(id, unreachable) {
		return
	}

	d.manager.clustersMutex.Lock()
	cluster, exists := d.manager.clusters[id]
	if !exists || !isOverlayEligible(cluster.Status) {
		d.manager.clustersMutex.Unlock()
		return
	}
	cluster.unreachableOverlay = unreachable
	snapshot := cluster.Clone()
	d.manager.clustersMutex.Unlock()

	d.manager.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": id, "unreachable": unreachable,
	}).Debug(logMessage)
	d.manager.NotifyWatchers(&pbv1.ClusterUpdate{
		Action:     pbv1.ClusterUpdate_MODIFIED,
		ChangeType: pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY,
		Cluster:    mapClusterToProto(snapshot),
	})
}

func (d *validationDispatcher) runUnverifiedReachability(id string) {
	d.runOverlayReachability(id, "unverified_reach", "UNVERIFIED connectivity overlay transition")
}

func (d *validationDispatcher) runHealthyReachability(id string) {
	d.runOverlayReachability(id, "healthy_reach", "HEALTHY connectivity overlay transition")
}

func (d *validationDispatcher) dispatchAll(buckets validationBuckets) {
	d.dispatch(buckets.full, d.runFullValidation)
	d.dispatch(buckets.needsAuth, d.runNeedsAuthReachability)
	d.dispatch(buckets.unverifiedReach, d.runUnverifiedReachability)
	d.dispatch(buckets.healthyReach, d.runHealthyReachability)
}

func (cm *ClusterManager) logAbandonedValidationPass(
	buckets validationBuckets,
	completed *sync.Map,
	hardTimeout time.Duration,
	startTime time.Time,
	maxWorkers int,
) {
	stuckNames := make([]string, 0)
	for _, clusterIDs := range buckets.all() {
		for _, id := range clusterIDs {
			if _, ok := completed.Load(id); !ok {
				stuckNames = append(stuckNames, id)
			}
		}
	}
	total := buckets.total()
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"stuck_clusters":         stuckNames,
		"stuck_count":            len(stuckNames),
		"completed_count":        total - len(stuckNames),
		"hard_timeout":           hardTimeout.String(),
		"duration_ms":            time.Since(startTime).Milliseconds(),
		"clusters_count":         total,
		"registered_count":       buckets.registered,
		"skipped_count":          buckets.registered - total,
		"full_count":             len(buckets.full),
		"reach_count":            len(buckets.needsAuth),
		"unverified_reach_count": len(buckets.unverifiedReach),
		"healthy_reach_count":    len(buckets.healthyReach),
		"workers":                maxWorkers,
	}).Warn("validateAllClusters hard-timeout fired, abandoning workers")
}

// validateAllClusters runs ONE validation pass over every cluster the four-bucket
// sort selects. Bounded parallelism prevents a spike load on the Kubernetes API
// servers.
//
// Parameters:
//   - ctx: context for cancellation
//   - maxWorkers: worker pool size (initial and periodic passes may differ)
//   - kind: which trigger started the pass
//
// kind names WHICH pass this is. It is a required parameter rather
// than a defaulted seam so the compiler — not review attention — guarantees that
// a future production trigger cannot dispatch a pass without naming it; the
// streamed VALIDATION_PROGRESS events carry it through to the client, which
// filters on it. This follows the package's stated preference for threading
// intent from call sites (see the ExecIntent doc in exec_resolve.go).
func (cm *ClusterManager) validateAllClusters(ctx context.Context, maxWorkers int, kind pbv1.ValidationPassKind) {
	buckets := cm.collectValidationBuckets(kind)
	clusterIDs := buckets.full
	pausedIDs := buckets.needsAuth
	unverifiedReachIDs := buckets.unverifiedReach
	healthyReachIDs := buckets.healthyReach
	registered := buckets.registered
	skips := buckets.skips

	// The ONE bucket total for this pass. Both log
	// sites below read THIS variable — the streamed `total` and the logged
	// clusters_count must be an IDENTITY, not two independent sums that happen to
	// agree. The bucket set has grown repeatedly; a new bucket must be able to
	// break only one place, loudly.
	total := len(clusterIDs) + len(pausedIDs) + len(unverifiedReachIDs) + len(healthyReachIDs)

	// Name the clusters this pass did not take, BEFORE the empty-bucket
	// early return below — a pass that skipped everything is exactly the one worth
	// a line, and it is also the one that returns earliest. Silent when nothing was
	// skipped.
	cm.logPassSkips(kind, registered, total, skips)

	// completed marks the clusters whose work item finished; absent after the hard
	// timeout == abandoned, and NAMED by the stuck-worker scan below.
	// Each worker marks itself with a deferred call registered LAST among its
	// defers — LIFO runs it FIRST, before the semaphore release and before
	// wg.Done(), so wg.Wait() cannot return with a mark still pending. A new early
	// return in ANY arm needs no bookkeeping; clusters the dispatch loop never
	// reached (break on passCtx.Done()) stay unmarked BY DESIGN.
	//
	// HOISTED above the empty-bucket return below so passProgress can own a
	// pointer to it — the progress terminal has to fire from that exit too.
	//
	// ⚠️ THE DEFER ORDERING IS CORRECTNESS, NOT BOOKKEEPING. The mark is
	// prog.markDone, which both stores here AND emits the running done/total. Because
	// LIFO runs it before wg.Done(), wg.Wait() cannot return with a mark pending, so
	// close(done) — and therefore the pass TERMINAL emitted by `defer prog.finish()`
	// — cannot fire until every mark has landed. That is the ONLY reason the
	// normal-exit terminal reports done == total exactly.
	//
	// Move markDone to an earlier defer slot (e.g. to release the semaphore before
	// notifying) and it runs AFTER wg.Done(): the terminal then reports done = N-1
	// PERMANENTLY, and the stuck-scan above starts naming clusters that actually
	// finished. It compiles, and on a fast machine the suite may still pass. The
	// regression guard is
	// TestValidationProgress_NormalExitTerminalIsExact
	// (cluster_validation_progress_test.go). Do not "optimise" this.
	var completed sync.Map

	// ONE defer terminates the pass. validateAllClusters has exactly
	// three exits — the empty-bucket return immediately below, the hard-timeout
	// return in the select, and the normal fall-through at the end — and this
	// single registration covers all three, plus any early return added later.
	// finish() is idempotent and mutes every worker that returns after this
	// point.
	prog := newPassProgress(cm, kind, total, registered-total, &completed)
	defer prog.finish()

	// This used to be a four-way `len(x) == 0 &&` chain —
	// the last place that re-enumerated the buckets. `total` is the sum of exactly
	// those four non-negative lengths, so `total == 0` is identical, and a new
	// bucket cannot make this return early while real work is pending.
	if total == 0 {
		return
	}

	// Bounded worker pool
	if maxWorkers <= 0 {
		maxWorkers = 20 // Fallback
	}

	// Bump the pass generation BEFORE launching any worker. Each worker
	// closure-captures this gen; processValidationResultGen drops a write whose
	// gen no longer matches, so a worker abandoned by the hard-timeout below
	// cannot clobber a fresh status from a subsequent pass.
	// This bump alone does NOT stop THIS pass's own stragglers — the second bump
	// on the abandonment arm below is what closes that.
	gen := cm.validationGen.Add(1)

	// hardTimeout <= 0 → disabled: passCtx stays == ctx (no WithTimeout(ctx, 0)
	// trap — that would yield an already-expired context and abandon all workers
	// on the very first select). Production configs are clamped to ≥30s by
	// Validate(); the <=0 guard is the backstop for configs built without it.
	hardTimeout := cm.managerConfig.ValidationHardTimeout
	passCtx := ctx
	if hardTimeout > 0 {
		hardCtx, hardCancel := context.WithTimeout(ctx, hardTimeout)
		defer hardCancel()
		passCtx = hardCtx
	}

	semaphore := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup
	done := make(chan struct{})

	startTime := time.Now()

	// The pass-START marker, kept adjacent to startTime so the duration base
	// and the line that opens the pass cannot drift apart. Until this existed the
	// log said nothing about how the clusters had been routed, so a slow startup
	// could not be attributed to a bucket without re-reading the dispatch code.
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"full_count":             len(clusterIDs),
		"reach_count":            len(pausedIDs),
		"unverified_reach_count": len(unverifiedReachIDs),
		"healthy_reach_count":    len(healthyReachIDs),
		"workers":                maxWorkers,
		"hard_timeout":           hardTimeout.String(),
	}).Debug("Cluster validation batch started")

	// Register this pass with the CM-level drain BEFORE launching the
	// coordinator, so ClusterManager.Stop() (cluster.go) blocks until the
	// coordinator AND its in-flight discovery worker have drained. Add/Done
	// bracket the coordinator's whole lifetime; Done fires on BOTH the normal
	// and the break-dispatch exit (it is a defer at the top of the goroutine,
	// so it pairs with close(done) either way). The abandonment
	// select below is independent — we only wrap drain tracking around it.
	cm.validationPassWG.Add(1)
	dispatcher := &validationDispatcher{
		manager: cm, ctx: passCtx, semaphore: semaphore, wg: &wg,
		progress: prog, gen: gen, kind: kind,
	}

	// ONE worker body, parameterized by passCtx (== ctx when disabled, hardCtx
	// when enabled). Do NOT duplicate this loop — both arms share it verbatim.
	go func() {
		defer cm.validationPassWG.Done() // signal pass drained (normal + break-dispatch)
		dispatcher.dispatchAll(buckets)

		// Reachability-only workers for the NeedsAuth (pausedIDs) bucket.
		// They share the SAME semaphore, wg, passCtx, gen, and completed map — no
		// new goroutine type, no per-cluster long-lived goroutine (memory).
		// A wedged reachability dial is exactly as stuck as a wedged GET; it rides
		// the same pool under the same ValidationHardTimeout and is NAMED by the
		// stuck-worker scan below (the deferred mark at the top of the worker
		// covers every exit — see the `completed` declaration above).
		// Reachability-only workers for the UNVERIFIED (unverifiedReachIDs) bucket.
		// They share the SAME semaphore, wg, passCtx, gen, completed map — like the
		// pausedIDs arm. Difference: the UNVERIFIED worker owns its OWN
		// set/clear-bit + NotifyWatchers write path (the stamp path cannot emit visible
		// UNVERIFIED) — it does NOT call processValidationResultGen.
		// Reachability-only workers for the HEALTHY-interactive (healthyReachIDs)
		// bucket. Same semaphore, wg, passCtx, gen, completed map as the other arms
		// — no new goroutine type, no per-cluster long-lived goroutine. Overlay-bit
		// owner like the UNVERIFIED arm: set/clear unreachableOverlay + NotifyWatchers; NO
		// processValidationResultGen, NO Reason stamp (a stamp would
		// overwrite the HEALTHY owner-truth). The HEALTHY arm mirrors dispatchUnverifiedReach
		// verbatim; the in-worker status guard covers UNVERIFIED|HEALTHY.
		wg.Wait()
		close(done) // reached on BOTH end-of-loop and break-dispatch exits
	}()

	if hardTimeout <= 0 {
		<-done // disabled arm: wait for the loop to finish (no abandonment here)
	} else {
		select {
		case <-done:
			// normal completion — fall through to the duration log below
		case <-passCtx.Done():
			// Hard-timeout (or parent cancel): abandon in-flight workers, name
			// the clusters that did NOT complete, and return. The caller releases
			// the validatingNow gate unconditionally — never gated on completion:
			// periodic loop (startHealthValidator ticker arm), RunValidationAll's
			// defer, and the startup path in startHealthValidator all Store(false)
			// regardless of how validateAllClusters returned.
			//
			// Retire the generation AT THE MOMENT OF ABANDONMENT, so THIS
			// pass's own stragglers are stale on return. The launch-time bump only
			// shields a fresh status from a PREDECESSOR's stragglers; ours keep a
			// matching gen until some LATER pass bumps it, and they come back with
			// context.DeadlineExceeded — which processValidationResult classifies
			// as a HEALTH VERDICT (only Canceled-and-not-Deadline is transient).
			// Without this bump each straggler reds a cluster off a verdict this
			// pass already declared worthless, for the whole window until the next
			// pass starts. Cost: a worker that genuinely succeeds in the instant
			// after the deadline also loses its verdict — near-unreachable on an
			// already-expired passCtx, and a dropped write only leaves the previous
			// status standing, which is what abandonment means everywhere else.
			// Must stay INSIDE this arm: on the normal-completion path it would
			// drop the last worker's legitimate write.
			cm.validationGen.Add(1)

			cm.logAbandonedValidationPass(buckets, &completed, hardTimeout, startTime, maxWorkers)
			return
		}
	}

	duration := time.Since(startTime)
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"duration_ms":            duration.Milliseconds(),
		"clusters_count":         total,              // THE shared bucket total — same value the stream carries
		"registered_count":       registered,         // what clusters_count is NOT
		"skipped_count":          registered - total, // the difference, in the same record
		"reach_count":            len(pausedIDs),
		"unverified_reach_count": len(unverifiedReachIDs),
		"healthy_reach_count":    len(healthyReachIDs),
		"workers":                maxWorkers,
	}).Debug("Cluster validation batch completed")
}

// processValidationResult handles the validation result of a single cluster.
//
// It updates the status in memory and notifies watchers if the status changed.
//
// Parameters:
//   - clusterID: cluster ID
//   - validationErr: validation error (nil = HEALTHY, non-nil = UNHEALTHY)
//   - suppressNotification: if true, do not notify watchers (used on a
//     kubeconfig change when the caller sends the right notification itself)
//
// Logic:
// 1. Determine the new status (err == nil → HEALTHY, err != nil → UNHEALTHY)
// 2. Get the old status from memory
// 3. Update it in memory (with the mutex)
// 4. If the status changed and !suppressNotification → notify watchers
//
// Error classification:
//   - context.Canceled (and NOT DeadlineExceeded) → TRANSIENT (probe cancel OR
//     engine Shutdown / CM teardown). Leaves the status UNCHANGED — checked
//     FIRST (the transient guard returns before any sign-in arm below).
//   - sign-in expiry → UNHEALTHY with signInExpiredMessage, on EITHER explicit
//     auth signal (a bare context.DeadlineExceeded is connectivity, not
//     sign-in, see authSignal below):
//     (a) a native kube-API 401/403 (apierrors.IsUnauthorized/IsForbidden — the
//     plugin succeeded but the token was rejected);
//     (b) the stable errSignInExpired sentinel joined in ValidateClusterHealth
//     when the per-cluster engine kill-marker (LastKillWasTimeout) fired —
//     the ONLY reliable signal for an engine timeout-kill, because the fork
//     rebuilds the SIGKILLed plugin's *exec.ExitError into a plain string
//     (no DeadlineExceeded, no apierror TYPE survives). The sentinel is the
//     reliable carrier; MapAuthFailure clause (c) joins it from the marker. NO
//     auto-backoff/retry — re-login is user-gated.
//   - any other error (incl. a bare context.DeadlineExceeded) → UNHEALTHY with
//     the raw error message (red-by-connectivity, reason UNSPECIFIED).
//
// Convergence (data-path vs probe): a timeout-kill on the DATA-path
// (informer/watch credential refresh inside the native fork RT) does NOT call
// this function directly — the watch error surfaces to the informer machinery.
// Convergence to UNHEALTHY happens on the NEXT periodic ValidateClusterHealth
// tick (which re-attempts the credential, gets the same 401 / consumes the
// per-cluster kill-marker, and marks UNHEALTHY here) OR on the next user-driven
// probe/click — i.e. within one validator interval, not instantly. Acceptable:
// the user is already not seeing fresh data; the card converges shortly after.
//
// processValidationResultGen is the generation-scoped wrapper around
// processValidationResult used by the validateAllClusters worker pool.
// A worker abandoned by the hard-timeout may return long after a newer pass has
// started; its verdict is stale and must not clobber the fresh status. The
// caller captures the pass generation at dispatch start and threads it here; if
// the Manager's current generation has moved on, the write is dropped.
//
// Best-effort, not a strict happens-before barrier: there is a benign TOCTOU
// window between the Load() check and the locked write inside
// processValidationResult, but the status write is idempotent last-writer-wins
// (no accumulating state), so a verdict that was current at check time can only
// be re-overwritten by the newer pass's own worker — never corrupted.
func (cm *ClusterManager) processValidationResultGen(clusterID string, validationErr error, suppressNotification bool, gen uint64) {
	if cm.validationGen.Load() != gen {
		return // stale: a newer pass superseded this abandoned worker
	}
	cm.processValidationResult(clusterID, validationErr, suppressNotification)
}

func (cm *ClusterManager) processValidationResult(clusterID string, validationErr error, suppressNotification bool) {
	// A typed 403 from an actually impersonated request is local to that request.
	// The validator still returns the cause, but it must not mutate global health.
	if !IsSignInExpired(validationErr) && isRequestForbiddenValidationError(validationErr) {
		return
	}

	// Transient cancellation (probe cancel OR engine Shutdown / CM teardown):
	// leave the status untouched — it is not a health signal.
	// DeadlineExceeded is NOT transient (it falls through to the
	// UNHEALTHY classification below), so the check is Canceled-and-not-Deadline.
	if validationErr != nil &&
		errors.Is(validationErr, context.Canceled) &&
		!errors.Is(validationErr, context.DeadlineExceeded) {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
		}).Debug("Validation cancelled (transient) — status unchanged")
		return
	}

	newStatus, errorMessage, reason := cm.classifyValidationResult(clusterID, validationErr)
	snapshot, oldStatus, shouldNotify := cm.storeValidationResult(
		clusterID, newStatus, errorMessage, reason,
	)
	if shouldNotify && !suppressNotification {
		cm.notifyValidationResult(clusterID, oldStatus, newStatus, errorMessage, snapshot)
	}
}

func (cm *ClusterManager) classifyValidationResult(
	clusterID string,
	validationErr error,
) (pbv1.ClusterStatus, string, pbv1.ClusterStatusReason) {
	if validationErr == nil {
		return pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, "",
			pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
	}
	authSignal := errors.Is(validationErr, errSignInExpired) ||
		apierrors.IsUnauthorized(validationErr) || apierrors.IsForbidden(validationErr)
	if authSignal && !cm.isStaticCredCluster(clusterID) {
		return pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, signInExpiredMessage,
			pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH
	}
	if authSignal {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
		}).Info("Static-cred auth rejection: red-by-credentials, NEEDS_AUTH suppressed (no in-app re-auth)")
	}
	return pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, validationErr.Error(),
		pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED
}

func (cm *ClusterManager) storeValidationResult(
	clusterID string,
	newStatus pbv1.ClusterStatus,
	errorMessage string,
	reason pbv1.ClusterStatusReason,
) (*Cluster, pbv1.ClusterStatus, bool) {
	cm.clustersMutex.Lock()
	defer cm.clustersMutex.Unlock()
	cluster, exists := cm.clusters[clusterID]
	if !exists {
		return nil, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, false
	}
	oldStatus := cluster.Status
	cluster.Status = newStatus
	cluster.LastCheck = time.Now()
	cluster.ErrorMessage = errorMessage
	cluster.Reason = reason
	shouldNotify := oldStatus != newStatus || newStatus == pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	if !shouldNotify {
		return nil, oldStatus, false
	}
	return &Cluster{
		ID: cluster.ID, Name: cluster.Name, Server: cluster.Server, Status: cluster.Status,
		Context: cluster.Context, Username: cluster.Username, Namespace: cluster.Namespace,
		Version: cluster.Version, VersionLastUpdate: cluster.VersionLastUpdate,
		LastCheck: cluster.LastCheck, ErrorMessage: cluster.ErrorMessage, Reason: cluster.Reason,
	}, oldStatus, true
}

func (cm *ClusterManager) notifyValidationResult(
	clusterID string,
	oldStatus, newStatus pbv1.ClusterStatus,
	errorMessage string,
	snapshot *Cluster,
) {
	if oldStatus != newStatus {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID, "old_status": oldStatus.String(), "new_status": newStatus.String(),
		}).Debug("Cluster status changed")
	} else {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID, "error_message": errorMessage,
		}).Warn("Cluster still unhealthy, re-notifying watchers")
	}
	cm.NotifyWatchers(&pbv1.ClusterUpdate{
		Action: pbv1.ClusterUpdate_MODIFIED, ChangeType: pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY,
		Cluster: mapClusterToProto(snapshot),
	})
}

// updateDiscoveryCache updates the Discovery cache of a cluster.
//
// An inline Discovery update inside the health validator.
//
// Parameters:
//   - ctx: parent context (may be cancelled on graceful shutdown)
//   - clusterID: cluster ID
//
// Logic:
//  1. Create a Discovery client
//  2. Get or create the Discovery cache
//  3. Update the cache from the Kubernetes Discovery API (with a timeout)
//  4. Errors are logged but do NOT affect the health status (error isolation)
//
// NON-BLOCKING: errors are not propagated, only logged
func (cm *ClusterManager) updateDiscoveryCache(ctx context.Context, clusterID string) {
	cache, err := cm.refreshDiscoveryCache(ctx, clusterID)
	if errors.Is(err, errDiscoveryClientBuild) {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Warn("Failed to create Discovery client")
		return
	}
	if err != nil {
		// Error isolation: Discovery errors do NOT affect the health status.
		// Log at DEBUG (not WARN) because this can be normal
		// (for example, some API groups are unavailable)
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Debug("Discovery cache update failed (non-critical)")
		return
	}

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":     clusterID,
		"resource_count": cache.ResourceCount(),
	}).Debug("Discovery cache updated successfully")
}

// discoveryStaleAfter: a cache this old is filled again when read through
// EnsureDiscoveryCache. The health validator refreshes the cache of a cluster
// it fully checks on every pass; one it checks only for reachability (an
// exec-auth cluster) is refreshed only here.
const discoveryStaleAfter = 5 * time.Minute

// EnsureDiscoveryCache returns the cluster's Discovery cache, filled first
// when it is empty or older than discoveryStaleAfter. A refresh that fails
// keeps a cache that has data (the last snapshot beats none). The fill uses
// the validator's Background build: an interactive exec plugin is refused, an
// unknown one gets at most one attempt, bounded by its cooldown. No cache is
// created before a client is built, so a key that stopped being a context
// meanwhile leaves nothing behind. The caller has checked that the cluster is
// a ready kubeconfig context the caller may see.
func (cm *ClusterManager) EnsureDiscoveryCache(ctx context.Context, clusterID string) (*DiscoveryCache, error) {
	cache, ok := cm.LookupDiscoveryCache(clusterID)
	if ok && !cache.IsEmpty() && time.Since(cache.LastUpdated()) < discoveryStaleAfter {
		return cache, nil
	}
	refreshed, err := cm.refreshDiscoveryCache(ctx, clusterID)
	if err != nil && ok && !cache.IsEmpty() {
		return cache, nil
	}
	return refreshed, err
}

// errDiscoveryClientBuild marks a refresh that failed before the Discovery
// request: no client could be built (exec credential, missing context).
var errDiscoveryClientBuild = errors.New("create Discovery client")

// refreshDiscoveryCache updates the cluster's Discovery cache from the
// Kubernetes Discovery API, bounded by the discovery timeout, and returns it.
func (cm *ClusterManager) refreshDiscoveryCache(ctx context.Context, clusterID string) (*DiscoveryCache, error) {
	// The discovery timeout is independent of the health validation timeout
	discoveryCtx, cancel := context.WithTimeout(ctx, cm.managerConfig.DiscoveryTimeout)
	defer cancel()

	// Build via eager BACKGROUND — NOT User. This is a background
	// health/discovery tick; interactive=true here (the old GetClientForContextWithTimeout
	// default) would let a LikelyInteractive cluster pop a browser on a background tick.
	// ExecIntentBackground = acquireAllowed(backgroundAcquireAllowed) + cooldown overlay,
	// no browser. The IsBackgroundPaused gate continues to short-circuit upstream.
	restConfig, err := cm.GetExecRestConfig(discoveryCtx, clusterID, ExecIntentBackground)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errDiscoveryClientBuild, err)
	}

	// Bound the Discovery GET. ServerPreferredResources()
	// (discovery_cache.go) is context-less, so restConfig.Timeout is the ONLY
	// effective bound — same pattern as ValidateClusterHealth (cluster_client.go)
	// and GetClientForContextBackground (cluster_client.go). Config-sourced
	// (lifecycle_defaults.go, default 5s) — no new env.
	// Race-safe: GetExecRestConfig returns a per-call shallow copy (exec_resolve.go).
	restConfig.Timeout = cm.managerConfig.DiscoveryTimeout

	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errDiscoveryClientBuild, err)
	}

	cache := cm.GetOrCreateDiscoveryCache(clusterID)
	if err := cache.UpdateFromCluster(client.Discovery()); err != nil {
		return nil, err
	}
	return cache, nil
}

// TryAcquireValidationGate tries to take the gate for all-clusters validation.
//
// If the gate is free it takes it and returns (true, clusterCount).
// If the gate is busy (periodic or a previous force) it returns (false, 0).
//
// ⚠️ After a successful acquire RunValidationAll() MUST be called to release the gate.
// Otherwise it deadlocks (the gate stays taken forever).
//
// Returns:
//   - acquired: true if the gate was taken
//   - count: number of clusters (0 if not acquired)
func (cm *ClusterManager) TryAcquireValidationGate() (acquired bool, count int) {
	if !cm.validatingNow.CompareAndSwap(false, true) {
		return false, 0
	}

	cm.clustersMutex.RLock()
	count = len(cm.clusters)
	cm.clustersMutex.RUnlock()

	return true, count
}

// RunValidationAll runs the full validation of all clusters and releases the gate.
//
// ⚠️ CALL ONLY after a successful TryAcquireValidationGate().
// It releases the validatingNow gate when it finishes (defer).
//
// It uses cm.ctx to support graceful shutdown.
// It updates lastValidation when done.
func (cm *ClusterManager) RunValidationAll() {
	defer cm.validatingNow.Store(false)

	cm.clustersMutex.RLock()
	count := len(cm.clusters)
	cm.clustersMutex.RUnlock()

	// registered_count, NOT clusters_count. This record announces how many
	// clusters EXIST; validateAllClusters then logs clusters_count = the four-bucket
	// sum it actually dispatched. Both used to carry the field name
	// `clusters_count`, in the same pass, seconds apart — 58 here and 49 there — so
	// whoever read the log saw one of them and believed they had seen the number.
	// The gap between the two has its own record
	// ("Validation pass skipped clusters") naming the clusters that fell into it.
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"registered_count": count,
		"trigger":          "force_revalidate",
	}).Info("Starting forced validation of all clusters")

	cm.validateAllClusters(cm.ctx, cm.managerConfig.ValidationWorkers,
		pbv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED)

	cm.clustersMutex.Lock()
	cm.lastValidation = time.Now()
	cm.clustersMutex.Unlock()
}
