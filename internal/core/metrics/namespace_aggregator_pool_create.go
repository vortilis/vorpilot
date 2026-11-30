// Package metrics - namespace_aggregator_pool_create.go
//
// Aggregator creation logic for NamespaceMetricsAggregatorPool.
// Contains shared helper initAndStartAggregator() and two wrappers:
// - createNewAggregatorBlocking (blocking wait, returns *ManagedNamespaceAggregator)
// - createNewAggregatorWithContext (context-aware, returns *ManagedNamespaceAggregator)
//
// Extracted from namespace_aggregator_pool.go to keep file sizes under 600 lines.
// Same pattern as pool_create.go for MetricsAggregatorPool.
package metrics

import (
	"context"
	"fmt"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// initAndStartAggregator creates ManagedNamespaceAggregator, stores via LoadOrStore, starts.
// Returns managed aggregator, whether we created it (vs race loser), and error.
// Caller is responsible for wait strategy when isOurCreate=false.
func (p *NamespaceMetricsAggregatorPool) initAndStartAggregator(clusterName string) (managed *ManagedNamespaceAggregator, isOurCreate bool, err error) {
	// Create aggregator config from pool config
	aggConfig := &NamespaceMetricsAggregatorConfig{
		ClusterName:         clusterName,
		EnableMetricsServer: true,
		DebounceInterval:    p.config.DebounceInterval,
		LimitedSource:       p.limitedSource,
	}

	aggregator, err := NewNamespaceMetricsAggregator(aggConfig, p.informerPool, p.clusterManager, p.pollerPool, p.logger)
	if err != nil {
		return nil, false, fmt.Errorf("failed to create namespace aggregator: %w", err)
	}

	managed = &ManagedNamespaceAggregator{
		aggregator:  aggregator,
		createdAt:   time.Now(),
		clusterName: clusterName,
		startDone:   make(chan struct{}),
	}
	managed.startWait.Add(1)

	// Atomic store-or-load: if another goroutine beat us, we get their managed wrapper
	if actual, loaded := p.aggregators.LoadOrStore(clusterName, managed); loaded {
		// Another goroutine won the race — return their managed wrapper
		return actual.(*ManagedNamespaceAggregator), false, nil
	}

	// We won — start aggregator with timeout
	startCtx, startCancel := context.WithTimeout(p.ctx, p.config.StartTimeout)
	defer startCancel()

	if err := managed.aggregator.Start(startCtx); err != nil {
		managed.startWait.Done()
		close(managed.startDone)
		// This very entry: a Stop during Start may have let a new aggregator
		// take the key meanwhile.
		p.aggregators.CompareAndDelete(clusterName, managed)
		return nil, true, fmt.Errorf("failed to start namespace aggregator: %w", err)
	}

	managed.startWait.Done()
	close(managed.startDone)

	// Register invalidation callback with ClusterManager
	p.clusterManager.RegisterInvalidationCallback(clusterName, "namespace_aggregator_pool", func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		managed.aggregator.OnInvalidation(changeType, reason)
	})

	return managed, true, nil
}

// createNewAggregatorBlocking creates a new aggregator with blocking wait on race loser path.
// Returns *ManagedNamespaceAggregator (used by GetOrCreate).
func (p *NamespaceMetricsAggregatorPool) createNewAggregatorBlocking(clusterName string) (*ManagedNamespaceAggregator, error) {
	managed, isOurs, err := p.initAndStartAggregator(clusterName)
	if err != nil {
		return nil, err
	}

	if !isOurs {
		// Wait for winner's Start() to complete (blocking)
		managed.startWait.Wait()

		newRefCount := managed.aggregator.IncrementRefCount()

		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
		}
		managed.mutex.Unlock()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("NamespaceAggregatorPool: used aggregator created by another goroutine")

		return managed, nil
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"refCount": 1,
	}).Info("NamespaceAggregatorPool: created and started new aggregator")

	return managed, nil
}

// createNewAggregatorWithContext creates a new aggregator with context-aware start waiting.
// If another goroutine already created the aggregator (LoadOrStore race), waits with context.
// Returns *ManagedNamespaceAggregator (used by GetOrCreateWithContext).
func (p *NamespaceMetricsAggregatorPool) createNewAggregatorWithContext(ctx context.Context, clusterName string) (*ManagedNamespaceAggregator, error) {
	managed, isOurs, err := p.initAndStartAggregator(clusterName)
	if err != nil {
		return nil, err
	}

	if !isOurs {
		// Wait with context — may return ErrNamespaceAggregatorStartInProgress on timeout
		select {
		case <-managed.startDone:
			// Start completed
		case <-ctx.Done():
			managed.aggregator.IncrementRefCount()
			return managed, ErrNamespaceAggregatorStartInProgress
		}

		newRefCount := managed.aggregator.IncrementRefCount()

		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
		}
		managed.mutex.Unlock()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("NamespaceAggregatorPool: GetOrCreateWithContext used aggregator from another goroutine")

		return managed, nil
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"refCount": 1,
	}).Info("NamespaceAggregatorPool: GetOrCreateWithContext created and started new aggregator")

	return managed, nil
}
