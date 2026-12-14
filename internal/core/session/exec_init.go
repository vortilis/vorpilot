// Package session - exec_init.go
//
// ExecSession construction and executor-initialization helpers.
//
//   - NewExecSession: validates config, creates pipes, rate limiter, and
//     terminal size queue; invokes initExecutor unless SkipExecutorSetup or
//     a prebuilt Executor (tests) is given
//   - initExecutor: protocol dispatcher (AUTO/WEBSOCKET/SPDY)
//   - initExecutorWithFallback: AUTO mode — WebSocket v5 primary,
//     SPDY v4 fallback (NewFallbackExecutor)
//   - initWebSocketExecutor: force WebSocket v5 (requires K8s 1.30+)
//   - initSPDYExecutor: force SPDY v4 (legacy, all K8s versions)
//   - buildExecRequest: builds the REST request with PodExecOptions
//     (Container/Command/Stdin/Stdout/Stderr/TTY flags)
package session

import (
	"context"
	"fmt"
	"io"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/klog/v2"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// NewExecSession creates a new exec session.
//
// Validation:
// - ClusterName, Namespace, PodName are required
// - Command is required (at least 1 element)
// - Clientset and RestConfig are required
//
// Returns an error if:
// - Required fields are missing
// - The SPDY executor could not be created
func NewExecSession(ctx context.Context, config *ExecConfig) (*ExecSession, error) {
	// Validation
	if config == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}
	if config.ClusterName == "" {
		return nil, fmt.Errorf("cluster name is required")
	}
	if config.Namespace == "" {
		return nil, fmt.Errorf("namespace is required")
	}
	if config.PodName == "" {
		return nil, fmt.Errorf("pod name is required")
	}
	if len(config.Command) == 0 {
		return nil, fmt.Errorf("command is required")
	}
	if config.Clientset == nil {
		return nil, fmt.Errorf("clientset is required")
	}
	if config.RestConfig == nil {
		return nil, fmt.Errorf("rest config is required")
	}

	// Use provided context or create new
	if ctx == nil {
		ctx = context.Background()
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	// client-go logs the errors of a stream through the logger of its context:
	// the session's own lowers those of its close (exec_close.go).
	closeStarted := make(chan struct{})
	sessionCtx = klog.NewContext(sessionCtx, closingLogger(klog.Background(), closeStarted))

	// Generate session ID
	sessionID := generateExecSessionID()

	// Create pipes for stdin/stdout/stderr
	stdinReader, stdinWriter := io.Pipe()
	stdoutReader, stdoutWriter := io.Pipe()
	stderrReader, stderrWriter := io.Pipe()

	// Create terminal size queue if TTY
	var termSizeQueue *terminalSizeQueue
	if config.TTY {
		termSizeQueue = newTerminalSizeQueue(config.InitialSize)
	}

	// Create rate limiter (100 calls per second for SendInput)
	rateLimiter := NewRateLimiter(MaxExecInputCallsPerSecond)

	session := &ExecSession{
		id:            sessionID,
		clusterName:   config.ClusterName,
		namespace:     config.Namespace,
		podName:       config.PodName,
		container:     config.Container,
		command:       config.Command,
		tty:           config.TTY,
		protocol:      config.Protocol, // unset is PROTOCOL_AUTO (the enum's zero)
		owner:         config.Owner.clone(),
		clientset:     config.Clientset,
		restConfig:    config.RestConfig,
		logger:        config.Logger, // may be nil
		stdinPipe:     stdinWriter,
		stdinReader:   stdinReader,
		stdoutReader:  stdoutReader,
		stdoutPipe:    stdoutWriter,
		stderrReader:  stderrReader,
		stderrPipe:    stderrWriter,
		outputChan:    make(chan *ExecOutputMessage, 100), // Buffered for async
		termSizeQueue: termSizeQueue,
		rateLimiter:   rateLimiter,
		ctx:           sessionCtx,
		cancelFunc:    cancel,
		closeGrace:    config.CloseGrace,
		closeStarted:  closeStarted,
		streamEnded:   make(chan struct{}),
		createdAt:     time.Now(),
	}

	if err := session.setupExecutor(config); err != nil {
		return nil, err
	}
	return session, nil
}

// setupExecutor installs the executor: the prebuilt one when given (tests),
// none with SkipExecutorSetup (tests), the protocol-selected one otherwise.
func (es *ExecSession) setupExecutor(config *ExecConfig) error {
	switch {
	case config.Executor != nil:
		es.executor = config.Executor
	case !config.SkipExecutorSetup:
		if err := es.initExecutor(); err != nil {
			return fmt.Errorf("failed to initialize executor: %w", err)
		}
	}
	return nil
}

// initExecutor creates the executor for the protocol mode.
func (es *ExecSession) initExecutor() error {
	switch es.protocol {
	case scoutv1.SessionProtocol_PROTOCOL_AUTO:
		// Default: automatic WebSocket → SPDY fallback
		return es.initExecutorWithFallback()

	case scoutv1.SessionProtocol_PROTOCOL_WEBSOCKET:
		// Force WebSocket v5 only
		return es.initWebSocketExecutor()

	case scoutv1.SessionProtocol_PROTOCOL_SPDY:
		// Force SPDY v4 only
		return es.initSPDYExecutor()

	default:
		// Unknown protocol → fallback to AUTO
		if es.logger != nil {
			es.logger.TypedWarnf(logpkg.LogTypeSession,
				"Unknown protocol %v, using AUTO", es.protocol)
		}
		return es.initExecutorWithFallback()
	}
}

// initExecutorWithFallback creates the FallbackExecutor (AUTO mode).
//
// es.restConfig is the eager non-baked config (TLS intact, WrapTransport =
// Scout injector+401-RT, ExecProvider=nil) supplied by
// CreateExecSession → GetExecRestConfig. The WS/SPDY/Fallback executor builds here
// (and in the protocol-specific init paths) consume it UNCHANGED — they no longer
// rebuild from cleared TLS. Do NOT add TLS re-derivation or any
// rc.Transport (fork-baked RT) assumption: the fork-baked transport is off the eager data path.
func (es *ExecSession) initExecutorWithFallback() error {
	// Build exec request
	req := es.buildExecRequest()
	if es.restConfig.Dial != nil {
		executor, err := kubernetes.NewDialAwareSPDYExecutor(es.restConfig, "POST", req.URL())
		if err != nil {
			return fmt.Errorf("failed to create tunneled SPDY executor: %w", err)
		}
		es.executor = executor
		if es.logger != nil {
			es.logger.TypedInfo(logpkg.LogTypeSession, "Initialized tunneled SPDY executor")
		}
		return nil
	}

	// Step 1: Create WebSocket executor (primary)
	primary, err := remotecommand.NewWebSocketExecutor(
		es.restConfig,
		"POST",
		req.URL().String(), // ⚠️ URL as string for WebSocket
	)
	if err != nil {
		return fmt.Errorf("failed to create WebSocket executor: %w", err)
	}

	// Step 2: Create SPDY executor (secondary/fallback)
	secondary, err := kubernetes.NewDialAwareSPDYExecutor(
		es.restConfig,
		"POST",
		req.URL(), // ⚠️ URL as *url.URL for SPDY
	)
	if err != nil {
		return fmt.Errorf("failed to create SPDY executor: %w", err)
	}

	// Step 3: Create FallbackExecutor with automatic WebSocket → SPDY
	executor, err := remotecommand.NewFallbackExecutor(
		primary,   // Try WebSocket first
		secondary, // Fallback to SPDY when the WebSocket upgrade fails
		func(err error) bool {
			// Only a failed upgrade: an established stream that ended with
			// an error must not run the command again.
			if !kubernetes.ShouldFallbackToSPDY(err) {
				return false
			}
			if es.logger != nil {
				es.logger.TypedWarnf(logpkg.LogTypeSession,
					"WebSocket upgrade failed (%v), falling back to SPDY", err)
			}
			return true
		},
	)
	if err != nil {
		return fmt.Errorf("failed to create fallback executor: %w", err)
	}

	es.executor = executor
	if es.logger != nil {
		es.logger.TypedInfo(logpkg.LogTypeSession,
			"Initialized FallbackExecutor (WebSocket → SPDY)")
	}

	return nil
}

// initWebSocketExecutor creates a WebSocket executor (force mode).
func (es *ExecSession) initWebSocketExecutor() error {
	// Build exec request
	req := es.buildExecRequest()
	if es.restConfig.Dial != nil {
		return fmt.Errorf("forced WebSocket exec is not supported through a remote cluster tunnel; use AUTO or SPDY")
	}

	executor, err := remotecommand.NewWebSocketExecutor(
		es.restConfig,
		"POST",
		req.URL().String(),
	)
	if err != nil {
		return fmt.Errorf("failed to create WebSocket executor: %w", err)
	}

	es.executor = executor
	if es.logger != nil {
		es.logger.TypedInfo(logpkg.LogTypeSession,
			"Initialized WebSocket executor (force mode)")
	}

	return nil
}

// initSPDYExecutor creates a SPDY executor (force mode).
func (es *ExecSession) initSPDYExecutor() error {
	// Build exec request
	req := es.buildExecRequest()

	executor, err := kubernetes.NewDialAwareSPDYExecutor(
		es.restConfig,
		"POST",
		req.URL(),
	)
	if err != nil {
		return fmt.Errorf("failed to create SPDY executor: %w", err)
	}

	es.executor = executor
	if es.logger != nil {
		es.logger.TypedInfo(logpkg.LogTypeSession,
			"Initialized SPDY executor (force mode)")
	}

	return nil
}

// buildExecRequest creates the REST request for exec.
func (es *ExecSession) buildExecRequest() *rest.Request {
	req := es.clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(es.podName).
		Namespace(es.namespace).
		SubResource("exec")

	// Add query parameters
	req.VersionedParams(&corev1.PodExecOptions{
		Container: es.container,
		Command:   es.command,
		Stdin:     true,
		Stdout:    true,
		Stderr:    !es.tty, // separate stderr only in non-TTY mode
		TTY:       es.tty,
	}, scheme.ParameterCodec)

	return req
}
