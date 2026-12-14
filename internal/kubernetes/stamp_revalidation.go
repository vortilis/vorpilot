// stamp_revalidation.go re-checks the clusters a data-path auth failure marked,
// on a replica where the health validator does not run.
//
// WHY. A failed request on the data path marks its cluster: a rejected base
// credential writes UNHEALTHY (RecordProbeResult), a sign-in expiry puts the
// auth owner in NeedsAuth and soft-holds the informers (OnAuthFailure,
// softHoldOnSignInExpired). Only the validator's silent re-check or a
// ProbeCluster ever clears the mark. In a multi-replica deployment the
// validator runs on the leader alone and ProbeCluster is routed there, so on
// every other replica — a follower, a former leader, the port-forward replica
// — the mark stayed until the pod restarted: requireClusterReady refused the
// cluster's data and IsBackgroundPaused kept port-forward from retrying, while
// the leader saw the cluster healthy.
//
// WHAT. While the validator does not run here, a marked cluster joins a set
// re-checked every ValidationInterval by the validator's own policy: a held
// cluster (NeedsAuth or soft-held informers) gets the browserless silent
// re-check (ExecIntentSilentReval, as silentRevalidateNeedsAuth), whose success
// clears the cooldown and resumes it; an UNHEALTHY one gets a background health
// check whose verdict is written like the validator's. A cluster leaves the set
// once nothing is marked, or when its context is gone. A validator that starts
// here takes over: the set is dropped. A validator that stops (a former leader)
// hands over the clusters it leaves held — their statuses are reset, their
// pause is not (resetValidatedStatuses).
//
// WHERE. Only in a process that enabled it (EnableAuthMarkRecheck): the core
// does so where an extension owns ClusterManager's lifecycle and the validator
// may therefore not run here. Where the core starts ClusterManager itself
// (Desktop, Server CE) the validator always runs once it serves.
//
// COST. One goroutine per manager, only while the set is not empty; one check
// per marked cluster per interval, each bounded by ValidationTimeout. Stop ends
// it for good and waits for it.
package kubernetes

import (
	"context"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// defaultStampRevalidationInterval stands in for a manager config without a
// validation interval (a test literal).
const defaultStampRevalidationInterval = time.Minute

// stampRevalidator is the set of marked clusters and its single loop. The zero
// value is ready; Stop is terminal.
type stampRevalidator struct {
	enabled atomic.Bool // EnableAuthMarkRecheck
	mu      sync.Mutex
	// pending maps a marked cluster to its mark generation, bumped by every
	// schedule: a round removes a cluster only if no new mark came while its
	// check ran (remove), so a re-mark is never lost.
	pending map[string]uint64
	gen     uint64
	running bool // a loop owns the set
	stopped bool
	ctx     context.Context // cancelled by stop; built with the first loop
	cancel  context.CancelFunc
	wg      sync.WaitGroup // the loop; Add only under mu while !stopped
}

// EnableAuthMarkRecheck turns the re-check on for this manager: a process whose
// validator may not run (an extension owns ClusterManager's lifecycle) calls it
// while wiring. Idempotent.
func (cm *ClusterManager) EnableAuthMarkRecheck() {
	cm.stampRevalidation.enabled.Store(true)
}

// AuthMarkRecheckEnabled reports whether EnableAuthMarkRecheck was called.
func (cm *ClusterManager) AuthMarkRecheckEnabled() bool {
	return cm.stampRevalidation.enabled.Load()
}

// scheduleStampRevalidation adds clusterID — a kubeconfig context — to the set
// when the re-check is enabled and the validator does not run here, starting
// the loop if none runs. A no-op where the validator runs (it re-checks every
// cluster itself), for a key that names no context, and after Stop.
func (cm *ClusterManager) scheduleStampRevalidation(clusterID string) {
	if cm == nil || !cm.stampRevalidation.enabled.Load() || cm.validatorRunning.Load() || !cm.clusterExists(clusterID) {
		return
	}
	r := &cm.stampRevalidation
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return
	}
	if r.pending == nil {
		r.pending = make(map[string]uint64)
	}
	r.gen++
	if _, ok := r.pending[clusterID]; !ok {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"cluster_id": clusterID}).
			Info("Cluster marked (auth failure or held): re-checked here until it recovers (no health validator on this replica)")
	}
	r.pending[clusterID] = r.gen
	if r.running {
		return
	}
	if r.ctx == nil {
		r.ctx, r.cancel = context.WithCancel(context.Background())
	}
	r.running = true
	r.wg.Add(1)
	go cm.runStampRevalidation(r.ctx)
}

// runStampRevalidation is the loop: one round per interval until the set is
// empty, the validator starts here, or Stop.
func (cm *ClusterManager) runStampRevalidation(ctx context.Context) {
	r := &cm.stampRevalidation
	defer r.wg.Done()
	interval := defaultStampRevalidationInterval
	if cm.managerConfig != nil && cm.managerConfig.ValidationInterval > 0 {
		interval = cm.managerConfig.ValidationInterval
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		for clusterID, gen := range r.snapshot(&cm.validatorRunning) {
			if ctx.Err() != nil {
				return
			}
			if cm.revalidateStamp(ctx, clusterID) {
				r.remove(clusterID, gen)
			}
		}
		if r.finishIfEmpty() {
			return
		}
		timer.Reset(interval)
	}
}

