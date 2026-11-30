// Package subscription - Subscription types and structures
//
// Contains the base types for managing subscriptions:
// - Subscription - the main subscription structure
// - SubscriptionConfig - the subscription configuration
// - SubscriptionStatus - the subscription statuses
// - SubscribeRequest - the request to create a subscription
// - SubscriptionInfo - subscription information for clients
//
// All getters/setters of Subscription are here too.
//
// Refactoring 2025-10-11: extracted from manager.go (2404 lines → <700)
package subscription

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"

	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/types"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// SubscriptionStatus is the state of a subscription.
type SubscriptionStatus int32

const (
	// INITIALIZING - the subscription is being created
	INITIALIZING SubscriptionStatus = iota
	// SYNCHRONIZING - a bulk sync is running
	SYNCHRONIZING
	// LIVE - the subscription is active and delivers live events
	LIVE
	// DISCONNECTED - the client disconnected
	DISCONNECTED
)

// sentRecord holds information about a sent object, for deduplication.
//
// The namespace/name fields exist for diff-prune tombstone synthesis:
// when synthesizing DELETED for a UID absent from the bulk-resync snapshot,
// the object's minimal identity (kind + namespace + name + uid) has to be
// restored for the client tombstone payload.
//
// Memory overhead: ~24 bytes per tracked UID (two string headers; the string
// payloads are interned through Go string deduplication for K8s namespace/name).
// With 10k UIDs ≈ 240KB of extra memory per subscription.
type sentRecord struct {
	resourceVersion string
	namespace       string
	name            string
}

// ResourceEvent - alias to avoid circular imports
type ResourceEvent = types.ResourceEvent

// SubscriptionStats - alias to avoid circular imports
type SubscriptionStats = types.SubscriptionStats

// StatsData - alias to avoid circular imports
type StatsData = types.StatsData

// String returns the string form of the status.
func (s SubscriptionStatus) String() string {
	switch s {
	case INITIALIZING:
		return "INITIALIZING"
	case SYNCHRONIZING:
		return "SYNCHRONIZING"
	case LIVE:
		return "LIVE"
	case DISCONNECTED:
		return "DISCONNECTED"
	default:
		return "UNKNOWN"
	}
}

// SubscriptionConfig is the configuration of a subscription.
type SubscriptionConfig struct {
	BufferSize        int
	HeartbeatInterval time.Duration
	EnableCompression bool
	MaxRetryCount     int
	WatchFields       []string
	BulkSyncChunkSize int // Chunk size for bulk sync (default 500)
	BulkSyncMaxChunks int // Maximum number of chunks (default 100)
}

