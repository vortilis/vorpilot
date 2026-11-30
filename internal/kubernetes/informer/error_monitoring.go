// Package informer - error monitoring for the resilience mechanism
//
// This file holds the error monitoring functionality of ManagedInformer.
// It implements centralized error detection, broadcast to handlers, and recovery tracking.
package informer

import (
	"context"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// errWatchClosed is the benign "watch channel closed" sentinel. A bare
// ResultChan close carries no Status code, so this generic value is the richest
// cause available at that boundary. Hung-past-grace promotion surfaces
// THIS error; errors.Is(err, errWatchClosed) identifies it downstream.
var errWatchClosed = errors.New("watch channel closed")

// errorMonitoringWatchWrapper wraps watch.Interface to monitor errors.
// It intercepts ERROR events from Kubernetes and sends them to errorCh.
//
// Architecture:
//   - One wrapper per watch.Interface
//   - Monitors ResultChan for ERROR events and channel closure
//   - Broadcasts errors via errorCh → ManagedInformer → all handlers
//
// Backward Compatibility:
//   - Does not affect normal events (it just passes them through)
//   - Gracefully handles channel closure
type errorMonitoringWatchWrapper struct {
	watch.Interface                    // Embedded original watch
	informer        *ManagedInformer   // Back-reference to the informer for logging
	resultCh        chan watch.Event   // Buffered channel for events
	errorCh         chan error         // Channel for errors
	ctx             context.Context    // Context for graceful shutdown
	cancel          context.CancelFunc // Cancel function
	watchCtxCancel  context.CancelFunc // Cancel for watch timeout context (may be nil)
	classifyError   func(error) error  // immutable classifier for this ListWatch generation
	publishError    func(error) error  // generation-gated classify + termination publication
	watchGeneration int64              // immutable generation owned by this wrapper
}

func newErrorMonitoringWatchWrapperForGeneration(
	w watch.Interface,
	informer *ManagedInformer,
	watchGeneration int64,
	classifier func(error) error,
	publisher func(error) error,
) *errorMonitoringWatchWrapper {
	ctx, cancel := context.WithCancel(context.Background())

	wrapper := &errorMonitoringWatchWrapper{
		Interface:       w,
		informer:        informer,
		resultCh:        make(chan watch.Event, 250), // Buffer to protect against backpressure
		errorCh:         make(chan error, 10),        // Small buffer for errors
		ctx:             ctx,
		cancel:          cancel,
		classifyError:   classifier,
		publishError:    publisher,
		watchGeneration: watchGeneration,
	}

	// Start the monitoring goroutine
	go wrapper.monitor()

	return wrapper
}

func (w *errorMonitoringWatchWrapper) classify(err error) error {
	if w.classifyError != nil {
		return w.classifyError(err)
	}
	return err
}

func (w *errorMonitoringWatchWrapper) publish(err error) error {
	if w.publishError != nil {
		return w.publishError(err)
	}
	classified := w.classify(err)
	if w.informer.setWatchTerminatedIfCurrent(classified) {
		return classified
	}
	return nil
}

// monitor watches events from the original watch and detects errors.
// Runs in a separate goroutine until Stop() or channel closure.
func (w *errorMonitoringWatchWrapper) monitor() {
	defer close(w.resultCh)
	defer close(w.errorCh)

	// 410 Gone/Expired is a normal watch lifecycle event (stale resourceVersion).
	// The reflector handles it automatically via relist. We must NOT report it as
	// an error to subscriptions, otherwise clients see spurious ERROR after RECONNECTED.
	// The channel closure after 410 is also expected and should not be reported.
	saw410 := false
	sawReportedError := false

	for {
		select {
		case event, ok := <-w.Interface.ResultChan():
			if !ok {
				w.handleWatchClose(saw410, sawReportedError)
				return
			}
			if w.informer != nil {
				w.informer.countWatchEvent(event.Type)
			}
			reported, keepGoing := w.handleWatchErrorEvent(event, &saw410)
			if !keepGoing {
				return
			}
			sawReportedError = sawReportedError || reported
			if !w.forwardWatchEvent(event, sawReportedError) {
				return
			}
		case <-w.ctx.Done():
			return
		}
	}
}

func (w *errorMonitoringWatchWrapper) handleWatchClose(saw410, sawReportedError bool) {
	select {
	case <-w.ctx.Done():
		return
	default:
	}
	if !saw410 && !sawReportedError {
		w.informer.armWatchCloseGrace(w.watchGeneration, w.publishError)
	}
}

func (w *errorMonitoringWatchWrapper) handleWatchErrorEvent(
	event watch.Event,
	saw410 *bool,
) (bool, bool) {
	if event.Type != watch.Error {
		return false, true
	}
	status, ok := event.Object.(*metav1.Status)
	if !ok {
		return false, true
	}
	if status.Code == 410 {
		*saw410 = true
		return false, true
	}
	err := w.publish(fmt.Errorf("watch error: %w", apierrors.FromObject(status)))
	if err == nil {
		return false, true
	}
	select {
	case w.errorCh <- err:
		return true, true
	case <-w.ctx.Done():
		return true, false
	default:
		return true, true
	}
}

func (w *errorMonitoringWatchWrapper) forwardWatchEvent(event watch.Event, sawReportedError bool) bool {
	select {
	case w.resultCh <- event:
		return true
	case <-time.After(5 * time.Second):
		if sawReportedError {
			return true
		}
		overflowErr := w.publish(fmt.Errorf("resultCh buffer overflow"))
		if overflowErr != nil {
			w.errorCh <- overflowErr
		}
		return true
	case <-w.ctx.Done():
		return false
	}
}

// ResultChan returns the channel to receive events from.
// Overrides the watch.Interface method to return our monitored channel.
func (w *errorMonitoringWatchWrapper) ResultChan() <-chan watch.Event {
	return w.resultCh
}

// Stop stops monitoring and closes the channels.
// Overrides the watch.Interface method.
func (w *errorMonitoringWatchWrapper) Stop() {
	w.cancel()         // Stop monitoring goroutine
	w.Interface.Stop() // Stop original watch
	if w.watchCtxCancel != nil {
		w.watchCtxCancel() // Release watch timeout context resources
	}
}

// handleError handles an informer error and broadcasts it to all handlers.
// Called from the monitoring goroutine or directly on List/Watch errors.
//
// Logic:
//   - First error: set errorState, call OnError on ALL handlers
//   - Later errors: update errorState, call broadcastRetrying for retry-aware handlers
//
// Thread-safe: uses errorStateMu for synchronization.
func (mi *ManagedInformer) handleError(err error) {
	if err == nil {
		return
	}
	var classified *classifiedInformerError
	if errors.As(err, &classified) {
		// GetOrCreate holds reviveMu for the whole revive, including the generation
		// increment and state rebind. Holding the same existing lifecycle guard makes
		// the generation decision and this error's projections atomic with revive.
		// The production callbacks only call SuspendCluster/RecordProbeResult; neither
		// re-enters reviveMu or waits for informer.Run, so the established
		// reviveMu -> mi.mutex lock order remains acyclic.
		mi.reviveMu.Lock()
		defer mi.reviveMu.Unlock()
		if classified.generation != mi.errorGeneration.Load() {
			return
		}
		claimed := false
		classified.handleOnce.Do(func() { claimed = true })
		if !claimed {
			return
		}
		err = classified.result.Err
	}
	// Terminal auth-expiry: a no-acquire LikelyInteractive relist returned
	// a sign-in-expiry error (the raw fork ErrAcquireDisallowed sentinel surviving
	// %w, or the joined errSignInExpired). Do NOT let the default reflector relist
	// (that is the storm). Soft-hold this cluster's informers (stop reflector, keep
	// indexer) and mark the cluster 🔴 via the existing RecordProbeResult →
	// processValidationResult → signInExpiredMessage path. Resume only on an
	// explicit ProbeCluster. All other errors keep the existing
	// first-error / subsequent-error behaviour unchanged.
	//
	if kubernetes.IsSignInExpired(err) {
		mi.mutex.RLock()
		key := mi.key
		mi.mutex.RUnlock()
		mi.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"informer": key,
		}).Warn("Informer: sign-in expired — soft-holding cluster, marking red (no relist)")
		mi.broadcastError(err) // surface to error-aware handlers (existing callback contract)
		if classified != nil && classified.onSignInExpired != nil {
			classified.onSignInExpired(err)
		} else if mi.onSignInExpired != nil {
			mi.onSignInExpired(err) // fallback for hand-built/legacy callers
		}
		return
	}

	if classified != nil && classified.result.Kind == kubernetes.AuthFailureBaseCredentials &&
		classified.onBaseCredentialsFailure != nil {
		classified.onBaseCredentialsFailure(classified.result)
	}

	mi.errorStateMu.Lock()

	if !mi.errorState.isInError {
		// First error - set up the error state
		mi.errorState.isInError = true
		mi.errorState.firstErrorTime = time.Now()
		mi.errorState.errorCount = 1
		mi.errorState.lastError = err

		mi.errorStateMu.Unlock()

		// Log the first error
		mi.mutex.RLock()
		key := mi.key
		mi.mutex.RUnlock()

		mi.logger.TypedError(logpkg.LogTypeInformer,
			fmt.Sprintf("Informer %s: first error detected: %v", key, err))

		// ⭐ BROADCAST OnError to ALL error-aware handlers
		mi.broadcastError(err)
	} else {
		// A later error - update the counter
		mi.errorState.errorCount++
		mi.errorState.lastError = err
		mi.errorStateMu.Unlock()

		// Notify retry-aware handlers (sliding window timeout support)
		mi.broadcastRetrying(err)
	}
}

