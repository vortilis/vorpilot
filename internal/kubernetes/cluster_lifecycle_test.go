// Package kubernetes tests for ClusterManager Start/Stop lifecycle.
// Verifies reusable Start(ctx)/Stop() for repeated start cycles: context derivation,
// done channel recreation, idempotent Stop, and context leak prevention.
package kubernetes

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// createLifecycleTestCM creates a minimal ClusterManager for lifecycle tests.
// Uses fast intervals so tests complete quickly.
func createLifecycleTestCM(t *testing.T) *ClusterManager {
	t.Helper()

	logger, err := logpkg.New(logpkg.DefaultConfig())
	require.NoError(t, err)

	cfg := &config.ClusterManagerConfig{
		ValidationInterval:       50 * time.Millisecond,
		ValidationTimeout:        20 * time.Millisecond,
		ValidationWorkers:        2,
		InitialValidationWorkers: 2,
		DebounceInterval:         100 * time.Millisecond,
		RetryAttempts:            1,
		WatcherBufferSize:        10,
	}

	ctx, cancel := context.WithCancel(context.Background())

	cm := &ClusterManager{
		clusters:                   make(map[string]*Cluster),
		clustersMutex:              sync.RWMutex{},
		logger:                     logger,
		managerConfig:              cfg,
		ctx:                        ctx,
		cancel:                     cancel,
		healthValidatorDone:        make(chan struct{}),
		fileWatcherDone:            make(chan struct{}),
		watchers:                   make([]chan<- *pbv1.ClusterUpdate, 0),
		watchersMutex:              sync.RWMutex{},
		discoveryCache:             make(map[string]*DiscoveryCache),
		discoveryCacheMutex:        sync.RWMutex{},
		invalidationCallbacks:      make(map[string][]InvalidationCallback),
		invalidationCallbacksMutex: sync.RWMutex{},
		changeCh:                   make(chan struct{}, 1),
	}

	t.Cleanup(func() {
		cancel()
		// Ensure Stop is called if test didn't call it
		_ = cm.Stop()
	})

	return cm
}

func TestStart_AcceptsExternalContext(t *testing.T) {
	cm := createLifecycleTestCM(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := cm.Start(ctx)
	require.NoError(t, err)

	cm.clustersMutex.RLock()
	started := cm.started
	cm.clustersMutex.RUnlock()

	assert.True(t, started, "started flag should be true after Start()")

	cancel()
	// Wait for goroutines to exit
	<-cm.healthValidatorDone
	<-cm.fileWatcherDone
}

func TestStart_RecreatesDoneChannels(t *testing.T) {
	cm := createLifecycleTestCM(t)

	// First cycle
	ctx1, cancel1 := context.WithCancel(context.Background())
	err := cm.Start(ctx1)
	require.NoError(t, err)

	cancel1()
	<-cm.healthValidatorDone
	<-cm.fileWatcherDone

	// Second cycle: should not panic (done channels recreated)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()

	err = cm.Start(ctx2)
	require.NoError(t, err, "second Start() should succeed without panic")

	cm.clustersMutex.RLock()
	started := cm.started
	cm.clustersMutex.RUnlock()
	assert.True(t, started)

	cancel2()
	<-cm.healthValidatorDone
	<-cm.fileWatcherDone
}

func TestStop_Idempotent(t *testing.T) {
	cm := createLifecycleTestCM(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := cm.Start(ctx)
	require.NoError(t, err)

	// First Stop
	err = cm.Stop()
	require.NoError(t, err)

	// Second Stop -- should be no-op, no panic or deadlock
	err = cm.Stop()
	require.NoError(t, err)
}

func TestStop_WithoutStart(t *testing.T) {
	cm := createLifecycleTestCM(t)

	// Stop without Start -- should be no-op
	err := cm.Stop()
	require.NoError(t, err)
}

func TestStartStop_RepeatedCycle(t *testing.T) {
	cm := createLifecycleTestCM(t)

	// Cycle 1: an extension starts ClusterManager for a cycle of its own
	ctx1, cancel1 := context.WithCancel(context.Background())
	err := cm.Start(ctx1)
	require.NoError(t, err)

	// The cycle ends (context cancelled externally)
	cancel1()
	<-cm.healthValidatorDone
	<-cm.fileWatcherDone

	// Stop after goroutines already exited (should be fast, no deadlock)
	err = cm.Stop()
	require.NoError(t, err)

	// Cycle 2: started again
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()

	err = cm.Start(ctx2)
	require.NoError(t, err)

	cm.clustersMutex.RLock()
	started := cm.started
	cm.clustersMutex.RUnlock()
	assert.True(t, started, "started should be true after second Start()")

	// Clean stop
	err = cm.Stop()
	require.NoError(t, err)

	cm.clustersMutex.RLock()
	startedAfterStop := cm.started
	cm.clustersMutex.RUnlock()
	assert.False(t, startedAfterStop, "started should be false after Stop()")
}

func TestStop_DoesNotCancelLongLivedCtx(t *testing.T) {
	cm := createLifecycleTestCM(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := cm.Start(ctx)
	require.NoError(t, err)

	err = cm.Stop()
	require.NoError(t, err)

	// cm.ctx should NOT be cancelled -- it's long-lived for operations outside a Start cycle
	select {
	case <-cm.ctx.Done():
		t.Error("cm.ctx should NOT be cancelled by Stop()")
	default:
		// Expected: cm.ctx is still alive
	}
}

func TestStop_CancelsStartCtx(t *testing.T) {
	cm := createLifecycleTestCM(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := cm.Start(ctx)
	require.NoError(t, err)

	// Capture startCtx before Stop
	cm.clustersMutex.RLock()
	startCtx := cm.startCtx
	cm.clustersMutex.RUnlock()

	err = cm.Stop()
	require.NoError(t, err)

	// startCtx should be cancelled after Stop
	select {
	case <-startCtx.Done():
		// Expected
	case <-time.After(time.Second):
		t.Error("startCtx should be cancelled after Stop()")
	}
}

func TestStart_CancelsPreviousStartContext(t *testing.T) {
	cm := createLifecycleTestCM(t)

	// First Start
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()

	err := cm.Start(ctx1)
	require.NoError(t, err)

	// Capture first startCtx
	cm.clustersMutex.RLock()
	firstStartCtx := cm.startCtx
	cm.clustersMutex.RUnlock()

	// Wait for first goroutines to start
	time.Sleep(10 * time.Millisecond)

	// Second Start without Stop -- should cancel previous startCtx (leak prevention)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()

	// Wait for old done channels before overwriting
	// (Start() recreates them, so we need to wait on old ones first)
	oldHealthDone := cm.healthValidatorDone
	oldFileDone := cm.fileWatcherDone

	err = cm.Start(ctx2)
	require.NoError(t, err)

	// First startCtx should be cancelled (context leak prevention)
	select {
	case <-firstStartCtx.Done():
		// Expected: previous startCancel was called
	case <-time.After(time.Second):
		t.Error("previous startCtx should be cancelled when Start() is called again")
	}

	// Old goroutines should exit (their context was cancelled)
	select {
	case <-oldHealthDone:
	case <-time.After(2 * time.Second):
		t.Error("old health validator goroutine should have exited")
	}
	select {
	case <-oldFileDone:
	case <-time.After(2 * time.Second):
		t.Error("old file watcher goroutine should have exited")
	}

	// Clean up
	err = cm.Stop()
	require.NoError(t, err)
}
