package session

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSessionAdmissionRejectsLateOldCredentialAndPrunesFence(t *testing.T) {
	sm := NewSessionManager()
	oldAdmission := sm.BeginSessionAdmission("remote-a")
	cutoff := sm.FenceClusterSessions("remote-a")
	if err := sm.CloseSessionsForClusterBefore("remote-a", cutoff); err != nil {
		t.Fatal(err)
	}
	old := &PortForwardSession{id: "old", clusterName: "remote-a", createdAt: cutoff.Add(time.Second)}
	if err := sm.RegisterWithAdmission(old, oldAdmission); !errors.Is(err, ErrCredentialRotated) {
		t.Fatalf("late registration error = %v", err)
	}
	oldAdmission.Release()
	blockedAdmission := sm.BeginSessionAdmission("remote-a")
	if err := sm.RegisterWithAdmission(&PortForwardSession{id: "blocked", clusterName: "remote-a"}, blockedAdmission); !errors.Is(err, ErrCredentialRotated) {
		t.Fatalf("registration before client pool invalidation = %v", err)
	}
	blockedAdmission.Release()
	sm.ReleaseClusterSessionFence("remote-a", cutoff.Add(-time.Nanosecond))
	if !sm.credentialFences["remote-a"].fenced {
		t.Fatal("older reconcile released a newer fence")
	}
	sm.ReleaseClusterSessionFence("remote-a", cutoff)

	newAdmission := sm.BeginSessionAdmission("remote-a")
	newSession := &PortForwardSession{id: "new", clusterName: "remote-a", createdAt: time.Now()}
	if err := sm.RegisterWithAdmission(newSession, newAdmission); err != nil {
		t.Fatal(err)
	}
	newAdmission.Release()
	if err := sm.CloseSessionsForClusterBefore("remote-a", cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.Find(newSession.ID()); err != nil {
		t.Fatal("new-generation session was closed")
	}
	if err := sm.Unregister(newSession.ID()); err != nil {
		t.Fatal(err)
	}
	if len(sm.credentialFences) != 0 || len(sm.sessionStarts) != 0 {
		t.Fatalf("credential fence retained after last session: %#v", sm.credentialFences)
	}
}

func TestSessionAdmissionClosesRegisteredSessionStartedBeforeCutoff(t *testing.T) {
	sm := NewSessionManager()
	admission := sm.BeginSessionAdmission("remote-a")
	created := time.Now().Add(time.Second)
	old := &PortForwardSession{id: "old", clusterName: "remote-a", createdAt: created}
	if err := sm.RegisterWithAdmission(old, admission); err != nil {
		t.Fatal(err)
	}
	cutoff := sm.FenceClusterSessions("remote-a")
	sm.ReleaseClusterSessionFence("remote-a", cutoff)
	admission.Release()
	if err := sm.CloseSessionsForClusterBefore("remote-a", cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.Find(old.ID()); err == nil {
		t.Fatal("session built before rotation survived because CreatedAt was later")
	}
}

func TestCloseSessionsForClusterBeforeKeepsNewSessions(t *testing.T) {
	sm := NewSessionManager()
	cutoff := time.Now()
	old := &PortForwardSession{id: "old-pf", clusterName: "remote-a", createdAt: cutoff.Add(-time.Second)}
	fresh := &PortForwardSession{id: "new-pf", clusterName: "remote-a", createdAt: cutoff.Add(time.Second)}
	direct := &PortForwardSession{id: "direct-pf", clusterName: "direct", createdAt: cutoff.Add(-time.Second)}
	for _, s := range []*PortForwardSession{old, fresh, direct} {
		if err := sm.Register(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := sm.CloseSessionsForClusterBefore("remote-a", cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.Find(old.ID()); err == nil {
		t.Fatal("pre-rotation session was retained")
	}
	if _, err := sm.Find(fresh.ID()); err != nil {
		t.Fatal("post-rotation session was closed")
	}
	if _, err := sm.Find(direct.ID()); err != nil {
		t.Fatal("direct session was closed")
	}
}

// mockSession - test implementation of the Session interface.
//
// LastActivity returns createdAt unconditionally: reaper tests that need to
// simulate an idle session back-date createdAt directly (e.g.
// `s.createdAt = time.Now().Add(-time.Hour)`) rather than going through a
// separate setter. Keeping the mock minimal.
type mockSession struct {
	id          string
	sessionType SessionType
	active      bool
	startErr    error
	stopErr     error
	mu          sync.Mutex
	createdAt   time.Time
}

func newMockSession(id string, sessionType SessionType) *mockSession {
	return &mockSession{
		id:          id,
		sessionType: sessionType,
		active:      false,
		createdAt:   time.Now(),
	}
}

func (m *mockSession) ID() string {
	return m.id
}

func (m *mockSession) Type() SessionType {
	return m.sessionType
}

func (m *mockSession) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.startErr != nil {
		return m.startErr
	}

	if m.active {
		return fmt.Errorf("session already active")
	}

	m.active = true
	return nil
}

func (m *mockSession) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopErr != nil {
		return m.stopErr
	}

	m.active = false
	return nil
}

func (m *mockSession) IsActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// LastActivity implements Session.LastActivity. Returns createdAt
// unconditionally — the mock does not track runtime activity events. Tests
// simulate idleness by back-dating createdAt.
func (m *mockSession) LastActivity() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createdAt
}

// TestSessionManager_Register checks session registration
func TestSessionManager_Register(t *testing.T) {
	sm := NewSessionManager()

	session := newMockSession("session-1", SessionTypePortForward)
	err := sm.Register(session)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	if sm.Count() != 1 {
		t.Errorf("Expected 1 session, got %d", sm.Count())
	}
}

// TestSessionManager_RegisterNil checks the error when registering nil
func TestSessionManager_RegisterNil(t *testing.T) {
	sm := NewSessionManager()

	err := sm.Register(nil)
	if err == nil {
		t.Fatal("Expected error when registering nil session")
	}
}

// TestSessionManager_RegisterDuplicate checks the error on a duplicate ID
func TestSessionManager_RegisterDuplicate(t *testing.T) {
	sm := NewSessionManager()

	session1 := newMockSession("session-1", SessionTypePortForward)
	err := sm.Register(session1)
	if err != nil {
		t.Fatalf("First Register failed: %v", err)
	}

	// Try to register a session with the same ID
	session2 := newMockSession("session-1", SessionTypeExec)
	err = sm.Register(session2)
	if err == nil {
		t.Fatal("Expected error when registering duplicate session ID")
	}
}

// TestSessionManager_Unregister checks session removal
func TestSessionManager_Unregister(t *testing.T) {
	sm := NewSessionManager()

	session := newMockSession("session-1", SessionTypePortForward)
	err := sm.Register(session)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	err = sm.Unregister("session-1")
	if err != nil {
		t.Fatalf("Unregister failed: %v", err)
	}

	if sm.Count() != 0 {
		t.Errorf("Expected 0 sessions after unregister, got %d", sm.Count())
	}

	// Check that Stop was called
	if session.IsActive() {
		t.Error("Expected session to be stopped after unregister")
	}
}

// TestSessionManager_UnregisterNotFound checks the error for a non-existent session
func TestSessionManager_UnregisterNotFound(t *testing.T) {
	sm := NewSessionManager()

	err := sm.Unregister("non-existent")
	if err == nil {
		t.Fatal("Expected error when unregistering non-existent session")
	}
}

// TestSessionManager_Find checks session lookup
func TestSessionManager_Find(t *testing.T) {
	sm := NewSessionManager()

	session := newMockSession("session-1", SessionTypePortForward)
	err := sm.Register(session)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	found, err := sm.Find("session-1")
	if err != nil {
		t.Fatalf("Find failed: %v", err)
	}

	if found.ID() != "session-1" {
		t.Errorf("Expected session ID 'session-1', got '%s'", found.ID())
	}
}

// TestSessionManager_FindNotFound checks the error when looking up a non-existent session
func TestSessionManager_FindNotFound(t *testing.T) {
	sm := NewSessionManager()

	_, err := sm.Find("non-existent")
	if err == nil {
		t.Fatal("Expected error when finding non-existent session")
	}
}

// TestSessionManager_FindByType checks lookup by type
func TestSessionManager_FindByType(t *testing.T) {
	sm := NewSessionManager()

	// Add sessions of different types
	pf1 := newMockSession("pf-1", SessionTypePortForward)
	pf2 := newMockSession("pf-2", SessionTypePortForward)
	exec1 := newMockSession("exec-1", SessionTypeExec)

	_ = sm.Register(pf1)
	_ = sm.Register(pf2)
	_ = sm.Register(exec1)

	// Find port-forward sessions
	pfSessions := sm.FindByType(SessionTypePortForward)
	if len(pfSessions) != 2 {
		t.Errorf("Expected 2 port-forward sessions, got %d", len(pfSessions))
	}

	// Find exec sessions
	execSessions := sm.FindByType(SessionTypeExec)
	if len(execSessions) != 1 {
		t.Errorf("Expected 1 exec session, got %d", len(execSessions))
	}
}

// TestSessionManager_ListAll checks listing all sessions
func TestSessionManager_ListAll(t *testing.T) {
	sm := NewSessionManager()

	session1 := newMockSession("session-1", SessionTypePortForward)
	session2 := newMockSession("session-2", SessionTypeExec)

	_ = sm.Register(session1)
	_ = sm.Register(session2)

	sessions := sm.ListAll()
	if len(sessions) != 2 {
		t.Errorf("Expected 2 sessions, got %d", len(sessions))
	}
}

// TestSessionManager_Count checks session counting
func TestSessionManager_Count(t *testing.T) {
	sm := NewSessionManager()

	if sm.Count() != 0 {
		t.Errorf("Expected 0 sessions initially, got %d", sm.Count())
	}

	session1 := newMockSession("session-1", SessionTypePortForward)
	session2 := newMockSession("session-2", SessionTypeExec)

	_ = sm.Register(session1)
	if sm.Count() != 1 {
		t.Errorf("Expected 1 session, got %d", sm.Count())
	}

	_ = sm.Register(session2)
	if sm.Count() != 2 {
		t.Errorf("Expected 2 sessions, got %d", sm.Count())
	}

	_ = sm.Unregister("session-1")
	if sm.Count() != 1 {
		t.Errorf("Expected 1 session after unregister, got %d", sm.Count())
	}
}

// TestSessionManager_CountByType checks counting by type
func TestSessionManager_CountByType(t *testing.T) {
	sm := NewSessionManager()

	pf1 := newMockSession("pf-1", SessionTypePortForward)
	pf2 := newMockSession("pf-2", SessionTypePortForward)
	exec1 := newMockSession("exec-1", SessionTypeExec)

	_ = sm.Register(pf1)
	_ = sm.Register(pf2)
	_ = sm.Register(exec1)

	pfCount := sm.CountByType(SessionTypePortForward)
	if pfCount != 2 {
		t.Errorf("Expected 2 port-forward sessions, got %d", pfCount)
	}

	execCount := sm.CountByType(SessionTypeExec)
	if execCount != 1 {
		t.Errorf("Expected 1 exec session, got %d", execCount)
	}
}

// TestSessionManager_Shutdown checks graceful shutdown
func TestSessionManager_Shutdown(t *testing.T) {
	sm := NewSessionManager()

	session1 := newMockSession("session-1", SessionTypePortForward)
	session2 := newMockSession("session-2", SessionTypeExec)

	_ = session1.Start()
	_ = session2.Start()

	_ = sm.Register(session1)
	_ = sm.Register(session2)

	err := sm.Shutdown()
	if err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	if sm.Count() != 0 {
		t.Errorf("Expected 0 sessions after shutdown, got %d", sm.Count())
	}

	// Check that all sessions are stopped
	if session1.IsActive() {
		t.Error("Expected session1 to be stopped after shutdown")
	}
	if session2.IsActive() {
		t.Error("Expected session2 to be stopped after shutdown")
	}
}

// TestSessionManager_ShutdownWithErrors checks shutdown with errors
func TestSessionManager_ShutdownWithErrors(t *testing.T) {
	sm := NewSessionManager()

	session1 := newMockSession("session-1", SessionTypePortForward)
	session2 := newMockSession("session-2", SessionTypeExec)

	// session2 returns an error on Stop()
	session2.stopErr = fmt.Errorf("stop error")

	_ = sm.Register(session1)
	_ = sm.Register(session2)

	err := sm.Shutdown()
	if err == nil {
		t.Fatal("Expected error from shutdown")
	}

	// Check that the pool is cleared despite the errors
	if sm.Count() != 0 {
		t.Errorf("Expected 0 sessions after shutdown, got %d", sm.Count())
	}
}

// TestSessionManager_ConcurrentAccess checks concurrent access (race detector)
func TestSessionManager_ConcurrentAccess(t *testing.T) {
	sm := NewSessionManager()

	var wg sync.WaitGroup
	numGoroutines := 10

	// Concurrent Register
	wg.Add(numGoroutines)
	for i := 0; i < numGoroutines; i++ {
		go func(i int) {
			defer wg.Done()
			session := newMockSession(fmt.Sprintf("session-%d", i), SessionTypePortForward)
			_ = sm.Register(session)
		}(i)
	}
	wg.Wait()

	if sm.Count() != numGoroutines {
		t.Errorf("Expected %d sessions, got %d", numGoroutines, sm.Count())
	}

	// Concurrent Find
	wg.Add(numGoroutines)
	for i := 0; i < numGoroutines; i++ {
		go func(i int) {
			defer wg.Done()
			_, _ = sm.Find(fmt.Sprintf("session-%d", i))
		}(i)
	}
	wg.Wait()

	// Concurrent Unregister
	wg.Add(numGoroutines)
	for i := 0; i < numGoroutines; i++ {
		go func(i int) {
			defer wg.Done()
			_ = sm.Unregister(fmt.Sprintf("session-%d", i))
		}(i)
	}
	wg.Wait()

	if sm.Count() != 0 {
		t.Errorf("Expected 0 sessions after concurrent unregister, got %d", sm.Count())
	}
}

// ===================================================================
// TESTS FOR TYPE-SAFE HELPER METHODS
// ===================================================================
//
// NOTE: The type-safe helper methods (FindExec, FindPortForward, ListExecSessions, ListPortForwardSessions)
// need concrete types (*ExecSession, *PortForwardSession) and do not work with mockSession.
// They are tested in manager_integration_test.go with real sessions.