// handleRecovery handles the informer's recovery after an error.
// Called when a watch is successfully created after an error state.
//
// Logic:
//   - If it was in an error state: call OnRecovery on ALL handlers, reset the state
//   - If it was NOT in an error state: do nothing (false positive)
//
// Thread-safe: uses errorStateMu for synchronization.
func (mi *ManagedInformer) handleRecovery() {
	mi.errorStateMu.Lock()
	wasInError := mi.errorState.isInError

	if !wasInError {
		mi.errorStateMu.Unlock()
		return // There was no error - do nothing
	}

	// Compute the downtime
	downtime := time.Since(mi.errorState.firstErrorTime)

	// Reset error state
	mi.errorState.isInError = false
	mi.errorState.firstErrorTime = time.Time{}
	mi.errorState.lastError = nil
	mi.errorState.errorCount = 0

	mi.errorStateMu.Unlock()

	// Log the recovery
	mi.mutex.RLock()
	key := mi.key
	mi.mutex.RUnlock()

	mi.logger.TypedInfo(logpkg.LogTypeInformer,
		fmt.Sprintf("Informer %s: recovered after %v downtime",
			key, downtime.Round(100*time.Millisecond)))

	// ⭐ BROADCAST OnRecovery to ALL error-aware handlers
	mi.broadcastRecovery()
}

