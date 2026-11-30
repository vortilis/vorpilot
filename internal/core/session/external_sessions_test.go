// external_sessions_test.go pins the extension point for sessions the manager
// publishes but does not run (external_sessions.go): the lock order
// (the manager never calls its owner under sm.mu — a reentrant fake owner
// would deadlock), shutdown order, the refusal of Unregister, the embedded list
// without external sessions, closing by cluster and rotation through the
// owner, the admission checks of publication, and the metrics observed once.
package session

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/config"
)

// reentrantExternal is an owner of external sessions that re-enters the
// manager from every call, as the real owner may: called under sm.mu, it would
// deadlock and the test would time out.
type reentrantExternal struct {
	sm *SessionManager

	mu        sync.Mutex
	finalized map[string]FinalizeReason
	shutdowns int
	// shutdownPublish is what PublishExternal answered inside Shutdown.
	shutdownPublish error
	// published are the IDs this owner published and has not unpublished.
	published map[string]*PortForwardSession
	// keepOnShutdown is an ID Shutdown leaves published (its stop still on
	// the way when the manager goes on to its own sessions).
	keepOnShutdown string
}

var _ ExternalSessions = (*reentrantExternal)(nil)

func newReentrantExternal(t *testing.T, sm *SessionManager) *reentrantExternal {
	t.Helper()
	ext := &reentrantExternal{sm: sm, finalized: map[string]FinalizeReason{}, published: map[string]*PortForwardSession{}}
	if err := sm.SetExternalSessions(ext); err != nil {
		t.Fatal(err)
	}
	return ext
}

func (f *reentrantExternal) publish(t *testing.T, pfs *PortForwardSession, admission *SessionAdmission) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sm.PublishExternal(pfs, admission); err != nil {
		t.Fatal(err)
	}
	f.published[pfs.ID()] = pfs
}

func (f *reentrantExternal) Finalize(id string, reason FinalizeReason) FinalizeResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sm.IsExternal(id)
	f.sm.ExternalAdmissionLive(id)
	if _, ok := f.finalized[id]; ok {
		return FinalizeResult{HandlerMustReturn: true, Done: closedTestDone()}
	}
	f.finalized[id] = reason
	f.sm.UnpublishExternal(id)
	delete(f.published, id)
	return FinalizeResult{Started: true, Done: closedTestDone()}
}

func (f *reentrantExternal) Shutdown(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shutdowns++
	f.shutdownPublish = f.sm.PublishExternal(newExternalTestSession("late", "c"), nil)
	for id := range f.published {
		if id == f.keepOnShutdown {
			continue
		}
		f.finalized[id] = FinalizeReasonShutdown
		f.sm.UnpublishExternal(id)
		delete(f.published, id)
	}
	return nil
}

func (f *reentrantExternal) reason(id string) (FinalizeReason, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reason, ok := f.finalized[id]
	return reason, ok
}

func closedTestDone() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// newExternalTestSession is an unstarted remote session of cluster.
func newExternalTestSession(id, cluster string) *PortForwardSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &PortForwardSession{
		id: id, clusterName: cluster, mode: ModeRemote, ctx: ctx, cancel: cancel,
		stopCh: make(chan struct{}), readyCh: make(chan struct{}), createdAt: time.Now(),
	}
}

// withinDeadline fails the test if call does not return in time — the
// symptom of the manager calling its owner under sm.mu.
func withinDeadline(t *testing.T, what string, call func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		call()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return: the manager called its owner under its lock", what)
	}
}

func TestExternalSessions_ClusterCloseAndRotationFinalizeThroughTheOwnerOutsideTheLock(t *testing.T) {
	sm := NewSessionManager()
	ext := newReentrantExternal(t, sm)
	gone := newExternalTestSession("removed-context", "gone")
	old := newExternalTestSession("rotated", "rotating")
	ext.publish(t, gone, nil)
	ext.publish(t, old, nil)
	time.Sleep(5 * time.Millisecond)
	cutoff := time.Now()

	withinDeadline(t, "CloseSessionsForCluster", func() {
		if err := sm.CloseSessionsForCluster("gone"); err != nil {
			t.Error(err)
		}
	})
	withinDeadline(t, "CloseSessionsForClusterBefore", func() {
		if err := sm.CloseSessionsForClusterBefore("rotating", cutoff); err != nil {
			t.Error(err)
		}
	})
	if reason, ok := ext.reason(gone.ID()); !ok || reason != FinalizeReasonUserClose {
		t.Fatalf("removed-context finalize = %v, %v; want UserClose", reason, ok)
	}
	if reason, ok := ext.reason(old.ID()); !ok || reason != FinalizeReasonCredentialRotation {
		t.Fatalf("rotation finalize = %v, %v; want CredentialRotation", reason, ok)
	}
	if sm.Count() != 0 {
		t.Fatalf("%d sessions left after the owner finalized them", sm.Count())
	}
}

