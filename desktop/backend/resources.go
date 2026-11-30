package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// Batching constants for EventsEmit optimization.
// Three flush triggers: maxBatchSize (immediate), batchIdleTimeout (no new events),
// batchFlushInterval (safety net for sustained flow).
const (
	maxBatchSize       = 200
	batchFlushInterval = 3 * time.Second
	batchIdleTimeout   = 75 * time.Millisecond
	eventChannelSize   = 500
)

// bulkSyncTrace accumulates timing data during bulk sync for diagnostics.
// Local to batcher goroutine — no synchronization needed.
type bulkSyncTrace struct {
	active         bool
	startTime      time.Time // BULK_SYNC_START received in batcher
	lastDataTime   time.Time // last data event received
	dataEventCount int       // ADDED/MODIFIED events
	flushCount     int       // flush() calls during sync
	emitTotalNs    int64     // total nanoseconds in EventsEmit
	emitMaxNs      int64     // longest single EventsEmit
	maxBatchLen    int       // largest batch emitted
}

// ResourceEvent represents resource event for frontend
// All events (including BULK_SYNC_START, ERROR, etc.) use this structure
type ResourceEvent struct {
	ClusterID    string                 `json:"clusterId"` // Cluster this event belongs to
	EventType    string                 `json:"eventType"` // BULK_SYNC_START, ADDED, MODIFIED, DELETED, BULK_SYNC_END, ERROR, TABLE_DEFINITION, etc.
	ResourceType string                 `json:"resourceType"`
	Object       map[string]interface{} `json:"object,omitempty"`
	Metrics      *ResourceMetrics       `json:"metrics,omitempty"`
	ErrorInfo    *ErrorInfo             `json:"errorInfo,omitempty"`

	// Table Cells API fields
	ResourceUID       string           `json:"resourceUid,omitempty"`       // Resource UID for identification
	ResourceName      string           `json:"resourceName,omitempty"`      // Resource name
	ResourceNamespace string           `json:"resourceNamespace,omitempty"` // Resource namespace (empty for cluster-scoped)
	Cells             []string         `json:"cells,omitempty"`             // Pre-formatted cell values
	TableDefinition   *TableDefinition `json:"tableDefinition,omitempty"`   // Column definitions (TABLE_DEFINITION event)

	// Structured Data Extension (table-only mode)
	// Populated when includeTableCells=true AND includeObject=false
	StructuredData    map[string]interface{} `json:"structuredData,omitempty"`    // Labels + resource-specific data
	CreationTimestamp string                 `json:"creationTimestamp,omitempty"` // ISO timestamp string

	// Bulk sync progress (BULK_SYNC_START, BULK_SYNC_END events)
	BulkSyncInfo *BulkSyncInfo `json:"bulkSyncInfo,omitempty"`

	// Subscription metadata (STATE_UPDATE events)
	SubscriptionStatus string `json:"subscriptionStatus,omitempty"`
	// Source of an all-namespaces subscription: CLUSTER | NAMESPACES
	SubscriptionScope string   `json:"subscriptionScope,omitempty"`
	ScopeNamespaces   []string `json:"scopeNamespaces,omitempty"`
	ScopeTruncated    bool     `json:"scopeTruncated,omitempty"`
}

// applySubscriptionMetadata copies the subscription metadata a frontend event carries.
func applySubscriptionMetadata(re *ResourceEvent, metadata *scoutv1.SubscriptionMetadata) {
	if metadata == nil {
		return
	}
	re.SubscriptionStatus = metadata.Status.String()
	re.SubscriptionScope = subscriptionScopeName(metadata.Scope)
	re.ScopeNamespaces = metadata.ScopeNamespaces
	re.ScopeTruncated = metadata.ScopeTruncated
}

type ResourceMetrics struct {
	CPUUsage    string              `json:"cpuUsage,omitempty"`
	MemoryUsage string              `json:"memoryUsage,omitempty"`
	Containers  []ContainerUsageDTO `json:"containers,omitempty"`
}

// ContainerUsageDTO carries per-container CPU/memory usage from PodUsageMetrics.
type ContainerUsageDTO struct {
	Name   string `json:"name"`
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

// ErrorInfo represents error details for ERROR events
type ErrorInfo struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	IsRetryable bool   `json:"isRetryable"`
}

