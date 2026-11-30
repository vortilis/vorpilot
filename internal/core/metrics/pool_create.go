// Package metrics - pool_create.go
//
// Aggregator creation logic for MetricsAggregatorPool.
// Contains shared helper initAndStartAggregator() and two wrappers:
// - createNewAggregator (blocking wait, returns *MetricsAggregator)
// - createNewAggregatorWithContext (context-aware, returns *ManagedAggregator)
//
// Extracted from pool.go to reduce duplication (~80% shared logic) and file size.
package metrics

import (
	"context"
	"fmt"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// initAndStartAggregator creates ManagedAggregator, stores via LoadOrStore, starts.
// Returns managed aggregator, whether we created it (vs race loser), and error.
// Caller is responsible for wait strategy when isOurCreate=false.
func (p *MetricsAggregatorPool) initAndStartAggregator(clusterName string, startTimeout time.Duration) (managed *ManagedAggregator, isOurCreate bool, err error) {
	config := DefaultMetricsAggregatorConfig(clusterName)
	aggregator, err := NewMetricsAggregator(config, p.informerPool, p.clusterManager, p.pollerPool, p.logger)
	if err != nil {
		return nil, false, fmt.Errorf("failed to create aggregator: %w", err)
	}

	managed = &ManagedAggregator{
		aggregator:  aggregator,
		createdAt:   time.Now(),
		clusterName: clusterName,
		startDone:   make(chan struct{}),
	}
	managed.startWait.Add(1)

	if actual, loaded := p.aggregators.LoadOrStore(clusterName, managed); loaded {
		// Another goroutine won the race
		return actual.(*ManagedAggregator), false, nil
	}

	// We won — start aggregator
	startCtx, startCancel := context.WithTimeout(p.ctx, startTimeout)
	defer startCancel()

	if err := managed.aggregator.Start(startCtx); err != nil {
		managed.startWait.Done()
		close(managed.startDone)
		// This very entry: a Stop during Start (InvalidateCluster) may have let a
		// new aggregator take the key meanwhile.
		p.aggregators.CompareAndDelete(clusterName, managed)
		return nil, true, fmt.Errorf("failed to start aggregator: %w", err)
	}

	managed.startWait.Done()
	close(managed.startDone)

	p.clusterManager.RegisterInvalidationCallback(clusterName, "aggregator_pool", func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		managed.aggregator.OnInvalidation(changeType, reason)
	})

	return managed, true, nil
}

// createNewAggregator creates a new aggregator with blocking wait on race loser path.
// Returns the underlying *MetricsAggregator (used by GetOrCreate).
func (p *MetricsAggregatorPool) createNewAggregator(clusterName string) (*MetricsAggregator, error) {
	managed, isOurs, err := p.initAndStartAggregator(clusterName, p.startTimeout)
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
		}).Debug("Used aggregator created by another goroutine")

		return managed.aggregator, nil
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"refCount": 1,
	}).Info("Created and started new aggregator")

	return managed.aggregator, nil
}

// createNewAggregatorWithContext creates a new ManagedAggregator with context-aware start waiting.
// If another goroutine already created the aggregator (LoadOrStore race), waits with context.
// Returns *ManagedAggregator (used by GetOrCreateWithContext).
func (p *MetricsAggregatorPool) createNewAggregatorWithContext(ctx context.Context, clusterName string) (*ManagedAggregator, error) {
	managed, isOurs, err := p.initAndStartAggregator(clusterName, p.startTimeout)
	if err != nil {
		return nil, err
	}

	if !isOurs {
		// Wait with context — may return ErrStartInProgress on timeout
		select {
		case <-managed.startDone:
			// Start completed
		case <-ctx.Done():
			managed.aggregator.IncrementRefCount()
			return managed, ErrStartInProgress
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
		}).Debug("GetOrCreateWithContext: used aggregator created by another goroutine")

		return managed, nil
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"refCount": 1,
	}).Info("GetOrCreateWithContext: created and started new aggregator")

	return managed, nil
}