// Subscription is an active client subscription to resources.
type Subscription struct {
	// Main fields
	subscriptionID string
	clusterName    string
	resourceType   string
	namespace      string

	// identity: the caller behind the subscription and the hold on its
	// cluster's grants (informer_identity.go). Set in
	// Subscribe before the source is acquired.
	identity *subscriptionIdentity

	// Source swap (subscription_swap.go): the generation of the
	// bound source (events of an older one are dropped), the informer waiting
	// for the event loop, and the loop's wake-up.
	sourceGeneration atomic.Uint64
	pendingSwap      atomic.Pointer[sourceSwap]
	swapSignal       chan struct{}
	// Rekey (manager_rekey.go): what a single source reads (nil — a source
	// that never moves), the namespace set of a limited subscription, and the
	// one-run-at-a-time flags.
	rekeyTarget  atomic.Pointer[rekeyTarget]
	namespaceSet atomic.Pointer[informer.NamespaceSetInformer]
	rekeyRunning atomic.Bool
	rekeyAgain   atomic.Bool

	// Event filters
	filters *ResourceFilters

	// Table Cells API options
	includeTableCells bool                   // Include server-side table cells in events
	includeObject     bool                   // Include full object (default semantic: true when includeTableCells=false)
	cellExtractor     printers.CellExtractor // Extractor for table cells (may be nil)

	// gRPC fields
	stream   grpc.ServerStream
	streamMu sync.Mutex // protects stream.SendMsg() from concurrent access

	// eventChannel — the subscription's event channel.
	//
	// INVARIANT: the field is set ONCE in BuildSubscription
	// (manager_subscribe.go) and NEVER reassigned. This makes reading the field
	// in SafeSendEvent / TrySendEvent / GetEventChannel / the main event loop
	// race-free WITHOUT mutex.RLock() — the Go memory model guarantees
	// happens-before visibility between publishing the struct and all later
	// reads of its fields.
	//
	// CloseEventChannel does NOT call close(ch) — it only sets
	// eventChannelClosed atomically. The main loop exits through <-ctx.Done(); the
	// channel is GC'd after the drop from sm.subscriptions. New write sites
	// (including close) are forbidden without a simultaneous migration to
	// atomic.Pointer[chan ResourceEvent].
	eventChannel chan ResourceEvent

	// eventChannelClosed — an atomic "channel closed" flag + a CAS idempotency
	// gate for CloseEventChannel. NOT a replacement for synchronizing the
	// eventChannel field — the stable-reference invariant (see above) is what
	// makes readers race-free. The flag is needed only for the fast-path early
	// return in SafeSendEvent/TrySendEvent (it avoids a send-on-closed-channel
	// panic in most cases; defer recover() catches the remaining race window).
	eventChannelClosed atomic.Bool

	// Metadata
	status       SubscriptionStatus
	createdAt    time.Time
	lastActivity time.Time

	// Configuration and statistics
	config *SubscriptionConfig
	stats  *SubscriptionStats

	// State management
	stateManager *StateManager

	// Pod metrics enrichment
	enricher    *PodEnricher         // enricher for pod metrics (may be nil)
	pollerEntry *metrics.PollerEntry // poller entry to release on unsubscribe (may be nil)

	// Metrics change detection
	metricsChangeDetector *MetricsChangeDetector // detector for METRICS_UPDATE events (may be nil)
	metricsCallbackID     string                 // ID of the callback registered in pollerEntry (to unregister on cleanup)

	// Degradation/Restoration callbacks
	degradationCallbackID string // ID of the degradation callback registered in pollerEntry
	restorationCallbackID string // ID of the restoration callback registered in pollerEntry

	// Service endpoint enrichment
	hasEndpointEnricher    bool // true if an EndpointEnricher is acquired for this subscription
	usesEndpointEnrichment bool // true if enrichment is really used (table-only mode)

	// Node metrics enrichment via NodeMetricsEnricher
	hasNodeMetricsEnricher    bool // true if a NodeMetricsEnricher is acquired. Used for Release on Unsubscribe.
	usesNodeMetricsEnrichment bool // true if table-only mode. Enables the push model (synthetic MODIFIED events).

	// Namespace metrics enrichment via NamespaceMetricsEnricher
	hasNamespaceMetricsEnricher    bool // true if a NamespaceMetricsEnricher is acquired. Used for Release on Unsubscribe.
	usesNamespaceMetricsEnrichment bool // true if table-only mode. Enables the push model (synthetic MODIFIED events).

	// Workload metrics enrichment via WorkloadMetricsEnricher
	hasWorkloadMetricsEnricher    bool // true if a WorkloadMetricsEnricher is acquired. Used for Release on Unsubscribe.
	usesWorkloadMetricsEnrichment bool // true if table-only mode. Enables the push model (synthetic MODIFIED events).

	// gRPC-Web: use JSON encoding for structured_data
	preferJsonEncoding bool

	// Unified bulk sync: recovery signal
	resyncSignal chan struct{} // buffered(1), signal for recovery bulk sync via event loop

	// Repair against the cache instead of a periodic bulk sync
	// (subscription_repair.go). dirtyUIDs — UIDs whose events the client did not
	// get; dirtyOverflow — more losses than maxDirty, or losses without a UID.
	repairInterval time.Duration // 0 = only after a loss; >0 — also on a timer
	repairSignal   chan struct{} // buffered(1): a loss is marked
	maxDirty       int
	dirtyMu        sync.Mutex
	dirtyUIDs      map[string]struct{}
	dirtyOverflow  bool

	// Two-phase bulk sync handler + Deduplication
	bulkSyncPhase   atomic.Bool // true during the bulk sync phase
	acceptingEvents atomic.Bool // true if the buffer is open to accept events
	// replayOnly: the buffer holds only a registration's replay, which the bulk
	// sync clears — an eviction loses nothing, and an event whose
	// check would decode the object is buffered unchecked.
	// replayEvicted: the replay overflowed the buffer; sendReplay, which has no
	// bulk sync after it, sends the cache instead of what is left.
	replayOnly    atomic.Bool
	replayEvicted atomic.Bool
	hybridBuffer  *HybridBuffer         // Per-UID buffer for buffering events during bulk sync
	sentObjects   map[string]sentRecord // map[UID]sentRecord for deduplication
	// pendingAdded: UID → resourceVersion of an ADDED the live handler queued
	// and the event loop has not taken yet. The handler records sentObjects
	// when it queues, so a MODIFIED queued behind the ADDED makes the record
	// newer than the ADDED; the mark keeps supersededQueuedEvent from dropping
	// that ADDED as stale (the client would get a MODIFIED for an object it
	// was never told of). Only the ADDED of that version takes it. Every
	// writer that sends the object itself — bulk sync, the buffer drain, the
	// repair — clears it. Nil whenever empty. Guarded by sentMutex.
	pendingAdded    map[string]string
	bulkSyncMetrics types.BulkSyncPhaseMetrics // metrics of the two-phase behavior
	sentMutex       sync.RWMutex               // mutex for sentObjects and pendingAdded
	metricsMutex    sync.RWMutex               // mutex for bulkSyncMetrics

	// Stream send timeout
	// Copied from lifecycleConfig at subscription creation time.
	// Used by HeartbeatManager, StateManager, and SendWithTimeout() method.
	streamSendTimeout time.Duration

	// Stream send interval (rate limiting)
	// Copied from lifecycleConfig at subscription creation time.
	// Used by SendWithTimeout() method.
	streamSendInterval time.Duration

	// Rate-limited logging for event drops (max 1 warn per 10s per subscription)
	// Uses atomic.Int64 storing UnixMilli — no mutex needed for CAS operation
	lastDropWarnTime atomic.Int64

	// Informer handler registration: the source this subscription
	// registered its event handler on, plus the registration returned by
	// AddEventHandlerWithRegistration. Published once by the event-loop
	// goroutine and read by Unsubscribe on another one, so it is atomic.
	binding atomic.Pointer[sourceBinding]

	// scope is the source the metadata reports: CLUSTER or
	// NAMESPACES for an all-namespaces subscription.
	scope scopeState

	// release drops the informer reference this subscription acquired —
	// exactly that object, never a regenerated key. Set in
	// Subscribe right after the acquisition; run at most once.
	release atomic.Pointer[releaseOnce]

	// ownCache is this subscription's own informer cache — what the caller
	// may see — published in Subscribe right after GetOrCreate. The
	// subscription is already listed (and its enrichers wired) before that,
	// so fan-out can reach it earlier and then skips it: until published, and
	// for objects the cache does not hold, it receives nothing.
	// Separate from binding, which belongs to the event loop's handler
	// registration and is set later on that goroutine.
	ownCache atomic.Pointer[cacheView]

	// Synchronization
	mutex  sync.RWMutex
	ctx    context.Context
	cancel context.CancelFunc
}

