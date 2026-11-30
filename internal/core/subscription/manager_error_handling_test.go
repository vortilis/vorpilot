// Package subscription - tests for error handling (resilience)
package subscription

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TESTS: classifyError (apierrors + string matching)
// ============================================================================

func TestClassifyError_ApiErrors(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		expectedCode  scoutv1.ErrorInfo_ErrorCode
		expectedRetry bool
	}{
		{
			name:          "Unauthorized (401)",
			err:           apierrors.NewUnauthorized("invalid credentials"),
			expectedCode:  scoutv1.ErrorInfo_AUTHENTICATION_FAILED,
			expectedRetry: false,
		},
		{
			name: "Forbidden (403)",
			err: apierrors.NewForbidden(
				schema.GroupResource{Group: "", Resource: "pods"},
				"test-pod",
				fmt.Errorf("permission denied"),
			),
			expectedCode:  scoutv1.ErrorInfo_PERMISSION_DENIED,
			expectedRetry: false,
		},
		{
			name: "NotFound (404)",
			err: apierrors.NewNotFound(
				schema.GroupResource{Group: "", Resource: "pods"},
				"test-pod",
			),
			expectedCode:  scoutv1.ErrorInfo_RESOURCE_NOT_FOUND,
			expectedRetry: false,
		},
		{
			name:          "Gone (410) - watch expired",
			err:           apierrors.NewGone("resourceVersion too old"),
			expectedCode:  scoutv1.ErrorInfo_WATCH_EXPIRED,
			expectedRetry: true,
		},
		{
			name:          "InternalServerError (500)",
			err:           apierrors.NewInternalError(fmt.Errorf("database error")),
			expectedCode:  scoutv1.ErrorInfo_API_SERVER_ERROR,
			expectedRetry: true,
		},
		{
			name:          "ServiceUnavailable (503)",
			err:           apierrors.NewServiceUnavailable("server overloaded"),
			expectedCode:  scoutv1.ErrorInfo_API_SERVER_ERROR, // Not CLUSTER_UNREACHABLE
			expectedRetry: true,
		},
		{
			name:          "Timeout",
			err:           apierrors.NewTimeoutError("request timeout", 30),
			expectedCode:  scoutv1.ErrorInfo_CLUSTER_UNREACHABLE,
			expectedRetry: true,
		},
		{
			name:          "TooManyRequests (429)",
			err:           apierrors.NewTooManyRequests("rate limit exceeded", 60),
			expectedCode:  scoutv1.ErrorInfo_RATE_LIMITED, // Not CLUSTER_UNREACHABLE
			expectedRetry: true,
		},
		{
			name: "ServerTimeout (504)",
			err: apierrors.NewServerTimeout(
				schema.GroupResource{Group: "", Resource: "pods"},
				"list",
				30,
			),
			expectedCode:  scoutv1.ErrorInfo_CLUSTER_UNREACHABLE,
			expectedRetry: true,
		},
	}

	// Create minimal SubscriptionManager for testing
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{}, // Empty config for test
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, retryable := sm.classifyError(tt.err)

			if code != tt.expectedCode {
				t.Errorf("Expected error code %v, got %v", tt.expectedCode, code)
			}
			if retryable != tt.expectedRetry {
				t.Errorf("Expected retryable=%v, got %v", tt.expectedRetry, retryable)
			}
		})
	}
}

