// Package events - ResilientWatcher component for Events API resilience
//
// ResilientWatcher wraps a K8s watch.Interface with auto-reconnect and error handling.
// A shared component reused by all Events APIs:
// - WatchResourceEvents
// - WatchNamespaceEvents
// - WatchControllerEvents
//
// Key capabilities:
// - Auto-reconnect with exponential backoff (1s → 2s → 4s → 8s → 16s)
// - Per-event ResourceVersion tracking for a seamless resume
// - 410 Gone handling with a full resync
// - Error classification (7 error codes)
// - Callbacks for ERROR/RECONNECTED events
package events

import (
	"context"
	stdErrors "errors"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/k8sstatus"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// WatchCreator is a function that creates a K8s watch.
// ResilientWatcher calls it at the initial start and on every reconnect.
type WatchCreator func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error)

// ErrorCallback is called on a watch error.
// ResilientWatcher classifies the error and calls this callback.
// ⚠️ It uses scoutv1.ErrorCode from the proto (NOT an internal type)
type ErrorCallback func(err error, code scoutv1.ErrorCode)

// ReconnectedCallback is called after a successful reconnect.
// attempt: the attempt number (1-5), resourceVersion: the current RV
type ReconnectedCallback func(attempt int, resourceVersion string)

// Recorder — optional metrics sink for ResilientWatcher. Nil-safe at call sites.
// Satisfied by *metrics.EventsMetrics (implements RecordDropped with matching signature).
// Defined locally in the events package so that `internal/core/events` does NOT
// import `internal/observability/metrics` (one-way dependency hygiene).
type Recorder interface {
	RecordDropped(apiName, reason string)
}

// ResilientWatcher wraps a K8s watch.Interface with auto-reconnect.
// A generic component reused by all Events APIs.
type ResilientWatcher struct {
	createWatch   WatchCreator
	onError       ErrorCallback
	onReconnected ReconnectedCallback
	apiName       string
	recorder      Recorder

	// Reconnect settings
	maxAttempts         int
	timeout             time.Duration
	initialBackoff      time.Duration
	maxBackoff          time.Duration
	credentialMayRotate bool
	streamStatus        bool

	// ResourceVersion tracking (for a seamless resume)
	currentResourceVersion string
	mu                     sync.RWMutex

	// Reconnect tracking
	reconnectAttempt int
	reconnectStart   time.Time

	logger *logpkg.Logger
}

// ResilientWatcherConfig is the configuration of a ResilientWatcher.
type ResilientWatcherConfig struct {
	CreateWatch         WatchCreator
	OnError             ErrorCallback
	OnReconnected       ReconnectedCallback
	MaxAttempts         int
	Timeout             time.Duration
	ApiName             string   // used as "api_name" label in dropped-events metric
	Recorder            Recorder // optional — nil disables metric recording
	Logger              *logpkg.Logger
	CredentialMayRotate bool // a 401 may recover once the rotated credential is reacquired
	StreamStatus        bool // deliver diagnostics in order with watch events
}

// WatchDelivery keeps Kubernetes events and stream diagnostics on one ordered path.
type WatchDelivery struct {
	Event  *watch.Event
	Status *scoutv1.EventEntry
}

// NewResilientWatcher creates a new ResilientWatcher.
func NewResilientWatcher(config ResilientWatcherConfig) *ResilientWatcher {
	if config.MaxAttempts <= 0 {
		config.MaxAttempts = 5 // Default
	}
	if config.Timeout <= 0 {
		config.Timeout = 30 * time.Second // Default
	}

	return &ResilientWatcher{
		createWatch:         config.CreateWatch,
		onError:             config.OnError,
		onReconnected:       config.OnReconnected,
		apiName:             config.ApiName,
		recorder:            config.Recorder,
		maxAttempts:         config.MaxAttempts,
		timeout:             config.Timeout,
		initialBackoff:      1 * time.Second,
		maxBackoff:          16 * time.Second,
		logger:              config.Logger,
		credentialMayRotate: config.CredentialMayRotate,
		streamStatus:        config.StreamStatus,
	}
}

