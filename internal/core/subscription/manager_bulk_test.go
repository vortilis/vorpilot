// Package subscription - Unit tests for bulk sync operations
//
// Tests:
//   - performBulkSyncCycle() — unified bulk sync cycle for initial/recovery
//   - prepopulateSentObjectsBatch() — batch write of all cached objects
//     to sentObjects map. Version dedup protects against race conditions.
package subscription

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/types"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

// createTestUnstructured creates an *unstructured.Unstructured with given UID and ResourceVersion.
func createTestUnstructured(uid, rv, name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]interface{}{
				"uid":             uid,
				"resourceVersion": rv,
				"name":            name,
				"namespace":       "default",
			},
		},
	}
}

// setupBatchTestManager creates a SubscriptionManager for batch prepopulate testing.
func setupBatchTestManager(t testing.TB) *SubscriptionManager {
	t.Helper()

	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	lc := config.LoadLifecycleConfigFromEnv()

	return &SubscriptionManager{
		subscriptions:   make(map[string]*Subscription),
		ctx:             ctx,
		cancel:          cancel,
		lifecycleConfig: lc,
		bulkSyncConfig:  &lc.BulkSync,
		logger:          testLogger,
	}
}

// createTestSubscription creates a minimal Subscription for prepopulate testing.
func createTestSubscription() *Subscription {
	ctx, cancel := context.WithCancel(context.Background())
	return &Subscription{
		subscriptionID:  "test-sub-1",
		clusterName:     "test-cluster",
		resourceType:    "pods",
		namespace:       "default",
		sentObjects:     make(map[string]sentRecord),
		bulkSyncMetrics: types.BulkSyncPhaseMetrics{},
		ctx:             ctx,
		cancel:          cancel,
	}
}

// createCycleTestSubscription creates a Subscription with all fields needed for performBulkSyncCycle.
func createCycleTestSubscription(stream *MockServerStream) *Subscription {
	ctx, cancel := context.WithCancel(context.Background())
	return &Subscription{
		subscriptionID:  "test-cycle-sub",
		clusterName:     "test-cluster",
		resourceType:    "pods",
		namespace:       "default",
		stream:          stream,
		sentObjects:     make(map[string]sentRecord),
		bulkSyncMetrics: types.BulkSyncPhaseMetrics{},
		hybridBuffer:    NewHybridBuffer(100),
		eventChannel:    make(chan ResourceEvent, 100),
		resyncSignal:    make(chan struct{}, 1),
		ctx:             ctx,
		cancel:          cancel,
		config: &SubscriptionConfig{
			BulkSyncChunkSize: 500,
			BulkSyncMaxChunks: 100,
		},
		stats: &SubscriptionStats{},
	}
}

// extractEventTypes extracts EventType from sent protobuf messages.
func extractEventTypes(messages []interface{}) []pbv1.ResourceUpdate_EventType {
	var result []pbv1.ResourceUpdate_EventType
	for _, msg := range messages {
		if update, ok := msg.(*pbv1.ResourceUpdate); ok {
			result = append(result, update.EventType)
		}
	}
	return result
}

// ============================================================================
// TESTS: performBulkSyncCycle
// ============================================================================

