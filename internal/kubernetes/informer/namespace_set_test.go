// namespace_set_test.go — unit suite for NamespaceSetInformer:
// the union of members, membership changes (replayed Adds, synthetic Deletes,
// no event after detach), RBAC exclusion, the error-episode contract, the
// empty and all-failing sets, non-blocking Close and its releases, the
// deadlock shapes, and leaks.
package informer

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

// recordingConsumer records what a NamespaceSetInformer delivers.
type recordingConsumer struct {
	mu          sync.Mutex
	adds        map[string]int
	deletes     map[string]int
	deletedObjs map[string]interface{} // the last object each key's Delete carried
	updates     int
	errs        []error
	recoveries  int
	retries     int
	onAdd       func()
}

func newRecordingConsumer() *recordingConsumer {
	return &recordingConsumer{adds: map[string]int{}, deletes: map[string]int{}}
}

func keyOf(obj interface{}) string {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		return tombstone.Key
	}
	u, _ := obj.(*unstructured.Unstructured)
	if u == nil {
		return ""
	}
	return u.GetNamespace() + "/" + u.GetName()
}

func (c *recordingConsumer) OnAdd(obj interface{}) {
	c.mu.Lock()
	c.adds[keyOf(obj)]++
	hook := c.onAdd
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
}
func (c *recordingConsumer) OnUpdate(_, _ interface{}) { c.mu.Lock(); c.updates++; c.mu.Unlock() }
func (c *recordingConsumer) OnDelete(obj interface{}) {
	c.mu.Lock()
	c.deletes[keyOf(obj)]++
	if c.deletedObjs == nil {
		c.deletedObjs = map[string]interface{}{}
	}
	c.deletedObjs[keyOf(obj)] = obj
	c.mu.Unlock()
}

func (c *recordingConsumer) lastDeleted(key string) interface{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deletedObjs[key]
}
func (c *recordingConsumer) OnError(err error) {
	c.mu.Lock()
	c.errs = append(c.errs, err)
	c.mu.Unlock()
}
func (c *recordingConsumer) OnRecovery()      { c.mu.Lock(); c.recoveries++; c.mu.Unlock() }
func (c *recordingConsumer) OnRetrying(error) { c.mu.Lock(); c.retries++; c.mu.Unlock() }

func (c *recordingConsumer) added(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.adds[key] > 0
}
func (c *recordingConsumer) deleted(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deletes[key] > 0
}
func (c *recordingConsumer) counts() (errs, recoveries int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.errs), c.recoveries
}

// namespaceDenial refuses LIST of pods in namespace with the authorizer's named-user 403.
func namespaceDenial(dyn *dynamicfake.FakeDynamicClient, namespace string) {
	dyn.PrependReactor("list", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.GetNamespace() != namespace {
			return false, nil, nil
		}
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "",
			fmt.Errorf(`User "system:serviceaccount:team-a:limited" cannot list resource "pods" in API group "" in the namespace %q`, namespace))
	})
}

func acquireSet(t *testing.T, pool *InformerPool, hooks NamespaceSetHooks, namespaces ...string) *NamespaceSetInformer {
	t.Helper()
	set, err := pool.AcquireNamespaceSet(context.Background(), NamespaceSetOptions{
		ClusterName: reviveTestCluster, ResourceType: "pods", Hooks: hooks,
	}, namespaces)
	if err != nil {
		t.Fatalf("AcquireNamespaceSet: %v", err)
	}
	t.Cleanup(set.Close)
	return set
}

func waitSynced(t *testing.T, set *NamespaceSetInformer) {
	t.Helper()
	if !waitFor(t, 5*time.Second, set.HasSynced) {
		t.Fatal("namespace set never synced")
	}
}