// Watch starts the resilient watch loop with auto-reconnect.
// Returns: the output channel for watch events
func (rw *ResilientWatcher) Watch(
	ctx context.Context,
	initialOpts metav1.ListOptions,
) (<-chan WatchDelivery, error) {
	// Output channel for events
	output := make(chan WatchDelivery, 100)

	// Track initial ResourceVersion
	rw.mu.Lock()
	if initialOpts.ResourceVersion != "" {
		rw.currentResourceVersion = initialOpts.ResourceVersion
	}
	rw.mu.Unlock()

	rw.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{
		"initial_resource_version": initialOpts.ResourceVersion,
		"max_attempts":             rw.maxAttempts,
		"timeout":                  rw.timeout,
	}).Info("Starting ResilientWatcher")

	// Run the watch loop in a goroutine
	go rw.watchLoop(ctx, initialOpts, output)

	return output, nil
}

// watchLoop is the main loop with the reconnect logic.
func (rw *ResilientWatcher) watchLoop(
	ctx context.Context,
	opts metav1.ListOptions,
	output chan<- WatchDelivery,
) {
	defer close(output)

	for {
		// Check context
		select {
		case <-ctx.Done():
			rw.logger.TypedInfo(logpkg.LogTypeSystem, "Context cancelled, stopping watch loop")
			return
		default:
		}

		// Update ListOptions with the current ResourceVersion
		rw.mu.RLock()
		opts.ResourceVersion = rw.currentResourceVersion
		rw.mu.RUnlock()

		rw.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"resource_version": opts.ResourceVersion,
		}).Debug("Creating watch")

		// Create the watch through the callback
		watcher, err := rw.createWatch(ctx, opts)
		if err != nil {
			rw.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"error": err.Error(),
			}).Error("Failed to create watch")

			// Handle error and attempt reconnect
			if !rw.handleWatchError(ctx, err, output) {
				return
			}
			continue
		}
		rw.notifyCurrentReconnect(ctx, output)

		// Read events from watcher
		watchStarted := time.Now()
		watchClosed, watchErr := rw.readWatchEvents(ctx, watcher, output)
		watcher.Stop()

		if !watchClosed {
			// Context cancelled
			return
		}

		if time.Since(watchStarted) >= rw.timeout {
			rw.resetReconnectAttempt()
		}
		if watchErr != nil && !rw.handleWatchError(ctx, watchErr, output) {
			return
		}
		if watchErr != nil {
			continue
		}
		// Watch closed - attempt reconnect
		if !rw.attemptReconnect(ctx, output) {
			return
		}
	}
}

// readWatchEvents reads events from the watcher until it closes.
// Returns: true if the watch closed, false if the context was cancelled
func (rw *ResilientWatcher) readWatchEvents(
	ctx context.Context,
	watcher watch.Interface,
	output chan<- WatchDelivery,
) (bool, error) {
	for {
		select {
		case <-ctx.Done():
			return false, nil

		case event, ok := <-watcher.ResultChan():
			if !ok {
				// Watcher closed
				rw.logger.TypedWarn(logpkg.LogTypeKubernetes, "Watch channel closed")
				return true, nil
			}

			if handled, err := rw.handleWatchEventError(ctx, event, output); handled {
				return true, err
			}
			rw.resetReconnectAttempt()

			// Update ResourceVersion for a seamless resume
			rw.updateResourceVersion(event)

			// Forward event to output — blocking, natural backpressure from consumer.
			// Context cancellation (client disconnect / gRPC stream close) is the
			// only acceptable unblock path; any buffered event not delivered at that
			// point is recorded via Recorder for observability.
			select {
			case output <- WatchDelivery{Event: &event}:
			case <-ctx.Done():
				if rw.recorder != nil {
					rw.recorder.RecordDropped(rw.apiName, "ctx_cancelled")
				}
				return false, nil
			}
		}
	}
}

func (rw *ResilientWatcher) handleWatchEventError(ctx context.Context, event watch.Event, output chan<- WatchDelivery) (bool, error) {
	if event.Type != watch.Error {
		return false, nil
	}
	rw.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"error_object": fmt.Sprintf("%v", event.Object),
	}).Error("Watch error event")
	if statusError, ok := event.Object.(*metav1.Status); ok && statusError.Code == 410 {
		rw.handle410Gone(ctx, output)
		return true, nil
	}
	if statusError, ok := event.Object.(*metav1.Status); ok {
		return true, errors.FromObject(statusError)
	}
	return true, fmt.Errorf("watch error: %v", event.Object)
}

// updateResourceVersion updates the current ResourceVersion from the event. It
// logs nothing: it runs for every event of the watch, and the version matters
// only where the watch restarts from it, which those paths log.
func (rw *ResilientWatcher) updateResourceVersion(event watch.Event) {
	if event.Object == nil {
		return
	}

	// Extract ResourceVersion from metadata
	if metaObj, ok := event.Object.(metav1.Object); ok {
		rv := metaObj.GetResourceVersion()
		if rv != "" {
			rw.mu.Lock()
			rw.currentResourceVersion = rv
			rw.mu.Unlock()
		}
	}
}

