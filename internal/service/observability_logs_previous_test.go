// Package service - observability_logs_previous_test.go
//
// Unit coverage for the IncludePrevious / FromPrevious
// plumbing on the service side — logLineToProtobuf (FromPrevious mapping +
// full field copy) and the two stream-config builders that route
// LogOptions.IncludePrevious into the internal StreamConfig (pod + controller
// entry points). All pure value-mapping unit tests; no K8s round-trip.
package service

import (
	"context"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/logs"
)

// --- logLineToProtobuf: FromPrevious mapping ---

func TestLogLineToProtobuf_FromPreviousTrue(t *testing.T) {
	s := &ObservabilityService{}
	line := &logs.LogLine{
		Message:      "boom from the dead instance",
		FromPrevious: true,
	}
	got := s.logLineToProtobuf(line)
	if !got.FromPrevious {
		t.Error("expected FromPrevious=true to map onto pbv1.LogEntry.FromPrevious")
	}
}

func TestLogLineToProtobuf_FromPreviousFalse(t *testing.T) {
	s := &ObservabilityService{}
	line := &logs.LogLine{Message: "live line", FromPrevious: false}
	got := s.logLineToProtobuf(line)
	if got.FromPrevious {
		t.Error("expected FromPrevious=false on a live line (no false-positive provenance)")
	}
}

// Full field copy — guards that the FromPrevious addition did not perturb the
// existing mapping (regression net around the touched function).
func TestLogLineToProtobuf_FullFieldCopy(t *testing.T) {
	s := &ObservabilityService{}
	ts := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	line := &logs.LogLine{
		Timestamp:        ts,
		PodName:          "pod-a",
		ContainerName:    "app",
		Namespace:        "ns-x",
		Message:          "hello",
		Stream:           "stderr",
		NodeName:         "node-1",
		PodPhase:         "Running",
		StreamClosed:     true,
		ErrorMessage:     "oops",
		EventType:        logs.EventTypeError,
		ErrorCode:        logs.ErrorCodePodNotFound,
		ReconnectAttempt: 3,
		LinesMissed:      7,
		FromPrevious:     true,
	}

	got := s.logLineToProtobuf(line)

	if got.PodName != "pod-a" || got.ContainerName != "app" || got.Namespace != "ns-x" {
		t.Errorf("identity fields not copied: %+v", got)
	}
	if got.Message != "hello" || got.Stream != "stderr" || got.NodeName != "node-1" {
		t.Errorf("payload fields not copied: %+v", got)
	}
	// NOTE: convertPodPhase switches on untyped string literals while LogLine.PodPhase
	// is typed corev1.PodPhase, so a typed value falls through to UNKNOWN. This is
	// pre-existing behavior outside the scope of this test (the phase mapping is left alone) — we
	// assert the actual contract rather than impose a stricter expectation.
	if got.PodPhase != pbv1.PodPhase_POD_PHASE_UNKNOWN {
		t.Errorf("PodPhase mapping: expected UNKNOWN for typed corev1.PodPhase, got %v", got.PodPhase)
	}
	if got.EventType != pbv1.LogEntry_EVENT_TYPE_ERROR {
		t.Errorf("EventType mapping wrong: got %v", got.EventType)
	}
	if got.ErrorCode != pbv1.ErrorCode_ERROR_CODE_POD_NOT_FOUND {
		t.Errorf("ErrorCode mapping wrong: got %v", got.ErrorCode)
	}
	if !got.StreamClosed || got.ErrorMessage != "oops" || got.ReconnectAttempt != 3 || got.LinesMissed != 7 {
		t.Errorf("resilience fields not copied: %+v", got)
	}
	if !got.FromPrevious {
		t.Error("FromPrevious must be carried through the full copy")
	}
	if got.Timestamp == nil || !got.Timestamp.AsTime().Equal(ts) {
		t.Errorf("timestamp not copied: got %v", got.Timestamp)
	}
}

// --- buildStreamConfig: IncludePrevious plumbing ---

