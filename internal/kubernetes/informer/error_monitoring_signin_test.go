// error_monitoring_signin_test.go — unit coverage for the sign-in-expiry
// branch of ManagedInformer.handleError: (1) a sign-in-expiry error
// routes to the soft-hold + red callback (onSignInExpired) and does NOT enter the
// normal first-error/relist state; (2) the sign-in-expiry sentinel survives
// the production List/Watch %w error-wrap as kubernetes.IsSignInExpired.
package informer

import (
	"fmt"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/execfork"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func signinTestLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	return logger
}

// TestHandleError_SignInExpired_SuspendsNotRelist verifies that a sign-in-expiry
// error triggers the soft-hold + red callback (onSignInExpired) and returns
// BEFORE the normal first-error flow — so errorState is NOT marked isInError (the
// relist/retry path is skipped) and the error-aware handler still received the
// broadcastError surface notification.
func TestHandleError_SignInExpired_SuspendsNotRelist(t *testing.T) {
	logger := signinTestLogger(t)

	var suspendCalls int
	handler := newMockErrorAwareHandler()

	mi := &ManagedInformer{
		logger:                   logger,
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		key:                      "cluster-a/pods",
		clusterName:              "cluster-a",
		onSignInExpired: func(error) {
			suspendCalls++
		},
	}

	// The raw informer/watch path surfaces the fork's no-acquire sentinel wrapped
	// with %w (RoundTrip "getting credentials: %w" → List/Watch "...: %w").
	signInErr := fmt.Errorf("listing pods: %w", execfork.ErrAcquireDisallowed)
	mi.handleError(signInErr)

	// Soft-hold callback fired.
	if suspendCalls != 1 {
		t.Fatalf("onSignInExpired must be called exactly once, got %d", suspendCalls)
	}

	// The normal first-error/relist state was NOT entered (the branch returns early).
	mi.errorStateMu.RLock()
	inError := mi.errorState.isInError
	mi.errorStateMu.RUnlock()
	if inError {
		t.Fatalf("sign-in-expiry must NOT enter the normal error/relist state (no retry storm)")
	}

	// The error was still surfaced to error-aware handlers (broadcastError).
	time.Sleep(50 * time.Millisecond)
	if handler.getErrorCount() != 1 {
		t.Fatalf("broadcastError must surface the sign-in-expiry once, got %d", handler.getErrorCount())
	}
}

// TestHandleError_SignInExpired_JoinedSentinel verifies the branch also fires for
// the Scout-joined errSignInExpired sentinel (NewSignInExpiredError), not only the
// raw fork sentinel — both converge through kubernetes.IsSignInExpired.
func TestHandleError_SignInExpired_JoinedSentinel(t *testing.T) {
	logger := signinTestLogger(t)
	var suspendCalls int
	mi := &ManagedInformer{
		logger:          logger,
		errorState:      &errorState{},
		key:             "cluster-b/pods",
		clusterName:     "cluster-b",
		onSignInExpired: func(error) { suspendCalls++ },
	}

	mi.handleError(fmt.Errorf("watch failed: %w", kubernetes.NewSignInExpiredError()))

	if suspendCalls != 1 {
		t.Fatalf("joined errSignInExpired must also trigger soft-hold, got %d", suspendCalls)
	}
}

// TestHandleError_NonSignIn_NormalPath verifies a transient (non-sign-in) error
// keeps the existing behaviour: enters the first-error state and does NOT call the
// soft-hold callback.
func TestHandleError_NonSignIn_NormalPath(t *testing.T) {
	logger := signinTestLogger(t)
	var suspendCalls int
	mi := &ManagedInformer{
		logger:          logger,
		errorState:      &errorState{},
		key:             "cluster-c/pods",
		clusterName:     "cluster-c",
		onSignInExpired: func(error) { suspendCalls++ },
	}

	mi.handleError(fmt.Errorf("connection refused"))

	if suspendCalls != 0 {
		t.Fatalf("a transient error must NOT trigger the soft-hold, got %d", suspendCalls)
	}
	mi.errorStateMu.RLock()
	inError := mi.errorState.isInError
	mi.errorStateMu.RUnlock()
	if !inError {
		t.Fatalf("a transient error must enter the normal first-error state (retry path preserved)")
	}
}