func TestClassifyError_StringMatching(t *testing.T) {
	tests := []struct {
		name          string
		errorMessage  string
		expectedCode  scoutv1.ErrorInfo_ErrorCode
		expectedRetry bool
	}{
		{
			name:          "Connection refused",
			errorMessage:  "dial tcp 10.0.0.1:6443: connection refused",
			expectedCode:  scoutv1.ErrorInfo_CLUSTER_UNREACHABLE,
			expectedRetry: true,
		},
		{
			name:          "Network unreachable (not matched)",
			errorMessage:  "network is unreachable",
			expectedCode:  scoutv1.ErrorInfo_UNKNOWN, // No string match for "network unreachable"
			expectedRetry: true,
		},
		{
			name:          "No route to host",
			errorMessage:  "no route to host 192.168.1.100",
			expectedCode:  scoutv1.ErrorInfo_CLUSTER_UNREACHABLE,
			expectedRetry: true,
		},
		{
			name:          "EOF error (not matched)",
			errorMessage:  "unexpected EOF while reading response",
			expectedCode:  scoutv1.ErrorInfo_UNKNOWN, // No string match for "eof"
			expectedRetry: true,
		},
		{
			name:          "I/O timeout",
			errorMessage:  "i/o timeout waiting for server",
			expectedCode:  scoutv1.ErrorInfo_CLUSTER_UNREACHABLE,
			expectedRetry: true,
		},
		{
			name:          "TLS handshake timeout (not matched)",
			errorMessage:  "net/http: TLS handshake timeout",
			expectedCode:  scoutv1.ErrorInfo_UNKNOWN, // No string match for "tls handshake"
			expectedRetry: true,
		},
		{
			name:          "Unknown error",
			errorMessage:  "some random error message",
			expectedCode:  scoutv1.ErrorInfo_UNKNOWN,
			expectedRetry: true,
		},
	}

	// Create minimal SubscriptionManager
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := fmt.Errorf("%s", tt.errorMessage)
			code, retryable := sm.classifyError(err)

			if code != tt.expectedCode {
				t.Errorf("Expected error code %v, got %v", tt.expectedCode, code)
			}
			if retryable != tt.expectedRetry {
				t.Errorf("Expected retryable=%v, got %v", tt.expectedRetry, retryable)
			}
		})
	}
}

func TestClassifyError_PriorityApiErrorsOverString(t *testing.T) {
	// Test that apierrors classification has priority over string matching

	// StatusError from apierrors with "connection refused" in message
	// Should be classified as PERMISSION_DENIED (from apierrors), NOT CLUSTER_UNREACHABLE (from string)
	statusErr := &apierrors.StatusError{
		ErrStatus: metav1.Status{
			Status:  "Failure",
			Message: "connection refused but actually it's forbidden",
			Reason:  metav1.StatusReasonForbidden,
			Code:    403,
		},
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	code, retryable := sm.classifyError(statusErr)

	// Should be PERMISSION_DENIED from apierrors, NOT CLUSTER_UNREACHABLE from string matching
	if code != scoutv1.ErrorInfo_PERMISSION_DENIED {
		t.Errorf("Expected PERMISSION_DENIED from apierrors (priority 1), got %v", code)
	}
	if retryable != false {
		t.Errorf("Expected retryable=false for PERMISSION_DENIED, got %v", retryable)
	}
}

// ============================================================================
// TESTS: sendErrorEvent
// ============================================================================
// NOTE: mockStream defined in manager_degradation_test.go (shared)

func TestSendErrorEvent_SuccessfulSend(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	mockStream := &mockStream{}
	subscription := &Subscription{
		subscriptionID: "test-sub-123",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         LIVE,
		ctx:            context.Background(), // Required for stream health check
	}

	// Test
	testError := fmt.Errorf("connection refused")
	err = sm.sendErrorEvent(subscription, testError)

	// Verify no error
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	// Verify message was sent
	messages := mockStream.getMessages()
	if len(messages) != 1 {
		t.Fatalf("Expected 1 message, got %d", len(messages))
	}

	// Verify message content
	update, ok := messages[0].(*scoutv1.ResourceUpdate)
	if !ok {
		t.Fatalf("Expected ResourceUpdate, got %T", messages[0])
	}

	if update.EventType != scoutv1.ResourceUpdate_ERROR {
		t.Errorf("Expected ERROR event type, got %v", update.EventType)
	}

	if update.Metadata.SubscriptionId != "test-sub-123" {
		t.Errorf("Expected subscription_id='test-sub-123', got %s", update.Metadata.SubscriptionId)
	}

	if update.ErrorInfo == nil {
		t.Fatal("Expected ErrorInfo to be set")
	}

	if update.ErrorInfo.Code != scoutv1.ErrorInfo_CLUSTER_UNREACHABLE {
		t.Errorf("Expected CLUSTER_UNREACHABLE code, got %v", update.ErrorInfo.Code)
	}

	if update.ErrorInfo.Message != "connection refused" {
		t.Errorf("Expected error message 'connection refused', got %s", update.ErrorInfo.Message)
	}

	if !update.ErrorInfo.IsRetryable {
		t.Error("Expected IsRetryable=true for connection refused")
	}
}

func TestSendErrorEvent_StreamError(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	mockStream := &mockStream{}
	mockStream.sendErr = fmt.Errorf("stream closed")

	subscription := &Subscription{
		subscriptionID: "test-sub-456",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         LIVE,
		ctx:            context.Background(), // Required for stream health check
	}

	// Test
	testError := fmt.Errorf("connection refused")
	err = sm.sendErrorEvent(subscription, testError)

	// Verify error returned
	if err == nil {
		t.Fatal("Expected error when stream.SendMsg fails")
	}

	// Returns a "stream dead" error instead of "failed to send ERROR event"
	if !strings.Contains(err.Error(), "stream dead") {
		t.Errorf("Expected error to contain 'stream dead', got: %v", err)
	}
}

func TestSendErrorEvent_ErrorClassification(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	tests := []struct {
		name                string
		err                 error
		expectedCode        scoutv1.ErrorInfo_ErrorCode
		expectedIsRetryable bool
	}{
		{
			name:                "Unauthorized",
			err:                 apierrors.NewUnauthorized("invalid token"),
			expectedCode:        scoutv1.ErrorInfo_AUTHENTICATION_FAILED,
			expectedIsRetryable: false,
		},
		{
			name:                "Timeout",
			err:                 apierrors.NewTimeoutError("request timeout", 30),
			expectedCode:        scoutv1.ErrorInfo_CLUSTER_UNREACHABLE,
			expectedIsRetryable: true,
		},
		{
			name:                "Gone (watch expired)",
			err:                 apierrors.NewGone("resourceVersion too old"),
			expectedCode:        scoutv1.ErrorInfo_WATCH_EXPIRED,
			expectedIsRetryable: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockStream := &mockStream{}
			subscription := &Subscription{
				subscriptionID: "test-sub",
				clusterName:    "test-cluster",
				resourceType:   "pods",
				namespace:      "default",
				stream:         mockStream,
				status:         LIVE,
				ctx:            context.Background(), // Required for stream health check
			}

			err := sm.sendErrorEvent(subscription, tt.err)
			if err != nil {
				t.Fatalf("Unexpected error: %v", err)
			}

			update := mockStream.getLastMessage().(*scoutv1.ResourceUpdate)
			if update.ErrorInfo.Code != tt.expectedCode {
				t.Errorf("Expected error code %v, got %v", tt.expectedCode, update.ErrorInfo.Code)
			}
			if update.ErrorInfo.IsRetryable != tt.expectedIsRetryable {
				t.Errorf("Expected IsRetryable=%v, got %v", tt.expectedIsRetryable, update.ErrorInfo.IsRetryable)
			}
		})
	}
}

