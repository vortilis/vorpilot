// error_monitoring_grace_auth_test.go verifies generation-safe auth
// classification and cause retention for grace-expired watch closures.
package informer

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	"vortilis.com/vorpilot/internal/kubernetes"
)

func generationPublisher(
	mi *ManagedInformer,
	errorGeneration uint64,
	watchGeneration int64,
	classify func(error) error,
) func(error) error {
	return func(err error) error {
		return mi.publishWatchErrorForGeneration(
			err, errorGeneration, watchGeneration, classify,
		)
	}
}

func TestWatchCloseGrace_CurrentAmbiguousTimeoutUsesImmutableClassifier(t *testing.T) {
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   signinTestLogger(t),
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		watchCloseGrace:          20 * time.Millisecond,
		key:                      "timeout-close/pods",
		clusterName:              "timeout-close",
	}
	mi.errorGeneration.Store(1)
	mi.watchGeneration.Store(1)

	var classifyCalls atomic.Int32
	projected := make(chan error, 1)
	publisher := generationPublisher(mi, 1, 1, func(err error) error {
		classifyCalls.Add(1)
		if !errors.Is(err, errWatchClosed) {
			t.Errorf("classifier input = %v, want errWatchClosed", err)
		}
		return &classifiedInformerError{
			result: kubernetes.AuthFailureResult{
				Kind: kubernetes.AuthFailureSignInExpired,
				Err: fmt.Errorf("ambiguous exec timeout: %w",
					errors.Join(kubernetes.NewSignInExpiredError(), err)),
			},
			generation:      1,
			onSignInExpired: func(cause error) { projected <- cause },
		}
	})
	fake := watch.NewFake()
	wrapper := newErrorMonitoringWatchWrapperForGeneration(fake, mi, 1, nil, publisher)
	t.Cleanup(wrapper.Stop)
	fake.Stop()

	select {
	case cause := <-projected:
		if !kubernetes.IsSignInExpired(cause) {
			t.Fatalf("timeout projection lost sign-in identity: %v", cause)
		}
	case <-time.After(time.Second):
		t.Fatal("grace-expired close bypassed the immutable auth classifier")
	}
	if got := classifyCalls.Load(); got != 1 {
		t.Fatalf("classifier calls = %d, want 1", got)
	}
	if mi.IsInError() {
		t.Fatal("classified timeout close entered ordinary retry state instead of sign-in handling")
	}
	if handler.getErrorCount() != 1 {
		t.Fatalf("sign-in timeout broadcasts = %d, want 1", handler.getErrorCount())
	}
}

func TestWatchCloseGrace_StaleTimerDoesNotClassifyOrPublish(t *testing.T) {
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   signinTestLogger(t),
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		watchCloseGrace:          20 * time.Millisecond,
		key:                      "stale-close/pods",
	}
	mi.errorGeneration.Store(1)
	mi.watchGeneration.Store(1)

	var classifyCalls atomic.Int32
	publisher := generationPublisher(mi, 1, 1, func(err error) error {
		classifyCalls.Add(1)
		return err
	})
	fake := watch.NewFake()
	wrapper := newErrorMonitoringWatchWrapperForGeneration(fake, mi, 1, nil, publisher)
	t.Cleanup(wrapper.Stop)
	fake.Stop()

	// Model revive plus a successful new watch before the old grace timer fires.
	mi.mutex.Lock()
	mi.errorGeneration.Store(2)
	mi.watchGeneration.Store(2)
	mi.mutex.Unlock()
	time.Sleep(80 * time.Millisecond)

	if got := classifyCalls.Load(); got != 0 {
		t.Fatalf("stale timer invoked classifier %d times and could consume the new marker", got)
	}
	if mi.watchTerminated.Load() || mi.IsInError() || handler.getErrorCount() != 0 {
		t.Fatalf("stale timer affected current state: terminated=%v inError=%v broadcasts=%d",
			mi.watchTerminated.Load(), mi.IsInError(), handler.getErrorCount())
	}
}