func TestPerformBulkSyncCycle_HappyPath(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	objects := []interface{}{
		createTestUnstructured("uid-1", "100", "pod-1"),
		createTestUnstructured("uid-2", "200", "pod-2"),
		createTestUnstructured("uid-3", "300", "pod-3"),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.performBulkSyncCycle(sub, mi, "initial")

	// Verify message sequence: BULK_SYNC_START + N × ADDED + BULK_SYNC_END
	eventTypes := extractEventTypes(stream.sentMessages)

	if len(eventTypes) < 5 {
		t.Fatalf("Expected at least 5 messages (START + 3 ADDED + END), got %d", len(eventTypes))
	}

	// First message: BULK_SYNC_START
	if eventTypes[0] != pbv1.ResourceUpdate_BULK_SYNC_START {
		t.Errorf("First message should be BULK_SYNC_START, got %v", eventTypes[0])
	}

	// Last message: BULK_SYNC_END
	if eventTypes[len(eventTypes)-1] != pbv1.ResourceUpdate_BULK_SYNC_END {
		t.Errorf("Last message should be BULK_SYNC_END, got %v", eventTypes[len(eventTypes)-1])
	}

	// Middle messages: ADDED
	for i := 1; i < len(eventTypes)-1; i++ {
		if eventTypes[i] != pbv1.ResourceUpdate_ADDED {
			t.Errorf("Message %d should be ADDED, got %v", i, eventTypes[i])
		}
	}
}

func TestPerformBulkSyncCycle_SentObjectsReset(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	// Pre-populate sentObjects with stale data
	sub.sentMutex.Lock()
	sub.sentObjects["stale-uid-1"] = sentRecord{resourceVersion: "old-1"}
	sub.sentObjects["stale-uid-2"] = sentRecord{resourceVersion: "old-2"}
	sub.sentMutex.Unlock()

	objects := []interface{}{
		createTestUnstructured("uid-new", "500", "pod-new"),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.performBulkSyncCycle(sub, mi, "recovery")

	// After cycle: stale UIDs should be gone (clean slate)
	sub.sentMutex.RLock()
	_, hasStale1 := sub.sentObjects["stale-uid-1"]
	_, hasStale2 := sub.sentObjects["stale-uid-2"]
	_, hasNew := sub.sentObjects["uid-new"]
	count := len(sub.sentObjects)
	sub.sentMutex.RUnlock()

	if hasStale1 || hasStale2 {
		t.Error("Stale sentObjects should be cleared after cycle")
	}
	if !hasNew {
		t.Error("New object should be in sentObjects")
	}
	if count != 1 {
		t.Errorf("Expected 1 sentObject after cycle, got %d", count)
	}
}

func TestPerformBulkSyncCycle_MetricsReset(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	// Set stale metrics from previous cycle
	sub.metricsMutex.Lock()
	sub.bulkSyncMetrics.DeferredEventsSent = 999
	sub.bulkSyncMetrics.DeduplicatedEvents = 888
	sub.metricsMutex.Unlock()

	mi := informer.NewTestManagedInformer(nil)

	sm.performBulkSyncCycle(sub, mi, "recovery")

	// After cycle: old counters should be reset, new metrics should be set
	sub.metricsMutex.RLock()
	m := sub.bulkSyncMetrics
	sub.metricsMutex.RUnlock()

	if m.DeferredEventsSent == 999 {
		t.Error("DeferredEventsSent should be reset (was 999)")
	}
	if m.DeduplicatedEvents == 888 {
		t.Error("DeduplicatedEvents should be reset (was 888)")
	}
	if m.BulkSyncStartTime.IsZero() {
		t.Error("BulkSyncStartTime should be set")
	}
	if m.BulkSyncDuration <= 0 {
		t.Error("BulkSyncDuration should be > 0")
	}
}

func TestPerformBulkSyncCycle_BulkSyncPhaseFlags(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	mi := informer.NewTestManagedInformer(nil)

	// Before: flags should be false
	if sub.bulkSyncPhase.Load() {
		t.Error("bulkSyncPhase should be false before cycle")
	}

	sm.performBulkSyncCycle(sub, mi, "initial")

	// After: flags should be false (cycle completed)
	if sub.bulkSyncPhase.Load() {
		t.Error("bulkSyncPhase should be false after cycle completes")
	}
	if sub.acceptingEvents.Load() {
		t.Error("acceptingEvents should be false after cycle completes")
	}
}

func TestPerformBulkSyncCycle_CancelledContext(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)

	// Cancel context immediately
	sub.cancel()

	objects := []interface{}{
		createTestUnstructured("uid-1", "100", "pod-1"),
	}
	mi := informer.NewTestManagedInformer(objects)

	// Should not panic, should exit early
	sm.performBulkSyncCycle(sub, mi, "initial")

	// After early exit: flags should be cleaned up
	if sub.bulkSyncPhase.Load() {
		t.Error("bulkSyncPhase should be false after cancelled cycle")
	}
	if sub.acceptingEvents.Load() {
		t.Error("acceptingEvents should be false after cancelled cycle")
	}
}

func TestPerformBulkSyncCycle_TriggerLabel(t *testing.T) {
	triggers := []string{"initial", "recovery"}

	for _, trigger := range triggers {
		t.Run(trigger, func(t *testing.T) {
			sm := setupBatchTestManager(t)
			stream := &MockServerStream{ctx: context.Background()}
			sub := createCycleTestSubscription(stream)
			defer sub.cancel()

			mi := informer.NewTestManagedInformer(nil)

			// Should not panic for any trigger value
			sm.performBulkSyncCycle(sub, mi, trigger)

			// Verify messages were sent (at least START + END)
			eventTypes := extractEventTypes(stream.sentMessages)
			if len(eventTypes) < 2 {
				t.Fatalf("Expected at least 2 messages (START + END), got %d", len(eventTypes))
			}
			if eventTypes[0] != pbv1.ResourceUpdate_BULK_SYNC_START {
				t.Errorf("First message should be BULK_SYNC_START, got %v", eventTypes[0])
			}
			if eventTypes[len(eventTypes)-1] != pbv1.ResourceUpdate_BULK_SYNC_END {
				t.Errorf("Last message should be BULK_SYNC_END, got %v", eventTypes[len(eventTypes)-1])
			}
		})
	}
}

func TestPerformBulkSyncCycle_HybridBufferDrain(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	objects := []interface{}{
		createTestUnstructured("uid-1", "100", "pod-1"),
	}
	mi := informer.NewTestManagedInformer(objects)

	// Simulate a buffered event that arrived during bulk sync
	// We need to add it WHILE acceptingEvents is true (during the cycle).
	// Since performBulkSyncCycle is synchronous, we pre-add to buffer before Clear().
	// Instead, test that buffer is empty after cycle (drain completed).
	sm.performBulkSyncCycle(sub, mi, "initial")

	// Buffer should be drained after cycle
	if sub.hybridBuffer.Len() != 0 {
		t.Errorf("HybridBuffer should be empty after cycle, has %d items", sub.hybridBuffer.Len())
	}
}

func TestPerformBulkSyncCycle_PrepopulateFromCache(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	objects := []interface{}{
		createTestUnstructured("uid-1", "100", "pod-1"),
		createTestUnstructured("uid-2", "200", "pod-2"),
		createTestUnstructured("uid-3", "300", "pod-3"),
		createTestUnstructured("uid-4", "400", "pod-4"),
		createTestUnstructured("uid-5", "500", "pod-5"),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.performBulkSyncCycle(sub, mi, "initial")

	// Verify prepopulate metrics
	sub.metricsMutex.RLock()
	prepopCount := sub.bulkSyncMetrics.PrepopulateObjectsCount
	prepopDuration := sub.bulkSyncMetrics.PrepopulateDuration
	sub.metricsMutex.RUnlock()

	if prepopCount != 5 {
		t.Errorf("Expected PrepopulateObjectsCount=5, got %d", prepopCount)
	}
	if prepopDuration <= 0 {
		t.Error("Expected PrepopulateDuration > 0")
	}

	// Verify sentObjects populated
	sub.sentMutex.RLock()
	count := len(sub.sentObjects)
	sub.sentMutex.RUnlock()

	if count != 5 {
		t.Errorf("Expected 5 sentObjects, got %d", count)
	}
}

func TestPerformBulkSyncCycle_EmptyCache(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	mi := informer.NewTestManagedInformer(nil)

	sm.performBulkSyncCycle(sub, mi, "initial")

	// Should still send START + END
	eventTypes := extractEventTypes(stream.sentMessages)
	if len(eventTypes) != 2 {
		t.Fatalf("Expected 2 messages (START + END) for empty cache, got %d", len(eventTypes))
	}
	if eventTypes[0] != pbv1.ResourceUpdate_BULK_SYNC_START {
		t.Errorf("Expected BULK_SYNC_START, got %v", eventTypes[0])
	}
	if eventTypes[1] != pbv1.ResourceUpdate_BULK_SYNC_END {
		t.Errorf("Expected BULK_SYNC_END, got %v", eventTypes[1])
	}
}

// ============================================================================
// TESTS: prepopulateSentObjectsBatch
// ============================================================================

func TestPrepopulateSentObjectsBatch(t *testing.T) {
	t.Run("empty cache produces empty sentObjects", func(t *testing.T) {
		sm := setupBatchTestManager(t)
		sub := createTestSubscription()
		defer sub.cancel()

		mi := informer.NewTestManagedInformer(nil)

		sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))

		sub.sentMutex.RLock()
		count := len(sub.sentObjects)
		sub.sentMutex.RUnlock()

		if count != 0 {
			t.Errorf("Expected 0 sentObjects for empty cache, got %d", count)
		}

		// Metrics should still be recorded
		sub.metricsMutex.RLock()
		objCount := sub.bulkSyncMetrics.PrepopulateObjectsCount
		sub.metricsMutex.RUnlock()

		if objCount != 0 {
			t.Errorf("Expected PrepopulateObjectsCount=0, got %d", objCount)
		}
	})

	t.Run("cache with objects populates sentObjects as sentRecord", func(t *testing.T) {
		sm := setupBatchTestManager(t)
		sub := createTestSubscription()
		defer sub.cancel()

		objects := []interface{}{
			createTestUnstructured("uid-1", "100", "pod-1"),
			createTestUnstructured("uid-2", "200", "pod-2"),
			createTestUnstructured("uid-3", "300", "pod-3"),
		}
		mi := informer.NewTestManagedInformer(objects)

		sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))

		sub.sentMutex.RLock()
		defer sub.sentMutex.RUnlock()

		if len(sub.sentObjects) != 3 {
			t.Fatalf("Expected 3 sentObjects, got %d", len(sub.sentObjects))
		}

		// Verify each object stored as sentRecord with correct RV
		for _, tc := range []struct{ uid, rv string }{
			{"uid-1", "100"},
			{"uid-2", "200"},
			{"uid-3", "300"},
		} {
			record, exists := sub.sentObjects[tc.uid]
			if !exists {
				t.Errorf("Missing sentObject for UID %s", tc.uid)
				continue
			}
			if record.resourceVersion != tc.rv {
				t.Errorf("UID %s: expected RV %q, got %q", tc.uid, tc.rv, record.resourceVersion)
			}
		}
	})

	t.Run("handles map[string]any objects", func(t *testing.T) {
		sm := setupBatchTestManager(t)
		sub := createTestSubscription()
		defer sub.cancel()

		// map[string]any is the alternate format extractUIDAndRV handles
		mapObj := map[string]any{
			"metadata": map[string]any{
				"uid":             "map-uid-1",
				"resourceVersion": "500",
				"name":            "map-pod",
				"namespace":       "default",
			},
		}

		// Use NewTestManagedInformer with direct store access
		// Since map doesn't implement cache.MetaNamespaceKeyFunc,
		// we test extractUIDAndRV directly via the function
		mi := informer.NewTestManagedInformer(nil)

		// Manually test extractUIDAndRV for map type
		uid, rv := sm.extractUIDAndRV(mapObj)
		if uid != "map-uid-1" {
			t.Errorf("Expected UID 'map-uid-1', got %q", uid)
		}
		if rv != "500" {
			t.Errorf("Expected RV '500', got %q", rv)
		}

		// Also test with nil and invalid objects
		uid, rv = sm.extractUIDAndRV(nil)
		if uid != "" || rv != "" {
			t.Errorf("Expected empty UID/RV for nil, got %q/%q", uid, rv)
		}

		uid, rv = sm.extractUIDAndRV("not-a-k8s-object")
		if uid != "" || rv != "" {
			t.Errorf("Expected empty UID/RV for string, got %q/%q", uid, rv)
		}

		_ = mi // used above
	})

	t.Run("thread safety with concurrent access", func(t *testing.T) {
		sm := setupBatchTestManager(t)
		sub := createTestSubscription()
		defer sub.cancel()

		objects := make([]interface{}, 100)
		for i := 0; i < 100; i++ {
			objects[i] = createTestUnstructured(
				fmt.Sprintf("uid-%d", i),
				fmt.Sprintf("%d", 100+i),
				fmt.Sprintf("pod-%d", i),
			)
		}
		mi := informer.NewTestManagedInformer(objects)

		// Run prepopulate concurrently with sentObjects reads
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))
		}()

		go func() {
			defer wg.Done()
			// Concurrent reads should not panic
			for i := 0; i < 50; i++ {
				sub.sentMutex.RLock()
				_ = len(sub.sentObjects)
				sub.sentMutex.RUnlock()
				time.Sleep(100 * time.Microsecond)
			}
		}()

		wg.Wait()

		sub.sentMutex.RLock()
		count := len(sub.sentObjects)
		sub.sentMutex.RUnlock()

		if count != 100 {
			t.Errorf("Expected 100 sentObjects after concurrent access, got %d", count)
		}
	})

	t.Run("metrics recorded correctly", func(t *testing.T) {
		sm := setupBatchTestManager(t)
		sub := createTestSubscription()
		defer sub.cancel()

		objects := make([]interface{}, 5)
		for i := 0; i < 5; i++ {
			objects[i] = createTestUnstructured(
				fmt.Sprintf("uid-%d", i),
				fmt.Sprintf("%d", i+1),
				fmt.Sprintf("pod-%d", i),
			)
		}
		mi := informer.NewTestManagedInformer(objects)

		sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))

		sub.metricsMutex.RLock()
		m := sub.bulkSyncMetrics
		sub.metricsMutex.RUnlock()

		if m.PrepopulateObjectsCount != 5 {
			t.Errorf("Expected PrepopulateObjectsCount=5, got %d", m.PrepopulateObjectsCount)
		}
		if m.PrepopulateDuration <= 0 {
			t.Error("Expected PrepopulateDuration > 0")
		}
	})
}