// PrinterColumn represents a table column definition from Kubernetes API
type PrinterColumn struct {
	Name        string `json:"name"`        // "NAME", "READY", "STATUS"
	Type        string `json:"type"`        // "string", "integer", "date"
	Format      string `json:"format"`      // "name", "date-time", ""
	Description string `json:"description"` // Column description
	Priority    int32  `json:"priority"`    // 0=always, >0=wide mode only
}

// TableDefinition contains column definitions for table rendering
type TableDefinition struct {
	Columns []PrinterColumn `json:"columns"`
}

// BulkSyncInfo contains progress information for bulk sync operations
type BulkSyncInfo struct {
	TotalObjects     int64  `json:"totalObjects"`               // Total objects to sync
	ProcessedObjects int64  `json:"processedObjects,omitempty"` // Objects processed so far
	RemainingObjects int64  `json:"remainingObjects,omitempty"` // Objects remaining
	IsComplete       bool   `json:"isComplete,omitempty"`       // Whether sync is complete
	StartedAt        string `json:"startedAt,omitempty"`        // ISO timestamp when sync started
}

// WatchResourcesRequest from frontend
type WatchResourcesRequest struct {
	ClusterID           string `json:"clusterId"`
	Namespace           string `json:"namespace"`
	ResourceType        string `json:"resourceType"`
	IncludeTableCells   bool   `json:"includeTableCells"`   // Include server-side table cells
	IncludeObject       bool   `json:"includeObject"`       // Include full K8s object (default: true)
	LabelSelector       string `json:"labelSelector"`       // K8s label selector for server-side filtering
	FieldSelector       string `json:"fieldSelector"`       // K8s field selector (e.g., "status.phase=Running")
	BulkSyncIntervalMin int32  `json:"bulkSyncIntervalMin"` // Periodic stream repair interval in minutes (0 = server default, -1 = only after a dropped event, >0 = interval)
	SubscriptionID      string `json:"subscriptionId"`      // Mandatory frontend-generated UUID for per-subscription Wails channel isolation
	ClientSessionID     string `json:"clientSessionId"`     // per-app-boot UUID for Layer-2 supersession
}

