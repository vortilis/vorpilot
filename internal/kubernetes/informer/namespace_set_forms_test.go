// namespace_set_forms_test.go — what each consumer of a NamespaceSetInformer
// gets of a member's objects: the compact object for a
// StoredObjectHandler, a typed pod for a TypedPodHandler, a decoded copy for the
// rest — in the replay, live events, a resync, a retract and a handover — and
// never the store's own Unstructured with the compact cache off.
package informer

import (
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/observability/perf"
)

// formConsumer records every object it gets, by callback.
type formConsumer struct {
	mu                  sync.Mutex
	adds, deletes       []interface{}
	updatesOld, updates []interface{}
}

func (c *formConsumer) OnAdd(obj interface{}) {
	c.mu.Lock()
	c.adds = append(c.adds, obj)
	c.mu.Unlock()
}
func (c *formConsumer) OnUpdate(oldObj, newObj interface{}) {
	c.mu.Lock()
	c.updatesOld, c.updates = append(c.updatesOld, oldObj), append(c.updates, newObj)
	c.mu.Unlock()
}
func (c *formConsumer) OnDelete(obj interface{}) {
	c.mu.Lock()
	c.deletes = append(c.deletes, obj)
	c.mu.Unlock()
}

type storedFormConsumer struct{ formConsumer }

func (*storedFormConsumer) WantsStoredObjects() {}

type typedFormConsumer struct{ formConsumer }

func (*typedFormConsumer) WantsTypedPods() {}

type decliningFormConsumer struct{ storedFormConsumer }

func (*decliningFormConsumer) DeclinesResync() bool { return true }

func formPod(name, rv string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{
			"name": name, "namespace": "team-a", "uid": "uid-" + name, "resourceVersion": rv,
		},
		"spec": map[string]interface{}{"nodeName": "node-1"},
	}}
}

// formSet is a set with one member over mi and its forwarder, without a run
// goroutine.
func formSet(t *testing.T, mi *ManagedInformer) (*NamespaceSetInformer, *setMember, *memberForwarder) {
	t.Helper()
	set, member, _ := bareMember(t, "team-a")
	member.mi = mi
	return set, member, &memberForwarder{set: set, member: member}
}