// ============================================================================
// SUBSCRIPTION GETTERS/SETTERS
// ============================================================================

// GetSubscriptionID returns the subscription ID.
func (s *Subscription) GetSubscriptionID() string {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.subscriptionID
}

// GetStatus returns the current subscription status.
func (s *Subscription) GetStatus() SubscriptionStatus {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.status
}

// GetEventChannel returns the subscription's event channel.
func (s *Subscription) GetEventChannel() <-chan ResourceEvent {
	return s.eventChannel
}

// Done returns a channel that is closed when the subscription is cancelled.
// Used to detect a force close of the subscription (for example by monitorErrorTimeout).
func (s *Subscription) Done() <-chan struct{} {
	return s.ctx.Done()
}

// CloseEventChannel sets the subscription's lifecycle tombstone flag.
// Used on ErrorTimeout to end the subscription forcibly and on a normal
// unsubscribe through UnsubscribeInternal.
//
// Thread-safe & idempotent:
//   - CompareAndSwap(false, true): the first caller wins and sets the tombstone,
//     the others return through the fast path (a race between ErrorTimeout and Unsubscribe).
//   - It does NOT close the channel: a concurrent close() with an in-flight
//     chansend is a Go-intrinsic race (runtime.chansend vs runtime.closechan) that
//     the -race detector flags regardless of field-level synchronization. The main
//     event loop (manager_subscribe_events.go) exits through <-subscription.ctx.Done();
//     the channel is GC'd after the drop from sm.subscriptions and after all senders exit.
//   - Both production callers (manager_unsubscribe.go, manager_error_handling.go)
//     call subscription.cancel() right before CloseEventChannel,
//     so the ctx-exit contract is already satisfied.
//   - defer recover() in SafeSendEvent/TrySendEvent stays as belt-and-suspenders
//     (a guard against exotic test helpers that call close() directly).
//
// A no-close tombstone eliminates the close vs chansend channel-primitive race
// by construction.
//
// Inherited invariant: the eventChannel reference is stable — the field is set
// ONCE in BuildSubscription and NEVER reassigned; CloseEventChannel does not write
// s.eventChannel = nil. Reading the field in SafeSendEvent/TrySendEvent/GetEventChannel/
// the main event loop is race-free WITHOUT extra synchronization.
func (s *Subscription) CloseEventChannel() {
	if !s.eventChannelClosed.CompareAndSwap(false, true) {
		return // tombstone already set by another caller
	}
	// Main loop exits via <-subscription.ctx.Done() (manager_subscribe_events.go).
	// Both production callers (manager_unsubscribe.go, manager_error_handling.go)
	// invoke subscription.cancel() immediately before CloseEventChannel, so the ctx-exit
	// contract is already satisfied.
}