// WatchResources starts watching resources in a cluster.
// Each call requires a unique SubscriptionID (frontend-generated UUID) for per-subscription
// Wails channel isolation. Events are emitted to "scout:resources:{subscriptionId}".
//
// It uses the unified subscriptionRegistry (the old replaceWatcher / b.watchers
// trio is gone). The composite descriptive watchKey
// is kept only for log readability; the registry keys on req.SubscriptionID
// directly. Heartbeat / supersession / reaper coverage now applies uniformly.
func (b *ScoutBackend) WatchResources(req WatchResourcesRequest) error {
	// Guard: subscriptionId is mandatory (frontend-generated UUID)
	if req.SubscriptionID == "" {
		return fmt.Errorf("WatchResources: subscriptionId is required")
	}
	if req.ClientSessionID == "" {
		return fmt.Errorf("WatchResources: clientSessionId is required")
	}
	channelName := "scout:resources:" + req.SubscriptionID

	// Descriptive log key — registry key is req.SubscriptionID alone.
	watchKey := fmt.Sprintf("resources:%s:%s:%s:%s:%s:%s", req.ClusterID, req.Namespace, req.ResourceType, req.LabelSelector, req.FieldSelector, req.SubscriptionID)
	fmt.Printf("[Backend] WatchResources starting for %s\n", watchKey)

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(req.SubscriptionID, req.ClientSessionID, "resources", cancel, done); err != nil {
		cancel()
		close(done)
		return fmt.Errorf("WatchResources: registry register failed: %w", err)
	}

	// Determine includeObject: default to true if not explicitly set and includeTableCells is false
	includeObject := req.IncludeObject
	if !req.IncludeTableCells && !req.IncludeObject {
		// Backward compatibility: if neither is set, include object by default
		includeObject = true
	}

	// IMPORTANT: Start goroutine immediately to avoid blocking Wails UI
	// The gRPC stream establishment can be slow and would freeze the frontend
	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(req.SubscriptionID)

		stream, err := b.watchClient.WatchResources(ctx, &scoutv1.WatchResourcesRequest{
			ClusterId:           req.ClusterID,
			Namespace:           req.Namespace,
			ResourceType:        req.ResourceType,
			LabelSelector:       req.LabelSelector, // Server-side label filtering
			FieldSelector:       req.FieldSelector, // Server-side field filtering
			IncludeBulkSync:     true,              // Include initial state sync
			IncludeTableCells:   req.IncludeTableCells,
			IncludeObject:       includeObject,
			BulkSyncIntervalMin: req.BulkSyncIntervalMin,
			PreferJsonEncoding:  true, // Avoid structpb.NewStruct overhead in table-only mode
		})
		if err != nil {
			// Emit error event to frontend via per-subscription channel (was "scout:resources:batch")
			if ctx.Err() == nil { // Only emit if not cancelled
				runtime.EventsEmit(b.wailsCtx, channelName, []ResourceEvent{{
					ClusterID:    req.ClusterID,
					EventType:    "ERROR",
					ResourceType: req.ResourceType,
					ErrorInfo: &ErrorInfo{
						Code:        "STREAM_ERROR",
						Message:     err.Error(),
						IsRetryable: true,
					},
				}})
			}
			fmt.Printf("[Backend] WatchResources stream error for %s: %v\n", watchKey, err)
			return
		}

		// G1 (recv goroutine): reads from gRPC stream, transforms, sends to channel
		eventCh := make(chan ResourceEvent, eventChannelSize)
		go func() {
			defer close(eventCh)
			for {
				event, err := stream.Recv()
				if err != nil {
					if ctx.Err() == nil {
						runtime.EventsEmit(b.wailsCtx, "scout:error", map[string]string{
							"source":  "resources",
							"message": err.Error(),
						})
					}
					return
				}
				// Log bulk sync lifecycle for diagnostics
				if et := event.EventType.String(); et == "BULK_SYNC_START" || et == "BULK_SYNC_END" {
					fmt.Printf("[Backend] %s for %s\n", et, watchKey)
				}
				// Unpack batch into N events at adapter boundary
				for _, re := range buildResourceEvents(req.ClusterID, req.ResourceType, event) {
					select {
					case eventCh <- re:
					case <-ctx.Done():
						return
					}
				}
			}
		}()

		// G0 (batcher): reads from channel, batches events, flushes via EventsEmit
		batch := make([]ResourceEvent, 0, maxBatchSize)
		var idleTimer *time.Timer
		var idleTimerCh <-chan time.Time // nil = blocks select forever
		var flushTimer *time.Timer
		var flushTimerCh <-chan time.Time // nil = blocks select forever

		// Trace: bulk sync timing diagnostics
		var trace bulkSyncTrace
		var pendingSummary bool

		flush := func() {
			if len(batch) == 0 {
				return
			}
			toSend := make([]ResourceEvent, len(batch))
			copy(toSend, batch)
			batchLen := len(toSend)
			batch = batch[:0]

			emitStart := time.Now()
			runtime.EventsEmit(b.wailsCtx, channelName, toSend)
			emitDur := time.Since(emitStart)

			// Trace: accumulate + per-batch log
			if trace.active {
				trace.flushCount++
				trace.emitTotalNs += emitDur.Nanoseconds()
				if emitDur.Nanoseconds() > trace.emitMaxNs {
					trace.emitMaxNs = emitDur.Nanoseconds()
				}
				if batchLen > trace.maxBatchLen {
					trace.maxBatchLen = batchLen
				}
				fmt.Printf("[Trace] flush #%d: events=%d, emit=%s, total_recv=%d\n",
					trace.flushCount, batchLen, emitDur, trace.dataEventCount)
			}

			// Print summary if BULK_SYNC_END was in this batch
			if pendingSummary {
				goTotal := time.Since(trace.startTime)
				recvWindow := trace.lastDataTime.Sub(trace.startTime)
				avgEmit := time.Duration(0)
				if trace.flushCount > 0 {
					avgEmit = time.Duration(trace.emitTotalNs / int64(trace.flushCount))
				}
				fmt.Printf("[Trace] ═══ GO BULK SYNC SUMMARY (%s) ═══\n", watchKey)
				fmt.Printf("[Trace] Data events: %d\n", trace.dataEventCount)
				fmt.Printf("[Trace] Recv window: %s (start → last data event)\n", recvWindow)
				fmt.Printf("[Trace] Flushes: %d, max batch: %d\n", trace.flushCount, trace.maxBatchLen)
				fmt.Printf("[Trace] EventsEmit: total=%s, avg=%s/flush, max=%s\n",
					time.Duration(trace.emitTotalNs), avgEmit, time.Duration(trace.emitMaxNs))
				fmt.Printf("[Trace] Go total: %s (BULK_SYNC_START → last EventsEmit)\n", goTotal)
				trace = bulkSyncTrace{}
				pendingSummary = false
			}

			if idleTimer != nil {
				idleTimer.Stop()
				idleTimerCh = nil
			}
			if flushTimer != nil {
				flushTimer.Stop()
				flushTimerCh = nil
			}
		}

		for {
			select {
			case ev, ok := <-eventCh:
				if !ok {
					flush()
					return
				}

				// Trace: track bulk sync lifecycle
				switch ev.EventType {
				case "BULK_SYNC_START":
					trace = bulkSyncTrace{active: true, startTime: time.Now()}
				case "BULK_SYNC_END":
					if trace.active {
						pendingSummary = true
					}
				default:
					if trace.active {
						trace.dataEventCount++
						trace.lastDataTime = time.Now()
					}
				}

				batch = append(batch, ev)

				// Idle timer: reset on each event
				if idleTimer != nil {
					idleTimer.Stop()
				}
				idleTimer = time.NewTimer(batchIdleTimeout)
				idleTimerCh = idleTimer.C

				// Flush timer: start only with first event in batch
				if len(batch) == 1 {
					flushTimer = time.NewTimer(batchFlushInterval)
					flushTimerCh = flushTimer.C
				}

				// Flush immediately when batch is full
				if len(batch) >= maxBatchSize {
					flush()
				}

			case <-idleTimerCh:
				flush()

			case <-flushTimerCh:
				flush()

			case <-ctx.Done():
				flush()
				return
			}
		}
	}()

	return nil
}

