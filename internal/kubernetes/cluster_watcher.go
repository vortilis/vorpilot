// Package kubernetes - file watcher for hot-reload kubeconfig, and the poll a
// manager allowed to run with an unloadable kubeconfig keeps until it loads.
package kubernetes

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// startFileWatcher starts the file watcher for the kubeconfig files
// (defaultKubeconfigPaths: each file KUBECONFIG lists, or ~/.kube/config).
//
// The goroutine watches them for changes and automatically reloads the
// cluster configuration.
//
// Features:
// - Debouncing (500ms) - avoids multiple reloads on a batch edit
// - Serial queue - processes events one at a time
// - Retry with backoff - on file read errors
// - Diff detection - finds ADDED/MODIFIED/REMOVED clusters
// - Cache invalidation - for critical changes (endpoint, certs)
// - Poll while unloadable (StartWithUnloadableKubeconfig) - a fix with no file event
//
// The poll lives in this goroutine: when no watcher can be made (the system's
// limit of them reached) or the home directory is unknown, there is no poll
// either, and a fixed file is taken at the next start.
func (cm *ClusterManager) startFileWatcher(ctx context.Context) {
	defer close(cm.fileWatcherDone)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Error("Failed to create file watcher")
		return
	}
	cm.fileWatcher = watcher
	defer func() {
		if err := watcher.Close(); err != nil {
			cm.logger.TypedWarnf(logpkg.LogTypeKubernetes, "Failed to close watcher: %v", err)
		}
	}()

	kubeconfigPaths, err := defaultKubeconfigPaths()
	if err != nil {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Error("Failed to get home directory")
		return
	}
	// Each file of the list on its own: a file that cannot be watched leaves
	// the others watched.
	var watched []string
	for _, path := range kubeconfigPaths {
		if err := watcher.Add(path); err != nil {
			// client-go loads a list with missing files, so this is no failure.
			cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"error":           err.Error(),
				"kubeconfig_path": path,
			}).Warn("Kubeconfig file not watched")
			continue
		}
		watched = append(watched, path)
	}
	// A manager that may run with a kubeconfig that does not load polls for
	// it (pollUnloadable), even with no file watched — the file it cannot
	// read cannot be watched either.
	poll := cm.managerConfig.StartWithUnloadableKubeconfig
	if len(watched) == 0 && !poll {
		cm.logger.TypedInfo(logpkg.LogTypeKubernetes, "No kubeconfig file to watch")
		return
	}

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"kubeconfig_paths":  watched,
		"debounce_interval": cm.managerConfig.DebounceInterval.String(),
	}).Info("File watcher started")
	cm.startKubeconfigChangeWorker(ctx)
	debouncer := &kubeconfigDebouncer{manager: cm, watcher: watcher, paths: watched, all: kubeconfigPaths}
	cm.watchKubeconfigEvents(ctx, watcher, debouncer, poll)
}

// unloadableKubeconfigPoll is how often a manager allowed to run with a
// kubeconfig that does not load (StartWithUnloadableKubeconfig) checks
// whether it loads now. A fix need not be a write to a watched file: a
// permission granted — chmod, or the folder allowed in macOS privacy
// settings — sends no event, and a file unreadable at start was never
// watched. Reading a few small files every few seconds, only while broken.
const unloadableKubeconfigPoll = 3 * time.Second

// defaultKubeconfigPaths are the files the kubeconfig is loaded from, as
// client-go's default loading rules read them: KUBECONFIG as a list of paths
// (":" apart, ";" on Windows; empty entries dropped, so a list of separators
// names no file), or ~/.kube/config without it.
func defaultKubeconfigPaths() ([]string, error) {
	if list := os.Getenv("KUBECONFIG"); list != "" {
		var paths []string
		for _, path := range filepath.SplitList(list) {
			if path != "" {
				paths = append(paths, filepath.Clean(path))
			}
		}
		return paths, nil
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return []string{filepath.Join(homeDir, ".kube", "config")}, nil
}

// watchedPath is the watched file an event is about, if any.
func watchedPath(paths []string, name string) (string, bool) {
	name = filepath.Clean(name)
	for _, path := range paths {
		if path == name {
			return path, true
		}
	}
	return "", false
}

func (cm *ClusterManager) startKubeconfigChangeWorker(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-cm.changeCh:
				cm.handleKubeconfigChange(ctx)

				// Drain any pending signal after processing
				// This prevents duplicate processing when multiple changes
				// occurred during long handleKubeconfigChange execution.
				// We already processed the latest state, so drain is safe.
				select {
				case <-cm.changeCh:
					cm.logger.TypedDebug(logpkg.LogTypeKubernetes, "Drained pending kubeconfig change signal")
				default:
					// No pending signal
				}
			}
		}
	}()
}

