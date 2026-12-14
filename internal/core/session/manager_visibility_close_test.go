// manager_visibility_close_test.go covers the visibility closure of the
// SessionManager: CloseExecSessionsWhere closes only the sessions whose
// (cluster, creator) the predicate rejects, never an identity-less one,
// without blocking the caller on a stalled exec; WithdrawExec takes back only
// the very session it was given. Remote port-forwards are closed by their
// owner (the remote session manager).
package session

import (
	"context"
	"testing"
	"time"

	"go.uber.org/goleak"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

// newOwnedExec builds a never-started exec session with a fixed ID.
func newOwnedExec(t *testing.T, id, cluster string, owner Owner) *ExecSession {
	t.Helper()
	es, err := NewExecSession(context.Background(), &ExecConfig{
		ClusterName: cluster, Namespace: "default", PodName: "pod", Command: []string{"sh"},
		Clientset: fake.NewSimpleClientset(), RestConfig: &rest.Config{Host: "https://example.test"},
		SkipExecutorSetup: true, Owner: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	es.id = id
	return es
}

// hiddenFromDev rejects cluster "prod" for an owner in neither "ops" nor
// "admins" — the predicate alone gives the groups their meaning.
func hiddenFromDev(scope SessionScope) bool {
	if scope.ClusterID != "prod" {
		return false
	}
	for _, group := range scope.Owner.Groups {
		if group == "ops" || group == "admins" {
			return false
		}
	}
	return true
}

func TestCloseExecSessionsWhere_ClosesOnlyInvisibleSessionsOfTheRightClusterAndOwner(t *testing.T) {
	unregistered := countUnregisters(t)
	manager := NewSessionManager()
	sessions := map[string]*ExecSession{
		"alice-prod":    newOwnedExec(t, "alice-prod", "prod", Owner{User: "alice@test", Groups: []string{"dev"}}),
		"alice-staging": newOwnedExec(t, "alice-staging", "staging", Owner{User: "alice@test", Groups: []string{"dev"}}),
		"bob-prod":      newOwnedExec(t, "bob-prod", "prod", Owner{User: "bob@test", Groups: []string{"ops"}}),
		"root-prod":     newOwnedExec(t, "root-prod", "prod", Owner{User: "root@test", Groups: []string{"admins"}}),
		"system-prod":   newOwnedExec(t, "system-prod", "prod", Owner{}),
	}
	for _, es := range sessions {
		if err := manager.Register(es); err != nil {
			t.Fatal(err)
		}
	}

	if n := manager.CloseExecSessionsWhere(hiddenFromDev); n != 1 {
		t.Fatalf("closed %d exec sessions, want 1", n)
	}
	if _, err := manager.FindExec("alice-prod"); err == nil {
		t.Fatal("the invisible session is still registered")
	}
	// The close has begun before the call returned: input refused, output
	// dropped; the cut follows in the detached tail.
	if closed := sessions["alice-prod"]; closed.IsActive() || !closed.Closing() {
		t.Fatal("the invisible session's close had not begun before the call returned")
	}
	waitForUnregisters(t, unregistered, 1, time.Second)
	if sessions["alice-prod"].ctx.Err() == nil {
		t.Fatal("the invisible session was never cancelled")
	}
	for _, id := range []string{"alice-staging", "bob-prod", "root-prod", "system-prod"} {
		if _, err := manager.FindExec(id); err != nil {
			t.Fatalf("%s must stay open: %v", id, err)
		}
	}
	// An identity-less session is never handed to the predicate.
	if n := manager.CloseExecSessionsWhere(func(scope SessionScope) bool { return scope.Owner.User == "" }); n != 0 {
		t.Fatalf("an identity-less session was closed: %d", n)
	}
	if manager.CloseExecSessionsWhere(nil) != 0 {
		t.Fatal("nil predicate must close nothing")
	}
	var nilManager *SessionManager
	if nilManager.CloseExecSessionsWhere(hiddenFromDev) != 0 {
		t.Fatal("nil manager must close nothing")
	}
}

func TestCloseExecSessionsWhere_DoesNotBlockOnAStalledExec(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	unregistered := countUnregisters(t)
	manager := NewSessionManager()
	manager.ConfigureCredentialSessionCloseTimeout(500 * time.Millisecond)
	es := newOwnedExec(t, "stalled", "prod", Owner{User: "alice@test", Groups: []string{"dev"}})
	transport := &stalledExecTransport{entered: make(chan struct{}), release: make(chan struct{})}
	es.executor = transport
	if err := es.Start(); err != nil {
		t.Fatal(err)
	}
	<-transport.entered
	if err := manager.Register(es); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	if n := manager.CloseExecSessionsWhere(hiddenFromDev); n != 1 {
		t.Fatalf("closed %d, want 1", n)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("the caller waited %s for a stalled exec (close timeout 500ms)", elapsed)
	}
	if es.IsActive() {
		t.Fatal("the closed exec is still active")
	}
	// The detached wait gives up at the close timeout; then the transport is
	// released and every goroutine is gone.
	waitForUnregisters(t, unregistered, 1, 2*time.Second)
	close(transport.release)
	select {
	case <-es.done:
	case <-time.After(time.Second):
		t.Fatal("exec workers did not drain")
	}
	goleak.VerifyNone(t, baseline)
}

func TestWithdrawExec_RemovesOnlyThatSession(t *testing.T) {
	manager := NewSessionManager()
	registered := newOwnedExec(t, "same-id", "prod", Owner{User: "alice@test"})
	impostor := newOwnedExec(t, "same-id", "prod", Owner{User: "alice@test"})
	if err := manager.Register(registered); err != nil {
		t.Fatal(err)
	}
	if err := manager.WithdrawExec(impostor); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.FindExec("same-id"); err != nil {
		t.Fatal("withdrawing another session with the same ID removed the registered one")
	}
	if err := manager.WithdrawExec(registered); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.FindExec("same-id"); err == nil {
		t.Fatal("the withdrawn session is still registered")
	}
	if registered.ctx.Err() == nil {
		t.Fatal("the withdrawn session was not stopped")
	}
	if manager.WithdrawExec(nil) != nil {
		t.Fatal("nil session")
	}
}