// TestR6_SignInExpiredSurvivesListWatchWrap is a regression test: the sign-in
// sentinel keeps identity across the SAME %w wrap shape the production ListFunc /
// WatchFunc use (pool_informer.go returns the resourceInterface.List/Watch error
// wrapped). If this fails, handleError's branch would not fire and the storm
// returns.
func TestR6_SignInExpiredSurvivesListWatchWrap(t *testing.T) {
	// Raw fork sentinel as RoundTrip emits it (%w), then the reflector List wrap (%w).
	roundTripWrapped := fmt.Errorf("getting credentials: %w", execfork.ErrAcquireDisallowed)
	listWrapped := fmt.Errorf("failed to list pods: %w", roundTripWrapped)
	if !kubernetes.IsSignInExpired(listWrapped) {
		t.Fatalf("errSignInExpired/ErrAcquireDisallowed must survive the List/Watch %%w wrap as IsSignInExpired")
	}

	// And the Scout-joined sentinel survives equally.
	joined := fmt.Errorf("watch: %w", kubernetes.NewSignInExpiredError())
	if !kubernetes.IsSignInExpired(joined) {
		t.Fatalf("joined errSignInExpired must survive %%w wrap")
	}
}

// TestHandleError_Classified401Suspends is the routing
// proof: a raw kube-API 401 — which is NOT the gate sentinel, so on its own it
// would fall through to the relist/retry path (the latent Silent-plugin storm)
// — is enriched by the request generation's classifier into the
// errSignInExpired sentinel, so
// handleError soft-holds the cluster instead of storming. A zero-value
// ClusterManager (nil engine) exercises the real (a)/(b) policy.
func TestHandleError_Classified401Suspends(t *testing.T) {
	logger := signinTestLogger(t)

	raw401 := apierrors.NewUnauthorized("token expired")
	// Precondition: a bare 401 is NOT a sign-in-expiry sentinel on its own — without
	// the mapper this falls through to the relist path (so the test proves the wiring).
	if kubernetes.IsSignInExpired(raw401) {
		t.Fatalf("precondition: a bare 401 must NOT be IsSignInExpired")
	}

	var suspendCalls int
	cm := &kubernetes.ClusterManager{} // nil engine → (a)/(b) policy; 401 hits (b)
	mi := &ManagedInformer{
		logger:      logger,
		errorState:  &errorState{},
		key:         "cluster-d/pods",
		clusterName: "cluster-d",
	}
	mi.errorGeneration.Store(1)

	// Production shape: RoundTrip/List wrap the 401 with %w.
	wrapped := fmt.Errorf("failed to list pods: %w", raw401)
	var projectedCause error
	classifiedErr := &classifiedInformerError{
		result:          cm.ClassifyAuthFailure(wrapped, "cluster-d", kubernetes.AuthRequestInfo{}),
		generation:      1,
		onSignInExpired: func(cause error) { suspendCalls++; projectedCause = cause },
	}
	mi.handleError(classifiedErr)

	if suspendCalls != 1 {
		t.Fatalf("a 401 relist must soft-hold via the auth-failure mapper, got %d calls", suspendCalls)
	}
	if !apierrors.IsUnauthorized(projectedCause) || !kubernetes.IsSignInExpired(projectedCause) {
		t.Fatalf("sign-in projection lost the original typed cause: %v", projectedCause)
	}
	mi.errorStateMu.RLock()
	inError := mi.errorState.isInError
	mi.errorStateMu.RUnlock()
	if inError {
		t.Fatalf("a mapped 401 must NOT enter the relist state (no storm)")
	}
}