func (cm *ClusterManager) watchKubeconfigEvents(
	ctx context.Context,
	watcher *fsnotify.Watcher,
	debouncer *kubeconfigDebouncer,
	poll bool,
) {
	var pollTick <-chan time.Time
	if poll {
		interval := cm.unloadablePoll
		if interval <= 0 {
			interval = unloadableKubeconfigPoll
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		pollTick = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			cm.logger.TypedInfo(logpkg.LogTypeKubernetes, "File watcher stopping")
			return

		case <-pollTick:
			debouncer.pollUnloadable()

		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			debouncer.handle(event)

		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"error": err.Error(),
			}).Warn("File watcher error")
		}
	}
}

// kubeconfigDebouncer turns file events into one queued reload. Its paths
// (the watched files) are read and grown only on the event loop's goroutine.
type kubeconfigDebouncer struct {
	manager *ClusterManager
	watcher *fsnotify.Watcher
	paths   []string // the files watched
	all     []string // every file of the list, watched or not
	timer   *time.Timer
	mu      sync.Mutex
}

// pollUnloadable, while the kubeconfig does not load, watches the files of
// the list that could not be watched yet and queues a reload once the files
// load. The check reads them without logging: a reload is queued only when
// it will succeed, so a file that stays broken fills no log.
func (d *kubeconfigDebouncer) pollUnloadable() {
	if !d.manager.kubeconfigBroken.Load() {
		return
	}
	for _, path := range d.all {
		if _, watched := watchedPath(d.paths, path); watched {
			continue
		}
		if err := d.watcher.Add(path); err == nil {
			d.paths = append(d.paths, path)
		}
	}
	if _, err := LoadKubeconfig(); err == nil {
		d.queueChange()
	}
}

func (d *kubeconfigDebouncer) handle(event fsnotify.Event) {
	replaced := d.rewatch(event)
	if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 && !replaced {
		return
	}
	d.manager.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"event": event.Op.String(), "file": event.Name,
	}).Debug("Kubeconfig file event detected")
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil {
		d.timer.Stop()
	}
	d.timer = time.AfterFunc(d.manager.managerConfig.DebounceInterval, d.queueChange)
}

// rewatch watches a watched file again after it was renamed or removed, and
// reports whether the file is back under its name — a replacement, which is a
// change to reload even though nothing was written or created there. Two
// writers replace the file: an editor that saves a new file over it, and the
// kubelet updating a Secret or ConfigMap volume — the file is a link into
// ..data, the update points ..data at a new directory and deletes the old one,
// so the watch (on the link's old target) sees only a removal. A file deleted
// for good cannot be watched again and reloads nothing, as before.
func (d *kubeconfigDebouncer) rewatch(event fsnotify.Event) bool {
	if event.Op&(fsnotify.Rename|fsnotify.Remove) == 0 {
		return false
	}
	path, ok := watchedPath(d.paths, event.Name)
	if !ok {
		return false
	}
	d.manager.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"event": event.Op.String(), "file": event.Name,
	}).Debug("Kubeconfig file renamed/removed, re-adding watch")
	time.Sleep(100 * time.Millisecond)
	if err := d.watcher.Add(path); err != nil {
		d.manager.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(), "path": path,
		}).Warn("Failed to re-add kubeconfig to watcher")
		return false
	}
	return true
}

func (d *kubeconfigDebouncer) queueChange() {
	select {
	case d.manager.changeCh <- struct{}{}:
		d.manager.logger.TypedDebug(logpkg.LogTypeKubernetes, "Queued kubeconfig change for processing")
	default:
		d.manager.logger.TypedDebug(logpkg.LogTypeKubernetes, "Kubeconfig change already queued")
	}
}