// IsEventChannelClosed reports whether the event channel is closed.
func (s *Subscription) IsEventChannelClosed() bool {
	return s.eventChannelClosed.Load()
}

// SafeSendEvent sends an event to the channel safely, guarded against panics.
// Returns true if the event was sent, false if the channel is closed or on timeout.
//
// Parameters:
//   - event: the event to send
//   - timeout: the maximum wait time (0 = non-blocking)
//
// Thread-safe: uses an atomic flag + defer recover as protection.
func (s *Subscription) SafeSendEvent(event ResourceEvent, timeout time.Duration) (sent bool) {
	// Fast path: check the closed flag (atomic, no lock)
	if s.eventChannelClosed.Load() {
		return false
	}

	// Check the context
	select {
	case <-s.ctx.Done():
		return false
	default:
	}

	// Defer recover as the last line of defense against a race condition
	defer func() {
		if r := recover(); r != nil {
			sent = false
		}
	}()

	// Send with a timeout
	if timeout == 0 {
		// Non-blocking send
		select {
		case s.eventChannel <- event:
			return true
		default:
			return false
		}
	}

	// Blocking send with a timeout
	select {
	case s.eventChannel <- event:
		return true
	case <-time.After(timeout):
		return false
	case <-s.ctx.Done():
		return false
	}
}