func waitNamespaces(t *testing.T, set *NamespaceSetInformer, want ...string) {
	t.Helper()
	ok := waitFor(t, 5*time.Second, func() bool {
		got := set.Namespaces()
		if len(got) != len(want) {
			return false
		}
		for i := range want {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	})
	if !ok {
		t.Fatalf("namespaces = %v, want %v", set.Namespaces(), want)
	}
}

func TestNamespaceSet_UnionReadsAndReplay(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	createPod(t, dyn, "team-a", "a2")
	createPod(t, dyn, "team-b", "b1")
	createPod(t, dyn, "team-x", "x1") // outside the set
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-b", "team-a")
	waitSynced(t, set)
	waitFor(t, 5*time.Second, func() bool { return len(set.ListCachedObjects()) == 3 })

	if got := len(set.ListCachedObjects()); got != 3 {
		t.Fatalf("ListCachedObjects = %d objects, want 3", got)
	}
	if _, ok := set.GetCachedObject("team-a/a1"); !ok {
		t.Fatal("GetCachedObject missed a member's object")
	}
	if _, ok := set.GetCachedObject("team-x/x1"); ok {
		t.Fatal("GetCachedObject found an object outside the set")
	}
	if _, ok := set.GetCachedObject("noslash"); ok {
		t.Fatal("a key without a namespace belongs to no member")
	}
	if value, found, err := set.GetCachedFieldByKey("team-b/b1", "metadata", "name"); err != nil || !found || value != "b1" {
		t.Fatalf("GetCachedFieldByKey = (%v, %v, %v)", value, found, err)
	}

	consumer := newRecordingConsumer()
	reg, err := set.AddEventHandlerWithRegistration(consumer)
	if err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	if !reg.HasSynced() {
		t.Fatal("registration of a synced set reports not synced")
	}
	for _, key := range []string{"team-a/a1", "team-a/a2", "team-b/b1"} {
		if !consumer.added(key) {
			t.Fatalf("consumer was not replayed %s", key)
		}
	}
	if consumer.added("team-x/x1") {
		t.Fatal("consumer got an object outside the set")
	}
}

func TestNamespaceSet_AddAndRemoveNamespaces(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	createPod(t, dyn, "team-b", "b1")
	createPod(t, dyn, "team-c", "c1")
	var mu sync.Mutex
	var attached, detached []string
	hooks := NamespaceSetHooks{
		OnMemberAttached: func(ns string) { mu.Lock(); attached = append(attached, ns); mu.Unlock() },
		OnMemberDetached: func(ns string) { mu.Lock(); detached = append(detached, ns); mu.Unlock() },
	}
	set := acquireSet(t, pool, hooks, "team-a")
	waitSynced(t, set)
	consumer := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}

	set.SetNamespaces([]string{"team-a", "team-b", "team-c"})
	waitNamespaces(t, set, "team-a", "team-b", "team-c")
	if !waitFor(t, 5*time.Second, func() bool { return consumer.added("team-b/b1") && consumer.added("team-c/c1") }) {
		t.Fatal("added namespaces did not replay their objects as Add")
	}

	set.SetNamespaces([]string{"team-a"})
	waitNamespaces(t, set, "team-a")
	if !waitFor(t, 5*time.Second, func() bool { return consumer.deleted("team-b/b1") && consumer.deleted("team-c/c1") }) {
		t.Fatal("removed namespaces did not delete what they delivered")
	}
	if consumer.deleted("team-a/a1") {
		t.Fatal("a kept namespace lost its object")
	}

	createPod(t, dyn, "team-b", "b2")
	time.Sleep(300 * time.Millisecond)
	if consumer.added("team-b/b2") {
		t.Fatal("an event of a detached member reached the consumer")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(attached) != 3 || len(detached) != 2 {
		t.Fatalf("hooks: attached=%v detached=%v, want 3 and 2", attached, detached)
	}
}

// A retracted member's Delete carries the cached object whole — its last state,
// as an informer's own Delete does — so consumers that read the spec (the
// namespace metrics aggregator) can account for the pod leaving.
func TestNamespaceSet_RetractDeliversCachedObjectsWhole(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": "b1", "namespace": "team-b"},
		"spec":     map[string]interface{}{"nodeName": "node-1"},
	}}
	if _, err := dyn.Resource(podsGVR).Namespace("team-b").Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-a", "team-b")
	waitSynced(t, set)
	consumer := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return consumer.added("team-b/b1") }) {
		t.Fatal("team-b/b1 was not delivered")
	}

	set.SetNamespaces([]string{"team-a"})
	if !waitFor(t, 5*time.Second, func() bool { return consumer.deleted("team-b/b1") }) {
		t.Fatal("the retracted member's pod was not deleted")
	}
	deleted, ok := consumer.lastDeleted("team-b/b1").(*unstructured.Unstructured)
	if !ok {
		t.Fatalf("Delete carried %T, want the pod", consumer.lastDeleted("team-b/b1"))
	}
	if _, hasSpec := deleted.Object["spec"]; !hasSpec {
		t.Fatal("the retracted pod's Delete lost its spec")
	}
}

