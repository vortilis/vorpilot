// Package types - Shared types to avoid circular imports
package types

import (
	"sync"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ResourceEvent represents a Kubernetes resource change event
type ResourceEvent struct {
	Type      string    // ADDED, MODIFIED, DELETED, METRICS_DEGRADED, METRICS_RESTORED
	Object    any       // Kubernetes object
	OldObject any       // Previous version of the object (for MODIFIED)
	Timestamp time.Time // Event time
	IsBulk    bool      // true if the event is from bulk sync, false for a live event

	// TransitionApplied marks events whose filter-exit/filter-entry
	// transition (applyMatchTransition) has ALREADY been computed at the
	// enqueue site (live OnUpdate path in manager_event_handler.go,
	// bulk processChunk, HybridBuffer push).
	//
	// A registration's replay whose check would decode the object is buffered
	// with this flag unset: the HybridBuffer drain and sendReplay
	// apply the transition on the object they decode to send it.
	//
	// processSubscriptionEvent (event-loop dequeue) skips a second
	// applyMatchTransition call when this flag is set, preventing duplicate
	// synthesis attempts that would (a) drop synthetic DELETED events because
	// sentObjects has already been mutated by the enqueue-site bookkeeping,
	// and (b) cost a redundant filter evaluation per live event.
	//
	// BroadcastEvent / enricher synthetic updates leave this false (they only
	// pre-check filters.MatchesEvent at enqueue, no transition), so dequeue-
	// site filtering still applies on those paths.
	TransitionApplied bool

	// PrebuiltUpdate contains pre-serialized ResourceUpdate for direct sending.
	// Used by METRICS_DEGRADED and METRICS_RESTORED events, which bypass normal event processing.
	// These events are routed through eventChannel → HybridBuffer for backpressure,
	// then sent directly via SafeSendMsg without additional conversion.
	// NOT used for METRICS_UPDATE: its RecordSent must follow a successful send.
	PrebuiltUpdate *pbv1.ResourceUpdate

	// SourceGeneration is the source binding an informer event came from:
	// after a subscription moves to another informer, events of
	// the previous one still in flight are dropped. 0 — not from an informer
	// handler (enrichment, control events), never dropped for it.
	SourceGeneration uint64
}

// SubscriptionStats represents statistics for resource subscriptions
type SubscriptionStats struct {
	EventsSent        int64
	EventsDropped     int64
	ErrorsCount       int64
	LastEventTime     time.Time
	LastHeartbeatTime time.Time
	AverageLatencyMs  float64
	sequenceNumber    int64
	// Metrics for chunked bulk sync
	BulkSyncChunksTotal   int64
	BulkSyncObjectsTotal  int64
	BulkSyncDurationMs    int64
	BulkSyncLastChunkSize int
	mutex                 sync.RWMutex
}

// UpdateStats updates the statistics.
func (s *SubscriptionStats) UpdateStats(eventsSent, eventsDropped, errorsCount int64, latency time.Duration) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.EventsSent += eventsSent
	s.EventsDropped += eventsDropped
	s.ErrorsCount += errorsCount
	s.LastEventTime = time.Now()

	// Update the average latency (simple exponential smoothing)
	if s.AverageLatencyMs == 0 {
		s.AverageLatencyMs = float64(latency.Nanoseconds()) / 1e6
	} else {
		alpha := 0.1
		s.AverageLatencyMs = (1-alpha)*s.AverageLatencyMs + alpha*(float64(latency.Nanoseconds())/1e6)
	}
}

// GetStats returns a snapshot of the statistics.
func (s *SubscriptionStats) GetStats() SubscriptionStats {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	return SubscriptionStats{
		EventsSent:            s.EventsSent,
		EventsDropped:         s.EventsDropped,
		ErrorsCount:           s.ErrorsCount,
		LastEventTime:         s.LastEventTime,
		LastHeartbeatTime:     s.LastHeartbeatTime,
		AverageLatencyMs:      s.AverageLatencyMs,
		sequenceNumber:        s.sequenceNumber,
		BulkSyncChunksTotal:   s.BulkSyncChunksTotal,
		BulkSyncObjectsTotal:  s.BulkSyncObjectsTotal,
		BulkSyncDurationMs:    s.BulkSyncDurationMs,
		BulkSyncLastChunkSize: s.BulkSyncLastChunkSize,
	}
}