func register(t *testing.T, set *NamespaceSetInformer, handlers ...EventHandler) {
	t.Helper()
	for _, handler := range handlers {
		if _, err := set.AddEventHandlerWithRegistration(handler); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
}

func storedAt(t *testing.T, mi *ManagedInformer, key string) interface{} {
	t.Helper()
	obj, ok := mi.StoredObjectForTest(key)
	if !ok {
		t.Fatalf("%s not stored", key)
	}
	return obj
}

func nameOf(t *testing.T, obj interface{}) string {
	t.Helper()
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	accessor, err := meta.Accessor(obj)
	if err != nil {
		t.Fatalf("no metadata on %T", obj)
	}
	return accessor.GetName()
}

func assertForms(t *testing.T, what string, stored interface{}, storedGot, typedGot, plainGot interface{}) {
	t.Helper()
	if storedGot != stored {
		t.Errorf("%s: the stored consumer got %T, not the stored object", what, storedGot)
	}
	if _, ok := typedGot.(*corev1.Pod); !ok {
		t.Errorf("%s: the typed consumer got %T, want *corev1.Pod", what, typedGot)
	}
	if _, ok := plainGot.(*unstructured.Unstructured); !ok {
		t.Errorf("%s: the plain consumer got %T, want *unstructured.Unstructured", what, plainGot)
	}
}

func TestNamespaceSetForms_EachConsumerGetsItsOwnForm(t *testing.T) {
	mi := NewTestManagedInformer([]interface{}{formPod("p1", "1")})
	set, _, forwarder := formSet(t, mi)
	stored := storedAt(t, mi, "team-a/p1")
	storedC, typedC, plainC := &storedFormConsumer{}, &typedFormConsumer{}, &formConsumer{}

	decodes := DecodesForTest()
	register(t, set, storedC)
	if got := DecodesForTest() - decodes; got != 0 {
		t.Fatalf("the replay to a stored consumer decoded %d objects", got)
	}
	register(t, set, typedC, plainC)
	assertForms(t, "replay", stored, storedC.adds[0], typedC.adds[0], plainC.adds[0])

	forwarder.OnAdd(stored)
	assertForms(t, "add", stored, storedC.adds[1], typedC.adds[1], plainC.adds[1])

	updated := storedAt(t, NewTestManagedInformer([]interface{}{formPod("p1", "2")}), "team-a/p1")
	forwarder.OnUpdate(stored, updated)
	assertForms(t, "update", updated, storedC.updates[0], typedC.updates[0], plainC.updates[0])
	assertForms(t, "update old", stored, storedC.updatesOld[0], typedC.updatesOld[0], plainC.updatesOld[0])

	forwarder.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/p1", Obj: updated})
	for name, got := range map[string]interface{}{"stored": storedC.deletes[0], "typed": typedC.deletes[0], "plain": plainC.deletes[0]} {
		tombstone, ok := got.(cache.DeletedFinalStateUnknown)
		if !ok || nameOf(t, tombstone) != "p1" {
			t.Fatalf("the %s consumer got %T, want a tombstone of p1", name, got)
		}
	}
	assertForms(t, "tombstone", updated,
		storedC.deletes[0].(cache.DeletedFinalStateUnknown).Obj,
		typedC.deletes[0].(cache.DeletedFinalStateUnknown).Obj,
		plainC.deletes[0].(cache.DeletedFinalStateUnknown).Obj)
}

// A periodic resync (one stored object as old and new) skips the consumers that
// decline it and decodes once for the others; a real update reaches everyone.
func TestNamespaceSetForms_ResyncSkipsDecliners(t *testing.T) {
	mi := NewTestManagedInformer([]interface{}{formPod("p1", "1")})
	set, _, forwarder := formSet(t, mi)
	stored := storedAt(t, mi, "team-a/p1")
	decliner, typedC := &decliningFormConsumer{}, &typedFormConsumer{}
	register(t, set, decliner, typedC)

	typedDecodes := TypedPodDecodesForTest()
	forwarder.OnUpdate(stored, stored)
	if len(decliner.updates) != 0 {
		t.Fatal("a consumer that declines the resync got it")
	}
	if len(typedC.updates) != 1 || typedC.updates[0] == typedC.updatesOld[0] {
		t.Fatalf("the typed consumer wants its own old and new: %d updates", len(typedC.updates))
	}
	if got := TypedPodDecodesForTest() - typedDecodes; got != 1 {
		t.Fatalf("a resync decoded %d typed pods, want 1", got)
	}

	// A real update: another stored object, the same (empty-in-fakes) version.
	same := storedAt(t, NewTestManagedInformer([]interface{}{formPod("p1", "1")}), "team-a/p1")
	forwarder.OnUpdate(stored, same)
	if len(decliner.updates) != 1 {
		t.Fatal("a real update did not reach a consumer that declines the resync")
	}
}

// With the compact cache off a member stores Unstructured: no consumer — in the
// replay, a live event or a retract — gets the store's own object.
func TestNamespaceSetForms_NoConsumerGetsTheStoresUnstructured(t *testing.T) {
	store := cache.NewStore(cache.MetaNamespaceKeyFunc)
	_ = store.Add(formPod("p1", "1"))
	mi := &ManagedInformer{informer: &fakeSharedIndexInformer{store: store}, status: ACTIVE, stopCh: make(chan struct{}), errorState: &errorState{}}
	set, member, forwarder := formSet(t, mi)
	own := storedAt(t, mi, "team-a/p1")
	storedC, plainC := &storedFormConsumer{}, &formConsumer{}
	register(t, set, storedC, plainC)

	forwarder.OnAdd(own)
	set.retractMember(member)
	for _, got := range [][]interface{}{storedC.adds, plainC.adds, storedC.deletes, plainC.deletes} {
		for _, obj := range got {
			if obj == own {
				t.Fatal("a consumer got the store's own Unstructured")
			}
		}
	}
	if len(storedC.adds) != 2 || len(storedC.deletes) != 1 {
		t.Fatalf("stored consumer: %d adds, %d deletes; want 2 and 1", len(storedC.adds), len(storedC.deletes))
	}
}

// A retract after a compact delivery deletes every row for every consumer, in
// its own form; a row sent but no longer cached goes as a typed tombstone. The
// typed consumer's registration leaves the sent refs typed.
func TestNamespaceSetForms_RetractDeletesInEachForm(t *testing.T) {
	mi := NewTestManagedInformer([]interface{}{formPod("p1", "1")})
	set, member, forwarder := formSet(t, mi)
	stored := storedAt(t, mi, "team-a/p1")
	storedC, typedC, plainC := &storedFormConsumer{}, &typedFormConsumer{}, &formConsumer{}
	register(t, set, storedC, typedC, plainC)
	if ref := member.sent["team-a/p1"]; ref.apiVersion != "v1" || ref.kind != "Pod" {
		t.Fatalf("the replay recorded %+v, want apiVersion v1 and kind Pod", ref)
	}
	gone := storedAt(t, NewTestManagedInformer([]interface{}{formPod("p2", "1")}), "team-a/p2")
	forwarder.OnAdd(gone) // delivered, never cached by this member's store

	set.retractMember(member)

	for name, c := range map[string]*formConsumer{"stored": &storedC.formConsumer, "typed": &typedC.formConsumer, "plain": plainC} {
		byName := map[string]interface{}{}
		for _, obj := range c.deletes {
			byName[nameOf(t, obj)] = obj
		}
		if len(byName) != 2 {
			t.Fatalf("the %s consumer got deletes for %v, want p1 and p2", name, byName)
		}
		tombstone, ok := byName["p2"].(*unstructured.Unstructured)
		if !ok || tombstone.GetKind() != "Pod" || tombstone.GetAPIVersion() != "v1" {
			t.Fatalf("the %s consumer's tombstone of p2 is %#v, want a typed Unstructured", name, byName["p2"])
		}
	}
	assertForms(t, "retract", stored, storedC.deletes[indexOf(t, storedC.deletes, "p1")],
		typedC.deletes[indexOf(t, typedC.deletes, "p1")], plainC.deletes[indexOf(t, plainC.deletes, "p1")])
}

func indexOf(t *testing.T, objects []interface{}, name string) int {
	t.Helper()
	for i, obj := range objects {
		if nameOf(t, obj) == name {
			return i
		}
	}
	t.Fatalf("no %s among %d objects", name, len(objects))
	return -1
}

// The copies made for a set's consumers count in scout_event_object_copies_total
// through the member's counters — the replay as add, a retract as delete; a
// stored consumer's compact object counts nothing.
func TestNamespaceSetForms_CopiesCountThroughTheMember(t *testing.T) {
	mi := NewTestManagedInformer([]interface{}{formPod("p1", "1")})
	mi.resourceType = "pods"
	set, member, _ := formSet(t, mi)
	member.perf = mi.perfCounters()
	copies := func(consumer, stage string) float64 {
		return perf.Value(perf.EventObjectCopies.WithLabelValues("pods", consumer, stage))
	}
	typedAdd, plainAdd := copies(perf.CopyConsumerTypedPod, perf.CopyStageAdd), copies(perf.CopyConsumerHandler, perf.CopyStageAdd)
	typedDelete := copies(perf.CopyConsumerTypedPod, perf.CopyStageDelete)

	register(t, set, &storedFormConsumer{}, &typedFormConsumer{}, &formConsumer{})
	set.retractMember(member)

	if got := copies(perf.CopyConsumerTypedPod, perf.CopyStageAdd) - typedAdd; got != 1 {
		t.Errorf("typed replay copies = %v, want 1", got)
	}
	if got := copies(perf.CopyConsumerHandler, perf.CopyStageAdd) - plainAdd; got != 1 {
		t.Errorf("plain replay copies = %v, want 1 (the stored consumer's counts none)", got)
	}
	if got := copies(perf.CopyConsumerTypedPod, perf.CopyStageDelete) - typedDelete; got != 1 {
		t.Errorf("typed retract copies = %v, want 1", got)
	}
}

// countingDecliner counts how often it is asked whether it declines the resync.
type countingDecliner struct {
	formConsumer
	asked int
}

func (c *countingDecliner) DeclinesResync() bool { c.asked++; return true }

// DeclinesResync is asked once, at registration, as client-go asks a
// handler's options — not on every event.
func TestNamespaceSetForms_DeclinesResyncAskedOnce(t *testing.T) {
	mi := NewTestManagedInformer([]interface{}{formPod("p1", "1")})
	set, _, forwarder := formSet(t, mi)
	stored := storedAt(t, mi, "team-a/p1")
	decliner := &countingDecliner{}
	register(t, set, decliner)

	for i := 0; i < 3; i++ {
		forwarder.OnUpdate(stored, stored)
	}
	if decliner.asked != 1 {
		t.Fatalf("DeclinesResync asked %d times, want once", decliner.asked)
	}
}

// A handover deletes, for every consumer, what the old member sent and the new
// one does not hold.
func TestNamespaceSetForms_HandOverDeletesWhatTheNewMemberLacks(t *testing.T) {
	mi := NewTestManagedInformer([]interface{}{formPod("p1", "1"), formPod("p2", "1")})
	set, old, _ := formSet(t, mi)
	storedC, typedC := &storedFormConsumer{}, &typedFormConsumer{}
	register(t, set, storedC, typedC)
	next := &setMember{namespace: "team-a", mi: NewTestManagedInformer([]interface{}{formPod("p1", "1")}), sent: map[string]sentRef{}}

	set.handOver(old, next, map[string]struct{}{"team-a/p1": {}})

	for name, c := range map[string]*formConsumer{"stored": &storedC.formConsumer, "typed": &typedC.formConsumer} {
		if len(c.deletes) != 1 || nameOf(t, c.deletes[0]) != "p2" {
			t.Fatalf("the %s consumer got %d deletes, want only p2", name, len(c.deletes))
		}
	}
}