// ============================================================================
// TESTS: sendReconnectedEvent
// ============================================================================

func TestSendReconnectedEvent_SuccessfulSend(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	mockStream := &mockStream{}
	subscription := &Subscription{
		subscriptionID: "test-sub-789",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         SYNCHRONIZING,
		ctx:            context.Background(), // Required for stream health check
	}

	// Test
	downtime := 5 * time.Second
	lastErrorCode := scoutv1.ErrorInfo_CLUSTER_UNREACHABLE

	err = sm.sendReconnectedEvent(subscription, downtime, lastErrorCode)

	// Verify no error
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	// Verify message was sent
	messages := mockStream.getMessages()
	if len(messages) != 1 {
		t.Fatalf("Expected 1 message, got %d", len(messages))
	}

	// Verify message content
	update, ok := messages[0].(*scoutv1.ResourceUpdate)
	if !ok {
		t.Fatalf("Expected ResourceUpdate, got %T", messages[0])
	}

	if update.EventType != scoutv1.ResourceUpdate_RECONNECTED {
		t.Errorf("Expected RECONNECTED event type, got %v", update.EventType)
	}

	if update.Metadata.SubscriptionId != "test-sub-789" {
		t.Errorf("Expected subscription_id='test-sub-789', got %s", update.Metadata.SubscriptionId)
	}

	if update.ErrorInfo == nil {
		t.Fatal("Expected ErrorInfo to be set (for context)")
	}

	if update.ErrorInfo.Code != scoutv1.ErrorInfo_CLUSTER_UNREACHABLE {
		t.Errorf("Expected CLUSTER_UNREACHABLE code (last error), got %v", update.ErrorInfo.Code)
	}

	if !strings.Contains(update.ErrorInfo.Message, "Recovered after") {
		t.Errorf("Expected message to contain 'Recovered after', got %s", update.ErrorInfo.Message)
	}

	if !strings.Contains(update.ErrorInfo.Details, "Full resync will be triggered") {
		t.Errorf("Expected details to mention full resync, got %s", update.ErrorInfo.Details)
	}

	if update.ErrorInfo.IsRetryable {
		t.Error("Expected IsRetryable=false (already recovered)")
	}
}