// UpdateBulkSyncStats updates the bulk sync metrics.
func (s *SubscriptionStats) UpdateBulkSyncStats(chunksTotal, objectsTotal int64, durationMs int64, lastChunkSize int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.BulkSyncChunksTotal += chunksTotal
	s.BulkSyncObjectsTotal += objectsTotal
	s.BulkSyncDurationMs = durationMs
	s.BulkSyncLastChunkSize = lastChunkSize
}

// GetSequenceNumber increments the sequence number and returns it.
func (s *SubscriptionStats) GetSequenceNumber() int64 {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.sequenceNumber++
	return s.sequenceNumber
}

// IncrementEventsSent increments the sent-events counter by 1 and updates LastEventTime.
// Thread-safe: guarded by the mutex.
func (s *SubscriptionStats) IncrementEventsSent() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.EventsSent++
	s.LastEventTime = time.Now()
}

// IncrementErrorsCount increments the error counter by 1.
// Thread-safe: guarded by the mutex.
func (s *SubscriptionStats) IncrementErrorsCount() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.ErrorsCount++
}

// IncrementEventsDropped increments the dropped-events counter by 1.
// Thread-safe: guarded by the mutex (consistent with IncrementEventsSent, IncrementErrorsCount).
func (s *SubscriptionStats) IncrementEventsDropped() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.EventsDropped++
}

// GetEventsDropped returns the current value of the dropped-events counter.
// Thread-safe: reads under the mutex.
func (s *SubscriptionStats) GetEventsDropped() int64 {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.EventsDropped
}

// RecordHeartbeatSent increments the events counter by 1 and updates LastHeartbeatTime.
// Thread-safe: guarded by the mutex.
func (s *SubscriptionStats) RecordHeartbeatSent() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.EventsSent++
	s.LastHeartbeatTime = time.Now()
}

// ToStatsData converts SubscriptionStats to StatsData for backward compatibility
func (s *SubscriptionStats) ToStatsData() StatsData {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	return StatsData{
		EventsSent:            s.EventsSent,
		EventsDropped:         s.EventsDropped,
		ErrorsCount:           s.ErrorsCount,
		LastEventTime:         s.LastEventTime,
		LastHeartbeatTime:     s.LastHeartbeatTime,
		AverageLatencyMs:      s.AverageLatencyMs,
		SequenceNumber:        s.sequenceNumber,
		BulkSyncChunksTotal:   s.BulkSyncChunksTotal,
		BulkSyncObjectsTotal:  s.BulkSyncObjectsTotal,
		BulkSyncDurationMs:    s.BulkSyncDurationMs,
		BulkSyncLastChunkSize: s.BulkSyncLastChunkSize,
	}
}

// StatsData represents a snapshot of subscription statistics for API responses
type StatsData struct {
	EventsSent        int64
	EventsDropped     int64
	ErrorsCount       int64
	LastEventTime     time.Time
	LastHeartbeatTime time.Time
	AverageLatencyMs  float64
	SequenceNumber    int64
	// Metrics for chunked bulk sync
	BulkSyncChunksTotal   int64
	BulkSyncObjectsTotal  int64
	BulkSyncDurationMs    int64
	BulkSyncLastChunkSize int
}

// BulkSyncPhaseMetrics represents metrics for two-phase event handling during bulk sync
type BulkSyncPhaseMetrics struct {
	// Events during the bulk sync phase
	BufferedEventsCount int64 // How many events were buffered during bulk
	BufferedAdded       int64 // ADDED in the buffer
	BufferedModified    int64 // MODIFIED in the buffer
	BufferedDeleted     int64 // DELETED in the buffer

	// Events after bulk sync
	DeferredEventsSent int64 // Sent from the buffer after bulk
	DeduplicatedEvents int64 // Filtered out as duplicates (relist protection)

	// Timing metrics
	BulkSyncStartTime        time.Time     // Start of bulk sync
	BulkSyncEndTime          time.Time     // End of bulk sync
	BulkSyncDuration         time.Duration // Duration of the bulk sync phase
	BufferProcessingStart    time.Time     // Start of buffer processing
	BufferProcessingEnd      time.Time     // End of buffer processing
	BufferProcessingDuration time.Duration // Buffer processing time after bulk

	// Health check metrics
	MaxBufferSize         int64   // Peak buffer fill
	BufferCapacity        int64   // Buffer capacity
	MaxBufferUsagePercent float64 // Peak buffer usage (%)

	// Prepopulate metrics (protection from a fast relist)
	PrepopulateObjectsCount int64         // How many objects were prepopulated from the cache
	PrepopulateDuration     time.Duration // Prepopulate duration
	PrepopulateRVMismatches int64         // How many objects had a different RV between prepopulate and bulk sync
}