// handleKubeconfigChange handles a change to the kubeconfig file.
//
// Algorithm:
// 1. Save old state (clone clusters)
// 2. Reload kubeconfig with retry
// 3. Diff clusters (ADDED/MODIFIED/REMOVED)
// 4. Process each change:
//   - ADDED: validate health
//   - MODIFIED: detect change type, invalidate if critical
//   - REMOVED: cleanup
//
// 5. Notify watchers
func (cm *ClusterManager) handleKubeconfigChange(ctx context.Context) {
	cm.logger.TypedInfo(logpkg.LogTypeKubernetes, "Handling kubeconfig change")

	// 1. Save old state
	cm.clustersMutex.RLock()
	oldClusters := cloneClusters(cm.clusters)
	cm.clustersMutex.RUnlock()

	// 2. Reload kubeconfig with retry
	err := cm.reloadKubeconfigWithRetry(ctx)
	if err != nil {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Error("Failed to reload kubeconfig after retries")
		return
	}

	// 3. Diff clusters
	cm.clustersMutex.RLock()
	newClusters := cloneClusters(cm.clusters)
	cm.clustersMutex.RUnlock()

	changes := diffClusters(oldClusters, newClusters)

	if len(changes) == 0 {
		cm.logger.TypedDebug(logpkg.LogTypeKubernetes, "No cluster changes detected")
		return
	}

	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"changes_count": len(changes),
	}).Info("Cluster changes detected")

	// 4. Process changes in parallel
	// Uses bounded worker pool for efficient parallel health validation
	cm.processClusterChangesParallel(ctx, changes)
}

// reloadKubeconfigWithRetry reloads kubeconfig with retry logic.
//
// Retry backoff: [100ms, 500ms, 1s]
// Used on file read errors (for example, a temporary write lock).
func (cm *ClusterManager) reloadKubeconfigWithRetry(ctx context.Context) error {
	backoff := DefaultRetryBackoff()

	for attempt := 0; attempt < cm.managerConfig.RetryAttempts; attempt++ {
		err := cm.RefreshConfig()
		if err == nil {
			if attempt > 0 {
				cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"attempt": attempt + 1,
				}).Info("Kubeconfig reloaded successfully after retry")
			}
			return nil
		}

		// Last attempt - return error
		if attempt == cm.managerConfig.RetryAttempts-1 {
			return err
		}

		// Wait before retry
		delay := backoff.Get(attempt)
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"attempt":  attempt + 1,
			"error":    err.Error(),
			"retry_in": delay.String(),
		}).Warn("Failed to reload kubeconfig, retrying")

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
			// Continue to next attempt
		}
	}

	return fmt.Errorf("all retry attempts exhausted")
}

// processClusterChange handles a single cluster change.
//
// ADDED: validate health of the new cluster
// MODIFIED: check change type, invalidate caches if critical
// REMOVED: cleanup resources (optional, currently no-op)
func (cm *ClusterManager) processClusterChange(ctx context.Context, change ClusterChange) {
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":  change.ClusterID,
		"action":      change.Action.String(),
		"change_type": change.ChangeType.String(),
	}).Info("Processing cluster change")

	switch change.Action {
	case pbv1.ClusterUpdate_ADDED:
		cm.processAddedCluster(ctx, change)

	case pbv1.ClusterUpdate_MODIFIED:
		cm.processModifiedCluster(ctx, change)

	case pbv1.ClusterUpdate_REMOVED:
		cm.processRemovedCluster(change)
	}
}

func (cm *ClusterManager) processAddedCluster(ctx context.Context, change ClusterChange) {
	initialStatus := cm.initialStatusForCluster(cm.config, change.ClusterID)
	if initialStatus == pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED {
		cm.clustersMutex.Lock()
		if cluster, ok := cm.clusters[change.ClusterID]; ok {
			cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED
		}
		cm.clustersMutex.Unlock()
	} else {
		err := cm.validateBehindExecGate(ctx, change.ClusterID)
		cm.processValidationResult(change.ClusterID, err, true)
		if err == nil {
			cm.updateDiscoveryCache(ctx, change.ClusterID)
		}
	}
	cm.notifyChangedCluster(change.ClusterID, pbv1.ClusterUpdate_ADDED,
		pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED)
}

func (cm *ClusterManager) processModifiedCluster(ctx context.Context, change ClusterChange) {
	if isCriticalChange(change.ChangeType) {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": change.ClusterID, "change_type": change.ChangeType.String(),
		}).Warn("Critical cluster change detected, invalidating caches")
		cm.invalidateClusterCaches(change.ClusterID, change.ChangeType, "kubeconfig change", false)
	}
	cm.clustersMutex.RLock()
	currentStatus := pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN
	if cluster, ok := cm.clusters[change.ClusterID]; ok {
		currentStatus = cluster.Status
	}
	cm.clustersMutex.RUnlock()
	if currentStatus != pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED &&
		!cm.IsBackgroundPaused(change.ClusterID) {
		err := cm.validateBehindExecGate(ctx, change.ClusterID)
		cm.processValidationResult(change.ClusterID, err, true)
	}
	cm.notifyChangedCluster(change.ClusterID, pbv1.ClusterUpdate_MODIFIED, change.ChangeType)
}