func TestPrepopulateSentObjectsBatchLargeCache(t *testing.T) {
	t.Run("10000 objects all populated correctly", func(t *testing.T) {
		sm := setupBatchTestManager(t)
		sub := createTestSubscription()
		defer sub.cancel()

		const n = 10000
		objects := make([]interface{}, n)
		for i := 0; i < n; i++ {
			objects[i] = createTestUnstructured(
				fmt.Sprintf("uid-%d", i),
				fmt.Sprintf("%d", 1000+i),
				fmt.Sprintf("pod-%d", i),
			)
		}
		mi := informer.NewTestManagedInformer(objects)

		sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))

		sub.sentMutex.RLock()
		count := len(sub.sentObjects)
		sub.sentMutex.RUnlock()

		if count != n {
			t.Errorf("Expected %d sentObjects, got %d", n, count)
		}

		// Verify metrics
		sub.metricsMutex.RLock()
		m := sub.bulkSyncMetrics
		sub.metricsMutex.RUnlock()

		if m.PrepopulateObjectsCount != int64(n) {
			t.Errorf("Expected PrepopulateObjectsCount=%d, got %d", n, m.PrepopulateObjectsCount)
		}
	})
}

// ============================================================================
// BENCHMARKS
// ============================================================================

func BenchmarkPrepopulateSentObjectsBatch(b *testing.B) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		b.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lc := config.LoadLifecycleConfigFromEnv()

	sm := &SubscriptionManager{
		subscriptions:   make(map[string]*Subscription),
		ctx:             ctx,
		cancel:          cancel,
		lifecycleConfig: lc,
		bulkSyncConfig:  &lc.BulkSync,
		logger:          testLogger,
	}

	const n = 1000
	objects := make([]interface{}, n)
	for i := 0; i < n; i++ {
		objects[i] = createTestUnstructured(
			fmt.Sprintf("uid-%d", i),
			fmt.Sprintf("%d", 1000+i),
			fmt.Sprintf("pod-%d", i),
		)
	}
	mi := informer.NewTestManagedInformer(objects)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sub := &Subscription{
			subscriptionID:  "bench-sub",
			sentObjects:     make(map[string]sentRecord, n),
			bulkSyncMetrics: types.BulkSyncPhaseMetrics{},
		}
		sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))
	}
}

