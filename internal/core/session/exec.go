// Package session - ExecSession implementation (types + getters)
//
// ExecSession manages interactive exec sessions in Kubernetes pods.
//
// Features:
// - Interactive shell in containers (/bin/sh, /bin/bash)
// - TTY support with terminal resize
// - Separate stdout/stderr for accurate diagnostics
// - Graceful cleanup on exit or disconnect (no goroutine leaks)
// - Rate limiting (100 calls/sec on SendInput)
//
// Architecture:
// - Scout = "Dumb Pipe": just passes data between gRPC and K8s SPDY
// - NO server-side batching: every SendInput goes straight to K8s
// - Client-side batching is recommended (50ms) but not required
// - Special chars (Enter, Ctrl+C, Tab, ESC) are ALWAYS sent immediately
//
// K8s Integration:
// - Uses k8s.io/client-go/tools/remotecommand.NewSPDYExecutor
// - SPDY protocol multiplexes the stdin/stdout/stderr/resize streams
// - Supports TTY and non-TTY modes
//
// Graceful Shutdown:
//   - Stop() guarantees all goroutines finish cleanly via sync.WaitGroup
//   - Order: begin the close (input refused, output dropped) → a TTY session
//     lets its shell end within the close grace (exec_close.go) → cancel
//     context → close stdin → wait StreamWithContext → close stdout/stderr →
//     unblock readers → wait all goroutines
//   - stdin is closed on the write side: the stdin copy in client-go gets EOF and
//     does not log ERROR. The errors client-go logs for a stream cut by the
//     close go to the Debug level (the session's own logger, exec_close.go).
//
// Files:
//   - exec.go        (this file): types (ExecConfig, ExecOutputType,
//     ExecOutputMessage, ExecSession, terminalSizeQueue) +
//     state getters (ID, ClusterName, Namespace, PodName, ...)
//   - exec_init.go:   NewExecSession + initExecutor + init{WebSocket,SPDY,
//     WithFallback}Executor + buildExecRequest
//   - exec_io.go:     Start + runExecutor + readStdout/Stderr + sendOutput +
//     SendInput + CloseStdin + Resize + Stop + cleanup
//   - exec_close.go:  beginClose + letShellEnd (the close keys) + cut + the
//     executor's logger
//
// Usage:
//
//	session, err := NewExecSession(ctx, &ExecConfig{
//	    ClusterName: "production",
//	    Namespace:   "default",
//	    PodName:     "nginx-abc123",
//	    Container:   "nginx",  // optional, defaults to first container
//	    Command:     []string{"/bin/sh"},
//	    TTY:         true,
//	    Clientset:   clientset,
//	    RestConfig:  restConfig,
//	})
//	err = session.Start()
//	defer session.Stop()
//
//	// Send input
//	session.SendInput([]byte("ls -la\n"))
//
//	// Resize terminal
//	session.Resize(24, 80)
//
//	// Read output
//	output := <-session.OutputChan()
package session

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ExecConfig holds the configuration for creating an exec session.
type ExecConfig struct {
	// Cluster info
	ClusterName string

	// Pod info
	Namespace string
	PodName   string
	Container string // Optional, defaults to first container

	// Command to execute
	Command []string // e.g., ["/bin/sh"], ["/bin/bash"]

	// TTY settings
	TTY bool
	// InitialSize is the TTY's size before the first resize (nil: the
	// container's default).
	InitialSize *remotecommand.TerminalSize
	// CloseGrace is how long closing a TTY session lets its shell end on its
	// own before the stream is cut (exec_close.go); 0 cuts at once.
	CloseGrace time.Duration

	// Protocol mode (KEP-4006 WebSocket support)
	// AUTO (default): v5 WebSocket → v4 SPDY fallback
	// WEBSOCKET: Force v5 (requires K8s 1.30+)
	// SPDY: Force v4 (legacy, all K8s versions)
	Protocol scoutv1.SessionProtocol

	// K8s clients (required)
	Clientset  kubernetes.Interface
	RestConfig *rest.Config

	// Logger (optional)
	Logger *logpkg.Logger

	// Owner (optional) is the verified identity that created the session: only
	// this user may use it (service.SessionService). The visibility closure
	// (CloseExecSessionsWhere) decides by it too; there an empty Owner.User is
	// never matched.
	Owner Owner

	// Context (optional, for graceful shutdown)
	Context context.Context

	// SkipExecutorSetup (optional, tests only)
	// If true, skips creating the SPDY executor
	SkipExecutorSetup bool

	// Executor (optional, tests only) is a prebuilt executor used instead of
	// the protocol-selected one; it lets packages outside session drive a
	// transport that ignores cancellation (bounded-close tests).
	Executor remotecommand.Executor
}

