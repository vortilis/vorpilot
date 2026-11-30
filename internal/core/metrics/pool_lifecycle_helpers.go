// pool_lifecycle_helpers.go shares TTL and shutdown mechanics used by the
// node, namespace, and workload metrics aggregator pools.
package metrics

import (
	"context"
	"fmt"
	"sync"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

type aggregatorTTLMessages struct {
	expired          string
	missing          string
	cancelMessage    string
	stopErrorMessage string
	removedMessage   string
}

type managedAggregatorTTL interface {
	lockTTL()
	unlockTTL()
	refCountForTTL() int32
	clearTTLTimer()
	cancelTTLTimer()
	stopForTTL() error
	createdAtForTTL() time.Time
}

func executeAggregatorTTL(
	clusterName string,
	logger *logpkg.Logger,
	messages aggregatorTTLMessages,
	load func(string) (managedAggregatorTTL, bool),
	unregister func(),
	remove func(),
) {
	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": clusterName,
	}).Info(messages.expired)
	managed, exists := load(clusterName)
	if !exists {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
		}).Warn(messages.missing)
		return
	}
	managed.lockTTL()
	defer managed.unlockTTL()

	currentRefCount := managed.refCountForTTL()
	if currentRefCount > 0 {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": currentRefCount,
		}).Info(messages.cancelMessage)
		managed.clearTTLTimer()
		return
	}
	if err := managed.stopForTTL(); err != nil {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
			"error":   err.Error(),
		}).Warn(messages.stopErrorMessage)
	}
	unregister()
	remove()
	managed.clearTTLTimer()
	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"lifetime": time.Since(managed.createdAtForTTL()).String(),
	}).Info(messages.removedMessage)
}

type aggregatorPoolShutdownOptions struct {
	startingMessage  string
	stoppingMessage  string
	completedMessage string
	timeoutError     string
	timeoutMessage   string
	errorsPrefix     string
	stoppedMessage   string
	finalMessage     string
}

type aggregatorPoolShutdownItem struct {
	clusterName string
	managed     managedAggregatorTTL
	unregister  func()
}

func waitForAggregatorPoolShutdown(
	ctx context.Context,
	logger *logpkg.Logger,
	shutdownErrors chan error,
	startWorkers func(*sync.WaitGroup),
	options aggregatorPoolShutdownOptions,
) ([]string, error) {
	var waitGroup sync.WaitGroup
	startWorkers(&waitGroup)
	done := make(chan struct{})
	go func() {
		waitGroup.Wait()
		close(done)
	}()

	var shutdownErr error
	select {
	case <-done:
		logger.TypedInfo(logpkg.LogTypeKubernetes, options.completedMessage)
	case <-ctx.Done():
		shutdownErr = fmt.Errorf("%s", options.timeoutError)
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": shutdownErr,
		}).Error(options.timeoutMessage)
	}

	close(shutdownErrors)
	var errors []string
	for err := range shutdownErrors {
		if err != nil {
			errors = append(errors, err.Error())
		}
	}
	if len(errors) > 0 && shutdownErr == nil {
		shutdownErr = fmt.Errorf("%s: %v", options.errorsPrefix, errors)
	}
	return errors, shutdownErr
}

func collectAggregatorPoolShutdownItems(
	aggregators *sync.Map,
	unregister func(string) func(),
) []aggregatorPoolShutdownItem {
	var items []aggregatorPoolShutdownItem
	aggregators.Range(func(key, value interface{}) bool {
		clusterName := key.(string)
		var unregisterItem func()
		if unregister != nil {
			unregisterItem = unregister(clusterName)
		}
		items = append(items, aggregatorPoolShutdownItem{
			clusterName: clusterName,
			managed:     value.(managedAggregatorTTL),
			unregister:  unregisterItem,
		})
		return true
	})
	return items
}

func shutdownAggregatorPool(
	timeout time.Duration,
	logger *logpkg.Logger,
	aggregators *sync.Map,
	cancel func(),
	unregister func(string) func(),
	options aggregatorPoolShutdownOptions,
) error {
	logger.TypedInfo(logpkg.LogTypeKubernetes, options.startingMessage)
	ctx, cancelTimeout := context.WithTimeout(context.Background(), timeout)
	defer cancelTimeout()
	items := collectAggregatorPoolShutdownItems(aggregators, unregister)
	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"count": len(items),
	}).Info(options.stoppingMessage)
	cancel()

	shutdownErrors := make(chan error, len(items))
	errors, shutdownErr := waitForAggregatorPoolShutdown(ctx, logger, shutdownErrors, func(waitGroup *sync.WaitGroup) {
		startAggregatorPoolShutdownWorkers(waitGroup, items, shutdownErrors, logger, options.stoppedMessage)
	}, options)
	aggregators.Range(func(key, _ interface{}) bool {
		aggregators.Delete(key)
		return true
	})
	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"stopped_count": len(items),
		"errors":        len(errors),
	}).Info(options.finalMessage)
	return shutdownErr
}

func startAggregatorPoolShutdownWorkers(
	waitGroup *sync.WaitGroup,
	items []aggregatorPoolShutdownItem,
	shutdownErrors chan<- error,
	logger *logpkg.Logger,
	stoppedMessage string,
) {
	for _, item := range items {
		waitGroup.Add(1)
		go func(current aggregatorPoolShutdownItem) {
			defer waitGroup.Done()
			current.managed.lockTTL()
			defer current.managed.unlockTTL()
			current.managed.cancelTTLTimer()
			if err := current.managed.stopForTTL(); err != nil {
				shutdownErrors <- err
			}
			if current.unregister != nil {
				current.unregister()
			}
			logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": current.clusterName,
			}).Debug(stoppedMessage)
		}(item)
	}
}
