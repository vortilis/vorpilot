// namespace_set_replay_test.go — a refusal replayed at registration:
// the member waits instead of being excluded and
// pinned; a refusal of its own afterwards still excludes it, and a recovery
// brings it back.
package informer

import (
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func forbiddenIn(namespace string) error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "",
		fmt.Errorf(`User "alice" cannot list resource "pods" in API group "" in the namespace %q`, namespace))
}

// bareMember builds a set with one member and its forwarder, without a run
// goroutine: exclusions stay queued in pendingOut for the test to read.
func bareMember(t *testing.T, namespace string) (*NamespaceSetInformer, *setMember, *memberForwarder) {
	t.Helper()
	pool, _ := newReviveTestPool(t)
	set := &NamespaceSetInformer{
		pool: pool, logger: pool.logger,
		members:    map[string]*setMember{},
		consumers:  map[*setRegistration]setConsumer{},
		pendingOut: map[string]struct{}{},
		wake:       make(chan struct{}, 1),
		done:       make(chan struct{}),
	}
	member := &setMember{namespace: namespace, mi: NewTestManagedInformer(nil), sent: map[string]sentRef{}}
	set.members[namespace] = member
	return set, member, &memberForwarder{set: set, member: member}
}

func queuedOut(set *NamespaceSetInformer, namespace string) bool {
	set.opsMu.Lock()
	defer set.opsMu.Unlock()
	_, queued := set.pendingOut[namespace]
	return queued
}

func memberState(set *NamespaceSetInformer, member *setMember) (denied, waiting bool) {
	set.fwdMu.Lock()
	defer set.fwdMu.Unlock()
	return member.denied, member.waiting
}

func TestNamespaceSet_ReplayedRefusalWaitsWithoutExclusion(t *testing.T) {
	set, member, forwarder := bareMember(t, "team-b")

	forwarder.replaying.Store(true)
	forwarder.OnError(forbiddenIn("team-b"))
	forwarder.replaying.Store(false)
	if queuedOut(set, "team-b") {
		t.Fatal("a refusal replayed at registration must not exclude (and pin) the member")
	}
	if denied, waiting := memberState(set, member); !denied || !waiting {
		t.Fatalf("member denied=%v waiting=%v, want a waiting member out of the episode", denied, waiting)
	}
	if set.IsInError() {
		t.Fatal("a waiting member must not put the set in error")
	}

	forwarder.OnRecovery()
	if denied, waiting := memberState(set, member); denied || waiting {
		t.Fatalf("after recovery denied=%v waiting=%v, want an active member", denied, waiting)
	}

	forwarder.replaying.Store(true)
	forwarder.OnError(forbiddenIn("team-b"))
	forwarder.replaying.Store(false)
	forwarder.OnRetrying(forbiddenIn("team-b"))
	if !queuedOut(set, "team-b") {
		t.Fatal("a refusal of its own after the replay must exclude the member")
	}
}

func TestNamespaceSet_OwnRefusalStillExcludes(t *testing.T) {
	set, member, forwarder := bareMember(t, "team-c")
	forwarder.OnError(forbiddenIn("team-c"))
	if !queuedOut(set, "team-c") {
		t.Fatal("a refusal outside the registration must exclude the member")
	}
	if denied, waiting := memberState(set, member); !denied || waiting {
		t.Fatalf("member denied=%v waiting=%v, want denied", denied, waiting)
	}
}
