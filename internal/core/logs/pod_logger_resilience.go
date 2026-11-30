// Package logs - pod_logger_resilience.go
//
// Resilience layer for PodLogger: silent reconnect loop, error classification,
// and ERROR/CLOSED event emission.
//
//   - streamContainerLogsResilient: wraps streamContainerLogs in a reconnect
//     loop; on transient error tries silent reconnect before emitting
//     ERROR+CLOSED, on permanent error emits ERROR+CLOSED immediately
//   - attemptReconnect: blocks until the container is Running, polling pod/container
//     state with exponential backoff (1s → 2s → 4s → 8s → 16s cap). For a
//     Waiting{CrashLoopBackOff} container it keeps waiting (bounded only by ctx
//     cancellation); a definitive pod-NotFound or container-Terminated
//     returns false (with the terminal closeCode) so the caller emits a single
//     ERROR+CLOSED. state.timeout / maxAttempts now bound ONLY the transient-Get-error
//     retry path, not the CrashLoopBackOff wait.
//   - classifyStreamError: returns (ErrorCode, isPermanent) — maps raw error
//     text to protocol-level ErrorCode and distinguishes transient (retry)
//     vs permanent (give up)
//   - sendErrorEvent / sendClosedEvent: non-blocking 100ms timeout emitters
//     for ERROR and CLOSED events
//   - exponentialBackoff: 2× with 16s cap
//   - getContainerState: pod.Status lookup for container state (running /
//     waiting / terminated)
//
// Base streaming (StreamLogs + streamContainerLogs + utility helpers)
// lives in pod_logger.go.
package logs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"vortilis.com/vorpilot/internal/clusteraccess"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// maxScanTokenSize is the buffer size of the line-by-line log scanner (default 64KB → 1MB).
// A shared constant for the live stream (streamContainerLogs) and the previous dump
// (streamPreviousContainerLogs) — a single source, no duplicated literal.
const maxScanTokenSize = 1024 * 1024

// streamContainerLogsResilient is the resilient wrapper for container streaming with auto-reconnect.
//
// It wraps streamContainerLogs in a reconnect loop:
// - On error: classifies the error → ERROR event → reconnect attempts (if transient)
// - On a permanent error or reconnect timeout → CLOSED event
// - On a successful reconnect → RECONNECTED event → continues streaming
func (pl *PodLogger) streamContainerLogsResilient(
	ctx context.Context,
	stream *LogStream,
	pod *corev1.Pod,
	containerName string,
) {
	// Smart-previous: a one-shot dump of the logs of the previous terminated instance BEFORE the live stream.
	// Runs inside the per-container goroutine → inside the WaitGroup → never emits after stream.close().
	if stream.Config.IncludePrevious && pl.containerHasPrevious(pod, containerName) {
		pl.streamPreviousContainerLogs(ctx, stream, pod, containerName)
	}

	// Reconnect loop
	reconnected := false
	reconnectAttempt := 0
	for {
		err := pl.streamContainerLogs(ctx, stream, pod, containerName, reconnected, reconnectAttempt)
		err, stop := pl.normalizeStreamResult(ctx, stream, containerName, err)
		if stop {
			return
		}

		errorCode, isPermanent := pl.classifyStreamError(ctx, stream.Config, containerName, err)
		pl.logStreamClassification(stream, containerName, err, errorCode, isPermanent)
		if pl.finishOnStreamError(ctx, stream, containerName, err, errorCode, isPermanent) {
			return
		}

		var attempt int
		var closeCode ErrorCode
		reconnected, attempt, closeCode = pl.attemptReconnect(ctx, stream, pod, containerName)
		if !reconnected {
			pl.finishReconnectFailure(ctx, stream, containerName, attempt, closeCode)
			return
		}
		pl.logReconnectSuccess(stream, containerName, attempt)
		reconnectAttempt = attempt
	}
}

func (pl *PodLogger) sendReconnectedEvent(
	ctx context.Context,
	stream *LogStream,
	pod *corev1.Pod,
	containerName string,
	attempt int,
) bool {
	line := &LogLine{
		Timestamp:        time.Now(),
		PodName:          pod.Name,
		ContainerName:    containerName,
		Namespace:        pod.Namespace,
		Stream:           "stdout",
		EventType:        EventTypeReconnected,
		ReconnectAttempt: int32(attempt + 1),
	}
	select {
	case stream.Output <- line:
		return true
	case <-ctx.Done():
		return false
	}
}