func (cm *ClusterManager) notifyChangedCluster(
	clusterID string,
	action pbv1.ClusterUpdate_Action,
	changeType pbv1.ClusterUpdate_ChangeType,
) {
	// Clone under the lock: the status fields are written under it (a validation
	// result, the reset when the validator stops), and the mapping reads them.
	cm.clustersMutex.RLock()
	var cluster *Cluster
	if registered, exists := cm.clusters[clusterID]; exists {
		cluster = registered.Clone()
	}
	cm.clustersMutex.RUnlock()
	if cluster != nil {
		cm.NotifyWatchers(&pbv1.ClusterUpdate{
			Action: action, Cluster: mapClusterToProto(cluster), ChangeType: changeType,
		})
	}
}

func (cm *ClusterManager) processRemovedCluster(change ClusterChange) {
	cm.invalidateClusterCaches(change.ClusterID, pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, "cluster removed", true)
	if cm.execAuthEngine != nil {
		cm.execAuthEngine.ForgetCluster(change.ClusterID)
	}
	cm.notifyClusterRemoved(change.ClusterID)
	cm.NotifyWatchers(&pbv1.ClusterUpdate{
		Action: pbv1.ClusterUpdate_REMOVED, Cluster: mapClusterToProto(change.Old),
		ChangeType: pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED,
	})
}

// processClusterChangesParallel processes cluster changes using bounded worker pool.
//
// Uses the same parallelism strategy as validateAllClusters (bounded semaphore).
// Improves processing time from ~36s (sequential) to ~6s (parallel) for 43 clusters.
//
// Benefits:
//   - Reduced processing time (parallel health validation)
//   - Same worker pool size as background validation (ValidationWorkers)
//   - No race conditions (NotifyWatchers is thread-safe)
//   - Graceful shutdown via ctx.Done()
//
// Parameters:
//   - ctx: context for cancellation
//   - changes: list of cluster changes to process
func (cm *ClusterManager) processClusterChangesParallel(ctx context.Context, changes []ClusterChange) {
	if len(changes) == 0 {
		return
	}

	// Use same worker count as background validation
	maxWorkers := cm.managerConfig.ValidationWorkers
	if maxWorkers <= 0 {
		maxWorkers = 20
	}

	semaphore := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup

	startTime := time.Now()

	for _, change := range changes {
		// Check context before starting new worker
		select {
		case <-ctx.Done():
			// Graceful shutdown: wait for running workers
			wg.Wait()
			return
		default:
		}

		wg.Add(1)
		semaphore <- struct{}{} // Acquire

		go func(c ClusterChange) {
			defer wg.Done()
			defer func() { <-semaphore }() // Release

			cm.processClusterChange(ctx, c)
		}(change)
	}

	wg.Wait()

	duration := time.Since(startTime)
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"duration_ms":   duration.Milliseconds(),
		"changes_count": len(changes),
		"workers":       maxWorkers,
	}).Debug("Parallel cluster change processing completed")
}