// ExecOutputType is the type of output from an exec session.
type ExecOutputType int

const (
	// ExecOutputStdout - standard output
	ExecOutputStdout ExecOutputType = iota
	// ExecOutputStderr - error output
	ExecOutputStderr
	// ExecOutputExit - the process has exited
	ExecOutputExit
	// ExecOutputError - session error
	ExecOutputError
)

// ExecOutputMessage is a message from an exec session.
//
// A session ends its output with exactly one terminal message: EXIT when the
// command ended (its own exit code, non-zero included), ERROR when the
// session failed (the stream broke, the status was lost, the exec could not
// start). Closing and CloseCause on a terminal message: the session's close
// had begun when it was made, and why — its end is the close's, not the
// command's own.
type ExecOutputMessage struct {
	Type       ExecOutputType
	Data       []byte
	ExitCode   int32
	Error      error
	Closing    bool
	CloseCause ExecCloseCause
}

// ExecSession is an exec session.
type ExecSession struct {
	// Session metadata
	id          string
	clusterName string
	namespace   string
	podName     string
	container   string

	// Command and TTY settings
	command []string
	tty     bool

	// Protocol mode (KEP-4006)
	protocol scoutv1.SessionProtocol

	// Creator identity; immutable after construction.
	owner Owner

	// K8s clients
	clientset  kubernetes.Interface
	restConfig *rest.Config

	// Logger
	logger *logpkg.Logger

	// SPDY executor
	executor remotecommand.Executor

	// I/O pipes
	stdinPipe    *io.PipeWriter
	stdinReader  *io.PipeReader
	stdoutReader *io.PipeReader
	stdoutPipe   *io.PipeWriter
	stderrReader *io.PipeReader
	stderrPipe   *io.PipeWriter

	// stdinClosed is set by CloseStdin: the command's input has ended and
	// SendInput refuses further data with ErrStdinClosed.
	stdinClosed atomic.Bool

	// Output channel (buffered for async writes)
	outputChan chan *ExecOutputMessage

	// Terminal size queue (for TTY resize)
	termSizeQueue *terminalSizeQueue

	// Rate limiter (abuse protection)
	rateLimiter *SimpleRateLimiter

	// Lifecycle management
	ctx        context.Context
	cancelFunc context.CancelFunc
	active     atomic.Bool
	started    atomic.Bool
	mu         sync.Mutex
	wg         sync.WaitGroup // Tracks running goroutines (executor, readers, the close's key writer)
	running    atomic.Int32
	// done is closed by the last worker (executor, readers); no waiter
	// goroutine. The close's key writer is not a worker: it ends once cut
	// closes stdin.
	done chan struct{}

	// readers tracks readStdout/readStderr only: runExecutor waits for them
	// before the terminal message, so the command's last output precedes it.
	readers sync.WaitGroup

	// Close (exec_close.go). closeGrace is how long a TTY session's close lets
	// its shell end on its own. closeStarted is closed when the close begins:
	// input is refused, output is dropped, and the executor's errors come from
	// the close itself. closeCause is why, written once before closeStarted
	// is closed. streamEnded is closed when StreamWithContext returns.
	closeGrace   time.Duration
	closeStarted chan struct{}
	closeOnce    sync.Once
	closeCause   ExecCloseCause
	streamEnded  chan struct{}

	// Cleanup tracking
	cleanupOnce sync.Once

	// Created timestamp
	createdAt time.Time

	// Last-activity tracker for the TTL reaper.
	// Embedded; zero-value safe — no constructor change needed.
	execActivity
}

// terminalSizeQueue implements remotecommand.TerminalSizeQueue
// Used for dynamic terminal resize
type terminalSizeQueue struct {
	resizeChan chan remotecommand.TerminalSize
	mu         sync.Mutex
}

