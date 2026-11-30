// Package session — portforward_lastactivity_test.go
//
// Unit tests for PortForwardSession.LastActivity
// and IsReapEligible.
package session

import (
	"context"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

func newTestPFSession(t *testing.T) *PortForwardSession {
	t.Helper()
	ctx := context.Background()
	cfg := &PortForwardConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		PodPort:     80,
		LocalPort:   8080,
		Mode:        ModeEmbedded,
		Clientset:   fake.NewSimpleClientset(),
		RestConfig:  &rest.Config{Host: "https://localhost:6443"},
		Context:     ctx,
	}
	s, err := NewPortForwardSession(ctx, cfg)
	if err != nil {
		t.Fatalf("NewPortForwardSession: %v", err)
	}
	return s
}

// TestPortForwardSession_LastActivity_FreshSession verifies a new session with
// no successful connections returns createdAt (never zero time).
func TestPortForwardSession_LastActivity_FreshSession(t *testing.T) {
	s := newTestPFSession(t)

	la := s.LastActivity()
	if la.IsZero() {
		t.Fatal("LastActivity must never return zero time")
	}
	if !la.Equal(s.createdAt) {
		t.Fatalf("expected LastActivity=createdAt=%v, got %v", s.createdAt, la)
	}
}

// TestPortForwardSession_LastActivity_AfterSuccessfulConn verifies that when
// lastSuccessfulConn is set (and is after createdAt) LastActivity returns it.
func TestPortForwardSession_LastActivity_AfterSuccessfulConn(t *testing.T) {
	s := newTestPFSession(t)

	// Simulate a successful connection completed just now.
	nowPlus := time.Now().Add(50 * time.Millisecond)
	s.healthMu.Lock()
	s.lastSuccessfulConn = nowPlus
	s.healthMu.Unlock()

	la := s.LastActivity()
	if !la.Equal(nowPlus) {
		t.Fatalf("expected LastActivity=%v, got %v", nowPlus, la)
	}
}

// TestPortForwardSession_LastActivity_BeforeCreated verifies that if
// lastSuccessfulConn somehow sits before createdAt (pathological), we floor
// to createdAt (never regress).
func TestPortForwardSession_LastActivity_BeforeCreated(t *testing.T) {
	s := newTestPFSession(t)

	s.healthMu.Lock()
	s.lastSuccessfulConn = s.createdAt.Add(-1 * time.Hour)
	s.healthMu.Unlock()

	la := s.LastActivity()
	if !la.Equal(s.createdAt) {
		t.Fatalf("expected LastActivity to floor to createdAt=%v, got %v", s.createdAt, la)
	}
}

// TestPortForwardSession_IsReapEligible_Table exercises the
// idle-AND-probe-grace composition rules.
func TestPortForwardSession_IsReapEligible_Table(t *testing.T) {
	type tc struct {
		name              string
		lastActivityAgo   time.Duration // how long ago was the last activity
		consecutiveProbes int64
		idleTTL           time.Duration
		graceProbes       int64
		want              bool
	}
	cases := []tc{
		{
			name:              "fresh session — not idle",
			lastActivityAgo:   1 * time.Millisecond,
			consecutiveProbes: 0,
			idleTTL:           1 * time.Hour,
			graceProbes:       3,
			want:              false,
		},
		{
			name:              "idle but probes healthy — not reaped",
			lastActivityAgo:   2 * time.Hour,
			consecutiveProbes: 0,
			idleTTL:           1 * time.Hour,
			graceProbes:       3,
			want:              false,
		},
		{
			name:              "idle AND probes exceeded — reaped",
			lastActivityAgo:   2 * time.Hour,
			consecutiveProbes: 3,
			idleTTL:           1 * time.Hour,
			graceProbes:       3,
			want:              true,
		},
		{
			name:              "idle, graceProbes=0 (gate disabled) — reaped",
			lastActivityAgo:   2 * time.Hour,
			consecutiveProbes: 0,
			idleTTL:           1 * time.Hour,
			graceProbes:       0,
			want:              true,
		},
		{
			name:              "not-quite idle (< TTL) — not reaped",
			lastActivityAgo:   59 * time.Minute,
			consecutiveProbes: 10,
			idleTTL:           1 * time.Hour,
			graceProbes:       3,
			want:              false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestPFSession(t)
			// Backdate createdAt so LastActivity reflects c.lastActivityAgo.
			s.createdAt = time.Now().Add(-c.lastActivityAgo)
			// consecutiveProbes is a raw atomic on the struct.
			s.consecutiveProbeErrors = c.consecutiveProbes

			got := s.IsReapEligible(c.idleTTL, c.graceProbes)
			if got != c.want {
				t.Fatalf("IsReapEligible(%v, %d) = %v, want %v",
					c.idleTTL, c.graceProbes, got, c.want)
			}
		})
	}
}

// TestPortForwardSession_ConsecutiveProbeErrors_AtomicRead verifies the getter
// returns the current atomic value.
func TestPortForwardSession_ConsecutiveProbeErrors_AtomicRead(t *testing.T) {
	s := newTestPFSession(t)
	if got := s.ConsecutiveProbeErrors(); got != 0 {
		t.Fatalf("fresh session should have 0 consecutive errors, got %d", got)
	}
	s.consecutiveProbeErrors = 7
	if got := s.ConsecutiveProbeErrors(); got != 7 {
		t.Fatalf("expected 7, got %d", got)
	}
}