// setWatchTerminated sets the atomic flag that the watch ended with an error.
// Called from the monitor() goroutine BEFORE the error is sent to errorCh.
//
// The Store order is critical: error → flag.
// Go memory model (sequential consistency for atomics):
// if a consumer sees flag=true via CAS, it is guaranteed to see the error value.
func (mi *ManagedInformer) setWatchTerminated(err error) {
	mi.watchTerminatedErr.Store(&err)
	mi.watchTerminated.Store(true)
}

// setWatchTerminatedIfCurrent prevents a late error from an old ListWatch from
// publishing termination state into a revived generation. The generation check
// shares mi.mutex with buildSharedInformer's increment, closing the gap between
// classification and the two atomic stores.
func (mi *ManagedInformer) setWatchTerminatedIfCurrent(err error) bool {
	if err == nil {
		return false
	}
	var classified *classifiedInformerError
	if !errors.As(err, &classified) {
		mi.setWatchTerminated(err)
		return true
	}

	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	if classified.generation != mi.errorGeneration.Load() {
		return false
	}
	mi.setWatchTerminated(err)
	return true
}

// publishWatchErrorForGeneration classifies and publishes an error only while
// both the ListWatch identity and the exact wrapper generation are current.
// Watch generation increments use mi.mutex's write side, so classification
// side effects (including timeout-marker consumption) and termination stores
// cannot cross a successful re-watch or revive boundary.
func (mi *ManagedInformer) publishWatchErrorForGeneration(
	err error,
	errorGeneration uint64,
	watchGeneration int64,
	classify func(error) error,
) error {
	if err == nil {
		return nil
	}
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	if mi.errorGeneration.Load() != errorGeneration ||
		mi.watchGeneration.Load() != watchGeneration {
		return nil
	}
	if classify != nil {
		err = classify(err)
	}
	if err == nil {
		return nil
	}
	mi.setWatchTerminated(err)
	return err
}

// advanceWatchGenerationAndCaptureTermination establishes a successful watch
// transition for one immutable ListWatch build. The write lock excludes all
// generation-bound publishers while it rejects stale build successes, advances
// the exact watch generation, and captures any prior termination carrier.
func (mi *ManagedInformer) advanceWatchGenerationAndCaptureTermination(
	errorGeneration uint64,
) (watchGeneration int64, terminated bool, termErr error, current bool) {
	mi.mutex.Lock()
	defer mi.mutex.Unlock()
	if mi.errorGeneration.Load() != errorGeneration {
		return 0, false, nil, false
	}
	watchGeneration = mi.watchGeneration.Add(1)
	terminated, termErr = mi.consumeWatchTerminated()
	return watchGeneration, terminated, termErr, true
}