// handle410Gone handles a 410 Gone error (ResourceVersion too old).
func (rw *ResilientWatcher) handle410Gone(ctx context.Context, output chan<- WatchDelivery) {
	rw.logger.TypedWarn(logpkg.LogTypeKubernetes,
		"410 Gone - ResourceVersion too old, performing full resync")

	// Reset ResourceVersion → full resync
	rw.mu.Lock()
	rw.currentResourceVersion = ""
	rw.mu.Unlock()

	// Report error
	rw.reportError(ctx, output, fmt.Errorf("resource version too old, performing full resync"), scoutv1.ErrorCode_ERROR_CODE_RESOURCE_VERSION_TOO_OLD)
}

// attemptReconnect tries to reconnect with exponential backoff.
// Returns: true if the reconnect succeeded or should continue, false if it should stop
func (rw *ResilientWatcher) attemptReconnect(ctx context.Context, output chan<- WatchDelivery) bool {
	currentAttempt := rw.nextReconnectAttempt()
	if currentAttempt > rw.maxAttempts {
		return rw.failReconnect(ctx, output,
			"Max reconnect attempts (%d) exceeded",
			"max reconnect attempts (%d) exceeded",
			rw.maxAttempts,
		)
	}
	if rw.reconnectElapsed() >= rw.timeout {
		return rw.failReconnect(ctx, output,
			"Reconnect timeout after %d attempts",
			"reconnect timeout after %d attempts",
			currentAttempt-1,
		)
	}

	backoff := rw.reconnectBackoff(currentAttempt)
	rw.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{
		"attempt": currentAttempt,
		"backoff": backoff,
	}).Info("Attempting reconnect")
	if !rw.waitForReconnect(ctx, backoff) {
		rw.resetReconnectAttempt()
		return false
	}
	return true
}

func (rw *ResilientWatcher) nextReconnectAttempt() int {
	rw.mu.Lock()
	if rw.reconnectAttempt == 0 {
		rw.reconnectStart = time.Now()
	}
	rw.reconnectAttempt++
	currentAttempt := rw.reconnectAttempt
	rw.mu.Unlock()
	return currentAttempt
}

func (rw *ResilientWatcher) reconnectElapsed() time.Duration {
	rw.mu.RLock()
	elapsed := time.Since(rw.reconnectStart)
	rw.mu.RUnlock()
	return elapsed
}

func (rw *ResilientWatcher) failReconnect(ctx context.Context, output chan<- WatchDelivery, logFormat, errorFormat string, value int) bool {
	rw.logger.TypedErrorf(logpkg.LogTypeSystem, logFormat, value)
	rw.reportError(ctx, output, fmt.Errorf(errorFormat, value), scoutv1.ErrorCode_ERROR_CODE_TIMEOUT)
	rw.resetReconnectAttempt()
	return false
}

func (rw *ResilientWatcher) reconnectBackoff(currentAttempt int) time.Duration {
	backoff := rw.initialBackoff
	for i := 1; i < currentAttempt; i++ {
		backoff *= 2
		if backoff > rw.maxBackoff {
			backoff = rw.maxBackoff
			break
		}
	}
	return backoff
}

func (rw *ResilientWatcher) waitForReconnect(ctx context.Context, backoff time.Duration) bool {
	select {
	case <-time.After(backoff):
		return true
	case <-ctx.Done():
		return false
	}
}

func (rw *ResilientWatcher) resetReconnectAttempt() {
	rw.mu.Lock()
	rw.reconnectAttempt = 0
	rw.mu.Unlock()
}

func (rw *ResilientWatcher) notifyReconnected(ctx context.Context, output chan<- WatchDelivery, currentAttempt int) {
	rw.mu.RLock()
	resourceVersion := rw.currentResourceVersion
	rw.mu.RUnlock()
	rw.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{
		"attempt":          currentAttempt,
		"resource_version": resourceVersion,
	}).Info("Reconnect successful")
	if rw.onReconnected != nil {
		rw.onReconnected(currentAttempt, resourceVersion)
	}
	if rw.streamStatus {
		rw.sendDelivery(ctx, output, WatchDelivery{Status: &scoutv1.EventEntry{
			StreamEventType:  scoutv1.EventEntry_STREAM_EVENT_TYPE_RECONNECTED,
			ReconnectAttempt: int32(currentAttempt), ResourceVersion: resourceVersion,
		}})
	}
}