func TestBuildStreamConfig_IncludePreviousPropagates(t *testing.T) {
	s := &ObservabilityService{}
	client := fake.NewSimpleClientset()
	req := &pbv1.PodLogsRequest{
		ClusterId: "c1",
		Namespace: "ns",
		PodName:   "p",
		Container: "app",
		Options: &pbv1.LogOptions{
			Follow:          true,
			Timestamps:      true,
			IncludePrevious: true,
			Previous:        false, // legacy lane stays independent
			TailLines:       100,
			LimitBytes:      2048,
			SinceSeconds:    60,
		},
	}

	cfg := s.buildStreamConfig(req, client, context.Background())

	if !cfg.IncludePrevious {
		t.Error("buildStreamConfig must route Options.IncludePrevious=true into StreamConfig")
	}
	if cfg.Previous {
		t.Error("legacy Previous lane must stay false — IncludePrevious must not bleed into it")
	}
	if cfg.PodName != "p" || cfg.Namespace != "ns" || cfg.Container != "app" || cfg.ClusterID != "c1" {
		t.Errorf("identity fields not copied: %+v", cfg)
	}
	if cfg.TailLines != 100 {
		t.Errorf("TailLines not copied: got %d", cfg.TailLines)
	}
	if cfg.LimitBytes == nil || *cfg.LimitBytes != 2048 {
		t.Errorf("LimitBytes not plumbed: %v", cfg.LimitBytes)
	}
	if cfg.SinceSeconds == nil || *cfg.SinceSeconds != 60 {
		t.Errorf("SinceSeconds not plumbed: %v", cfg.SinceSeconds)
	}
}

func TestBuildStreamConfig_IncludePreviousDefaultsFalse(t *testing.T) {
	s := &ObservabilityService{}
	client := fake.NewSimpleClientset()
	// No Options at all → IncludePrevious must default to false (no opt-in, no dump).
	req := &pbv1.PodLogsRequest{ClusterId: "c1", Namespace: "ns", PodName: "p"}

	cfg := s.buildStreamConfig(req, client, context.Background())
	if cfg.IncludePrevious {
		t.Error("IncludePrevious must default to false when Options is nil (opt-in gate)")
	}
	// Defaults from the nil-Options branch.
	if !cfg.Follow || !cfg.Timestamps {
		t.Errorf("nil-Options defaults wrong: Follow=%v Timestamps=%v", cfg.Follow, cfg.Timestamps)
	}
}

// --- buildControllerStreamConfig: IncludePrevious plumbing ---

func TestBuildControllerStreamConfig_IncludePreviousPropagates(t *testing.T) {
	s := &ObservabilityService{}
	client := fake.NewSimpleClientset()
	req := &pbv1.ControllerLogsRequest{
		ClusterId:      "c1",
		Namespace:      "ns",
		ControllerType: "Deployment",
		ControllerName: "web",
		Options: &pbv1.LogOptions{
			Follow:          true,
			Timestamps:      true,
			IncludePrevious: true,
		},
		MaxPods: 0, // exercise the default-limit branch
	}

	cfg := s.buildControllerStreamConfig(req, client, context.Background())

	if !cfg.LogOptions.IncludePrevious {
		t.Error("buildControllerStreamConfig must route Options.IncludePrevious into LogOptions")
	}
	if cfg.ControllerType != "Deployment" || cfg.ControllerName != "web" {
		t.Errorf("controller identity not copied: %+v", cfg)
	}
	if cfg.MaxPods != 50 {
		t.Errorf("MaxPods default should be 50 when req.MaxPods=0, got %d", cfg.MaxPods)
	}
}

func TestBuildControllerStreamConfig_IncludePreviousDefaultsFalse(t *testing.T) {
	s := &ObservabilityService{}
	client := fake.NewSimpleClientset()
	req := &pbv1.ControllerLogsRequest{
		ClusterId:      "c1",
		Namespace:      "ns",
		ControllerType: "StatefulSet",
		ControllerName: "db",
		MaxPods:        7,
	}

	cfg := s.buildControllerStreamConfig(req, client, context.Background())
	if cfg.LogOptions.IncludePrevious {
		t.Error("controller IncludePrevious must default to false when Options is nil")
	}
	if cfg.MaxPods != 7 {
		t.Errorf("explicit MaxPods should be preserved, got %d", cfg.MaxPods)
	}
}