// newTerminalSizeQueue creates a new terminal size queue.
func newTerminalSizeQueue(initialSize *remotecommand.TerminalSize) *terminalSizeQueue {
	tsq := &terminalSizeQueue{
		resizeChan: make(chan remotecommand.TerminalSize, 10),
	}

	// Add the initial size if given
	if initialSize != nil {
		tsq.resizeChan <- *initialSize
	}

	return tsq
}

// Next returns the next terminal size (blocks until available)
// Implements the remotecommand.TerminalSizeQueue interface
func (t *terminalSizeQueue) Next() *remotecommand.TerminalSize {
	size, ok := <-t.resizeChan
	if !ok {
		return nil
	}
	return &size
}

// resize adds a new terminal size to the queue.
func (t *terminalSizeQueue) resize(rows, cols uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()

	select {
	case t.resizeChan <- remotecommand.TerminalSize{Width: cols, Height: rows}:
	default:
		// Channel full, skip resize (not critical)
	}
}

// close closes the resize channel.
func (t *terminalSizeQueue) close() {
	t.mu.Lock()
	defer t.mu.Unlock()

	select {
	case <-t.resizeChan:
		// Already closed
	default:
		close(t.resizeChan)
	}
}

// ID returns the unique session ID.
func (es *ExecSession) ID() string {
	return es.id
}

// GetClusterName returns the cluster name.
func (es *ExecSession) GetClusterName() string {
	return es.clusterName
}

// Type returns the session type.
func (es *ExecSession) Type() SessionType {
	return SessionTypeExec
}

// OutputChan returns the channel for reading output from the exec session.
//
// The channel is buffered (100 messages).
// Closed when the session ends.
func (es *ExecSession) OutputChan() <-chan *ExecOutputMessage {
	return es.outputChan
}

// IsActive reports whether the session is active.
func (es *ExecSession) IsActive() bool {
	return es.active.Load()
}

// ClusterName returns the cluster name.
func (es *ExecSession) ClusterName() string {
	return es.clusterName
}

// Namespace returns the pod namespace.
func (es *ExecSession) Namespace() string {
	return es.namespace
}

// PodName returns the pod name.
func (es *ExecSession) PodName() string {
	return es.podName
}

// Container returns the container name.
func (es *ExecSession) Container() string {
	return es.container
}

// Owner returns the verified identity that created the session (zero for a
// session created without one). Its Groups must not be mutated.
func (es *ExecSession) Owner() Owner {
	return es.owner
}

// CreatedAt returns the session creation time.
func (es *ExecSession) CreatedAt() time.Time {
	return es.createdAt
}

// LastActivity implements Session.LastActivity.
//
// Returns max(createdAt, embedded execActivity's last touch). Never returns
// the zero time.Time — a fresh session with no stdin/stdout activity yet
// returns createdAt so the reaper sees a valid idle-window baseline.
//
// Used by SessionManager.reapOnce to decide exec idle-TTL eligibility.
func (es *ExecSession) LastActivity() time.Time {
	last := es.getLastActivity()
	if last.IsZero() || last.Before(es.createdAt) {
		return es.createdAt
	}
	return last
}

// GetPod returns the pod of the exec session (for exit classification).
//
// Used in classifyExitReason to check pod status and container termination reason,
// e.g. to detect OOMKilled via ContainerStatus.Terminated.Reason.
//
// Parameters:
//   - ctx: context with a timeout (2-5s recommended to avoid blocking)
//
// Returns:
//   - the pod object if found
//   - error if the pod does not exist or the K8s API is unavailable
func (es *ExecSession) GetPod(ctx context.Context) (*corev1.Pod, error) {
	pod, err := es.clientset.CoreV1().Pods(es.namespace).Get(ctx, es.podName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get pod %s/%s: %w", es.namespace, es.podName, err)
	}
	return pod, nil
}

// GetContainerName returns the container name (alias for Container).
//
// Used in classifyExitReason to find the container status in pod.Status.ContainerStatuses.
// It gives the exit classification logic a more explicit method name.
func (es *ExecSession) GetContainerName() string {
	return es.container
}

// generateExecSessionID generates the ID of an exec session: random (UUIDv4,
// crypto/rand), so it cannot be guessed from when the session was opened.
func generateExecSessionID() string {
	return "exec-" + uuid.NewString()
}
