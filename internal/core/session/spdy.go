// Package session - ResilientSPDYWrapper for Session APIs resilience
//
// ResilientSPDYWrapper wraps K8s SPDY connections with auto-reconnect and error handling.
// Shared component for reuse across Session APIs:
// - AttachPortForward (with reconnect)
// - WatchExecOutput (uses wrapper but no reconnect)
//
// Key capabilities:
// - Auto-reconnect with exponential backoff (1s → 2s → 4s → 10s max)
// - Read/Write with automatic reconnection on errors
// - Callback-based error/reconnect notifications
// - Configurable max attempts and timeout
//
// Based on: internal/core/events/resilient_watcher.go (reference implementation)
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// errReconnectDeferred is returned by tryReconnect when background work is
// paused for the cluster: the reconnect is DEFERRED, not failed. The Read/Write retry
// loops treat it as "not an attempt" — they bail WITHOUT consuming a
// MaxReconnectAttempts budget slot (don't burn the
// SCOUT_EVENTS_MAX_RECONNECT_ATTEMPTS budget on a paused cluster). When the
// cluster un-pauses, a fresh data-path operation reconnects with the full budget.
var errReconnectDeferred = fmt.Errorf("spdy reconnect deferred: cluster background-paused")

// SPDYConnection is the interface for K8s SPDY connections.
// Used for port-forward and exec through the K8s API.
type SPDYConnection interface {
	io.ReadWriteCloser
}

// SPDYConnectionFactory is a function that creates a new SPDY connection.
// Called by ResilientSPDYWrapper on the initial start and on every reconnect.
type SPDYConnectionFactory func(ctx context.Context) (SPDYConnection, error)

// SPDYErrorCallback is called on a Read/Write error.
// ResilientSPDYWrapper passes the error and the reconnect attempt number.
type SPDYErrorCallback func(err error, attempt int)

// SPDYReconnectedCallback is called after a successful reconnect.
// attempt: the attempt number (1-N) that succeeded
type SPDYReconnectedCallback func(attempt int)

// ResilientSPDYWrapper wraps a SPDY connection with auto-reconnect.
// A generic component for reuse in all Session APIs.
type ResilientSPDYWrapper struct {
	createSPDY    SPDYConnectionFactory
	onError       SPDYErrorCallback
	onReconnected SPDYReconnectedCallback

	// Reconnect settings
	maxAttempts int
	timeout     time.Duration

	// clusterID + isBackgroundPaused gate the reconnect: while background work
	// is paused for this cluster, tryReconnect defers (no new connection, no attempt
	// budget burned). Injected via ResilientSPDYWrapperConfig from the owning
	// PortForwardSession. nil predicate → never paused.
	clusterID          string
	isBackgroundPaused func(clusterID string) bool

	// Current connection state
	mu           sync.RWMutex
	currentConn  SPDYConnection
	reconnecting bool
	closed       bool

	// Context for graceful shutdown
	ctx    context.Context
	cancel context.CancelFunc

	logger *logpkg.Logger
}

// ResilientSPDYWrapperConfig is the configuration of ResilientSPDYWrapper.
type ResilientSPDYWrapperConfig struct {
	CreateSPDY    SPDYConnectionFactory
	OnError       SPDYErrorCallback
	OnReconnected SPDYReconnectedCallback
	MaxAttempts   int
	Timeout       time.Duration
	Logger        *logpkg.Logger

	// ClusterID + IsBackgroundPaused inject the reconnect gate.
	// nil predicate → never paused.
	ClusterID          string
	IsBackgroundPaused func(clusterID string) bool
}

// NewResilientSPDYWrapper creates a new ResilientSPDYWrapper.
func NewResilientSPDYWrapper(config ResilientSPDYWrapperConfig) *ResilientSPDYWrapper {
	if config.MaxAttempts <= 0 {
		config.MaxAttempts = 3 // Default
	}
	if config.Timeout <= 0 {
		config.Timeout = 30 * time.Second // Default
	}

	ctx, cancel := context.WithCancel(context.Background())

	return &ResilientSPDYWrapper{
		createSPDY:         config.CreateSPDY,
		onError:            config.OnError,
		onReconnected:      config.OnReconnected,
		maxAttempts:        config.MaxAttempts,
		timeout:            config.Timeout,
		ctx:                ctx,
		cancel:             cancel,
		logger:             config.Logger,
		clusterID:          config.ClusterID,
		isBackgroundPaused: config.IsBackgroundPaused,
	}
}

// Init initializes the first SPDY connection.
// Must be called before using Read/Write.
func (w *ResilientSPDYWrapper) Init() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	conn, err := w.createSPDY(w.ctx)
	if err != nil {
		return fmt.Errorf("failed to create initial SPDY connection: %w", err)
	}

	w.currentConn = conn
	w.logger.TypedInfo(logpkg.LogTypeSession, "ResilientSPDYWrapper initialized")
	return nil
}

// SetCallbacks sets the callbacks for ERROR/RECONNECTED events.
// Used when the wrapper is created with nil callbacks (e.g. in startRemote)
// and the callbacks must be set later (e.g. on AttachPortForward).
//
// Thread-safe: can be called while the wrapper is running.
func (w *ResilientSPDYWrapper) SetCallbacks(
	onError SPDYErrorCallback,
	onReconnected SPDYReconnectedCallback,
) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.onError = onError
	w.onReconnected = onReconnected

	w.logger.TypedInfo(logpkg.LogTypeSession, "ResilientSPDYWrapper callbacks updated")
}