func TestNamespaceSet_ForbiddenMemberIsExcludedQuietly(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	namespaceDenial(dyn, "team-c")
	refused := make(chan string, 4)
	set := acquireSet(t, pool, NamespaceSetHooks{OnForbidden: func(ns string) { refused <- ns }}, "team-a", "team-c")
	consumer := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}

	select {
	case ns := <-refused:
		if ns != "team-c" {
			t.Fatalf("OnForbidden(%q), want team-c", ns)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a namespace RBAC refuses was never excluded")
	}
	waitNamespaces(t, set, "team-a")
	waitSynced(t, set)
	if set.IsInError() {
		t.Fatal("an RBAC exclusion must not put the set in error")
	}
	if errs, _ := consumer.counts(); errs != 0 {
		t.Fatalf("consumer got %d errors for a quiet exclusion", errs)
	}
	if !waitFor(t, 5*time.Second, func() bool { return consumer.added("team-a/a1") }) {
		t.Fatal("the allowed namespace stopped delivering")
	}
}

// R2a: the refused informer already exists and is in error, so attaching the
// member replays OnError(Forbidden) under the member's handlersMutex.
func TestNamespaceSet_ForbiddenCatchUpOnAttachDoesNotDeadlock(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	namespaceDenial(dyn, "team-c")
	existing, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "team-c")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	waitInError(t, existing)

	refused := make(chan struct{}, 1)
	set := acquireSet(t, pool, NamespaceSetHooks{OnForbidden: func(string) { refused <- struct{}{} }}, "team-c")
	select {
	case <-refused:
	case <-time.After(5 * time.Second):
		t.Fatal("catch-up refusal never excluded the member (deadlock?)")
	}
	waitNamespaces(t, set)
	if err := pool.ReleaseInformer(existing); err != nil {
		t.Fatalf("release the pre-existing reference: %v", err)
	}
}

func memberOf(t *testing.T, set *NamespaceSetInformer, namespace string) *memberForwarder {
	t.Helper()
	set.membersMu.RLock()
	defer set.membersMu.RUnlock()
	member := set.members[namespace]
	if member == nil {
		t.Fatalf("no member for %s", namespace)
	}
	return &memberForwarder{set: set, member: member}
}

func TestNamespaceSet_ErrorEpisodeContract(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	createPod(t, dyn, "team-b", "b1")
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-a", "team-b")
	waitSynced(t, set)
	consumer := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}
	a, b := memberOf(t, set, "team-a"), memberOf(t, set, "team-b")
	outage := errors.New("connection refused")

	a.OnError(outage)
	if errs, _ := consumer.counts(); errs != 0 || set.IsInError() {
		t.Fatalf("one failing member of two must stay invisible: errs=%d inError=%v", errs, set.IsInError())
	}
	a.OnRetrying(outage)
	if consumer.retries != 0 {
		t.Fatal("retries outside an episode must not reach the consumer")
	}

	b.OnError(outage)
	if errs, _ := consumer.counts(); errs != 1 || !set.IsInError() {
		t.Fatalf("all members failing must open one episode: errs=%d inError=%v", errs, set.IsInError())
	}
	b.OnRetrying(outage)
	if consumer.retries != 1 {
		t.Fatalf("retries inside the episode = %d, want 1", consumer.retries)
	}

	late := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(late); err != nil {
		t.Fatalf("register late: %v", err)
	}
	if errs, _ := late.counts(); errs != 1 {
		t.Fatalf("a consumer registered during the episode must get a catch-up OnError, got %d", errs)
	}

	a.OnRecovery()
	if _, recoveries := consumer.counts(); recoveries != 1 || set.IsInError() {
		t.Fatalf("one member recovering must close the episode: recoveries=%d inError=%v", recoveries, set.IsInError())
	}

	// A refusal following an outage (seen only through OnRetrying) still excludes (R25).
	refusal := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New(`User "u" cannot watch`))
	b.OnRetrying(refusal)
	waitNamespaces(t, set, "team-a")
}