// ============================================================================
// TESTS: Diff-prune (recovery path)
// ============================================================================

// extractTombstoneTriples returns (eventType, uid, name) for every
// DELETED message in stream. Used by diff-prune tests to assert which
// UIDs were synthesized as tombstones.
func extractTombstoneTriples(messages []interface{}) []struct {
	uid       string
	name      string
	namespace string
} {
	var out []struct {
		uid       string
		name      string
		namespace string
	}
	for _, msg := range messages {
		update, ok := msg.(*pbv1.ResourceUpdate)
		if !ok {
			continue
		}
		if update.EventType != pbv1.ResourceUpdate_DELETED {
			continue
		}
		out = append(out, struct {
			uid       string
			name      string
			namespace string
		}{
			uid:       update.ResourceUid,
			name:      update.ResourceName,
			namespace: update.ResourceNamespace,
		})
	}
	return out
}

// TestPerformBulkSyncCycle_DiffPrune_LabelDrift (case 6):
// Pre-populate sentObjects[uid-drift] = {rv, ns, name}; cache snapshot
// does NOT contain uid-drift (filtered out at the K8s API upstream
// OR removed mid-cycle). Expect synthetic DELETED sent for uid-drift
// before cycle completes.
func TestPerformBulkSyncCycle_DiffPrune_LabelDrift(t *testing.T) {
	sm := setupBatchTestManager(t)
	// Explicit: synthesis on (do NOT rely on ENV state).
	sm.lifecycleConfig.Subscription.SelectorExitSynthesis = true

	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	// Pre-populate: client previously had two pods on screen. One ("uid-drift")
	// drifted out of the selector during disconnect — it will be absent from
	// the cache snapshot when bulk-sync runs.
	sub.sentMutex.Lock()
	sub.sentObjects["uid-drift"] = sentRecord{
		resourceVersion: "100",
		namespace:       "default",
		name:            "pod-drift",
	}
	sub.sentObjects["uid-stay"] = sentRecord{
		resourceVersion: "100",
		namespace:       "default",
		name:            "pod-stay",
	}
	sub.sentMutex.Unlock()

	// Cache only has uid-stay (uid-drift filtered out at API level / drifted away).
	objects := []interface{}{
		createTestUnstructured("uid-stay", "200", "pod-stay"),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.performBulkSyncCycle(sub, mi, "recovery")

	// Assert: exactly one DELETED tombstone for uid-drift with correct identity.
	tombstones := extractTombstoneTriples(stream.sentMessages)
	if len(tombstones) != 1 {
		t.Fatalf("expected exactly 1 tombstone (diff-prune for uid-drift), got %d: %+v",
			len(tombstones), tombstones)
	}
	tomb := tombstones[0]
	if tomb.uid != "uid-drift" {
		t.Errorf("tombstone.uid: got %q, want %q", tomb.uid, "uid-drift")
	}
	if tomb.name != "pod-drift" {
		t.Errorf("tombstone.name: got %q, want %q", tomb.name, "pod-drift")
	}
	if tomb.namespace != "default" {
		t.Errorf("tombstone.namespace: got %q, want %q", tomb.namespace, "default")
	}

	// Assert: uid-stay was sent as ADDED in the bulk-sync chunk.
	eventTypes := extractEventTypes(stream.sentMessages)
	addedCount := 0
	for _, et := range eventTypes {
		if et == pbv1.ResourceUpdate_ADDED {
			addedCount++
		}
	}
	if addedCount != 1 {
		t.Errorf("expected 1 ADDED for uid-stay, got %d", addedCount)
	}
}

// TestPerformBulkSyncCycle_DiffPrune_FieldDrift (case 7):
// Same shape as LabelDrift but the implicit drift cause is a field-selector
// mutation (e.g. status.phase Running→Failed). The cycle-level invariant is
// identical: pre-resync UID absent from delivered set → synthesize DELETED.
// We verify the prune fires regardless of the drift cause.
func TestPerformBulkSyncCycle_DiffPrune_FieldDrift(t *testing.T) {
	sm := setupBatchTestManager(t)
	sm.lifecycleConfig.Subscription.SelectorExitSynthesis = true

	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	// Pre-populate: 3 pods. One transitioned status.phase Running→Failed during
	// disconnect; the selector status.phase=Running won't return it.
	sub.sentMutex.Lock()
	sub.sentObjects["uid-running-1"] = sentRecord{resourceVersion: "10", namespace: "ns1", name: "pod-r1"}
	sub.sentObjects["uid-running-2"] = sentRecord{resourceVersion: "10", namespace: "ns1", name: "pod-r2"}
	sub.sentObjects["uid-failed"] = sentRecord{resourceVersion: "10", namespace: "ns2", name: "pod-f"}
	sub.sentMutex.Unlock()

	// Cache returns only the two Running pods.
	objects := []interface{}{
		createTestUnstructured("uid-running-1", "20", "pod-r1"),
		createTestUnstructured("uid-running-2", "20", "pod-r2"),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.performBulkSyncCycle(sub, mi, "recovery")

	tombstones := extractTombstoneTriples(stream.sentMessages)
	if len(tombstones) != 1 {
		t.Fatalf("expected exactly 1 tombstone (for uid-failed), got %d: %+v",
			len(tombstones), tombstones)
	}
	if tombstones[0].uid != "uid-failed" {
		t.Errorf("tombstone.uid: got %q, want %q", tombstones[0].uid, "uid-failed")
	}
	if tombstones[0].name != "pod-f" {
		t.Errorf("tombstone.name: got %q, want %q", tombstones[0].name, "pod-f")
	}
	if tombstones[0].namespace != "ns2" {
		t.Errorf("tombstone.namespace: got %q, want %q", tombstones[0].namespace, "ns2")
	}
}

// TestPerformBulkSyncCycle_DiffPrune_NoPruneRegression (regression):
// All pre-resync UIDs are present in the cache → no prune events.
func TestPerformBulkSyncCycle_DiffPrune_NoPruneRegression(t *testing.T) {
	sm := setupBatchTestManager(t)
	sm.lifecycleConfig.Subscription.SelectorExitSynthesis = true

	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	sub.sentMutex.Lock()
	sub.sentObjects["uid-1"] = sentRecord{resourceVersion: "100", namespace: "default", name: "pod-1"}
	sub.sentObjects["uid-2"] = sentRecord{resourceVersion: "100", namespace: "default", name: "pod-2"}
	sub.sentMutex.Unlock()

	// Cache has BOTH UIDs (no drift).
	objects := []interface{}{
		createTestUnstructured("uid-1", "200", "pod-1"),
		createTestUnstructured("uid-2", "200", "pod-2"),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.performBulkSyncCycle(sub, mi, "recovery")

	tombstones := extractTombstoneTriples(stream.sentMessages)
	if len(tombstones) != 0 {
		t.Errorf("expected zero tombstones (no drift), got %d: %+v",
			len(tombstones), tombstones)
	}
}

// TestPerformBulkSyncCycle_DiffPrune_KillSwitch:
// SelectorExitSynthesis=false → no prune events even when UIDs missing
// from cache. The kill-switch globally disables both predicate-leg AND
// diff-prune synthesis.
func TestPerformBulkSyncCycle_DiffPrune_KillSwitch(t *testing.T) {
	sm := setupBatchTestManager(t)
	sm.lifecycleConfig.Subscription.SelectorExitSynthesis = false // kill-switch

	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()

	// Same setup as LabelDrift case: uid-drift is in sentObjects, absent from cache.
	sub.sentMutex.Lock()
	sub.sentObjects["uid-drift"] = sentRecord{
		resourceVersion: "100",
		namespace:       "default",
		name:            "pod-drift",
	}
	sub.sentObjects["uid-stay"] = sentRecord{
		resourceVersion: "100",
		namespace:       "default",
		name:            "pod-stay",
	}
	sub.sentMutex.Unlock()

	objects := []interface{}{
		createTestUnstructured("uid-stay", "200", "pod-stay"),
	}
	mi := informer.NewTestManagedInformer(objects)

	sm.performBulkSyncCycle(sub, mi, "recovery")

	// Kill-switch must prevent any diff-prune emission.
	tombstones := extractTombstoneTriples(stream.sentMessages)
	if len(tombstones) != 0 {
		t.Errorf("kill-switch should prevent diff-prune; got %d tombstones: %+v",
			len(tombstones), tombstones)
	}
}