func TestSendReconnectedEvent_StreamError(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	mockStream := &mockStream{}
	mockStream.sendErr = fmt.Errorf("stream closed")

	subscription := &Subscription{
		subscriptionID: "test-sub-999",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         SYNCHRONIZING,
		ctx:            context.Background(), // Required for stream health check
	}

	// Test
	err = sm.sendReconnectedEvent(subscription, 3*time.Second, scoutv1.ErrorInfo_CLUSTER_UNREACHABLE)

	// Verify error returned
	if err == nil {
		t.Fatal("Expected error when stream.SendMsg fails")
	}

	// Returns a "stream dead" error instead of "failed to send RECONNECTED event"
	if !strings.Contains(err.Error(), "stream dead") {
		t.Errorf("Expected error to contain 'stream dead', got: %v", err)
	}
}

// ============================================================================
// TESTS: Zombie Subscription Cleanup
// ============================================================================

func TestUnsubscribe_Idempotent(t *testing.T) {
	// Verify that Unsubscribe returns nil for non-existent subscription
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             context.Background(),
		subscriptions:   make(map[string]*Subscription),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	// First call with non-existent ID should return nil (idempotent)
	err = sm.Unsubscribe("non-existent-subscription-123")
	if err != nil {
		t.Errorf("Expected nil for non-existent subscription, got: %v", err)
	}

	// Second call should also return nil
	err = sm.Unsubscribe("non-existent-subscription-123")
	if err != nil {
		t.Errorf("Expected nil on second call, got: %v", err)
	}
}

func TestSendErrorEvent_StreamHealthCheck(t *testing.T) {
	// Verify that sendErrorEvent returns early when context is cancelled
	// Verify that zombie cleanup is triggered when context is cancelled
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	managerCtx, managerCancel := context.WithCancel(context.Background())
	defer managerCancel()

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             managerCtx,
		subscriptions:   make(map[string]*Subscription),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	// Create subscription with cancelled context
	subCtx, subCancel := context.WithCancel(managerCtx)
	subCancel() // Cancel immediately

	mockStream := &mockStream{}
	subscription := &Subscription{
		subscriptionID: "test-sub-cancelled-error",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         LIVE,
		ctx:            subCtx,
		cancel:         subCancel,
	}

	// Add subscription to manager
	sm.addSubscription(subscription)

	// Verify subscription exists before test
	if _, exists := sm.getSubscription("test-sub-cancelled-error"); !exists {
		t.Fatal("Subscription should exist before test")
	}

	// Test - should return error due to cancelled context
	err = sm.sendErrorEvent(subscription, fmt.Errorf("test error"))

	if err == nil {
		t.Error("Expected error when context is cancelled")
	}
	if !strings.Contains(err.Error(), "subscription context cancelled") {
		t.Errorf("Expected 'subscription context cancelled' error, got: %v", err)
	}

	// Verify no message was sent
	if len(mockStream.getMessages()) != 0 {
		t.Error("Expected no messages to be sent when context is cancelled")
	}

	// Wait for async cleanup and verify subscription was removed
	time.Sleep(100 * time.Millisecond)
	if _, exists := sm.getSubscription("test-sub-cancelled-error"); exists {
		t.Error("Subscription should have been cleaned up when context was cancelled")
	}
}

