// namespace_source_test.go — NamespaceListSource: served objects
// and stubs, replay, the diff on a scope change (including stub ↔ object), and
// Close.
package access

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

type namespaceRecorder struct {
	mu      sync.Mutex
	adds    []string
	deletes []string
	updates int
}

func nameOf(obj interface{}) string {
	if u, ok := obj.(*unstructured.Unstructured); ok {
		return u.GetName() + "@" + string(u.GetUID())
	}
	return ""
}

func (r *namespaceRecorder) OnAdd(obj interface{}) {
	r.mu.Lock()
	r.adds = append(r.adds, nameOf(obj))
	r.mu.Unlock()
}
func (r *namespaceRecorder) OnUpdate(_, _ interface{}) { r.mu.Lock(); r.updates++; r.mu.Unlock() }
func (r *namespaceRecorder) OnDelete(obj interface{}) {
	r.mu.Lock()
	r.deletes = append(r.deletes, nameOf(obj))
	r.mu.Unlock()
}
func (r *namespaceRecorder) snapshot() (adds, deletes []string, updates int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.adds...), append([]string(nil), r.deletes...), r.updates
}

func TestNamespaceListSource_ObjectsAndStubs(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{})
	registry.SetHints("c1", []string{"team-b", "team-c"})
	source, err := NewNamespaceListSource(context.Background(), acquire(t, registry, "c1"))
	if err != nil {
		t.Fatalf("NewNamespaceListSource: %v", err)
	}
	defer source.Close()

	if names := source.Names(); !equal(names, []string{"team-a", "team-b"}) {
		t.Fatalf("names = %v, want the accessible team-a and team-b (team-c has no rights)", names)
	}
	real, _ := source.GetCachedObject("team-a")
	if real.(*unstructured.Unstructured).GetResourceVersion() != "7" {
		t.Fatal("team-a must be the object the user may GET (resourceVersion 7 from the fake API)")
	}
	stubObj, _ := source.GetCachedObject("team-b")
	stub := stubObj.(*unstructured.Unstructured)
	if len(stub.GetLabels()) != 0 || stub.GetResourceVersion() != stubResourceVersion {
		t.Fatalf("stub = %+v, want no labels and the numeric stub resourceVersion", stub.Object)
	}
	if again := namespaceStub("c1", "team-b"); again.GetUID() != stub.GetUID() || again.GetUID() == "" {
		t.Fatal("a stub's UID must be deterministic and non-empty")
	}
	if errs := validation.IsDNS1123Label(stub.GetName()); len(errs) > 0 {
		t.Fatalf("stub name invalid: %v", errs)
	}

	recorder := &namespaceRecorder{}
	if _, err := source.AddEventHandlerWithRegistration(recorder); err != nil {
		t.Fatal(err)
	}
	if adds, _, _ := recorder.snapshot(); len(adds) != 2 {
		t.Fatalf("replayed %v, want both namespaces", adds)
	}
}

