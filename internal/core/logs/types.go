// Package logs provides functionality for streaming logs from Kubernetes pods.
//
// Architecture:
// - PodLogger: a simple API for getting logs from one pod
// - ControllerLogger: an advanced API that multiplexes logs from all pods of a controller
// - Multiplexer: merges N log streams with timestamp ordering
// - Parser: parses timestamps from K8s log lines
//
// Main types:
// - StreamManager: manages active log stream sessions
// - LogStream: represents one active log stream
// - LogLine: the internal representation of one log line (before conversion to protobuf)
//
// Thread-safety:
// - All public methods are thread-safe
// - Internal buffers are protected by mutexes
//
// Performance:
// - Buffered channels are used to minimize latency
// - Timestamp parsing is lazy (only when ordering is needed)
// - Memory limits on the number of active streams
package logs

import (
	"context"
	"io"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

// PodLifecycleInfo holds the information about a pod lifecycle event.
// It matches PodLifecycleInfo in the proto.
type PodLifecycleInfo struct {
	PodName   string    // Pod name
	Reason    string    // Reason: "ScaleUp", "RollingUpdate", "Deleted", "Crashed"
	TotalPods int32     // Total number of pods in the stream
	Timestamp time.Time // Event time
}

// LogLine is one log line with metadata.
// An internal type for working with logs before conversion to protobuf.
type LogLine struct {
	Timestamp     time.Time       // Parsed timestamp or receive time
	PodName       string          // Pod name
	ContainerName string          // Container name
	Namespace     string          // Namespace
	Message       string          // Log line text
	Stream        string          // "stdout" or "stderr"
	NodeName      string          // Node name (optional)
	PodPhase      corev1.PodPhase // Pod phase

	// Resilience fields
	EventType        EventType // Event type (default: EventTypeLog)
	ErrorCode        ErrorCode // Error code (for ERROR/CLOSED events)
	StreamClosed     bool      // EXISTING: for backward compatibility
	ErrorMessage     string    // EXISTING: for backward compatibility
	ReconnectAttempt int32     // Reconnect attempt number (for RECONNECTED events)
	LinesMissed      int64     // Approximate number of missed lines

	// Controller-specific fields
	PodLifecycle *PodLifecycleInfo // Pod lifecycle information (for POD_ADDED/POD_REMOVED events)

	// Previous-instance provenance
	FromPrevious bool // true if the line comes from the previous (crashed) terminated instance of the container
}

// EventType is the type of a log streaming event.
// It matches LogEntry.EventType in the proto.
type EventType int

const (
	EventTypeLog               EventType = iota // Regular log line
	EventTypeError                              // Streaming error (temporary)
	EventTypeReconnected                        // Stream recovered after an error
	EventTypeClosed                             // Stream closed for good
	EventTypePodAdded                           // New pod added to the stream (controller logs)
	EventTypePodRemoved                         // Pod removed from the stream (controller logs)
	EventTypeControllerDeleted                  // Reserved for future use (controller deletion detection)
)

// ErrorCode is the error code of log streaming.
// It matches ErrorCode in the proto (codes 6-12 for log streaming).
type ErrorCode int

const (
	ErrorCodeUnspecified ErrorCode = iota
	// Metrics codes (0-5) - not used in logs
	_
	_
	_
	_
	_
	// Log streaming codes (6-12)
	ErrorCodePodNotFound          ErrorCode = 6
	ErrorCodePodDeleted           ErrorCode = 7
	ErrorCodeContainerNotFound    ErrorCode = 8
	ErrorCodeContainerTerminated  ErrorCode = 9
	ErrorCodeContainerWaiting     ErrorCode = 10
	ErrorCodeStreamInterrupted    ErrorCode = 11
	ErrorCodeTimeout              ErrorCode = 12
	ErrorCodeAuthenticationFailed ErrorCode = 4 // Reused from metrics
	ErrorCodePermissionDenied     ErrorCode = 5 // Reused from metrics
)

// StreamConfig is the configuration of a log stream.
//
// Two independent previous lanes:
//   - Previous (raw previous=7): "instead of current" — the legacy single-pod semantics, unchanged.
//   - IncludePrevious (smart-previous): a one-shot dump of the logs of the previous
//     terminated instance of the container BEFORE the regular live stream; safe for
//     healthy containers (gated by containerHasPrevious). The live stream is always Previous=false.
//
// Setting Previous and IncludePrevious together is undefined.
type StreamConfig struct {
	// K8s client for API access
	Client kubernetes.Interface
	// ClientForAttempt returns a current-version client for each new stream or
	// reconnect attempt. Nil keeps the fixed Client for direct/static callers.
	ClientForAttempt func(context.Context) (kubernetes.Interface, error)
	// CredentialMayRotate enables a bounded retry when a rotated-out credential
	// returns 401. Without it auth failures remain terminal.
	CredentialMayRotate bool

	// Cluster/Pod identification
	ClusterID string
	Namespace string
	PodName   string
	Container string // Empty = all containers

	// Log options
	TailLines       int64      // 0 = all lines
	Follow          bool       // Real-time streaming
	Timestamps      bool       // Include K8s timestamps
	SinceTime       *time.Time // Starting from a time
	SinceSeconds    *int64     // For the last N seconds
	LimitBytes      *int64     // Size limit
	Previous        bool       // Logs from the previous container (raw previous=7 legacy)
	IncludePrevious bool       // Smart-previous: one-shot dump of the previous terminated instance before the live stream

	// Context for cancellation
	Context context.Context
}

func (config StreamConfig) currentClient(ctx context.Context) (kubernetes.Interface, error) {
	if config.ClientForAttempt != nil {
		return config.ClientForAttempt(ctx)
	}
	return config.Client, nil
}

// ControllerStreamConfig is the configuration of a controller log stream.
type ControllerStreamConfig struct {
	// K8s client
	Client              kubernetes.Interface
	ClientForAttempt    func(context.Context) (kubernetes.Interface, error)
	CredentialMayRotate bool

	// Controller identification
	ClusterID      string
	Namespace      string
	ControllerType string // "Deployment", "StatefulSet", etc.
	ControllerName string

	// Log options (shared by all pods)
	LogOptions StreamConfig

	// Filters
	PodNameFilter     string // Regex for pod names
	ContainerFilter   string // Regex for containers
	IncludeTerminated bool   // Include terminated pods
	MaxPods           int32  // Maximum pods (0 = no limit)

	// DynamicMultiplexer config
	PodWatcherResyncPeriod time.Duration // Resync period for the pod informer (0 = use default 30s)

	// Context
	Context context.Context
}

// LogStream is an active log stream.
type LogStream struct {
	ID     string        // Unique stream ID
	Config StreamConfig  // Configuration
	Output chan *LogLine // Channel for log line output
	Done   chan struct{} // Channel that signals completion
	Error  chan error    // Channel for errors

	// Resilience fields
	Reconnected chan int // Signal of a successful reconnect (attempt number)

	cancel        context.CancelFunc
	mu            sync.RWMutex
	closed        bool
	linesStreamed int64
	bytesStreamed int64

	// Reconnect state
	reconnectState *reconnectState
}

// reconnectState manages the reconnect logic.
type reconnectState struct {
	enabled     bool // Whether auto-reconnect is on (depends on Follow=true)
	maxAttempts int  // Maximum transient-Get-error retries in attemptReconnect (default: 5)
	// timeout is the configured ReconnectTimeout (mirrored from LogsConfig).
	// block-until-Running no longer applies a 30s give-up to the CrashLoopBackOff
	// wait: the bound is now maxAttempts (transient retries) + ctx cancel.
	// The field holds the config value.
	timeout      time.Duration
	startTime    time.Time // Time of the first error (used by reset() and the IsZero gate)
	attemptCount int       // Count of transient retries made
	mu           sync.RWMutex
}

// reset clears the reconnect state after logs are received successfully.
// This lets streams with periodic breaks keep working
// indefinitely, as long as logs keep arriving.
func (rs *reconnectState) reset() {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.startTime = time.Time{} // Reset to zero value
	rs.attemptCount = 0
}

// MultiLogStream is a multiplexed stream from N pods.
type MultiLogStream struct {
	ID     string // Unique stream ID
	Config ControllerStreamConfig
	Output chan *LogLine // Merged output
	Done   chan struct{}
	Error  chan error
	cancel context.CancelFunc
	mu     sync.RWMutex
	closed bool

	// DynamicMultiplexer instead of static podStreams
	dynamicMux *DynamicMultiplexer
}

// podStreamEntry is one active pod stream in the DynamicMultiplexer.
type podStreamEntry struct {
	podName    string             // Pod name
	stream     *LogStream         // LogStream of this pod
	cancelFunc context.CancelFunc // Cancel function of this pod stream
	startedAt  time.Time          // Stream start time
}

// StreamStats holds the stream statistics.
type StreamStats struct {
	LinesStreamed int64
	BytesStreamed int64
	ActivePods    int
	ErrorCount    int
	StartedAt     time.Time
	LastActivity  time.Time
}

// StreamReader is the interface for reading logs from the K8s API.
// An abstraction that makes testing simpler.
type StreamReader interface {
	// Stream returns an io.ReadCloser for reading logs
	Stream(ctx context.Context, config StreamConfig) (io.ReadCloser, error)
}

// PodFinder is the interface for finding the pods of a controller.
type PodFinder interface {
	// FindPods finds all pods that belong to the controller
	FindPods(ctx context.Context, namespace, controllerType, controllerName string) ([]*corev1.Pod, error)
}