// invalidateClusterCaches invalidates all caches for a cluster.
//
// Called on critical changes (endpoint, certificates) or when a cluster is removed.
//
// Parameters:
//   - clusterID: cluster ID
//   - changeType: type of change (CONFIGURATION or METADATA)
//   - reason: invalidation reason (for logging and callbacks)
//   - removed: the cluster is gone, not changed (which session close)
//
// Behaviour:
//  1. Calls notifyInvalidation() to notify the registered callbacks
//  2. Invalidates the caches: ClientPool, InformerPool, MetricsAggregatorPool
//  3. Closes active sessions: SessionManager
//  4. Removes the Discovery cache
//
// Callbacks are notified BEFORE the actual invalidation, for graceful recovery.
func (cm *ClusterManager) invalidateClusterCaches(clusterID string, changeType pbv1.ClusterUpdate_ChangeType,
	reason string, removed bool) {
	cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":  clusterID,
		"change_type": changeType.String(),
		"reason":      reason,
	}).Info("Invalidating cluster caches")

	// IMPORTANT: Notify callbacks BEFORE invalidation
	// This lets components prepare for the invalidation (for example,
	// MetricsAggregator can move to the INVALIDATING state and send ERROR events).
	cm.notifyInvalidation(clusterID, changeType, reason)

	// Invalidate ClientPool (ALWAYS - for both METADATA and CONFIGURATION)
	// Clients must be recreated with the new credentials/endpoint
	if cm.clientPool != nil {
		if err := cm.clientPool.InvalidateCluster(clusterID); err != nil {
			cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster_id": clusterID,
				"error":      err.Error(),
			}).Warn("Failed to invalidate client pool")
		}
	}

	// Invalidate InformerPool (ALWAYS - for both METADATA and CONFIGURATION)
	// Informers use a cached clientset and must be recreated with a fresh client
	if cm.informerPool != nil {
		if err := cm.informerPool.InvalidateCluster(clusterID); err != nil {
			cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster_id": clusterID,
				"error":      err.Error(),
			}).Warn("Failed to invalidate informer pool")
		}
	}

	// Invalidate MetricsAggregatorPool:
	// - CONFIGURATION changes: HARD INVALIDATION - stop the aggregator
	// - METADATA changes: SOFT INVALIDATION - the aggregator got a callback via OnInvalidation(),
	//   releases its informers, and the informer pool hook (OnClusterInvalidated) takes
	//   new ones and rebuilds the spec after they sync (we do NOT stop it!)
	switch changeType {
	case pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION:
		// HARD INVALIDATION: the Server URL changed, the aggregator cannot continue
		if cm.aggregatorPool != nil {
			if err := cm.aggregatorPool.InvalidateCluster(clusterID); err != nil {
				cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster_id": clusterID,
					"error":      err.Error(),
				}).Warn("Failed to invalidate aggregator pool")
			}
		}
	case pbv1.ClusterUpdate_CHANGE_TYPE_METADATA:
		// SOFT INVALIDATION: Token/Username rotation
		// The aggregator got a callback via OnInvalidation() and moved to the INVALIDATING state
		// We do NOT stop the aggregator: the InformerPool.OnClusterInvalidated hook (called above,
		// from informerPool.InvalidateCluster) gives it new informers
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
		}).Info("Soft invalidation (METADATA) - aggregator not stopped, waiting for recovery")
	}

	// TODO(resilience): Notify SubscriptionManager about cluster invalidation
	//
	// PROBLEM: Currently error detection is PASSIVE (latency-sensitive)
	// ─────────────────────────────────────────────────────────────────
	// When cluster becomes invalid:
	//   1. ClusterManager detects issue (health validation OR kubeconfig change)
	//   2. ClusterManager.invalidateClusterCaches() is called
	//   3. InformerPool/ClientPool/AggregatorPool are invalidated
	//   4. SubscriptionManager learns about error LATER when:
	//      - Informer makes next List/Watch call → connection fails
	//      - errorMonitoringWatchWrapper detects error
	//      - OnError handler sends ERROR event to client
	//
	// LATENCY: Time from invalidation to ERROR event = "time until next watch call"
	//          Can be several seconds depending on watch interval and timing.
	//
	// SOLUTION: Proactive notification (instant error events)
	// ─────────────────────────────────────────────────────────────────
	// Add SubscriptionManager integration here:
	//
	//   if cm.subscriptionManager != nil {
	//       cm.subscriptionManager.OnClusterInvalidated(clusterID)
	//   }
	//
	// OnClusterInvalidated() implementation:
	//   - Find all subscriptions for this cluster
	//   - Immediately send ERROR events with code CLUSTER_UNREACHABLE
	//   - Set errorStartTime for timeout handling
	//   - No need to wait for next informer call
	//
	// BENEFITS:
	//   ✅ Instant ERROR events (< 1ms vs seconds)
	//   ✅ Better user experience (faster feedback)
	//   ✅ More predictable error handling
	//
	// IMPLEMENTATION STEPS:
	//   1. Add subscriptionManager field to ClusterManager struct
	//   2. Add OnClusterInvalidated(clusterID string) method to SubscriptionManager
	//   3. Call from invalidateClusterCaches()
	//   4. Write unit tests for proactive notification
	//
	// PRIORITY: MEDIUM (improvement, not critical - passive detection works)
	// EFFORT: ~1-2 hours

	// Close sessions; a terminal's user is told whether the cluster is gone or
	// only its connection changed.
	if cm.sessionManager != nil {
		closeSessions := cm.sessionManager.CloseSessionsForChangedCluster
		if removed {
			closeSessions = cm.sessionManager.CloseSessionsForCluster
		}
		if err := closeSessions(clusterID); err != nil {
			cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster_id": clusterID,
				"error":      err.Error(),
			}).Warn("Failed to close sessions")
		}
	}

	// Remove Discovery cache and this replica's snapshot: a changed endpoint
	// may serve other types, a removed context none.
	cm.RemoveDiscoveryCache(clusterID)
	cm.invalidateDirectDiscovery(clusterID)
}