func TestNamespaceSet_EmptySetIsSyncedWithoutError(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	set := acquireSet(t, pool, NamespaceSetHooks{})
	waitSynced(t, set)
	if set.IsInError() || len(set.ListCachedObjects()) != 0 {
		t.Fatal("an empty set is synced, empty and not in error")
	}
}

func TestNamespaceSet_NotSyncedBeforeFirstSet(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	set := &NamespaceSetInformer{pool: pool, members: map[string]*setMember{}}
	if set.HasSynced() {
		t.Fatal("a set whose first namespaces are not applied yet must not report synced (R23)")
	}
}

func TestNamespaceSet_AllAcquisitionsFailingIsAnError(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	set, err := pool.AcquireNamespaceSet(context.Background(), NamespaceSetOptions{
		ClusterName: reviveTestCluster, ResourceType: "no-such-resource-type",
	}, []string{"team-a"})
	if err != nil {
		t.Fatalf("AcquireNamespaceSet: %v", err)
	}
	t.Cleanup(set.Close)
	consumer := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}
	if !waitFor(t, 5*time.Second, set.IsInError) {
		t.Fatal("a set whose every acquisition failed must be in error")
	}
	if !waitFor(t, 5*time.Second, func() bool { errs, _ := consumer.counts(); return errs == 1 }) {
		t.Fatal("the consumer never learned the acquisition failure")
	}
	if !set.HasSynced() {
		t.Fatal("a set in acquisition error is still synced (nothing to wait for)")
	}
}

func TestNamespaceSet_InvalidNamespaceRefusedBeforeThePool(t *testing.T) {
	pool, _ := newReviveTestPool(t)
	for _, bad := range []string{"Team-A", "a/b", "", "x_y", string(make([]byte, 64))} {
		if _, err := pool.AcquireNamespaceSet(context.Background(), NamespaceSetOptions{
			ClusterName: reviveTestCluster, ResourceType: "pods",
		}, []string{bad}); err == nil {
			t.Fatalf("namespace %q must be refused", bad)
		}
	}
	count := 0
	pool.informers.Range(func(_, _ any) bool { count++; return true })
	if count != 0 {
		t.Fatalf("refused sets created %d informers", count)
	}
	if _, err := NormalizeNamespaceSet([]string{"a", "b", "c"}, 2); err == nil {
		t.Fatal("a set over the limit must be refused")
	}
	normalized, err := NormalizeNamespaceSet([]string{"b", "a", "b"}, 0)
	if err != nil || len(normalized) != 2 || normalized[0] != "a" {
		t.Fatalf("normalize = %v, %v; want sorted unique [a b]", normalized, err)
	}
}

func TestNamespaceSet_CloseReleasesEverything(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	createPod(t, dyn, "team-b", "b1")
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-a", "team-b")
	waitSynced(t, set)
	set.membersMu.RLock()
	members := []*ManagedInformer{set.members["team-a"].mi, set.members["team-b"].mi}
	set.membersMu.RUnlock()

	set.Close()
	set.Close() // idempotent
	select {
	case <-set.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Close never finished")
	}
	for _, mi := range members {
		if got := mi.GetRefCount(); got != 0 {
			t.Fatalf("%s refCount = %d after Close, want 0", mi.GetKey(), got)
		}
		if got := mi.WithRegistrationHandlerCountForTesting(); got != 0 {
			t.Fatalf("%s still has %d registrations after Close", mi.GetKey(), got)
		}
	}
	if _, err := set.AddEventHandlerWithRegistration(newRecordingConsumer()); err == nil {
		t.Fatal("a closed set must refuse new consumers")
	}
}