// consumeWatchTerminated atomically checks and clears the watchTerminated flag.
// Returns (true, error) if the watch ended with an error, (false, nil) otherwise.
//
// CAS semantics: only ONE call handles the flag (concurrent-safe).
// Called from WatchFunc before handleRecovery() to fix the primary race condition.
func (mi *ManagedInformer) consumeWatchTerminated() (bool, error) {
	if !mi.watchTerminated.CompareAndSwap(true, false) {
		return false, nil
	}
	errPtr := mi.watchTerminatedErr.Load()
	if errPtr == nil {
		// Defensive: should never happen (setWatchTerminated always stores error first).
		// But prevent panic on *nil dereference.
		return true, fmt.Errorf("watch terminated (unknown error)")
	}
	return true, *errPtr
}

// armWatchCloseGrace arms a generation-gated grace timer for a benign bare
// watch-close. The monitor() goroutine captured gen := watchGeneration.Load()
// and called this, then returned — the timer is the only thing keeping the
// benign-close decision alive.
//
// Production wrappers pass a publisher bound to the actual client config and the
// wrapper's exact generation. The publisher rejects a successful re-watch or
// revive before auth classification, then stores the classified carrier before
// releasing the generation guard. Hand-built callers retain the original raw
// errWatchClosed behavior. The timer is goroutine-scoped via time.AfterFunc; no
// field or separate disarm lifecycle is added.
func (mi *ManagedInformer) armWatchCloseGrace(gen int64, publishers ...func(error) error) {
	grace := mi.watchCloseGrace
	if grace <= 0 {
		// Defensive only: production sets watchCloseGrace from p.graceDuration at
		// construction (createNewInformer) and startTTL, both >0. This branch covers
		// hand-built test ManagedInformers that omit the field — never the hot path.
		grace = 5 * time.Second
	}

	var publisher func(error) error
	if len(publishers) > 0 {
		publisher = publishers[0]
	}
	time.AfterFunc(grace, func() { mi.promoteWatchClose(gen, publisher) })
}

// promoteWatchClose is the synchronous body of the grace timer. Keeping the
// timer boundary outside this helper lets concurrency tests wait until direct
// promotion handling has fully completed rather than observing only its entry.
func (mi *ManagedInformer) promoteWatchClose(gen int64, publisher func(error) error) {
	var promoted error
	if publisher != nil {
		// The production publisher checks both immutable ListWatch identity and
		// this wrapper's exact watch generation before classification. It also
		// stores the classified carrier before releasing the shared guard.
		promoted = publisher(errWatchClosed)
	} else if mi.watchGeneration.Load() == gen {
		// Legacy/hand-built tests have no request classifier.
		mi.setWatchTerminated(errWatchClosed)
		promoted = errWatchClosed
	}
	if promoted == nil {
		mi.mutex.RLock()
		key := mi.key
		mi.mutex.RUnlock()
		mi.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"informer":   key,
			"generation": gen,
		}).Debug("Informer: benign watch close suppressed — re-watch landed within grace")
		return
	}
	// Hung past grace, no re-watch → promote the benign close to a real ERROR.
	mi.handleError(promoted)
}

// snapshotHandlersDeduped returns the registered handlers as a fresh slice, taken
// under handlersMutex.RLock and identity-deduped.
//
// The broadcast{Error,Recovery,Retrying} fan-out must run
// OnError/OnRecovery/OnRetrying UNLOCKED (never under handlersMutex), so each
// callsite snapshots the set here then iterates the returned slice without the lock.
// Identity-dedup guard: a handler registered twice is told once.
//
// Lock discipline: snapshot under RLock, return, iterate unlocked.
func (mi *ManagedInformer) snapshotHandlersDeduped() []EventHandler {
	mi.handlersMutex.RLock()
	defer mi.handlersMutex.RUnlock()

	seen := make(map[EventHandler]struct{}, len(mi.withRegistrationHandlers))
	handlers := make([]EventHandler, 0, len(mi.withRegistrationHandlers))
	for _, rh := range mi.withRegistrationHandlers {
		if _, dup := seen[rh.handler]; dup {
			continue
		}
		seen[rh.handler] = struct{}{}
		handlers = append(handlers, rh.handler)
	}
	return handlers
}