func TestWatchErrorThenCloseRetainsTypedForbiddenCause(t *testing.T) {
	mi := &ManagedInformer{
		logger:          signinTestLogger(t),
		errorState:      &errorState{},
		watchCloseGrace: 20 * time.Millisecond,
		key:             "typed-close/secrets",
	}
	mi.errorGeneration.Store(1)
	mi.watchGeneration.Store(1)

	var classifyCalls atomic.Int32
	publisher := generationPublisher(mi, 1, 1, func(err error) error {
		classifyCalls.Add(1)
		return &classifiedInformerError{
			result: kubernetes.AuthFailureResult{
				Kind: kubernetes.AuthFailureRequestForbidden,
				Err:  err,
			},
			generation: 1,
		}
	})
	fake := watch.NewFake()
	wrapper := newErrorMonitoringWatchWrapperForGeneration(fake, mi, 1, nil, publisher)
	t.Cleanup(wrapper.Stop)
	fake.Error(&metav1.Status{
		Status:  metav1.StatusFailure,
		Reason:  metav1.StatusReasonForbidden,
		Code:    http.StatusForbidden,
		Message: "viewer cannot watch secrets",
	})

	select {
	case <-wrapper.ResultChan():
	case <-time.After(time.Second):
		t.Fatal("wrapper did not process typed watch error")
	}
	select {
	case err := <-wrapper.errorCh:
		if !apierrors.IsForbidden(err) {
			t.Fatalf("reported watch error is not typed Forbidden: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("typed watch error was not published")
	}
	fake.Stop()
	time.Sleep(80 * time.Millisecond)

	if got := classifyCalls.Load(); got != 1 {
		t.Fatalf("classifier calls = %d, want typed error only; generic close overwrote it", got)
	}
	errPtr := mi.watchTerminatedErr.Load()
	if errPtr == nil || !apierrors.IsForbidden(*errPtr) ||
		!strings.Contains((*errPtr).Error(), "viewer cannot watch secrets") {
		t.Fatalf("generic close replaced typed Forbidden termination: %v", errPtr)
	}
}

func TestWatchCloseGrace_PlainCloseRemainsOrdinaryError(t *testing.T) {
	mi := &ManagedInformer{
		logger:          signinTestLogger(t),
		errorState:      &errorState{},
		watchCloseGrace: 20 * time.Millisecond,
		key:             "plain-close/pods",
	}
	mi.errorGeneration.Store(1)
	mi.watchGeneration.Store(1)
	publisher := generationPublisher(mi, 1, 1, func(err error) error {
		return &classifiedInformerError{
			result:     kubernetes.AuthFailureResult{Err: err},
			generation: 1,
		}
	})
	fake := watch.NewFake()
	wrapper := newErrorMonitoringWatchWrapperForGeneration(fake, mi, 1, nil, publisher)
	t.Cleanup(wrapper.Stop)
	fake.Stop()

	if !waitFor(t, time.Second, mi.IsInError) {
		t.Fatal("plain grace-expired close did not enter ordinary error state")
	}
	mi.errorStateMu.RLock()
	last := mi.errorState.lastError
	mi.errorStateMu.RUnlock()
	if !errors.Is(last, errWatchClosed) {
		t.Fatalf("plain close lost errWatchClosed cause: %v", last)
	}
}

func TestWatchCloseGrace_RewatchAndNewErrorCannotEnableOldTimerReplay(t *testing.T) {
	tests := []struct {
		name       string
		kind       kubernetes.AuthFailureKind
		cause      error
		wantSignIn int32
	}{
		{name: "ordinary close stays recovered", cause: errWatchClosed},
		{
			name:       "sign-in close callback is not repeated",
			kind:       kubernetes.AuthFailureSignInExpired,
			cause:      kubernetes.NewSignInExpiredError(),
			wantSignIn: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := newMockErrorAwareHandler()
			mi := &ManagedInformer{
				logger:                   signinTestLogger(t),
				errorState:               &errorState{},
				withRegistrationHandlers: registeredForTest(handler),
				watchCloseGrace:          10 * time.Millisecond,
				key:                      "barrier-close/pods",
			}
			mi.errorGeneration.Store(1)
			mi.watchGeneration.Store(1)
			var signInCalls atomic.Int32
			oldCarrier := &classifiedInformerError{
				result:     kubernetes.AuthFailureResult{Kind: tt.kind, Err: tt.cause},
				generation: 1,
				onSignInExpired: func(error) {
					signInCalls.Add(1)
				},
			}
			published := make(chan error, 1)
			releaseTimer := make(chan struct{})
			publisher := func(err error) error {
				promoted := mi.publishWatchErrorForGeneration(err, 1, 1, func(error) error {
					return oldCarrier
				})
				published <- promoted
				<-releaseTimer
				return promoted
			}
			promotionDone := make(chan struct{})
			go func() {
				defer close(promotionDone)
				mi.promoteWatchClose(1, publisher)
			}()

			select {
			case promoted := <-published:
				if promoted != error(oldCarrier) {
					t.Fatalf("published carrier = %T, want shared old carrier", promoted)
				}
			case <-time.After(time.Second):
				t.Fatal("old grace timer did not publish before barrier")
			}

			// Exact successful re-watch transition: advance and capture the old
			// termination atomically, then handle/recover it before a new monitor
			// can publish another carrier.
			watchGen, terminated, termErr, current :=
				mi.advanceWatchGenerationAndCaptureTermination(1)
			if !current || watchGen != 2 || !terminated || termErr != error(oldCarrier) {
				t.Fatalf("rewatch capture = gen:%d terminated:%v err:%T current:%v",
					watchGen, terminated, termErr, current)
			}
			mi.handleError(termErr)
			mi.handleRecovery()

			// Model an immediately failing new wrapper after the captured old
			// transition completed. It may use the termination slot without losing
			// the old carrier, because the old timer retains the same pointer.
			newCarrier := &classifiedInformerError{
				result:     kubernetes.AuthFailureResult{Err: errors.New("new watch error")},
				generation: 1,
			}
			publishedNew := mi.publishWatchErrorForGeneration(
				newCarrier.result.Err, 1, 2, func(error) error { return newCarrier },
			)
			if publishedNew == nil {
				t.Fatal("current new-wrapper error was not published")
			}
			newTerminated, newTermErr := mi.consumeWatchTerminated()
			if !newTerminated || newTermErr != error(newCarrier) {
				t.Fatalf("new termination capture = terminated:%v err:%T", newTerminated, newTermErr)
			}
			mi.handleError(newTermErr)
			mi.handleRecovery()

			close(releaseTimer)
			select {
			case <-promotionDone:
			case <-time.After(time.Second):
				t.Fatal("old timer direct promotion did not complete after release")
			}
			if mi.IsInError() {
				t.Fatal("old timer replay re-entered error state after new-watch recovery")
			}
			if got := signInCalls.Load(); got != tt.wantSignIn {
				t.Fatalf("sign-in callback calls = %d, want %d", got, tt.wantSignIn)
			}
		})
	}
}
