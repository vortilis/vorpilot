//go:build !integration

// Package events - Unit tests for ResilientWatcher
//
// Tests of the ResilientWatcher component:
// - Successful watch flow
// - ResourceVersion tracking
// - 410 Gone handling
// - Reconnect logic
// - Permanent error handling
// - Error classification
package events

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestResilientWatcher_SuccessfulWatch tests normal watch flow
func TestResilientWatcher_SuccessfulWatch(t *testing.T) {
	// Setup
	mockWatcher := watch.NewFake()
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		return mockWatcher, nil
	}

	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		Logger:      testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Start watch
	events, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Send test events
	testEvent := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "test-event",
			ResourceVersion: "1000",
		},
		Reason: "TestReason",
	}

	go func() {
		time.Sleep(100 * time.Millisecond)
		mockWatcher.Add(testEvent)
		time.Sleep(100 * time.Millisecond)
		mockWatcher.Stop()
	}()

	// Read events
	var receivedEvents []WatchDelivery
	for event := range events {
		receivedEvents = append(receivedEvents, event)
	}

	// Verify
	require.Len(t, receivedEvents, 1)
	assert.Equal(t, watch.Added, receivedEvents[0].Event.Type)

	receivedEvent := receivedEvents[0].Event.Object.(*corev1.Event)
	assert.Equal(t, "test-event", receivedEvent.Name)
}

// TestResilientWatcher_ResourceVersionTracking tests RV tracking
func TestResilientWatcher_ResourceVersionTracking(t *testing.T) {
	mockWatcher := watch.NewFake()
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		return mockWatcher, nil
	}

	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		Logger:      testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	events, err := rw.Watch(ctx, metav1.ListOptions{ResourceVersion: "100"})
	require.NoError(t, err)

	// Send events with different ResourceVersions
	event1 := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{ResourceVersion: "101"},
	}
	event2 := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{ResourceVersion: "102"},
	}

	go func() {
		mockWatcher.Add(event1)
		time.Sleep(50 * time.Millisecond)
		mockWatcher.Add(event2)
		time.Sleep(50 * time.Millisecond)
		mockWatcher.Stop()
	}()

	// Drain events
	for range events {
	}

	// Verify ResourceVersion updated
	rw.mu.RLock()
	currentRV := rw.currentResourceVersion
	rw.mu.RUnlock()

	assert.Equal(t, "102", currentRV)
}

// TestResilientWatcher_410Gone tests 410 Gone handling
func TestResilientWatcher_410Gone(t *testing.T) {
	mockWatcher := watch.NewFake()
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		return mockWatcher, nil
	}

	errorReceived := false
	var errorCode scoutv1.ErrorCode

	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		OnError: func(err error, code scoutv1.ErrorCode) {
			errorReceived = true
			errorCode = code
		},
		Logger: testLogger(),
	}
	rw := NewResilientWatcher(config)

	// Set initial ResourceVersion
	rw.currentResourceVersion = "1000"

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Send 410 Gone error
	go func() {
		time.Sleep(100 * time.Millisecond)
		mockWatcher.Error(&metav1.Status{
			Code:    410,
			Message: "ResourceVersion too old",
		})
		time.Sleep(100 * time.Millisecond)
		mockWatcher.Stop()
	}()

	// Drain events
	for range events {
	}

	// Verify
	assert.True(t, errorReceived, "ERROR callback should be called")
	assert.Equal(t, scoutv1.ErrorCode_ERROR_CODE_RESOURCE_VERSION_TOO_OLD, errorCode)

	// Verify ResourceVersion reset
	rw.mu.RLock()
	currentRV := rw.currentResourceVersion
	rw.mu.RUnlock()
	assert.Empty(t, currentRV, "ResourceVersion should be reset for full resync")
}

// TestResilientWatcher_Reconnect tests reconnect logic
func TestResilientWatcher_Reconnect(t *testing.T) {
	callCount := 0
	mockWatcher := watch.NewFake()

	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		callCount++
		if callCount == 1 {
			// First attempt fails
			return nil, fmt.Errorf("transient error")
		}
		// Second attempt succeeds
		return mockWatcher, nil
	}

	reconnectReceived := false
	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		OnReconnected: func(attempt int, resourceVersion string) {
			reconnectReceived = true
		},
		MaxAttempts: 5,
		Timeout:     10 * time.Second,
		Logger:      testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	events, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Wait for reconnect
	time.Sleep(2 * time.Second)

	// Stop watcher
	mockWatcher.Stop()

	// Drain events
	for range events {
	}

	// Verify reconnect happened
	assert.True(t, reconnectReceived, "OnReconnected callback should be called")
	// Note: callCount will be higher because after mockWatcher.Stop(), reconnect attempts continue
	// We just verify that reconnect callback was called, which means at least one reconnect succeeded
	assert.GreaterOrEqual(t, callCount, 2, "CreateWatch should be called at least twice (fail + success)")
}