func TestExternalSessions_ReaperFinalizesThroughTheOwnerOutsideTheLock(t *testing.T) {
	sm := NewSessionManager()
	ext := newReentrantExternal(t, sm)
	idle := newExternalTestSession("idle", "c")
	idle.createdAt = time.Now().Add(-time.Hour)
	ext.publish(t, idle, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sm.Start(ctx, &config.SessionsConfig{
		PfIdleTTL: time.Minute, PfAutoCloseEnabled: true, ReaperInterval: 10 * time.Millisecond, ReapDrainDelay: time.Minute,
	}, testLogger(t))
	defer sm.Stop()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if reason, ok := ext.reason(idle.ID()); ok {
			if reason != FinalizeReasonReaper {
				t.Fatalf("reaper finalize reason = %v, want Reaper", reason)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the reaper did not finalize the idle external session through its owner")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestExternalSessions_ShutdownStopsAdmissionThenAsksTheOwner(t *testing.T) {
	sm := NewSessionManager()
	ext := newReentrantExternal(t, sm)
	published := newExternalTestSession("published", "c")
	ext.publish(t, published, nil)
	embedded := newMockSession("embedded", SessionTypePortForward)
	if err := embedded.Start(); err != nil {
		t.Fatal(err)
	}
	if err := sm.Register(embedded); err != nil {
		t.Fatal(err)
	}

	withinDeadline(t, "Shutdown", func() { _ = sm.Shutdown() })
	if ext.shutdowns != 1 {
		t.Fatalf("owner Shutdown called %d times, want 1", ext.shutdowns)
	}
	if !errors.Is(ext.shutdownPublish, ErrShuttingDown) {
		t.Fatalf("publication during shutdown = %v, want ErrShuttingDown", ext.shutdownPublish)
	}
	if reason, ok := ext.reason(published.ID()); !ok || reason != FinalizeReasonShutdown {
		t.Fatalf("published session finalize = %v, %v; want Shutdown by the owner", reason, ok)
	}
	if embedded.IsActive() {
		t.Fatal("the manager's own session was not stopped")
	}
	if err := sm.PublishExternal(newExternalTestSession("after", "c"), nil); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("publication after shutdown = %v, want ErrShuttingDown", err)
	}
	if err := sm.Register(newMockSession("after-embedded", SessionTypePortForward)); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("registration after shutdown = %v, want ErrShuttingDown", err)
	}
}

// Only UnpublishExternal removes an external ID: a session the owner still
// holds published after its Shutdown is neither stopped nor dropped by the
// manager's own loop.
func TestExternalSessions_ShutdownLeavesTheOwnersSessionsToTheOwner(t *testing.T) {
	sm := NewSessionManager()
	ext := newReentrantExternal(t, sm)
	held := newExternalTestSession("held", "c")
	held.active = true
	ext.keepOnShutdown = held.ID()
	ext.publish(t, held, nil)

	withinDeadline(t, "Shutdown", func() { _ = sm.Shutdown() })
	if !sm.IsExternal(held.ID()) {
		t.Fatal("the manager's loop dropped a session its owner still holds")
	}
	if !held.IsActive() {
		t.Fatal("the manager's loop stopped a session its owner still holds")
	}
	if !sm.UnpublishExternal(held.ID()) {
		t.Fatal("the held session was not published")
	}
}

func TestExternalSessions_UnregisterIsRefusedAndListsExcludeThem(t *testing.T) {
	sm := NewSessionManager()
	ext := newReentrantExternal(t, sm)
	remote := newExternalTestSession("remote", "c")
	ext.publish(t, remote, nil)
	embedded := newExternalTestSession("embedded", "c")
	embedded.mode = ModeEmbedded
	if err := sm.Register(embedded); err != nil {
		t.Fatal(err)
	}

	if err := sm.Unregister(remote.ID()); !errors.Is(err, ErrExternalSession) {
		t.Fatalf("Unregister of an external session = %v, want ErrExternalSession", err)
	}
	if _, err := sm.Find(remote.ID()); err != nil {
		t.Fatalf("a refused Unregister removed the session: %v", err)
	}
	listed := sm.ListPortForwardSessions()
	if len(listed) != 1 || listed[0].ID() != embedded.ID() {
		t.Fatalf("embedded list = %v, want only the embedded session", listed)
	}
	if !sm.IsExternal(remote.ID()) || sm.IsExternal(embedded.ID()) {
		t.Fatal("IsExternal does not tell the two apart")
	}
	if !sm.UnpublishExternal(remote.ID()) || sm.UnpublishExternal(remote.ID()) {
		t.Fatal("UnpublishExternal must report the first withdrawal only")
	}
	if sm.UnpublishExternal(embedded.ID()) {
		t.Fatal("UnpublishExternal withdrew an embedded session")
	}
}

func TestExternalSessions_PublicationChecks(t *testing.T) {
	sm := NewSessionManager()
	if err := sm.PublishExternal(newExternalTestSession("no-owner", "c"), nil); err == nil {
		t.Fatal("publication without an owner succeeded")
	}
	if err := sm.SetExternalSessions(nil); err == nil {
		t.Fatal("a nil owner was accepted")
	}
	ext := newReentrantExternal(t, sm)
	if err := sm.SetExternalSessions(ext); err == nil {
		t.Fatal("a second owner was accepted")
	}
	first := newExternalTestSession("same-id", "c")
	ext.publish(t, first, nil)
	if err := sm.PublishExternal(newExternalTestSession("same-id", "c"), nil); err == nil {
		t.Fatal("a duplicate ID was published")
	}

	// A rotation between the admission's start and the publication refuses
	// it, and covers a published session for ExternalAdmissionLive.
	stale := sm.BeginSessionAdmission("remote")
	cutoff := sm.FenceClusterSessions("remote")
	if err := sm.PublishExternal(newExternalTestSession("stale", "remote"), stale); !errors.Is(err, ErrCredentialRotated) {
		t.Fatalf("publication across a rotation = %v, want ErrCredentialRotated", err)
	}
	stale.Release()
	sm.ReleaseClusterSessionFence("remote", cutoff)
	time.Sleep(2 * time.Millisecond) // an admission at the fence's instant counts as covered
	admission := sm.BeginSessionAdmission("remote")
	covered := newExternalTestSession("covered", "remote")
	ext.publish(t, covered, admission)
	admission.Release()
	if !sm.ExternalAdmissionLive(covered.ID()) {
		t.Fatal("a fresh publication is not live")
	}
	sm.FenceClusterSessions("remote")
	if sm.ExternalAdmissionLive(covered.ID()) {
		t.Fatal("a session the rotation covers is still live")
	}
	if sm.ExternalAdmissionLive("unknown") {
		t.Fatal("an unknown ID is live")
	}
}

func TestExternalSessions_ShuttingDownIsNotLive(t *testing.T) {
	sm := NewSessionManager()
	ext := newReentrantExternal(t, sm)
	pending := newExternalTestSession("pending", "c")
	ext.publish(t, pending, nil)
	sm.mu.Lock()
	sm.shuttingDown = true // between Shutdown's flag and the owner's finalization
	sm.mu.Unlock()
	if sm.ExternalAdmissionLive(pending.ID()) {
		t.Fatal("a session of a shutting-down manager is live")
	}
}

func TestExternalSessions_MetricsObservedOncePerPublication(t *testing.T) {
	previousRegister, previousUnregister := observeRegister, observeUnregister
	defer func() { observeRegister, observeUnregister = previousRegister, previousUnregister }()
	var mu sync.Mutex
	registered, unregistered := 0, 0
	observeRegister = func(string) { mu.Lock(); registered++; mu.Unlock() }
	observeUnregister = func(string, float64) { mu.Lock(); unregistered++; mu.Unlock() }

	sm := NewSessionManager()
	ext := newReentrantExternal(t, sm)
	pfs := newExternalTestSession("observed", "c")
	ext.publish(t, pfs, nil)
	withinDeadline(t, "CloseSessionsForCluster", func() { _ = sm.CloseSessionsForCluster("c") })
	ext.Finalize(pfs.ID(), FinalizeReasonUserClose) // repeated: no second unregister
	mu.Lock()
	defer mu.Unlock()
	if registered != 1 || unregistered != 1 {
		t.Fatalf("metrics: register %d, unregister %d; want 1 and 1", registered, unregistered)
	}
}