func TestSendReconnectedEvent_StreamHealthCheck(t *testing.T) {
	// Verify that sendReconnectedEvent returns early when context is cancelled
	// Verify that zombie cleanup is triggered when context is cancelled
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	managerCtx, managerCancel := context.WithCancel(context.Background())
	defer managerCancel()

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             managerCtx,
		subscriptions:   make(map[string]*Subscription),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	// Create subscription with cancelled context
	subCtx, subCancel := context.WithCancel(managerCtx)
	subCancel() // Cancel immediately

	mockStream := &mockStream{}
	subscription := &Subscription{
		subscriptionID: "test-sub-cancelled-reconnected",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         SYNCHRONIZING,
		ctx:            subCtx,
		cancel:         subCancel,
	}

	// Add subscription to manager
	sm.addSubscription(subscription)

	// Verify subscription exists before test
	if _, exists := sm.getSubscription("test-sub-cancelled-reconnected"); !exists {
		t.Fatal("Subscription should exist before test")
	}

	// Test - should return error due to cancelled context
	err = sm.sendReconnectedEvent(subscription, 5*time.Second, scoutv1.ErrorInfo_CLUSTER_UNREACHABLE)

	if err == nil {
		t.Error("Expected error when context is cancelled")
	}
	if !strings.Contains(err.Error(), "subscription context cancelled") {
		t.Errorf("Expected 'subscription context cancelled' error, got: %v", err)
	}

	// Verify no message was sent
	if len(mockStream.getMessages()) != 0 {
		t.Error("Expected no messages to be sent when context is cancelled")
	}

	// Wait for async cleanup and verify subscription was removed
	time.Sleep(100 * time.Millisecond)
	if _, exists := sm.getSubscription("test-sub-cancelled-reconnected"); exists {
		t.Error("Subscription should have been cleaned up when context was cancelled")
	}
}

func TestSendErrorEvent_ZombieCleanup(t *testing.T) {
	// Verify that zombie cleanup is triggered on SendMsg failure
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             ctx,
		subscriptions:   make(map[string]*Subscription),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	// Create mock stream that returns error on SendMsg
	mockStream := &mockStream{}
	mockStream.sendErr = fmt.Errorf("stream closed")

	subCtx, subCancel := context.WithCancel(ctx)
	subscription := &Subscription{
		subscriptionID: "zombie-test-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         LIVE,
		ctx:            subCtx,
		cancel:         subCancel,
	}

	// Add subscription to manager
	sm.addSubscription(subscription)

	// Verify subscription exists
	if _, exists := sm.getSubscription("zombie-test-sub"); !exists {
		t.Fatal("Subscription should exist before test")
	}

	// Test - should trigger cleanup
	err = sm.sendErrorEvent(subscription, fmt.Errorf("test error"))

	// Should return error (stream dead)
	if err == nil {
		t.Error("Expected error when stream.SendMsg fails")
	}
	if !strings.Contains(err.Error(), "stream dead") {
		t.Errorf("Expected 'stream dead' in error, got: %v", err)
	}

	// Wait for async cleanup goroutine
	time.Sleep(100 * time.Millisecond)

	// Verify subscription was cleaned up (Unsubscribe is idempotent, so this should work)
	// Note: Unsubscribe returns nil even if already unsubscribed
	if _, exists := sm.getSubscription("zombie-test-sub"); exists {
		t.Error("Subscription should have been cleaned up")
	}
}

func TestSendReconnectedEvent_ZombieCleanup(t *testing.T) {
	// Verify that zombie cleanup is triggered on SendMsg failure
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             ctx,
		subscriptions:   make(map[string]*Subscription),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	// Create mock stream that returns error on SendMsg
	mockStream := &mockStream{}
	mockStream.sendErr = fmt.Errorf("stream closed")

	subCtx, subCancel := context.WithCancel(ctx)
	subscription := &Subscription{
		subscriptionID: "zombie-reconnect-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         SYNCHRONIZING,
		ctx:            subCtx,
		cancel:         subCancel,
	}

	// Add subscription to manager
	sm.addSubscription(subscription)

	// Verify subscription exists
	if _, exists := sm.getSubscription("zombie-reconnect-sub"); !exists {
		t.Fatal("Subscription should exist before test")
	}

	// Test - should trigger cleanup
	err = sm.sendReconnectedEvent(subscription, 5*time.Second, scoutv1.ErrorInfo_CLUSTER_UNREACHABLE)

	// Should return error (stream dead)
	if err == nil {
		t.Error("Expected error when stream.SendMsg fails")
	}
	if !strings.Contains(err.Error(), "stream dead") {
		t.Errorf("Expected 'stream dead' in error, got: %v", err)
	}

	// Wait for async cleanup goroutine
	time.Sleep(100 * time.Millisecond)

	// Verify subscription was cleaned up
	if _, exists := sm.getSubscription("zombie-reconnect-sub"); exists {
		t.Error("Subscription should have been cleaned up")
	}
}

