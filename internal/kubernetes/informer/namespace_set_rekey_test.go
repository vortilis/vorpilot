// namespace_set_rekey_test.go — a namespace set moves a member to
// the informer of its widened identity in place — the namespace's rows never
// leave the consumers — and keeps the member when the new informer cannot
// be read (no exclusion, no refusal reported).
package informer

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// setIdentities serves IdentityFor from a map the test changes.
type setIdentities struct {
	mu     sync.Mutex
	groups map[string][]string
}

func (s *setIdentities) set(namespace string, groups ...string) {
	s.mu.Lock()
	s.groups[namespace] = groups
	s.mu.Unlock()
}

func (s *setIdentities) identityFor(namespace string) (Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Identity{Kind: IdentityShared, User: sharedTestUser, Groups: append([]string(nil), s.groups[namespace]...)}, nil
}

func acquireRekeyingSet(t *testing.T, pool *InformerPool, identities *setIdentities, hooks NamespaceSetHooks, namespaces ...string) *NamespaceSetInformer {
	t.Helper()
	set, err := pool.AcquireNamespaceSet(t.Context(), NamespaceSetOptions{
		ClusterName: reviveTestCluster, ResourceType: "pods", IdentityFor: identities.identityFor, Hooks: hooks,
	}, namespaces)
	if err != nil {
		t.Fatalf("AcquireNamespaceSet: %v", err)
	}
	t.Cleanup(set.Close)
	return set
}

func memberInformer(set *NamespaceSetInformer, namespace string) *ManagedInformer {
	set.membersMu.RLock()
	defer set.membersMu.RUnlock()
	if member := set.members[namespace]; member != nil {
		return member.mi
	}
	return nil
}

func TestNamespaceSet_RekeyMovesTheMemberInPlace(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	createPod(t, dyn, "team-a", "a2")
	createPod(t, dyn, "team-b", "b1")
	identities := &setIdentities{groups: map[string][]string{"team-a": {"dev"}, "team-b": {"dev"}}}
	set := acquireRekeyingSet(t, pool, identities, NamespaceSetHooks{}, "team-a", "team-b")
	waitSynced(t, set)
	consumer := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool { return consumer.added("team-a/a1") && consumer.added("team-b/b1") })
	oldA, oldB := memberInformer(set, "team-a"), memberInformer(set, "team-b")

	identities.set("team-a", "dev", "qa") // qa is named in team-a now
	set.Rekey()

	if !waitFor(t, 5*time.Second, func() bool { return memberInformer(set, "team-a") != oldA }) {
		t.Fatal("team-a never moved to the informer of {dev, qa}")
	}
	if memberInformer(set, "team-b") != oldB {
		t.Fatal("team-b's identity did not widen: it must stay")
	}
	if consumer.deleted("team-a/a1") || consumer.deleted("team-a/a2") {
		t.Fatal("rows the new member holds must not leave the consumers")
	}
	if !waitFor(t, 5*time.Second, func() bool { return oldA.GetRefCount() == 0 }) {
		t.Fatalf("the old member's informer was not given back: refCount %d", oldA.GetRefCount())
	}
	if _, ok := set.GetCachedObject("team-a/a1"); !ok {
		t.Fatal("reads must go to the new member")
	}
}

func TestNamespaceSet_RekeyKeepsTheMemberWhenTheNewInformerIsRefused(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	identities := &setIdentities{groups: map[string][]string{"team-a": {"dev"}}}
	var forbidden atomic.Int32
	set := acquireRekeyingSet(t, pool, identities, NamespaceSetHooks{
		OnForbidden: func(string) { forbidden.Add(1) },
	}, "team-a")
	waitSynced(t, set)
	old := memberInformer(set, "team-a")

	namespaceDenial(dyn, "team-a") // the authorizer has not seen the new binding yet
	identities.set("team-a", "dev", "qa")
	set.Rekey()

	time.Sleep(500 * time.Millisecond)
	if memberInformer(set, "team-a") != old {
		t.Fatal("a refused candidate must not replace the member")
	}
	if got := set.Namespaces(); len(got) != 1 || got[0] != "team-a" {
		t.Fatalf("namespaces = %v: the namespace must not be excluded", got)
	}
	if forbidden.Load() != 0 {
		t.Fatal("a candidate's refusal must not be reported as the namespace's")
	}
}