func TestNamespaceListSource_FollowsTheScope(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")
	source, err := NewNamespaceListSource(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	recorder := &namespaceRecorder{}
	if _, err := source.AddEventHandlerWithRegistration(recorder); err != nil {
		t.Fatal(err)
	}

	// team-c gains rights and becomes hinted; team-b's object becomes readable.
	cluster.mu.Lock()
	cluster.rules["team-c"] = []authorizationv1.ResourceRule{readRule("pods")}
	cluster.nsAccess["team-b"] = true
	cluster.mu.Unlock()
	registry.SetHints("c1", []string{"team-b", "team-c"})

	deadline := time.Now().Add(3 * time.Second)
	for !equal(source.Names(), []string{"team-a", "team-b", "team-c"}) {
		if time.Now().After(deadline) {
			t.Fatalf("names = %v, want team-c added", source.Names())
		}
		time.Sleep(20 * time.Millisecond)
	}
	waitFor := func(cond func([]string, []string) bool) {
		t.Helper()
		end := time.Now().Add(3 * time.Second)
		for {
			adds, deletes, _ := recorder.snapshot()
			if cond(adds, deletes) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("adds=%v deletes=%v", adds, deletes)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	stubB := "team-b@" + string(namespaceStub("c1", "team-b").GetUID())
	waitFor(func(adds, deletes []string) bool {
		return containsName(deletes, stubB) && containsName(adds, "team-b@") && containsPrefix(adds, "team-c@")
	})

	// Dropping the hint removes team-b and team-c.
	registry.SetHints("c1", nil)
	waitFor(func(_, deletes []string) bool { return len(deletes) >= 3 })
	if names := source.Names(); !equal(names, []string{"team-a"}) {
		t.Fatalf("names = %v, want only the kubeconfig namespace", names)
	}
}

// The subscription learns of a new set of namespaces, after its rows,
// and of nothing else.
func TestNamespaceListSource_TellsWhenNamesChange(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"team-b"})
	source, err := NewNamespaceListSource(context.Background(), acquire(t, registry, "c1"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	recorder := &namespaceRecorder{}
	if _, err := source.AddEventHandlerWithRegistration(recorder); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen [][]string
	var deletesAtCall [][]string // the rows' deletes already handed over at each call
	source.OnNamesChanged(func() {
		_, deletes, _ := recorder.snapshot()
		mu.Lock()
		seen = append(seen, source.Names())
		deletesAtCall = append(deletesAtCall, deletes)
		mu.Unlock()
	})
	calls := func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		return append([][]string(nil), seen...)
	}

	// The same names, team-b's stub turning into its object: rows change, the
	// set does not. The new hint team-c (no rights, so not served) only makes
	// the scope re-evaluate.
	cluster.mu.Lock()
	cluster.nsAccess["team-b"] = true
	cluster.mu.Unlock()
	registry.SetHints("c1", []string{"team-b", "team-c"})
	stubB := "team-b@" + string(namespaceStub("c1", "team-b").GetUID())
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, deletes, _ := recorder.snapshot(); containsName(deletes, stubB) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("team-b's stub was never replaced by its object")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("called for an unchanged set: %v", got)
	}

	// Dropping the hint removes team-b: called once, with the new names, after the delete.
	registry.SetHints("c1", nil)
	deadline = time.Now().Add(3 * time.Second)
	for len(calls()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("never told that team-b left")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := calls(); len(got) != 1 || !equal(got[0], []string{"team-a"}) {
		t.Fatalf("calls = %v, want one with [team-a]", got)
	}
	// Two deletes of team-b by then: its stub (the first phase) and its object.
	mu.Lock()
	atCall := deletesAtCall[0]
	mu.Unlock()
	teamB := 0
	for _, name := range atCall {
		if strings.HasPrefix(name, "team-b@") {
			teamB++
		}
	}
	if teamB != 2 || !containsName(atCall, stubB) {
		t.Fatalf("deletes at the call = %v: team-b's object row must be gone before the subscription is told", atCall)
	}
}

func TestNamespaceListSource_CloseStopsDelivery(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{})
	source, err := NewNamespaceListSource(context.Background(), acquire(t, registry, "c1"))
	if err != nil {
		t.Fatal(err)
	}
	recorder := &namespaceRecorder{}
	if _, err := source.AddEventHandlerWithRegistration(recorder); err != nil {
		t.Fatal(err)
	}
	source.Close()
	source.Close()
	registry.SetHints("c1", []string{"team-b"})
	time.Sleep(200 * time.Millisecond)
	if adds, _, _ := recorder.snapshot(); len(adds) != 1 {
		t.Fatalf("a closed source delivered %v", adds)
	}
	if _, err := source.AddEventHandlerWithRegistration(&namespaceRecorder{}); err == nil {
		t.Fatal("a closed source must refuse consumers")
	}
}

func containsPrefix(values []string, prefix string) bool {
	for _, value := range values {
		if len(value) >= len(prefix) && value[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}