func (pl *PodLogger) normalizeStreamResult(
	ctx context.Context,
	stream *LogStream,
	containerName string,
	err error,
) (error, bool) {
	if err != nil {
		return err, false
	}
	if ctx.Err() != nil || !stream.Config.Follow {
		return nil, true
	}
	client, err := stream.Config.currentClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire logs client after stream close: %w", err), false
	}
	currentPod, podErr := client.CoreV1().Pods(stream.Config.Namespace).Get(
		ctx, stream.Config.PodName, metav1.GetOptions{})
	if podErr != nil {
		if apierrors.IsNotFound(podErr) {
			pl.sendClosedEvent(stream, containerName, ErrorCodePodNotFound, podErr)
			return nil, true
		}
		return fmt.Errorf("failed to check pod after stream close: %w", podErr), false
	}
	containerState := pl.getContainerState(currentPod, containerName)
	if containerState == nil {
		pl.sendClosedEvent(stream, containerName, ErrorCodeContainerNotFound,
			fmt.Errorf("container %s not found in pod", containerName))
		return nil, true
	}
	if containerState.Terminated != nil {
		pl.sendClosedEvent(stream, containerName, ErrorCodeContainerTerminated,
			fmt.Errorf("container %s terminated: %s", containerName, containerState.Terminated.Reason))
		return nil, true
	}
	return fmt.Errorf("stream closed unexpectedly for Follow=true mode"), false
}

func (pl *PodLogger) finishOnStreamError(
	ctx context.Context,
	stream *LogStream,
	containerName string,
	err error,
	errorCode ErrorCode,
	isPermanent bool,
) bool {
	if ctx.Err() != nil {
		pl.sendErrorEvent(stream, containerName, err, errorCode)
		pl.sendClosedEvent(stream, containerName, errorCode, ctx.Err())
		return true
	}
	if !isPermanent && stream.reconnectState.enabled {
		return false
	}
	pl.sendErrorEvent(stream, containerName, err, errorCode)
	pl.sendClosedEvent(stream, containerName, errorCode, err)
	return true
}

func (pl *PodLogger) finishReconnectFailure(
	ctx context.Context,
	stream *LogStream,
	containerName string,
	attempt int,
	closeCode ErrorCode,
) {
	if ctx.Err() != nil {
		return
	}
	closeErr := fmt.Errorf("reconnect failed after %d attempts (code=%d)", attempt, closeCode)
	pl.sendErrorEvent(stream, containerName, closeErr, closeCode)
	pl.sendClosedEvent(stream, containerName, closeCode, closeErr)
}

func (pl *PodLogger) logStreamClassification(
	stream *LogStream,
	containerName string,
	err error,
	errorCode ErrorCode,
	isPermanent bool,
) {
	if pl.logger == nil {
		return
	}
	pl.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod":        stream.Config.PodName,
		"container":  containerName,
		"error":      err.Error(),
		"error_code": int(errorCode),
		"permanent":  isPermanent,
	}).Debug("Log stream error classified")
}

func (pl *PodLogger) logReconnectSuccess(stream *LogStream, containerName string, attempt int) {
	if pl.logger == nil {
		return
	}
	pl.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod":       stream.Config.PodName,
		"container": containerName,
		"attempts":  attempt,
	}).Debug("Log stream reconnect successful")
}

