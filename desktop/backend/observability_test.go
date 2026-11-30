// observability_test.go — coverage for log + event Watch methods.
//
// What this file tests:
//   - Watch{Pod,Controller}Logs + Watch{Namespace,Resource}Events surface
//     missing subscriptionId / clientSessionId as explicit errors (input validation).
//   - StopWatch{Pod,Controller,Namespace,Resource}{Logs,Events} delegate to the
//     subscription registry and are no-ops on unknown subIDs.
//
// What this file deliberately does NOT test:
//   - The full Watch goroutine lifecycle (depends on a live observabilityClient
//     stub which would need extensive scoutv1 mocking — out of scope for this
//     unit-test layer). End-to-end coverage of the goroutine lifecycle lives in
//     the Wails frontend adapter tests (wails-sessions.test.ts) where the
//     gRPC client is mocked at the JS boundary.
package backend

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestLogWatchOptionsCarryTimeoutAndNanosecondResume(t *testing.T) {
	const since = "2026-09-28T18:00:00.123456789Z"
	for name, options := range map[string]*scoutv1.LogOptions{
		"pod":        podLogOptions(WatchPodLogsRequest{TimeoutSeconds: 7, SinceTime: since}),
		"controller": controllerLogOptions(WatchControllerLogsRequest{TimeoutSeconds: 7, SinceTime: since}),
	} {
		if options.TimeoutSeconds != 7 || options.SinceTime == nil || options.SinceTime.AsTime().Nanosecond() != 123456789 {
			t.Errorf("%s options lost timeout or nanosecond resume: %#v", name, options)
		}
	}
}

func TestLogWatchEndPayloadClassifiesEOFAndRPCError(t *testing.T) {
	if got := logWatchEndPayload(io.EOF); got["closed"] != true {
		t.Fatalf("EOF payload not marked closed: %#v", got)
	}
	if got := logWatchEndPayload(status.Error(codes.PermissionDenied, "forbidden")); got["closed"] != false || got["code"] != "PermissionDenied" {
		t.Fatalf("permission payload not classified: %#v", got)
	}
}

func TestMapLogEntryPreservesNanosecondTimestamp(t *testing.T) {
	stamp := time.Date(2026, 9, 28, 18, 0, 0, 123456789, time.UTC)
	entry := mapLogEntry(&scoutv1.LogEntry{Timestamp: timestamppb.New(stamp)})
	if entry.Timestamp != "2026-09-28T18:00:00.123456789Z" {
		t.Fatalf("nanosecond timestamp truncated: %q", entry.Timestamp)
	}
}

// newScoutBackendForTests builds a minimal ScoutBackend wired with a fresh
// subscription registry. The gRPC client fields stay nil — callers must not
// invoke methods that need them.
func newScoutBackendForTests() *ScoutBackend {
	ctx, cancel := context.WithCancel(context.Background())
	return &ScoutBackend{
		serverCtx:    ctx,
		serverCancel: cancel,
		subs:         newSubscriptionRegistry(),
	}
}

func TestMapEventEntryToFrontendPreservesStreamType(t *testing.T) {
	tests := []struct {
		proto scoutv1.EventEntry_StreamEventType
		want  string
	}{
		{scoutv1.EventEntry_STREAM_EVENT_TYPE_EVENT, "EVENT"},
		{scoutv1.EventEntry_STREAM_EVENT_TYPE_ERROR, "ERROR"},
		{scoutv1.EventEntry_STREAM_EVENT_TYPE_RECONNECTED, "RECONNECTED"},
		{scoutv1.EventEntry_STREAM_EVENT_TYPE_UNSPECIFIED, "UNSPECIFIED"},
	}
	for _, tt := range tests {
		got := mapEventEntryToFrontend(&scoutv1.EventEntry{StreamEventType: tt.proto})
		if got.StreamEventType != tt.want {
			t.Errorf("stream type %v: got %q, want %q", tt.proto, got.StreamEventType, tt.want)
		}
	}
}

// ============================================================
// WatchPodLogs — input validation
// ============================================================

