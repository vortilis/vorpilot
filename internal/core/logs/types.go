// Package logs streams the logs of Kubernetes pods.
//
// Architecture:
//   - PodLogger: the logs of one pod; one containerStream per container reads
//     across broken connections and restarts
//   - ControllerLogger: the logs of all pods of a controller; PodWatcher finds
//     the pods, DynamicMultiplexer merges their streams
//
// Main types:
//   - StreamConfig / ControllerStreamConfig: what the client asked for
//   - LogStream / MultiLogStream: what the service reads from
//   - LogLine: one log line or event before its conversion to protobuf
//
// No line is dropped for a slow reader: every send waits, and the kubelet is
// read only as fast as the client reads. What cannot be had any more (a rotated
// file, a run between two restarts) is said with a GAP event.
package logs

import (
	"context"
	"sync/atomic"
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
	Timestamp     time.Time       // The time the runtime gave the line; for events, the time of the event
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
	Resumed          bool      // RECONNECTED: only lines not sent before follow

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
	EventTypeGap                                // Lines are missing at this place; Message says why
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
//   - Previous (raw previous=7): "instead of current" — the run before the
//     current one, read once.
//   - IncludePrevious (smart-previous): a one-shot dump of the logs of the previous
//     terminated instance of the container BEFORE the regular live stream; safe for
//     healthy containers. The live stream is always Previous=false.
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
	// PodClient returns a client for the short requests of a pod. The client of
	// a log has no timeout and with it a connection of its own, which a request
	// every few seconds must not open. Nil uses the client of the logs.
	PodClient func(context.Context) (kubernetes.Interface, error)
	// CurrentPod returns the pod as a watch knows it now, nil once it is deleted.
	// Without it the pod is asked for when it has to be looked at.
	CurrentPod func() *corev1.Pod

	// Cluster/Pod identification
	ClusterID string
	Namespace string
	PodName   string
	Container string // Empty = all containers
	// Pod is the pod as the caller already knows it; nil asks for it by name.
	Pod *corev1.Pod

	// Log options. TailLines and the time options apply to the first open of a
	// container; later ones start where reading stopped.
	TailLines       int64      // The last N lines of each container; 0 = all lines
	Follow          bool       // Real-time streaming
	SinceTime       *time.Time // Starting from a time; wins over SinceSeconds
	SinceSeconds    *int64     // For the last N seconds
	LimitBytes      *int64     // Size limit; the stream of a container ends there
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

func (config StreamConfig) podClient(ctx context.Context) (kubernetes.Interface, error) {
	if config.PodClient != nil {
		return config.PodClient(ctx)
	}
	return config.currentClient(ctx)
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
	PodNameFilter     string // Exact name of the only pod to read; empty = all pods
	ContainerFilter   string // Exact name of the only container to read; empty = all containers
	IncludeTerminated bool   // Include terminated pods, and pods not running yet

	// DynamicMultiplexer config
	PodWatcherResyncPeriod time.Duration // Resync period for the pod informer (0 = use default 30s)

	// Context
	Context context.Context
}

// LogStream is an active log stream.
type LogStream struct {
	ID     string        // Unique stream ID
	Config StreamConfig  // Configuration
	Output chan *LogLine // Lines and events; closed when the stream has ended

	cancel  context.CancelFunc
	nudges  []chan struct{} // one per container (PodChanged)
	reading atomic.Int32    // containers whose stream has not ended
}

// MultiLogStream is a multiplexed stream from N pods.
type MultiLogStream struct {
	ID     string // Unique stream ID
	Config ControllerStreamConfig
	Output chan *LogLine // Merged output; closed when the stream has ended
	Error  chan error    // The pod watcher gave up: the stream cannot go on

	cancel     context.CancelFunc
	dynamicMux *DynamicMultiplexer
}