// attemptReconnect blocks until the container is Running (block-until-Running).
//
// It polls the pod's existence + the container state with exponential backoff (1s → 16s cap):
//   - Running              → return (true,  n, ErrorCodeUnspecified): the caller re-streams once
//   - pod NotFound         → return (false, n, ErrorCodePodNotFound):        the caller emits CLOSED(PodNotFound)
//   - container Terminated → return (false, n, ErrorCodeContainerTerminated): the caller emits CLOSED(ContainerTerminated)
//   - container missing    → return (false, n, ErrorCodeContainerNotFound):   the caller emits CLOSED(ContainerNotFound)
//   - Waiting{CrashLoopBackOff} → keep waiting (NO 30s give-up, NO ERROR/CLOSED)
//   - transient Get error  → bounded retry (state.maxAttempts), then return (false, n, ErrorCodeTimeout)
//   - ctx cancelled        → return (false, n, ErrorCodeUnspecified) SILENTLY (the caller checks ctx.Err())
//
// Returns:
//   - success:   true if streaming can resume (the container reached Running)
//   - attempts:  the number of transient-error retries made
//   - closeCode: the terminal ErrorCode the caller emits through sendClosedEvent when success==false
//     (ErrorCodeUnspecified when success==true and on the silent ctx-cancel path)
//
// The CrashLoopBackOff wait is bounded only by ctx: a client disconnect cancels
// streamCtx and frees the goroutine; a deleted/terminated pod is closed definitively.
func (pl *PodLogger) attemptReconnect(
	ctx context.Context,
	stream *LogStream,
	pod *corev1.Pod,
	containerName string,
) (success bool, attempts int, closeCode ErrorCode) {
	state := stream.reconnectState
	state.mu.Lock()
	if state.startTime.IsZero() {
		state.startTime = time.Now()
	}
	state.mu.Unlock()

	backoff := time.Second // Initial backoff: 1 second
	transientAttempts := 0 // count of consecutive non-definitive Get errors (bounded by state.maxAttempts)

	for {
		// ctx is the universal goroutine exit. A silent false — no ERROR/CLOSED.
		// closeCode = Unspecified: the caller checks ctx.Err()!=nil and stays silent.
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return false, transientAttempts, ErrorCodeUnspecified
		}

		containerState, terminalCode, err := pl.reconnectContainerState(ctx, stream, containerName)
		if terminalCode != ErrorCodeUnspecified {
			return false, transientAttempts, terminalCode
		}
		if err != nil {
			// ANY OTHER Get error (apiserver blip) → bounded retry.
			transientAttempts++
			if transientAttempts >= state.maxAttempts {
				// Transient errors exhausted → close with Timeout. Really deleted
				// pods are caught by IsNotFound above; this guards against a persistently unreachable apiserver.
				return false, transientAttempts, ErrorCodeTimeout
			}
			backoff = pl.exponentialBackoff(backoff)
			continue
		}

		if containerState.Running != nil {
			// Container Running → reconnect. closeCode is irrelevant on success.
			state.mu.Lock()
			state.attemptCount = transientAttempts
			state.mu.Unlock()
			return true, transientAttempts, ErrorCodeUnspecified
		}

		if containerState.Terminated != nil {
			// Container terminated → no reconnect (a real terminal reason).
			// The caller emits CLOSED(ContainerTerminated).
			return false, transientAttempts, ErrorCodeContainerTerminated
		}

		// Waiting (including CrashLoopBackOff) → keep polling. NO 30s give-up, NO ERROR/CLOSED.
		// This is the block-until-Running behaviour; ctx.Done() above is the only exit.
		backoff = pl.exponentialBackoff(backoff)
	}
}

func (pl *PodLogger) reconnectContainerState(
	ctx context.Context, stream *LogStream, containerName string,
) (*corev1.ContainerState, ErrorCode, error) {
	requestCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client, err := stream.Config.currentClient(requestCtx)
	var pod *corev1.Pod
	if err == nil {
		pod, err = client.CoreV1().Pods(stream.Config.Namespace).Get(
			requestCtx, stream.Config.PodName, metav1.GetOptions{})
	}
	if errors.Is(err, clusteraccess.ErrRevoked) {
		return nil, ErrorCodeAuthenticationFailed, err
	}
	if apierrors.IsNotFound(err) {
		return nil, ErrorCodePodNotFound, err
	}
	if apierrors.IsForbidden(err) {
		return nil, ErrorCodePermissionDenied, err
	}
	if !stream.Config.CredentialMayRotate && apierrors.IsUnauthorized(err) {
		return nil, ErrorCodeAuthenticationFailed, err
	}
	if err != nil {
		return nil, ErrorCodeUnspecified, err
	}
	state := pl.getContainerState(pod, containerName)
	if state == nil {
		return nil, ErrorCodeContainerNotFound, nil
	}
	return state, ErrorCodeUnspecified, nil
}

