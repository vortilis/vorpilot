package session

import (
	"context"
	"testing"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

// TestSessionManager_Integration_ExecSession checks behavior with real ExecSessions
func TestSessionManager_Integration_ExecSession(t *testing.T) {
	sm := NewSessionManager()
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	// Create a real exec session
	cfg := &ExecConfig{
		ClusterName:       "test-cluster",
		Namespace:         "default",
		PodName:           "test-pod",
		Command:           []string{"/bin/sh"},
		Clientset:         fakeClient,
		RestConfig:        restConfig,
		SkipExecutorSetup: true, // Skip SPDY setup for tests
	}

	execSession, err := NewExecSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Failed to create exec session: %v", err)
	}

	// Register
	err = sm.Register(execSession)
	if err != nil {
		t.Fatalf("Failed to register exec session: %v", err)
	}

	// FindExec
	found, err := sm.FindExec(execSession.ID())
	if err != nil {
		t.Fatalf("FindExec failed: %v", err)
	}
	if found == nil {
		t.Fatal("Expected to find exec session, got nil")
	}
	if found.ID() != execSession.ID() {
		t.Errorf("Expected session ID '%s', got '%s'", execSession.ID(), found.ID())
	}

	// ListExecSessions
	execSessions := sm.ListExecSessions()
	if len(execSessions) != 1 {
		t.Errorf("Expected 1 exec session, got %d", len(execSessions))
	}

	// Cleanup
	err = sm.Unregister(execSession.ID())
	if err != nil {
		t.Fatalf("Failed to unregister exec session: %v", err)
	}

	if sm.Count() != 0 {
		t.Errorf("Expected 0 sessions after unregister, got %d", sm.Count())
	}
}

// TestSessionManager_Integration_MixedSessions checks behavior with mixed session types
func TestSessionManager_Integration_MixedSessions(t *testing.T) {
	sm := NewSessionManager()
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	// Create an exec session
	execCfg := &ExecConfig{
		ClusterName:       "test-cluster",
		Namespace:         "default",
		PodName:           "test-pod",
		Command:           []string{"/bin/sh"},
		Clientset:         fakeClient,
		RestConfig:        restConfig,
		SkipExecutorSetup: true,
	}

	execSession, err := NewExecSession(ctx, execCfg)
	if err != nil {
		t.Fatalf("Failed to create exec session: %v", err)
	}

	// Create a port-forward session
	pfCfg := &PortForwardConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		PodPort:     80,
		LocalPort:   8080,
		Mode:        ModeEmbedded,
		Clientset:   fakeClient,
		RestConfig:  restConfig,
		Context:     ctx,
	}

	pfSession, err := NewPortForwardSession(ctx, pfCfg)
	if err != nil {
		t.Fatalf("Failed to create port-forward session: %v", err)
	}

	// Register both
	err = sm.Register(execSession)
	if err != nil {
		t.Fatalf("Failed to register exec session: %v", err)
	}

	err = sm.Register(pfSession)
	if err != nil {
		t.Fatalf("Failed to register port-forward session: %v", err)
	}

	// Check counts
	if sm.Count() != 2 {
		t.Errorf("Expected 2 sessions, got %d", sm.Count())
	}

	if sm.CountByType(SessionTypeExec) != 1 {
		t.Errorf("Expected 1 exec session, got %d", sm.CountByType(SessionTypeExec))
	}

	if sm.CountByType(SessionTypePortForward) != 1 {
		t.Errorf("Expected 1 port-forward session, got %d", sm.CountByType(SessionTypePortForward))
	}

	// FindExec should work
	foundExec, err := sm.FindExec(execSession.ID())
	if err != nil {
		t.Fatalf("FindExec failed: %v", err)
	}
	if foundExec.ID() != execSession.ID() {
		t.Errorf("Expected exec session ID '%s', got '%s'", execSession.ID(), foundExec.ID())
	}

	// FindPortForward should work
	foundPF, err := sm.FindPortForward(pfSession.ID())
	if err != nil {
		t.Fatalf("FindPortForward failed: %v", err)
	}
	if foundPF.ID() != pfSession.ID() {
		t.Errorf("Expected port-forward session ID '%s', got '%s'", pfSession.ID(), foundPF.ID())
	}

	// FindExec on port-forward session should fail
	_, err = sm.FindExec(pfSession.ID())
	if err == nil {
		t.Fatal("Expected error when finding port-forward session via FindExec")
	}

	// FindPortForward on exec session should fail
	_, err = sm.FindPortForward(execSession.ID())
	if err == nil {
		t.Fatal("Expected error when finding exec session via FindPortForward")
	}

	// ListExecSessions
	execSessions := sm.ListExecSessions()
	if len(execSessions) != 1 {
		t.Errorf("Expected 1 exec session, got %d", len(execSessions))
	}

	// ListPortForwardSessions
	pfSessions := sm.ListPortForwardSessions()
	if len(pfSessions) != 1 {
		t.Errorf("Expected 1 port-forward session, got %d", len(pfSessions))
	}

	// ListAll
	allSessions := sm.ListAll()
	if len(allSessions) != 2 {
		t.Errorf("Expected 2 sessions, got %d", len(allSessions))
	}

	// FindByType
	execByType := sm.FindByType(SessionTypeExec)
	if len(execByType) != 1 {
		t.Errorf("Expected 1 exec session by type, got %d", len(execByType))
	}

	pfByType := sm.FindByType(SessionTypePortForward)
	if len(pfByType) != 1 {
		t.Errorf("Expected 1 port-forward session by type, got %d", len(pfByType))
	}

	// Cleanup
	err = sm.Shutdown()
	if err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	if sm.Count() != 0 {
		t.Errorf("Expected 0 sessions after shutdown, got %d", sm.Count())
	}
}
