package backend

import (
	"errors"
	"sync/atomic"
	"testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestCloseExecSessionClosesBeforeCancellingWatch(t *testing.T) {
	var cancelled atomic.Bool
	mock := &mockSessionClient{
		closeExecSessionFn: func() (*scoutv1.CloseExecSessionResponse, error) {
			if cancelled.Load() {
				t.Error("output watch was cancelled before backend Close")
			}
			return &scoutv1.CloseExecSessionResponse{Success: true}, nil
		},
	}
	backend := newTestBackend(mock)
	backend.subs = newSubscriptionRegistry()
	if err := backend.subs.Register("exec:session-1", "client-1", "exec", func() {
		cancelled.Store(true)
	}, make(chan struct{})); err != nil {
		t.Fatal(err)
	}

	resp := backend.CloseExecSession("session-1")
	if !resp.Success {
		t.Fatalf("CloseExecSession failed: %s", resp.Message)
	}
	if !cancelled.Load() {
		t.Fatal("output watch was not cancelled after backend Close")
	}
}

func TestCloseExecSessionCancelsWatchAfterBackendFailure(t *testing.T) {
	var cancelled atomic.Bool
	mock := &mockSessionClient{
		closeExecSessionFn: func() (*scoutv1.CloseExecSessionResponse, error) {
			if cancelled.Load() {
				t.Error("output watch was cancelled before backend Close")
			}
			return nil, errors.New("transport unavailable")
		},
	}
	backend := newTestBackend(mock)
	backend.subs = newSubscriptionRegistry()
	if err := backend.subs.Register("exec:session-1", "client-1", "exec", func() {
		cancelled.Store(true)
	}, make(chan struct{})); err != nil {
		t.Fatal(err)
	}

	resp := backend.CloseExecSession("session-1")
	if resp.Success || !cancelled.Load() {
		t.Fatalf("failure must still cancel watch: response=%+v cancelled=%t", resp, cancelled.Load())
	}
}