// broadcastError sends the OnError call to ALL error-aware handlers.
// Non-blocking: if a handler panics, the panic is caught and we continue.
func (mi *ManagedInformer) broadcastError(err error) {
	// Union both handler sets under RLock, identity-deduped, then iterate
	// UNLOCKED — OnError must never run under handlersMutex. Snapshot logic is
	// centralised in snapshotHandlersDeduped.
	handlers := mi.snapshotHandlersDeduped()

	for _, handler := range handlers {
		// Type assertion for ErrorAwareEventHandler
		if errorAware, ok := handler.(ErrorAwareEventHandler); ok {
			// Protection against a panic in user code
			func() {
				defer func() {
					if r := recover(); r != nil {
						mi.logger.TypedError(logpkg.LogTypeInformer,
							fmt.Sprintf("Handler panicked in OnError: %v", r))
					}
				}()
				errorAware.OnError(err)
			}()
		}
	}
}

// broadcastRecovery sends the OnRecovery call to ALL error-aware handlers.
// Non-blocking: if a handler panics, the panic is caught and we continue.
func (mi *ManagedInformer) broadcastRecovery() {
	// Union both handler sets under RLock, identity-deduped, then iterate
	// UNLOCKED (OnRecovery never under handlersMutex). Snapshot logic is
	// centralised in snapshotHandlersDeduped.
	handlers := mi.snapshotHandlersDeduped()

	for _, handler := range handlers {
		// Type assertion for ErrorAwareEventHandler
		if errorAware, ok := handler.(ErrorAwareEventHandler); ok {
			// Protection against a panic in user code
			func() {
				defer func() {
					if r := recover(); r != nil {
						mi.logger.TypedError(logpkg.LogTypeInformer,
							fmt.Sprintf("Handler panicked in OnRecovery: %v", r))
					}
				}()
				errorAware.OnRecovery()
			}()
		}
	}
}

// broadcastRetrying sends the OnRetrying call to retry-aware handlers.
// Called on every error after the first one (a retry attempt).
func (mi *ManagedInformer) broadcastRetrying(err error) {
	// Union both handler sets under RLock, identity-deduped, then iterate
	// UNLOCKED (OnRetrying never under handlersMutex). Snapshot logic is
	// centralised in snapshotHandlersDeduped.
	handlers := mi.snapshotHandlersDeduped()

	for _, handler := range handlers {
		if retryAware, ok := handler.(RetryAwareEventHandler); ok {
			func() {
				defer func() {
					if r := recover(); r != nil {
						mi.logger.TypedError(logpkg.LogTypeInformer,
							fmt.Sprintf("Handler panicked in OnRetrying: %v", r))
					}
				}()
				retryAware.OnRetrying(err)
			}()
		}
	}
}

// startErrorMonitoring starts background monitoring of errors from the wrapper.
// Must be called right after the errorMonitoringWatchWrapper is created.
//
// generation is the current value of watchGeneration (for the secondary race fix).
// Runs in a separate goroutine until stopCh closes.
func (mi *ManagedInformer) startErrorMonitoring(wrapper *errorMonitoringWatchWrapper, generation int64) {
	go mi.monitorErrors(wrapper, generation)
}

// monitorErrors reads errors from wrapper.errorCh and calls handleError.
// generation is the value of watchGeneration when this goroutine started.
// If watchGeneration changed (a new WatchFunc was called), the goroutine exits quietly.
// Runs until stopCh closes (graceful shutdown).
//
// mi.stopCh is rebindable (revive rebuilds it under mi.mutex). Capture it into a
// LOCAL under mi.mutex.RLock ONCE before the loop and select on the local —
// re-reading mi.stopCh unlocked in the loop would race the revive write. The
// old-generation goroutine still exits via the watchGeneration check after a
// revive; the new reflector starts its own monitorErrors with the new stopCh.
func (mi *ManagedInformer) monitorErrors(wrapper *errorMonitoringWatchWrapper, generation int64) {
	mi.mutex.RLock()
	stopCh := mi.stopCh // capture once; this generation's stopCh
	mi.mutex.RUnlock()

	for {
		select {
		case err, ok := <-wrapper.errorCh:
			if !ok {
				// errorCh closed - wrapper stopped
				return
			}
			// Secondary race fix: skip if this goroutine belongs to a stale watch generation.
			// New WatchFunc has already incremented generation and called handleRecovery().
			// Calling handleError() here would cause spurious re-error after recovery.
			if mi.watchGeneration.Load() != generation {
				return
			}
			mi.handleError(err)

		case <-stopCh:
			return
		}
	}
}