// Read reads from SPDY with auto-reconnect.
// On a read error it tries to reconnect (up to maxAttempts times).
// Returns an error if all attempts are exhausted.
//
// maxAttempts semantics (compatible with ResilientWatcher):
// - Initial attempt (attempt 0)
// - Reconnect attempts 1..maxAttempts
// - Total connections: maxAttempts + 1
func (w *ResilientSPDYWrapper) Read(p []byte) (int, error) {
	return w.transfer(p, "Read", "read", func(conn SPDYConnection, data []byte) (int, error) {
		return conn.Read(data)
	})
}

// Write writes to SPDY with auto-reconnect.
// On a write error it tries to reconnect (up to maxAttempts times).
// Returns an error if all attempts are exhausted.
//
// maxAttempts semantics (compatible with ResilientWatcher):
// - Initial attempt (attempt 0)
// - Reconnect attempts 1..maxAttempts
// - Total connections: maxAttempts + 1
func (w *ResilientSPDYWrapper) Write(p []byte) (int, error) {
	return w.transfer(p, "Write", "write", func(conn SPDYConnection, data []byte) (int, error) {
		return conn.Write(data)
	})
}

func (w *ResilientSPDYWrapper) transfer(
	p []byte,
	operation string,
	errorOperation string,
	transfer func(SPDYConnection, []byte) (int, error),
) (int, error) {
	// attempt 0 = initial, 1..maxAttempts = reconnect attempts
	for attempt := 0; attempt <= w.maxAttempts; attempt++ {
		w.mu.RLock()
		conn := w.currentConn
		closed := w.closed
		w.mu.RUnlock()

		if closed {
			return 0, io.EOF
		}

		if conn == nil {
			return 0, fmt.Errorf("no active SPDY connection")
		}

		n, err := transfer(conn, p)
		if err == nil {
			return n, nil
		}
		if terminalErr := w.handleTransferError(err, attempt, operation, errorOperation); terminalErr != nil {
			return 0, terminalErr
		}
	}

	return 0, fmt.Errorf("SPDY %s failed after %d reconnect attempts", errorOperation, w.maxAttempts)
}

func (w *ResilientSPDYWrapper) handleTransferError(
	err error,
	attempt int,
	operation string,
	errorOperation string,
) error {
	if attempt == 0 {
		w.logger.TypedWarnf(logpkg.LogTypeSession,
			"SPDY %s error (initial attempt): %v", operation, err)
	} else {
		w.logger.TypedWarnf(logpkg.LogTypeSession,
			"SPDY %s error (reconnect attempt %d/%d): %v",
			operation, attempt, w.maxAttempts, err)
	}
	if w.onError != nil {
		w.onError(err, attempt)
	}
	if attempt == w.maxAttempts {
		return fmt.Errorf("SPDY %s failed after %d reconnect attempts: %w",
			errorOperation, w.maxAttempts, err)
	}

	reconnectAttempt := attempt + 1
	if reconnErr := w.tryReconnect(reconnectAttempt); reconnErr != nil {
		if errors.Is(reconnErr, errReconnectDeferred) {
			return errReconnectDeferred
		}
		w.logger.TypedErrorf(logpkg.LogTypeSession,
			"Reconnect failed (attempt %d/%d): %v",
			reconnectAttempt, w.maxAttempts, reconnErr)
		return nil
	}
	if w.onReconnected != nil {
		w.onReconnected(reconnectAttempt)
	}
	return nil
}

// tryReconnect tries to create a new SPDY connection.
// Uses exponential backoff: 1s, 2s, 4s, max 10s.
func (w *ResilientSPDYWrapper) tryReconnect(attempt int) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	// Defer-reconnect: while background work is paused for this cluster, do NOT
	// reconnect and do NOT consume an attempt slot (don't burn the
	// MaxReconnectAttempts budget). Return the deferred sentinel BEFORE the
	// close-old / backoff / createSPDY work; the caller (Read/Write) treats it as
	// "deferred, retry later", NOT as a failed attempt. nil-safe predicate.
	if w.isBackgroundPaused != nil && w.isBackgroundPaused(w.clusterID) {
		w.logger.TypedWarnf(logpkg.LogTypeSession,
			"SPDY reconnect deferred: cluster %q background-paused — not consuming attempt budget", w.clusterID)
		return errReconnectDeferred
	}

	// Close the old connection
	if w.currentConn != nil {
		_ = w.currentConn.Close() // Reconnect must continue even if the stale transport cannot close cleanly.
		w.currentConn = nil
	}

	w.reconnecting = true
	defer func() { w.reconnecting = false }()

	// Exponential backoff: 1s, 2s, 4s, max 10s
	backoff := time.Duration(1<<(attempt-1)) * time.Second
	if backoff > 10*time.Second {
		backoff = 10 * time.Second
	}

	w.logger.TypedInfof(logpkg.LogTypeSession,
		"Attempting SPDY reconnect (attempt %d/%d) after %v backoff",
		attempt, w.maxAttempts, backoff)

	time.Sleep(backoff)

	// Create a new connection
	ctx, cancel := context.WithTimeout(w.ctx, w.timeout)
	defer cancel()

	conn, err := w.createSPDY(ctx)
	if err != nil {
		return fmt.Errorf("failed to create SPDY connection: %w", err)
	}

	w.currentConn = conn
	w.logger.TypedInfof(logpkg.LogTypeSession,
		"SPDY reconnect successful (attempt %d)", attempt)

	return nil
}

// Close closes the wrapper and the underlying SPDY connection.
// Idempotent - a repeated call does nothing.
func (w *ResilientSPDYWrapper) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}

	w.closed = true
	w.cancel()

	if w.currentConn != nil {
		return w.currentConn.Close()
	}

	return nil
}