// Close from inside a consumer callback (under fwdMu) must not deadlock.
func TestNamespaceSet_CloseFromConsumerCallback(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "team-a", "a1")
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-a")
	waitSynced(t, set)
	consumer := newRecordingConsumer()
	consumer.onAdd = set.Close
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}
	select {
	case <-set.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Close from a consumer callback deadlocked")
	}
}

// R2d: a consumer holds fwdMu (blocked in OnAdd) while the member is revived
// (revive waits for in-flight handler calls) and run wants to detach it. Once
// the consumer returns, everything completes: nothing under fwdMu waits on a
// member lock.
func TestNamespaceSet_ReviveWhileForwardingDoesNotDeadlock(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-a")
	waitSynced(t, set)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	consumer := newRecordingConsumer()
	consumer.onAdd = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // let the member's watch start
	createPod(t, dyn, "team-a", "a1")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the consumer never received the pod")
	}

	revived := make(chan error, 1)
	go func() {
		if err := pool.SuspendCluster(reviveTestCluster); err != nil {
			revived <- err
			return
		}
		pool.ResumeCluster(reviveTestCluster)
		mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "team-a")
		if err == nil {
			err = pool.ReleaseInformer(mi)
		}
		revived <- err
	}()
	set.SetNamespaces(nil)
	time.Sleep(200 * time.Millisecond)
	close(release)

	select {
	case err := <-revived:
		if err != nil {
			t.Fatalf("revive: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("revive deadlocked against a forwarding consumer")
	}
	waitNamespaces(t, set)
}

// Concurrent membership changes under a flow of events: no race, no lost
// member, and the final membership wins.
func TestNamespaceSet_ConcurrentSetNamespaces(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	for _, ns := range []string{"team-a", "team-b", "team-c", "team-d"} {
		createPod(t, dyn, ns, "p")
	}
	set := acquireSet(t, pool, NamespaceSetHooks{}, "team-a")
	consumer := newRecordingConsumer()
	if _, err := set.AddEventHandlerWithRegistration(consumer); err != nil {
		t.Fatalf("register: %v", err)
	}
	options := [][]string{{"team-a"}, {"team-a", "team-b"}, {"team-c", "team-d"}, {"team-b", "team-d"}}
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			set.SetNamespaces(options[i%len(options)])
			_ = set.ListCachedObjects()
			_, _ = set.GetCachedObject("team-b/p")
		}(i)
	}
	wg.Wait()
	set.SetNamespaces([]string{"team-b", "team-c"})
	waitNamespaces(t, set, "team-b", "team-c")
}

// No goroutine of a set or its members outlives the pool.
func TestNamespaceSet_NoGoroutineLeak(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	// After the pool: its ClusterManager starts an exec reaper of its own.
	baseline := goleak.IgnoreCurrent()
	createPod(t, dyn, "team-a", "a1")
	namespaceDenial(dyn, "team-c")
	set, err := pool.AcquireNamespaceSet(context.Background(), NamespaceSetOptions{
		ClusterName: reviveTestCluster, ResourceType: "pods",
	}, []string{"team-a", "team-c"})
	if err != nil {
		t.Fatalf("AcquireNamespaceSet: %v", err)
	}
	waitSynced(t, set)
	set.SetNamespaces([]string{"team-a"})
	waitNamespaces(t, set, "team-a")

	if err := pool.Stop(5 * time.Second); err != nil {
		t.Fatalf("pool.Stop: %v", err)
	}
	select {
	case <-set.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("pool.Stop did not close the live set")
	}
	goleak.VerifyNone(t, baseline, goleak.IgnoreTopFunction("time.Sleep"))
}