func TestWatchPodLogs_EmptySubID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchPodLogs(WatchPodLogsRequest{
		ClusterID:       "c1",
		Namespace:       "default",
		PodName:         "p1",
		ClientSessionID: "client-1",
	})
	if err == nil {
		t.Fatal("expected error for empty subscriptionId")
	}
}

func TestWatchPodLogs_EmptyClientSessionID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchPodLogs(WatchPodLogsRequest{
		ClusterID:      "c1",
		Namespace:      "default",
		PodName:        "p1",
		SubscriptionID: "sub-1",
	})
	if err == nil {
		t.Fatal("expected error for empty clientSessionId")
	}
}

// ============================================================
// StopWatchPodLogs — registry delegation
// ============================================================

func TestStopWatchPodLogs_CancelsExactSub(t *testing.T) {
	b := newScoutBackendForTests()
	var cancelledA, cancelledB atomic.Bool
	// Register two podlogs subs directly (bypass WatchPodLogs goroutine path).
	_ = b.subs.Register("sub-A", "client-1", "podlogs", fakeCancel(&cancelledA), make(chan struct{}))
	_ = b.subs.Register("sub-B", "client-1", "podlogs", fakeCancel(&cancelledB), make(chan struct{}))

	b.StopWatchPodLogs("sub-A")

	if !cancelledA.Load() {
		t.Fatal("expected sub-A to be cancelled")
	}
	if cancelledB.Load() {
		t.Fatal("sub-B should not be cancelled (StopWatch is subId-scoped)")
	}
}

func TestStopWatchPodLogs_UnknownSub_NoOp(t *testing.T) {
	b := newScoutBackendForTests()
	// No subs registered; this MUST be a silent no-op (no panic, no error).
	b.StopWatchPodLogs("does-not-exist")
	if got := b.subs.cCancel.Load(); got != 0 {
		t.Fatalf("expected cCancel=0 on no-op, got %d", got)
	}
}

// ============================================================
// WatchControllerLogs — input validation
// ============================================================

func TestWatchControllerLogs_EmptySubID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchControllerLogs(WatchControllerLogsRequest{
		ClusterID:       "c1",
		Namespace:       "default",
		ControllerType:  "Deployment",
		ControllerName:  "nginx",
		ClientSessionID: "client-1",
	})
	if err == nil {
		t.Fatal("expected error for empty subscriptionId")
	}
}

func TestWatchControllerLogs_EmptyClientSessionID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchControllerLogs(WatchControllerLogsRequest{
		ClusterID:      "c1",
		Namespace:      "default",
		ControllerType: "Deployment",
		ControllerName: "nginx",
		SubscriptionID: "sub-1",
	})
	if err == nil {
		t.Fatal("expected error for empty clientSessionId")
	}
}

// ============================================================
// StopWatchControllerLogs — registry delegation
// ============================================================

func TestStopWatchControllerLogs_CancelsExactSub(t *testing.T) {
	b := newScoutBackendForTests()
	var cancelledA, cancelledB atomic.Bool
	_ = b.subs.Register("ctrl-A", "client-1", "controllerlogs", fakeCancel(&cancelledA), make(chan struct{}))
	_ = b.subs.Register("ctrl-B", "client-1", "controllerlogs", fakeCancel(&cancelledB), make(chan struct{}))

	b.StopWatchControllerLogs("ctrl-A")

	if !cancelledA.Load() {
		t.Fatal("expected ctrl-A to be cancelled")
	}
	if cancelledB.Load() {
		t.Fatal("ctrl-B should not be cancelled (StopWatch is subId-scoped)")
	}
}

func TestStopWatchControllerLogs_UnknownSub_NoOp(t *testing.T) {
	b := newScoutBackendForTests()
	b.StopWatchControllerLogs("does-not-exist")
	if got := b.subs.cCancel.Load(); got != 0 {
		t.Fatalf("expected cCancel=0 on no-op, got %d", got)
	}
}

// ============================================================
// WatchNamespaceEvents — input validation
// ============================================================

func TestWatchNamespaceEvents_EmptySubID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchNamespaceEvents(WatchNamespaceEventsRequest{
		ClusterID:       "c1",
		Namespace:       "default",
		ClientSessionID: "client-1",
	})
	if err == nil {
		t.Fatal("expected error for empty subscriptionId")
	}
}