// buildResourceEvents transforms a gRPC ResourceUpdate into frontend ResourceEvent(s).
// When BatchMetrics is populated, returns N events (one per pod).
// Otherwise returns a single event using legacy usage_metrics path.
// Pure function -- no ScoutBackend dependencies, suitable for unit testing.
func buildResourceEvents(clusterID, resourceType string, event *scoutv1.ResourceUpdate) []ResourceEvent {
	// Fast path: batch metrics present
	if len(event.BatchMetrics) > 0 {
		events := make([]ResourceEvent, 0, len(event.BatchMetrics))
		for _, bm := range event.BatchMetrics {
			re := ResourceEvent{
				ClusterID:         clusterID,
				EventType:         event.EventType.String(),
				ResourceType:      resourceType,
				ResourceUID:       bm.ResourceUid,
				ResourceName:      bm.ResourceName,
				ResourceNamespace: bm.ResourceNamespace,
			}
			if bm.UsageMetrics != nil {
				re.Metrics = &ResourceMetrics{
					CPUUsage:    bm.UsageMetrics.CpuTotal,
					MemoryUsage: bm.UsageMetrics.MemoryTotal,
				}
				if len(bm.UsageMetrics.Containers) > 0 {
					containers := make([]ContainerUsageDTO, 0, len(bm.UsageMetrics.Containers))
					for _, c := range bm.UsageMetrics.Containers {
						containers = append(containers, ContainerUsageDTO{
							Name:   c.Name,
							CPU:    c.Cpu,
							Memory: c.Memory,
						})
					}
					re.Metrics.Containers = containers
				}
			}
			// Subscription status (same for all events in batch); the scope
			// travels on STATE_UPDATE only, not copied onto every pod's event
			if event.Metadata != nil {
				re.SubscriptionStatus = event.Metadata.Status.String()
			}
			events = append(events, re)
		}
		return events
	}

	// Legacy path: single event with usage_metrics (field 20)
	return []ResourceEvent{buildSingleResourceEvent(clusterID, resourceType, event)}
}