// TestResilientWatcher_PermanentError tests permanent error handling
func TestResilientWatcher_PermanentError(t *testing.T) {
	callCount := 0
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		callCount++
		// Return permanent error (Forbidden)
		return nil, errors.NewForbidden(
			schema.GroupResource{},
			"test",
			fmt.Errorf("no permissions"),
		)
	}

	errorReceived := false
	var errorCode scoutv1.ErrorCode

	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		OnError: func(err error, code scoutv1.ErrorCode) {
			errorReceived = true
			errorCode = code
		},
		Logger: testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Drain events
	for range events {
	}

	// Verify
	assert.True(t, errorReceived)
	assert.Equal(t, scoutv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, errorCode)
	assert.Equal(t, 1, callCount, "Should not retry permanent error")
}

// TestResilientWatcher_ErrorClassification tests error classification
func TestResilientWatcher_ErrorClassification(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected scoutv1.ErrorCode
	}{
		{
			name:     "Unauthorized",
			err:      errors.NewUnauthorized("invalid token"),
			expected: scoutv1.ErrorCode_ERROR_CODE_AUTHENTICATION_FAILED,
		},
		{
			name:     "Forbidden",
			err:      errors.NewForbidden(schema.GroupResource{}, "test", fmt.Errorf("no perms")),
			expected: scoutv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED,
		},
		{
			name:     "Timeout",
			err:      errors.NewTimeoutError("request timeout", 30),
			expected: scoutv1.ErrorCode_ERROR_CODE_TIMEOUT,
		},
		{
			name:     "ServiceUnavailable",
			err:      errors.NewServiceUnavailable("service down"),
			expected: scoutv1.ErrorCode_ERROR_CODE_API_ERROR,
		},
		{
			name:     "NotFound",
			err:      errors.NewNotFound(schema.GroupResource{}, "cluster"),
			expected: scoutv1.ErrorCode_ERROR_CODE_CLUSTER_UNAVAILABLE,
		},
		{
			name:     "Generic",
			err:      fmt.Errorf("unknown error"),
			expected: scoutv1.ErrorCode_ERROR_CODE_WATCH_CLOSED,
		},
		{
			// client-go's own Status for a watch stream it could not read on
			// (code 500, reason InternalError): a lost connection, not an API error.
			name: "Watch decoder lost the connection",
			err: fmt.Errorf("watch error: %w", errors.FromObject(
				errors.NewClientErrorReporter(500, "GET", "ClientWatchDecoding").
					AsObject(fmt.Errorf("unable to decode an event from the watch stream: http2: client connection lost")))),
			expected: scoutv1.ErrorCode_ERROR_CODE_CLUSTER_UNAVAILABLE,
		},
		{
			name:     "Server's own 500",
			err:      errors.NewInternalError(fmt.Errorf("etcd unavailable")),
			expected: scoutv1.ErrorCode_ERROR_CODE_API_ERROR,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code := classifyWatchError(tt.err)
			assert.Equal(t, tt.expected, code)
		})
	}
}

// TestResilientWatcher_IsPermanentError tests permanent error detection
func TestResilientWatcher_IsPermanentError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "Unauthorized is permanent",
			err:      errors.NewUnauthorized("invalid token"),
			expected: true,
		},
		{
			name:     "Forbidden is permanent",
			err:      errors.NewForbidden(schema.GroupResource{}, "test", fmt.Errorf("no perms")),
			expected: true,
		},
		{
			name:     "NotFound is permanent",
			err:      errors.NewNotFound(schema.GroupResource{}, "cluster"),
			expected: true,
		},
		{
			name:     "Timeout is transient",
			err:      errors.NewTimeoutError("request timeout", 30),
			expected: false,
		},
		{
			name:     "ServiceUnavailable is transient",
			err:      errors.NewServiceUnavailable("service down"),
			expected: false,
		},
		{
			name:     "Generic error is transient",
			err:      fmt.Errorf("unknown error"),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isPermanentWatchError(tt.err, false)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestResilientWatcher_MaxAttemptsExceeded tests max reconnect attempts
func TestResilientWatcher_MaxAttemptsExceeded(t *testing.T) {
	callCount := 0
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		callCount++
		// Always fail with transient error
		return nil, fmt.Errorf("transient error")
	}

	errorCount := 0
	lastErrorCode := scoutv1.ErrorCode_ERROR_CODE_UNSPECIFIED

	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		OnError: func(err error, code scoutv1.ErrorCode) {
			errorCount++
			lastErrorCode = code
		},
		MaxAttempts: 3,
		Timeout:     10 * time.Second,
		Logger:      testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	events, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Drain events
	for range events {
	}

	// Verify max attempts exceeded
	// Note: callCount = initial call (1) + max_attempts (3) = 4 total
	assert.Equal(t, 4, callCount, "Should attempt initial + max_attempts times (1 + 3 = 4)")
	assert.Equal(t, scoutv1.ErrorCode_ERROR_CODE_TIMEOUT, lastErrorCode, "Last error should be TIMEOUT")
}