func (rw *ResilientWatcher) notifyCurrentReconnect(ctx context.Context, output chan<- WatchDelivery) {
	rw.mu.RLock()
	attempt := rw.reconnectAttempt
	rw.mu.RUnlock()
	if attempt > 0 {
		rw.notifyReconnected(ctx, output, attempt)
	}
}

// handleWatchError handles an error raised while creating a watch.
func (rw *ResilientWatcher) handleWatchError(
	ctx context.Context,
	err error,
	output chan<- WatchDelivery,
) bool {
	// Classify and report error
	rw.classifyAndReportError(ctx, output, err)

	// Check if permanent error (no retry)
	if isPermanentWatchError(err, rw.credentialMayRotate) {
		rw.logger.TypedErrorf(logpkg.LogTypeKubernetes,
			"Permanent error, stopping: %v", err)
		return false
	}

	// Transient error - attempt reconnect
	return rw.attemptReconnect(ctx, output)
}

// classifyAndReportError classifies the error and sends it to the error callback.
func (rw *ResilientWatcher) classifyAndReportError(ctx context.Context, output chan<- WatchDelivery, err error) {
	code := classifyWatchError(err)

	rw.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"error":      err.Error(),
		"error_code": code,
	}).Error("Watch error classified")

	rw.reportError(ctx, output, err, code)
}

func (rw *ResilientWatcher) reportError(ctx context.Context, output chan<- WatchDelivery, err error, code scoutv1.ErrorCode) {
	if rw.onError != nil {
		rw.onError(err, code)
	}
	if rw.streamStatus {
		rw.sendDelivery(ctx, output, WatchDelivery{Status: &scoutv1.EventEntry{
			StreamEventType: scoutv1.EventEntry_STREAM_EVENT_TYPE_ERROR,
			ErrorMessage:    err.Error(), ErrorCode: code,
		}})
	}
}

func (rw *ResilientWatcher) sendDelivery(ctx context.Context, output chan<- WatchDelivery, delivery WatchDelivery) {
	select {
	case output <- delivery:
	case <-ctx.Done():
		if rw.recorder != nil {
			rw.recorder.RecordDropped(rw.apiName, "ctx_cancelled")
		}
	}
}

// classifyWatchError classifies a watch error.
// ⚠️ It returns scoutv1.ErrorCode from the proto (NOT an internal type)
//
// A lost connection comes before the API-status checks: client-go reports a
// watch stream it could not read on as a Status of its own (code 500, reason
// InternalError), which would otherwise read as an API error.
func classifyWatchError(err error) scoutv1.ErrorCode {
	if stdErrors.Is(err, clusteraccess.ErrRevoked) {
		return scoutv1.ErrorCode_ERROR_CODE_AUTHENTICATION_FAILED
	}
	if k8sstatus.ConnectionLost(err) {
		return scoutv1.ErrorCode_ERROR_CODE_CLUSTER_UNAVAILABLE
	}
	if errors.IsUnauthorized(err) {
		return scoutv1.ErrorCode_ERROR_CODE_AUTHENTICATION_FAILED
	}
	if errors.IsForbidden(err) {
		return scoutv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED
	}
	if errors.IsTimeout(err) || errors.IsServerTimeout(err) {
		return scoutv1.ErrorCode_ERROR_CODE_TIMEOUT
	}
	if errors.IsServiceUnavailable(err) || errors.IsInternalError(err) {
		return scoutv1.ErrorCode_ERROR_CODE_API_ERROR
	}
	if errors.IsNotFound(err) {
		return scoutv1.ErrorCode_ERROR_CODE_CLUSTER_UNAVAILABLE
	}

	// Default: generic watch closed
	return scoutv1.ErrorCode_ERROR_CODE_WATCH_CLOSED
}

// isPermanentWatchError keeps auth failures terminal unless the cluster's
// credential may rotate: then a stale credential's 401 reacquires the current one.
func isPermanentWatchError(err error, credentialMayRotate bool) bool {
	if stdErrors.Is(err, clusteraccess.ErrRevoked) {
		return true
	}
	// Unauthorized/Forbidden - credentials or RBAC issue (permanent)
	if errors.IsForbidden(err) || (!credentialMayRotate && errors.IsUnauthorized(err)) {
		return true
	}
	// NotFound - cluster/resource does not exist (permanent)
	if errors.IsNotFound(err) {
		return true
	}
	return false
}