// buildSingleResourceEvent transforms a single gRPC ResourceUpdate into a frontend ResourceEvent.
// This is the legacy path used when batch_metrics is empty.
func buildSingleResourceEvent(clusterID, resourceType string, event *scoutv1.ResourceUpdate) ResourceEvent {
	var obj map[string]interface{}
	if event.Object != nil {
		obj = event.Object.AsMap()
	}

	re := ResourceEvent{
		ClusterID:    clusterID,
		EventType:    event.EventType.String(),
		ResourceType: resourceType,
		Object:       obj,
	}

	// Table Cells API fields
	re.ResourceUID = event.ResourceUid
	re.ResourceName = event.ResourceName
	re.ResourceNamespace = event.ResourceNamespace
	re.Cells = event.Cells

	// Table definition (TABLE_DEFINITION event)
	if event.TableDefinition != nil {
		cols := make([]PrinterColumn, 0, len(event.TableDefinition.Columns))
		for _, col := range event.TableDefinition.Columns {
			cols = append(cols, PrinterColumn{
				Name:        col.Name,
				Type:        col.Type,
				Format:      col.Format,
				Description: col.Description,
				Priority:    col.Priority,
			})
		}
		re.TableDefinition = &TableDefinition{Columns: cols}
	}

	// Metrics (METRICS_UPDATE events)
	if event.UsageMetrics != nil {
		re.Metrics = &ResourceMetrics{
			CPUUsage:    event.UsageMetrics.CpuTotal,
			MemoryUsage: event.UsageMetrics.MemoryTotal,
		}
		if len(event.UsageMetrics.Containers) > 0 {
			containers := make([]ContainerUsageDTO, 0, len(event.UsageMetrics.Containers))
			for _, c := range event.UsageMetrics.Containers {
				containers = append(containers, ContainerUsageDTO{
					Name:   c.Name,
					CPU:    c.Cpu,
					Memory: c.Memory,
				})
			}
			re.Metrics.Containers = containers
		}
	}

	// Structured data (table-only mode)
	// PreferJsonEncoding: Scout sends JSON bytes instead of protobuf Struct
	if len(event.StructuredDataJson) > 0 {
		var sd map[string]interface{}
		if err := json.Unmarshal(event.StructuredDataJson, &sd); err != nil {
			fmt.Printf("[Backend] Failed to parse StructuredDataJson: %v\n", err)
		} else {
			re.StructuredData = sd
		}
	} else if event.StructuredData != nil {
		re.StructuredData = event.StructuredData.AsMap()
	}

	// Creation timestamp (table-only mode)
	if event.CreationTimestamp != nil {
		re.CreationTimestamp = event.CreationTimestamp.AsTime().Format("2006-01-02T15:04:05Z")
	}

	// Error info (ERROR events)
	if event.ErrorInfo != nil {
		re.ErrorInfo = &ErrorInfo{
			Code:        event.ErrorInfo.Code.String(),
			Message:     event.ErrorInfo.Message,
			IsRetryable: event.ErrorInfo.IsRetryable,
		}
	}

	// Bulk sync info (BULK_SYNC_START, BULK_SYNC_END events)
	if event.BulkSyncInfo != nil {
		re.BulkSyncInfo = &BulkSyncInfo{
			TotalObjects:     event.BulkSyncInfo.TotalObjects,
			ProcessedObjects: event.BulkSyncInfo.ProcessedObjects,
			RemainingObjects: event.BulkSyncInfo.RemainingObjects,
			IsComplete:       event.BulkSyncInfo.IsComplete,
		}
		if event.BulkSyncInfo.StartedAt != nil {
			re.BulkSyncInfo.StartedAt = event.BulkSyncInfo.StartedAt.AsTime().Format("2006-01-02T15:04:05Z")
		}
	}

	// Subscription metadata (STATE_UPDATE events)
	applySubscriptionMetadata(&re, event.Metadata)

	return re
}

// StopWatchResources stops a specific resource watcher identified by subscriptionId.
// It delegates to b.subs.CancelBySubID — the registry
// goroutine's deferred RemoveOnExit handles map cleanup on natural exit.
func (b *ScoutBackend) StopWatchResources(req WatchResourcesRequest) {
	if req.SubscriptionID == "" {
		fmt.Printf("[Backend] StopWatchResources: ignoring call with empty subscriptionId (clusterId=%s, resourceType=%s)\n",
			req.ClusterID, req.ResourceType)
		return
	}
	fmt.Printf("[Backend] StopWatchResources for %s\n", req.SubscriptionID)
	b.subs.CancelBySubID(req.SubscriptionID)
}