// classifyStreamError classifies a streaming error.
//
// Returns:
// - ErrorCode: the error code for the client
// - isPermanent: true if the error is permanent (no reconnect is attempted)
func (pl *PodLogger) classifyStreamError(
	ctx context.Context,
	config StreamConfig,
	containerName string,
	err error,
) (ErrorCode, bool) {
	if errors.Is(err, clusteraccess.ErrRevoked) {
		return ErrorCodeAuthenticationFailed, true
	}
	if apierrors.IsUnauthorized(err) {
		return ErrorCodeAuthenticationFailed, !config.CredentialMayRotate
	}
	if apierrors.IsForbidden(err) {
		return ErrorCodePermissionDenied, true
	}
	errStr := strings.ToLower(err.Error())

	// Pod-level errors
	if strings.Contains(errStr, "not found") {
		return pl.classifyNotFoundStreamError(ctx, config)
	}

	// Network/IO errors (transient)
	if containsAny(errStr, "connection reset", "broken pipe", "i/o timeout", "unexpected eof") {
		return ErrorCodeStreamInterrupted, false // Transient
	}

	// API errors
	if strings.Contains(errStr, "unauthorized") {
		return ErrorCodeAuthenticationFailed, !config.CredentialMayRotate
	}
	if strings.Contains(errStr, "forbidden") {
		return ErrorCodePermissionDenied, true // Permanent
	}

	// Idle timeout - transient, should try reconnect
	// If cluster/pod is temporarily unavailable (network failure, pause), reconnect will succeed
	// If pod genuinely stopped producing logs, reconnect will fail and timeout
	if strings.Contains(errStr, "idle timeout") {
		return ErrorCodeStreamInterrupted, false // Transient - try reconnect
	}

	// Pod lifecycle - permanent (specific patterns to avoid false positives)
	if containsAny(errStr, "container terminated", "pod terminated", "evicted") {
		return ErrorCodePodNotFound, true // Permanent
	}

	// TLS/cert errors - permanent (precise patterns)
	if containsAny(errStr, "tls:", "x509:", "certificate") {
		return ErrorCodeAuthenticationFailed, true // Permanent
	}

	// Context errors - explicit transient (API server issues)
	if containsAny(errStr, "deadline exceeded", "context canceled") {
		return ErrorCodeStreamInterrupted, false // Transient
	}

	// Default: treat as transient (a reconnect can be tried)
	return ErrorCodeStreamInterrupted, false
}

func (pl *PodLogger) classifyNotFoundStreamError(ctx context.Context, config StreamConfig) (ErrorCode, bool) {
	client, err := config.currentClient(ctx)
	if errors.Is(err, clusteraccess.ErrRevoked) {
		return ErrorCodeAuthenticationFailed, true
	}
	if err != nil {
		return ErrorCodeStreamInterrupted, false
	}
	_, err = client.CoreV1().Pods(config.Namespace).Get(ctx, config.PodName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return ErrorCodePodNotFound, true
	}
	if apierrors.IsUnauthorized(err) {
		return ErrorCodeAuthenticationFailed, !config.CredentialMayRotate
	}
	if apierrors.IsForbidden(err) {
		return ErrorCodePermissionDenied, true
	}
	if err != nil {
		return ErrorCodeStreamInterrupted, false
	}
	return ErrorCodeContainerNotFound, true
}