func TestWatchNamespaceEvents_EmptyClientSessionID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchNamespaceEvents(WatchNamespaceEventsRequest{
		ClusterID:      "c1",
		Namespace:      "default",
		SubscriptionID: "sub-1",
	})
	if err == nil {
		t.Fatal("expected error for empty clientSessionId")
	}
}

// ============================================================
// StopWatchNamespaceEvents — registry delegation
// ============================================================

func TestStopWatchNamespaceEvents_CancelsExactSub(t *testing.T) {
	b := newScoutBackendForTests()
	var cancelledA, cancelledB atomic.Bool
	_ = b.subs.Register("ns-A", "client-1", "namespace-events", fakeCancel(&cancelledA), make(chan struct{}))
	_ = b.subs.Register("ns-B", "client-1", "namespace-events", fakeCancel(&cancelledB), make(chan struct{}))

	b.StopWatchNamespaceEvents("ns-A")

	if !cancelledA.Load() {
		t.Fatal("expected ns-A to be cancelled")
	}
	if cancelledB.Load() {
		t.Fatal("ns-B should not be cancelled (StopWatch is subId-scoped)")
	}
}

func TestStopWatchNamespaceEvents_UnknownSub_NoOp(t *testing.T) {
	b := newScoutBackendForTests()
	b.StopWatchNamespaceEvents("does-not-exist")
	if got := b.subs.cCancel.Load(); got != 0 {
		t.Fatalf("expected cCancel=0 on no-op, got %d", got)
	}
}

// ============================================================
// WatchResourceEvents — input validation
// ============================================================

func TestWatchResourceEvents_EmptySubID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchResourceEvents(WatchResourceEventsRequest{
		ClusterID:       "c1",
		Namespace:       "default",
		Kind:            "Pod",
		Name:            "p1",
		ClientSessionID: "client-1",
	})
	if err == nil {
		t.Fatal("expected error for empty subscriptionId")
	}
}

func TestWatchResourceEvents_EmptyClientSessionID_ReturnsError(t *testing.T) {
	b := newScoutBackendForTests()
	err := b.WatchResourceEvents(WatchResourceEventsRequest{
		ClusterID:      "c1",
		Namespace:      "default",
		Kind:           "Pod",
		Name:           "p1",
		SubscriptionID: "sub-1",
	})
	if err == nil {
		t.Fatal("expected error for empty clientSessionId")
	}
}

// ============================================================
// StopWatchResourceEvents — registry delegation
// ============================================================

func TestStopWatchResourceEvents_CancelsExactSub(t *testing.T) {
	b := newScoutBackendForTests()
	var cancelledA, cancelledB atomic.Bool
	_ = b.subs.Register("res-A", "client-1", "resource-events", fakeCancel(&cancelledA), make(chan struct{}))
	_ = b.subs.Register("res-B", "client-1", "resource-events", fakeCancel(&cancelledB), make(chan struct{}))

	b.StopWatchResourceEvents("res-A")

	if !cancelledA.Load() {
		t.Fatal("expected res-A to be cancelled")
	}
	if cancelledB.Load() {
		t.Fatal("res-B should not be cancelled (StopWatch is subId-scoped)")
	}
}

func TestStopWatchResourceEvents_UnknownSub_NoOp(t *testing.T) {
	b := newScoutBackendForTests()
	b.StopWatchResourceEvents("does-not-exist")
	if got := b.subs.cCancel.Load(); got != 0 {
		t.Fatalf("expected cCancel=0 on no-op, got %d", got)
	}
}

// ============================================================
// mapLogEntry — FromPrevious parity (web half = grpcWeb-mappers-sessions)
// ============================================================

// TestMapLogEntryMapsFromPrevious guards the Go half of the proto→frontend
// mapper-parity pair: a scout LogEntry with FromPrevious=true must surface
// FromPrevious=true on the frontend struct so the per-line previous marker
// renders on the Desktop (Wails) deployment.
func TestMapLogEntryMapsFromPrevious(t *testing.T) {
	out := mapLogEntry(&scoutv1.LogEntry{Message: "x", FromPrevious: true})
	if !out.FromPrevious {
		t.Fatalf("expected FromPrevious=true, got false")
	}
}