// TestResilientWatcher_ContextCancellation tests context cancellation
func TestResilientWatcher_ContextCancellation(t *testing.T) {
	mockWatcher := watch.NewFake()
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		return mockWatcher, nil
	}

	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		Logger:      testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithCancel(context.Background())

	events, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Cancel context after short delay
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	// Drain events (should close quickly)
	count := 0
	for range events {
		count++
	}

	// Verify channel closed
	assert.Equal(t, 0, count, "Should receive no events before cancellation")
}

// -----------------------------------------------------------------------------
// Blocking send + Recorder tests
// -----------------------------------------------------------------------------

// fakeRecorder — thread-safe test double for events.Recorder.
// All access to `calls` MUST go through Snapshot() which takes the mutex;
// direct field access from tests is forbidden (would race under -race with
// late-arriving RecordDropped calls during watch-loop teardown).
type fakeRecorder struct {
	mu    sync.Mutex
	calls []dropCall
}

type dropCall struct{ api, reason string }

func (f *fakeRecorder) RecordDropped(api, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, dropCall{api, reason})
}

// Snapshot returns a copy of the current call log. Safe to call concurrently.
func (f *fakeRecorder) Snapshot() []dropCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]dropCall, len(f.calls))
	copy(out, f.calls)
	return out
}

// TestResilientWatcher_BlockingSend_CancelledCtx_RecordsDropped verifies the
// post-#252 behaviour: when the consumer stops reading, the watch loop blocks
// on the send; ctx cancellation unblocks it and records a dropped-event metric.
func TestResilientWatcher_BlockingSend_CancelledCtx_RecordsDropped(t *testing.T) {
	// 200-slot fake buffer absorbs all 101 Adds without blocking the producer;
	// NewFake()'s 100-slot buffer would leak the producer goroutine, and
	// defer mockWatcher.Stop() would cause a send-on-closed-channel panic.
	mockWatcher := watch.NewFakeWithChanSize(200, false)
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		return mockWatcher, nil
	}
	rec := &fakeRecorder{}

	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		ApiName:     "TestApi",
		Recorder:    rec,
		Logger:      testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	outCh, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Do NOT drain outCh — fill the output buffer (100) + 1 so that the
	// ResilientWatcher blocks on send of the 101st event.
	go func() {
		for i := 0; i < 101; i++ {
			mockWatcher.Add(&corev1.Event{
				ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("e-%d", i), ResourceVersion: fmt.Sprintf("%d", i+1)},
			})
		}
	}()

	// Give the producer a moment to fill the buffer and block on the 101st.
	time.Sleep(50 * time.Millisecond)

	// Cancel ctx → blocked send should return via <-ctx.Done() branch,
	// recording one drop.
	cancel()

	// outCh must close within 1s of cancel (no goroutine leak).
	closed := make(chan struct{})
	go func() {
		for range outCh {
		}
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(1 * time.Second):
		t.Fatal("output channel not closed within 1s of ctx cancel — watch loop leak")
	}

	// Assert: ≥1 RecordDropped("TestApi", "ctx_cancelled").
	snap := rec.Snapshot()
	require.GreaterOrEqual(t, len(snap), 1, "expected ≥1 RecordDropped call")
	for _, c := range snap {
		assert.Equal(t, "TestApi", c.api)
		assert.Equal(t, "ctx_cancelled", c.reason)
	}
}

// TestResilientWatcher_NilRecorder_NoPanic verifies that a nil Recorder is
// tolerated on the ctx-cancel drop path (no RecordDropped call, no panic).
func TestResilientWatcher_NilRecorder_NoPanic(t *testing.T) {
	mockWatcher := watch.NewFakeWithChanSize(200, false)
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		return mockWatcher, nil
	}
	config := ResilientWatcherConfig{
		CreateWatch: createWatch,
		ApiName:     "TestApi",
		Recorder:    nil, // explicit nil — must not panic
		Logger:      testLogger(),
	}
	rw := NewResilientWatcher(config)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	outCh, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	// Fill + cancel, same shape as above; assert no panic.
	go func() {
		for i := 0; i < 101; i++ {
			mockWatcher.Add(&corev1.Event{
				ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("e-%d", i), ResourceVersion: fmt.Sprintf("%d", i+1)},
			})
		}
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()

	// Drain; assert channel closes within 1s (no leak / no panic).
	closed := make(chan struct{})
	go func() {
		for range outCh {
		}
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(1 * time.Second):
		t.Fatal("output channel not closed within 1s of ctx cancel — watch loop leak")
	}
}