// snapshot returns the set to re-check this round, each cluster with its mark
// generation; with the validator running here it drops the set instead (the
// validator owns every cluster now). The flag is read under the set's lock: a
// stopping validator clears it before it hands its held clusters over, so the
// hand-over is either seen or still to come — never dropped.
func (r *stampRevalidator) snapshot(validatorRunning *atomic.Bool) map[string]uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if validatorRunning.Load() {
		clear(r.pending)
		return nil
	}
	return maps.Clone(r.pending)
}

// remove drops clusterID unless it was marked again since gen.
func (r *stampRevalidator) remove(clusterID string, gen uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending[clusterID] == gen {
		delete(r.pending, clusterID)
	}
}

// finishIfEmpty ends the loop's ownership when nothing is left; decided under
// the lock, so a cluster scheduled meanwhile starts a new loop or is seen by
// this one.
func (r *stampRevalidator) finishIfEmpty() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) > 0 {
		return false
	}
	r.running = false
	return true
}

// revalidateStamp re-checks one marked cluster and reports whether nothing is
// left to re-check (no mark remains, or no context). The checks are the
// validator's: a held cluster gets the browserless silent re-check, an
// UNHEALTHY one a background health check whose verdict is written as the
// validator writes it. Nothing is written after Stop or into a validator epoch
// that began while the check ran (validationGen): that epoch's verdicts win.
func (cm *ClusterManager) revalidateStamp(ctx context.Context, clusterID string) bool {
	if !cm.clusterExists(clusterID) {
		return true
	}
	gen := cm.validationGen.Load()
	checkCtx, cancel := context.WithTimeout(ctx, cm.stampCheckTimeout())
	defer cancel()
	switch {
	case cm.stampHeld(clusterID):
		err := cm.silentValidate(checkCtx, clusterID)
		if ctx.Err() != nil || cm.validationGen.Load() != gen {
			return false
		}
		if err != nil {
			cm.logStampStillMarked(clusterID, err)
			return false
		}
		cm.ClearAuthCooldown(clusterID)
		cm.ResumeOnSilentSuccess(clusterID)
	case cm.clusterStatus(clusterID) == pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY:
		validate := cm.validateClusterFn
		if validate == nil {
			validate = cm.ValidateClusterHealth
		}
		err := validate(checkCtx, clusterID)
		if ctx.Err() != nil {
			return false
		}
		cm.processValidationResultGen(clusterID, err, false, gen)
		if err != nil {
			cm.logStampStillMarked(clusterID, err)
		}
	}
	remaining := cm.stampHeld(clusterID) ||
		cm.clusterStatus(clusterID) == pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	if !remaining {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"cluster_id": clusterID}).
			Info("No auth mark left: the cluster leaves the re-check on this replica")
	}
	return !remaining
}

// stampHeld reports a sign-in hold: the auth owner in NeedsAuth, or informers
// soft-held without it (the relist backstop holds without owning).
func (cm *ClusterManager) stampHeld(clusterID string) bool {
	return cm.IsNeedsAuth(clusterID) || (cm.informerPool != nil && cm.informerPool.IsSuspended(clusterID))
}

// clusterStatus is the cluster's current status, UNKNOWN when it is gone.
func (cm *ClusterManager) clusterStatus(clusterID string) pbv1.ClusterStatus {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	if cluster, ok := cm.clusters[clusterID]; ok {
		return cluster.Status
	}
	return pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN
}

func (cm *ClusterManager) stampCheckTimeout() time.Duration {
	if cm.managerConfig != nil && cm.managerConfig.ValidationTimeout > 0 {
		return cm.managerConfig.ValidationTimeout
	}
	return 5 * time.Second
}

func (cm *ClusterManager) logStampStillMarked(clusterID string, err error) {
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": clusterID, "error": err.Error(),
	}).Debug("Data-path auth mark re-check failed, next try in one interval")
}

// scheduleHeldClusters hands over the clusters a stopping validator leaves held
// (resetValidatedStatuses clears their statuses, not their pause).
func (cm *ClusterManager) scheduleHeldClusters() {
	cm.clustersMutex.RLock()
	ids := make([]string, 0, len(cm.clusters))
	for clusterID := range cm.clusters {
		ids = append(ids, clusterID)
	}
	cm.clustersMutex.RUnlock()
	for _, clusterID := range ids {
		if cm.stampHeld(clusterID) {
			cm.scheduleStampRevalidation(clusterID)
		}
	}
}

// stopStampRevalidation stops the loop for good and waits for it
// (ClusterManager.Stop): nothing is scheduled afterwards.
func (cm *ClusterManager) stopStampRevalidation() {
	r := &cm.stampRevalidation
	r.mu.Lock()
	r.stopped = true
	clear(r.pending)
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
	r.mu.Lock()
	r.running = false // the loop left on the cancel; none starts after stopped
	r.mu.Unlock()
}
