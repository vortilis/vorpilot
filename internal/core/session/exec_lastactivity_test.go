// Package session — exec_lastactivity_test.go
//
// Unit tests for ExecSession.LastActivity.
package session

import (
	"context"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

// newTestExecSession constructs an ExecSession suitable for non-K8s unit
// tests (SkipExecutorSetup=true).
func newTestExecSession(t *testing.T) *ExecSession {
	t.Helper()
	ctx := context.Background()
	cfg := &ExecConfig{
		ClusterName:       "test-cluster",
		Namespace:         "default",
		PodName:           "test-pod",
		Container:         "c",
		Command:           []string{"/bin/sh"},
		Clientset:         fake.NewSimpleClientset(),
		RestConfig:        &rest.Config{Host: "https://localhost:6443"},
		Context:           ctx,
		SkipExecutorSetup: true,
	}
	s, err := NewExecSession(ctx, cfg)
	if err != nil {
		t.Fatalf("NewExecSession: %v", err)
	}
	return s
}

// TestExecSession_LastActivity_StartsAtCreated verifies that a fresh session
// with no activity returns createdAt (never zero time).
func TestExecSession_LastActivity_StartsAtCreated(t *testing.T) {
	s := newTestExecSession(t)
	la := s.LastActivity()
	if !la.Equal(s.createdAt) {
		t.Fatalf("expected LastActivity=%v (createdAt), got %v", s.createdAt, la)
	}
	if la.IsZero() {
		t.Fatalf("LastActivity must never return zero time, got %v", la)
	}
}

// TestExecSession_LastActivity_UpdatedBySendInput verifies that a successful
// SendInput touches the activity timestamp.
func TestExecSession_LastActivity_UpdatedBySendInput(t *testing.T) {
	s := newTestExecSession(t)
	// Mark session active so SendInput does not early-return.
	s.active.Store(true)

	before := s.LastActivity()
	time.Sleep(2 * time.Millisecond)

	// Write to stdin pipe. Drain the reader in parallel so Write doesn't
	// block on a full pipe.
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 64)
		_, _ = s.stdinReader.Read(buf)
	}()

	if err := s.SendInput([]byte("x")); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	<-done

	after := s.LastActivity()
	if !after.After(before) {
		t.Fatalf("expected LastActivity to advance after SendInput: before=%v after=%v", before, after)
	}
}

// TestExecSession_LastActivity_UpdatedBySendOutput verifies that a successful
// sendOutput channel write touches the activity timestamp.
func TestExecSession_LastActivity_UpdatedBySendOutput(t *testing.T) {
	s := newTestExecSession(t)

	before := s.LastActivity()
	time.Sleep(2 * time.Millisecond)

	// Drain in parallel so sendOutput does not block.
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-s.OutputChan()
	}()

	s.sendOutput(&ExecOutputMessage{Type: ExecOutputStdout, Data: []byte("hi")})
	<-done

	after := s.LastActivity()
	if !after.After(before) {
		t.Fatalf("expected LastActivity to advance after sendOutput: before=%v after=%v", before, after)
	}
}

// TestExecSession_LastActivity_CtxDoneDoesNotTouch verifies that cancelled
// ctx path in sendOutput does NOT touch activity (drops the message).
func TestExecSession_LastActivity_CtxDoneDoesNotTouch(t *testing.T) {
	s := newTestExecSession(t)

	// Cancel the session context so sendOutput takes the ctx.Done() branch.
	s.cancelFunc()

	before := s.LastActivity()
	time.Sleep(2 * time.Millisecond)

	// outputChan is buffered (100), so in principle the select could prefer
	// the send case. To deterministically force the ctx-done branch we need
	// to fill the buffer first.
	for i := 0; i < cap(s.outputChan); i++ {
		s.outputChan <- &ExecOutputMessage{Type: ExecOutputStdout, Data: []byte("x")}
	}

	s.sendOutput(&ExecOutputMessage{Type: ExecOutputStdout, Data: []byte("dropped")})

	after := s.LastActivity()
	if !after.Equal(before) {
		t.Fatalf("expected LastActivity unchanged when ctx is done (buffer full), before=%v after=%v", before, after)
	}
}