func TestZombieCleanup_NonBlocking(t *testing.T) {
	// Verify that cleanup goroutine doesn't block the caller
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sm := &SubscriptionManager{
		logger:          logger,
		ctx:             ctx,
		subscriptions:   make(map[string]*Subscription),
		lifecycleConfig: &config.LifecycleConfig{},
	}

	// Create mock stream that returns error
	mockStream := &mockStream{}
	mockStream.sendErr = fmt.Errorf("stream closed")

	subCtx, subCancel := context.WithCancel(ctx)
	subscription := &Subscription{
		subscriptionID: "nonblocking-test-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		status:         LIVE,
		ctx:            subCtx,
		cancel:         subCancel,
	}

	sm.addSubscription(subscription)

	// Measure time - should return quickly (not blocked by cleanup)
	start := time.Now()
	_ = sm.sendErrorEvent(subscription, fmt.Errorf("test error"))
	elapsed := time.Since(start)

	// Should return in under 10ms (cleanup is async)
	if elapsed > 10*time.Millisecond {
		t.Errorf("sendErrorEvent took too long (%v), cleanup may be blocking", elapsed)
	}
}

// ============================================================================
// TESTS: monitorErrorTimeout dual timeout (sliding window + absolute cap)
// ============================================================================

// newTestHandler creates a subscriptionEventHandler with short timeouts for testing.
// errorTimeout: sliding window timeout (no retry activity → kill).
// maxErrorDuration: absolute cap (total error time → kill, 0=disabled).
func newTestHandler(t *testing.T, errorTimeout, maxErrorDuration time.Duration) (*subscriptionEventHandler, context.CancelFunc) {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	subCtx, subCancel := context.WithCancel(context.Background())
	sub := &Subscription{
		subscriptionID: "test-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         &mockStream{},
		status:         SYNCHRONIZING,
		ctx:            subCtx,
		cancel:         subCancel,
		eventChannel:   make(chan ResourceEvent, 10),
	}

	sm := &SubscriptionManager{
		logger: logger,
		ctx:    context.Background(),
		lifecycleConfig: &config.LifecycleConfig{
			Subscription: config.SubscriptionConfig{
				ErrorTimeout:     errorTimeout,
				MaxErrorDuration: maxErrorDuration,
			},
		},
		subscriptions: make(map[string]*Subscription),
	}

	handler := &subscriptionEventHandler{
		subscription: sub,
		manager:      sm,
	}

	return handler, subCancel
}

func TestMonitorErrorTimeout_SlidingWindow(t *testing.T) {
	// No retry → sliding window expires → subscription cancelled.
	handler, cleanup := newTestHandler(t, 100*time.Millisecond, 0) // 0 = absolute cap disabled
	defer cleanup()

	// Set error state (as OnError would)
	handler.errorMutex.Lock()
	handler.errorStartTime = time.Now()
	handler.lastRetryTime = time.Now()
	handler.errorMutex.Unlock()

	// Start monitoring in goroutine
	go handler.monitorErrorTimeout()

	// Wait for sliding window to expire (100ms timeout + 5s check interval is too long).
	// We need to patch checkInterval for tests. Since monitorErrorTimeout uses hardcoded 5s,
	// we wait enough for the timer to fire. Instead, let's wait for ctx cancellation.
	// The 5s check interval makes this test slow. Accept it for correctness.
	// Actually, let's use a shorter approach: just verify via context.
	select {
	case <-handler.subscription.ctx.Done():
		// Expected: subscription cancelled by monitorErrorTimeout
	case <-time.After(10 * time.Second):
		t.Fatal("Expected subscription to be cancelled by sliding window timeout")
	}
}