// TrySendEvent sends an event to the subscription channel without blocking.
// Guards against a panic in a race with Unsubscribe() (closing the channel):
// an atomic flag (fast path) + defer recover (last-line defense).
// Returns true if the event was sent, false if the channel is closed or full.
func (s *Subscription) TrySendEvent(event ResourceEvent) (sent bool) {
	if s.eventChannelClosed.Load() {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			sent = false
		}
	}()
	select {
	case s.eventChannel <- event:
		return true
	default:
		return false
	}
}

// SafeSendMsg wraps stream.SendMsg with mutex protection.
// gRPC SendMsg is NOT thread-safe — concurrent calls can corrupt protobuf framing.
//
// This method MUST be used for all direct stream writes to prevent data races.
// The main event loop already serializes sends, but this is needed for bypass events like:
// - HEARTBEAT (from heartbeat ticker goroutine)
// - ERROR/RECONNECTED (from informer callbacks)
// - METRICS_UPDATE (from poller callbacks)
// - STATE_UPDATE (from state transitions)
// - METRICS_DEGRADED/RESTORED (from poller degradation callbacks)
func (s *Subscription) SafeSendMsg(msg any) error {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	return s.stream.SendMsg(msg)
}

// GetStreamSendTimeout returns the configured stream send timeout.
// Returns 0 if timeout is disabled.
func (s *Subscription) GetStreamSendTimeout() time.Duration {
	return s.streamSendTimeout
}

// SendWithTimeout sends a message with timeout protection.
// If timeout <= 0, sends directly without timeout.
// Returns ErrSendTimeout if timeout exceeded.
//
// This method is used by HeartbeatManager and StateManager which don't have access
// to SubscriptionManager.sendWithTimeout(). The implementation is identical.
//
// IMPORTANT: This spawns a goroutine per send. If timeout fires but SendMsg
// eventually completes, the goroutine will exit normally (no leak) because:
// 1. done channel is buffered (size=1)
// 2. Caller calls s.cancel() → stream closes → SendMsg returns error
func (s *Subscription) SendWithTimeout(msg any) error {
	timeout := s.streamSendTimeout
	if timeout <= 0 {
		if err := s.SafeSendMsg(msg); err != nil {
			return err
		}
		// Rate limiting even without timeout
		if s.streamSendInterval > 0 {
			time.Sleep(s.streamSendInterval)
		}
		return nil
	}

	done := make(chan error, 1)
	go func() {
		done <- s.SafeSendMsg(msg)
	}()

	// Use NewTimer instead of time.After to avoid timer leak on early return
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-done:
		if err != nil {
			return err
		}
		// Rate limiting after successful send
		if s.streamSendInterval > 0 {
			time.Sleep(s.streamSendInterval)
		}
		return nil
	case <-s.ctx.Done():
		return fmt.Errorf("send cancelled: %w", s.ctx.Err())
	case <-timer.C:
		s.cancel()
		return fmt.Errorf("%w: after %v", ErrSendTimeout, timeout)
	}
}

// SetStatus sets a new subscription status.
func (s *Subscription) SetStatus(status SubscriptionStatus) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.status = status
	s.lastActivity = time.Now()
}

// GetClusterName returns the cluster name.
func (s *Subscription) GetClusterName() string {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.clusterName
}

// GetResourceType returns the resource type.
func (s *Subscription) GetResourceType() string {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.resourceType
}

// GetNamespace returns the namespace.
func (s *Subscription) GetNamespace() string {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.namespace
}

// GetConfig returns the subscription configuration.
func (s *Subscription) GetConfig() *SubscriptionConfig {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.config
}

// GetStats returns the subscription statistics.
func (s *Subscription) GetStats() *SubscriptionStats {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.stats
}

// GetCreatedAt returns the creation time.
func (s *Subscription) GetCreatedAt() time.Time {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.createdAt
}

