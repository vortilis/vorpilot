// manager_permission_timeout_test.go covers retention of typed permission causes
// across informer retry, timeout termination, recovery, and cleanup.
package subscription

import (
	"errors"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestPermissionCauseTracking_UsesLatestRetryAndResetsOnRecovery(t *testing.T) {
	handler, cleanup := newTestHandler(t, time.Minute, 0)
	defer cleanup()
	forbidden := apierrors.NewForbidden(
		schema.GroupResource{Resource: "secrets"}, "private", errors.New("viewer denied"),
	)

	handler.OnError(forbidden)
	handler.errorMutex.RLock()
	firstCause := handler.lastErrorCause
	handler.errorMutex.RUnlock()
	if !apierrors.IsForbidden(firstCause) {
		t.Fatalf("first cause = %v, want typed Forbidden", firstCause)
	}

	latest := errors.New("connection refused after permission policy changed")
	handler.OnRetrying(latest)
	handler.errorMutex.RLock()
	lastCause := handler.lastErrorCause
	handler.errorMutex.RUnlock()
	if lastCause != latest {
		t.Fatalf("last cause = %v, want latest retry cause %v", lastCause, latest)
	}

	handler.OnRecovery()
	handler.errorMutex.RLock()
	defer handler.errorMutex.RUnlock()
	if handler.lastErrorCause != nil {
		t.Fatalf("recovery retained stale error cause: %v", handler.lastErrorCause)
	}
}

func TestMonitorErrorTimeout_PermissionDeniedRetainsCauseAndCleansUp(t *testing.T) {
	handler, cleanup := newTestHandler(t, 10*time.Millisecond, 0)
	defer cleanup()
	forbidden := apierrors.NewForbidden(
		schema.GroupResource{Resource: "secrets"}, "private",
		errors.New("viewer cannot list secret private"),
	)

	handler.OnError(forbidden)
	select {
	case <-handler.subscription.Done():
	case <-time.After(7 * time.Second):
		t.Fatal("permission timeout did not terminate the subscription")
	}
	// closeTimedOutSubscription cancels before it closes the channel, so Done
	// can be observed a moment before the flag is set.
	if !waitCond(handler.subscription.IsEventChannelClosed) {
		t.Fatal("permission timeout did not mark the event channel closed")
	}

	stream := handler.subscription.stream.(*mockStream)
	messages := stream.getMessages()
	if len(messages) < 2 {
		t.Fatalf("ERROR messages = %d, want initial and final timeout events", len(messages))
	}
	final, ok := messages[len(messages)-1].(*scoutv1.ResourceUpdate)
	if !ok || final.GetErrorInfo() == nil {
		t.Fatalf("final message = %T, want ResourceUpdate ERROR", messages[len(messages)-1])
	}
	info := final.GetErrorInfo()
	if info.Code != scoutv1.ErrorInfo_PERMISSION_DENIED || info.IsRetryable ||
		!strings.Contains(info.Message, "viewer cannot list secret private") ||
		!strings.Contains(info.Message, "timeout reached") {
		t.Fatalf("final permission diagnostic = %+v", info)
	}
}