func TestMonitorErrorTimeout_SlidingWindowExtended(t *testing.T) {
	// Retry activity extends sliding window → subscription stays alive.
	handler, cleanup := newTestHandler(t, 8*time.Second, 0) // 8s sliding window, no absolute cap
	defer cleanup()

	handler.errorMutex.Lock()
	handler.errorStartTime = time.Now()
	handler.lastRetryTime = time.Now()
	handler.errorMutex.Unlock()

	go handler.monitorErrorTimeout()

	// Simulate retry activity every 2s for 12s total (well past initial 8s window)
	for i := 0; i < 6; i++ {
		time.Sleep(2 * time.Second)
		handler.errorMutex.Lock()
		handler.lastRetryTime = time.Now()
		handler.errorMutex.Unlock()
	}

	// After 12s of retries, subscription should still be alive
	select {
	case <-handler.subscription.ctx.Done():
		t.Fatal("Subscription should NOT be cancelled while retries are active")
	default:
		// Expected: still alive
	}

	// Now stop retrying and wait for sliding window to expire
	select {
	case <-handler.subscription.ctx.Done():
		// Expected: cancelled after sliding window expires
	case <-time.After(15 * time.Second):
		t.Fatal("Expected subscription to be cancelled after retry activity stopped")
	}
}

func TestMonitorErrorTimeout_AbsoluteCap(t *testing.T) {
	// Retry activity continues, but absolute cap expires → force close.
	handler, cleanup := newTestHandler(t, 30*time.Second, 8*time.Second) // 30s sliding, 8s absolute
	defer cleanup()

	handler.errorMutex.Lock()
	handler.errorStartTime = time.Now()
	handler.lastRetryTime = time.Now()
	handler.errorMutex.Unlock()

	go handler.monitorErrorTimeout()

	// Simulate continuous retry activity (every 1s)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-handler.subscription.ctx.Done():
				return
			case <-time.After(1 * time.Second):
				handler.errorMutex.Lock()
				handler.lastRetryTime = time.Now()
				handler.errorMutex.Unlock()
			}
		}
	}()

	// Absolute cap = 8s, but checkInterval = 5s, so expect cancellation at ~10s
	select {
	case <-handler.subscription.ctx.Done():
		// Expected: cancelled by absolute cap
	case <-time.After(15 * time.Second):
		t.Fatal("Expected subscription to be cancelled by absolute cap")
	}

	<-done // Wait for retry goroutine to exit
}

func TestMonitorErrorTimeout_RecoveryExits(t *testing.T) {
	// OnRecovery resets errorStartTime → monitorErrorTimeout exits cleanly.
	handler, cleanup := newTestHandler(t, 100*time.Millisecond, 0) // Very short sliding window
	defer cleanup()

	handler.errorMutex.Lock()
	handler.errorStartTime = time.Now()
	handler.lastRetryTime = time.Now()
	handler.errorMutex.Unlock()

	monitorDone := make(chan struct{})
	go func() {
		handler.monitorErrorTimeout()
		close(monitorDone)
	}()

	// Simulate recovery (reset errorStartTime as OnRecovery does)
	handler.errorMutex.Lock()
	handler.errorStartTime = time.Time{}
	handler.lastRetryTime = time.Time{}
	handler.errorMutex.Unlock()

	// monitorErrorTimeout should exit within one check interval (5s)
	select {
	case <-monitorDone:
		// Expected: goroutine exited because recovery happened
	case <-time.After(10 * time.Second):
		t.Fatal("monitorErrorTimeout should have exited after recovery")
	}

	// Verify subscription was NOT cancelled (recovery happened before timeout)
	select {
	case <-handler.subscription.ctx.Done():
		t.Fatal("Subscription should NOT be cancelled after recovery")
	default:
		// Expected: still alive
	}
}

func TestOnRetrying_UpdatesLastRetryTime(t *testing.T) {
	handler, cleanup := newTestHandler(t, time.Minute, 0)
	defer cleanup()

	// Initially zero
	handler.errorMutex.RLock()
	if !handler.lastRetryTime.IsZero() {
		t.Fatal("lastRetryTime should be zero initially")
	}
	handler.errorMutex.RUnlock()

	// Call OnRetrying
	handler.OnRetrying(fmt.Errorf("retry error"))

	// Verify updated
	handler.errorMutex.RLock()
	if handler.lastRetryTime.IsZero() {
		t.Fatal("lastRetryTime should be set after OnRetrying")
	}
	timeSince := time.Since(handler.lastRetryTime)
	handler.errorMutex.RUnlock()

	if timeSince > 1*time.Second {
		t.Fatalf("lastRetryTime should be recent, but was %v ago", timeSince)
	}
}