// GetLastActivity returns the time of the last activity.
func (s *Subscription) GetLastActivity() time.Time {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.lastActivity
}

// GetLabelSelector returns the label selector.
func (s *Subscription) GetLabelSelector() string {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	if s.filters != nil {
		return s.filters.LabelSelector
	}
	return ""
}

// GetFieldSelector returns the field selector.
func (s *Subscription) GetFieldSelector() string {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	if s.filters != nil {
		return s.filters.FieldSelector
	}
	return ""
}

// GetResourceFilters returns the advanced filters.
func (s *Subscription) GetResourceFilters() *ResourceFilters {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.filters
}

// GetStateManager returns the StateManager that manages the state.
func (s *Subscription) GetStateManager() *StateManager {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.stateManager
}

// GetIncludeTableCells returns whether table cells should be included in events
func (s *Subscription) GetIncludeTableCells() bool {
	return s.includeTableCells
}

// GetIncludeObject returns whether full object should be included in events
// Note: default semantic is true when includeTableCells=false
func (s *Subscription) GetIncludeObject() bool {
	return s.includeObject
}

// GetCellExtractor returns the cell extractor for table cells (may be nil)
func (s *Subscription) GetCellExtractor() printers.CellExtractor {
	return s.cellExtractor
}

// GetPreferJsonEncoding returns whether JSON encoding should be used for structured_data.
// When true, structured_data_json (bytes) is populated instead of structured_data (Struct).
// Used for gRPC-Web clients where Envoy has issues with google.protobuf.Struct in streams.
func (s *Subscription) GetPreferJsonEncoding() bool {
	return s.preferJsonEncoding
}

// ============================================================================
// SUBSCRIPTION INFO & REQUEST TYPES
// ============================================================================

// SubscriptionInfo is subscription information for API responses.
type SubscriptionInfo struct {
	SubscriptionID string
	ClusterName    string
	ResourceType   string
	Namespace      string
	LabelSelector  string // For backward compatibility
	FieldSelector  string // For backward compatibility
	Status         SubscriptionStatus
	CreatedAt      time.Time
	LastActivity   time.Time
	Config         *SubscriptionConfig
	Stats          *SubscriptionStats
}

// GetSubscriptionInfo returns the subscription information.
func (s *Subscription) GetSubscriptionInfo() SubscriptionInfo {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	return SubscriptionInfo{
		SubscriptionID: s.subscriptionID,
		ClusterName:    s.clusterName,
		ResourceType:   s.resourceType,
		Namespace:      s.namespace,
		LabelSelector:  s.GetLabelSelector(),
		FieldSelector:  s.GetFieldSelector(),
		Status:         s.status,
		CreatedAt:      s.createdAt,
		LastActivity:   s.lastActivity,
		Config:         s.config,
		Stats:          s.stats,
	}
}

// SubscribeRequest is a request to create a subscription.
type SubscribeRequest struct {
	ClusterName   string
	ResourceType  string
	Namespace     string
	LabelSelector string
	FieldSelector string
	Filters       *ResourceFilters // Advanced filters

	// Table Cells API options
	IncludeTableCells bool                   // Include server-side table cells in events
	IncludeObject     bool                   // Include full object (default semantic: true when IncludeTableCells=false)
	CellExtractor     printers.CellExtractor // Extractor for table cells (may be nil)

	// gRPC-Web compatibility
	PreferJsonEncoding bool // Use JSON encoding for structured_data (gRPC-Web clients)

	// Periodic repair interval (the name is the proto field's)
	BulkSyncIntervalMin int32 // 0 = server default (5m), -1 = only after a dropped event, >0 = interval in minutes
}

// Validate checks that the request is valid.
func (r *SubscribeRequest) Validate() error {
	if r.ClusterName == "" {
		return fmt.Errorf("cluster_name is required")
	}
	if r.ResourceType == "" {
		return fmt.Errorf("resource_type is required")
	}
	return nil
}