func containsAny(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

// sendErrorEvent sends an ERROR event to the client.
func (pl *PodLogger) sendErrorEvent(
	stream *LogStream,
	containerName string,
	err error,
	errorCode ErrorCode,
) {
	errorEvent := &LogLine{
		Timestamp:     time.Now(),
		PodName:       stream.Config.PodName,
		ContainerName: containerName,
		Namespace:     stream.Config.Namespace,
		EventType:     EventTypeError,
		ErrorCode:     errorCode,
		Message:       err.Error(),
		ErrorMessage:  err.Error(), // BACKWARD COMPAT
		StreamClosed:  false,       // Stream not closed yet (trying to reconnect)
	}

	// Non-blocking send
	select {
	case stream.Output <- errorEvent:
	case <-time.After(100 * time.Millisecond):
		// Channel full, skip
	}
}

// sendClosedEvent sends a CLOSED event to the client.
func (pl *PodLogger) sendClosedEvent(
	stream *LogStream,
	containerName string,
	errorCode ErrorCode,
	err error,
) {
	closedEvent := &LogLine{
		Timestamp:     time.Now(),
		PodName:       stream.Config.PodName,
		ContainerName: containerName,
		Namespace:     stream.Config.Namespace,
		EventType:     EventTypeClosed,
		ErrorCode:     errorCode,
		StreamClosed:  true,        // BACKWARD COMPAT
		ErrorMessage:  err.Error(), // BACKWARD COMPAT
		Message:       fmt.Sprintf("Stream closed: %v", err),
	}

	// Non-blocking send
	select {
	case stream.Output <- closedEvent:
	case <-time.After(100 * time.Millisecond):
	}
}

// exponentialBackoff computes the next backoff with exponential growth.
func (pl *PodLogger) exponentialBackoff(current time.Duration) time.Duration {
	next := current * 2
	if next > 16*time.Second {
		return 16 * time.Second // Cap at 16 seconds
	}
	return next
}

// getContainerState gets the container state from the pod status.
func (pl *PodLogger) getContainerState(pod *corev1.Pod, containerName string) *corev1.ContainerState {
	// Check regular containers
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == containerName {
			return &status.State
		}
	}
	// Check init containers
	for _, status := range pod.Status.InitContainerStatuses {
		if status.Name == containerName {
			return &status.State
		}
	}
	return nil
}

// containerHasPrevious returns true if the container has a previous
// terminated instance (restartCount>0 or LastTerminationState.Terminated != nil).
// It scans both regular and init containers. A strict gate:
// healthy containers (restartCount=0, no LastTerminationState) are excluded,
// so as not to hit a permanent "previous terminated container not found".
func (pl *PodLogger) containerHasPrevious(pod *corev1.Pod, containerName string) bool {
	hasPrevious := func(status corev1.ContainerStatus) bool {
		return status.RestartCount > 0 || status.LastTerminationState.Terminated != nil
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == containerName {
			return hasPrevious(status)
		}
	}
	for _, status := range pod.Status.InitContainerStatuses {
		if status.Name == containerName {
			return hasPrevious(status)
		}
	}
	return false
}

// streamPreviousContainerLogs does a one-shot read of the logs of the previous
// terminated instance of the container and emits them with FromPrevious=true BEFORE the live stream.
// Previous=true is incompatible with Follow=true in k8s — hence Follow:false.
// Timestamps is forced to true: the client orders merged streams by the real timestamp.
// A "not found" error is swallowed silently — the containerHasPrevious gate already rules it out (defensive).
func (pl *PodLogger) streamPreviousContainerLogs(
	ctx context.Context,
	stream *LogStream,
	pod *corev1.Pod,
	containerName string,
) {
	opts := &corev1.PodLogOptions{
		Container:  containerName,
		Previous:   true,
		Follow:     false,
		Timestamps: true,                     // real timestamps for client-side ordering
		LimitBytes: stream.Config.LimitBytes, // reuse the existing cap, no new ENV
	}

	client, err := stream.Config.currentClient(ctx)
	if err != nil {
		return
	}
	req := client.CoreV1().Pods(stream.Config.Namespace).GetLogs(pod.Name, opts)
	rc, err := req.Stream(ctx)
	if err != nil {
		// "previous terminated container not found" → exit silently (defensive).
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return
		}
		// other errors — a debug log, no ERROR/CLOSED event (the dump is optional)
		if pl.logger != nil {
			pl.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"pod":       pod.Name,
				"container": containerName,
				"error":     err.Error(),
			}).Debug("previous-dump failed")
		}
		return
	}
	defer func() { _ = rc.Close() }()

	scanner := bufio.NewScanner(rc)
	buf := make([]byte, maxScanTokenSize)
	scanner.Buffer(buf, maxScanTokenSize)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		timestamp, message := parseLogLine(scanner.Text(), true) // Timestamps forced true
		logLine := &LogLine{
			Timestamp:     timestamp,
			PodName:       pod.Name,
			ContainerName: containerName,
			Namespace:     pod.Namespace,
			Message:       message,
			Stream:        "stdout",
			NodeName:      pod.Spec.NodeName,
			PodPhase:      pod.Status.Phase,
			FromPrevious:  true, // provenance marker (proto from_previous=16)
		}
		select {
		case stream.Output <- logLine:
			stream.incrementStats(int64(len(message)))
		case <-ctx.Done():
			return
		}
	}
}
