// pool_credential_rotation_test.go covers holder continuity and reflector generation barriers.
package informer

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type blockedRotationHandler struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *blockedRotationHandler) OnAdd(obj interface{}) {
	pod, ok := obj.(*unstructured.Unstructured)
	if !ok || pod.GetName() != "blocked-rotation" {
		return
	}
	h.once.Do(func() { close(h.entered) })
	<-h.release
}
func (*blockedRotationHandler) OnUpdate(interface{}, interface{}) {}
func (*blockedRotationHandler) OnDelete(interface{})              {}

func TestRefreshClusterCredentialWaitsForOldHandlerGeneration(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	probe := installReviveWatchRegistrationProbe(t, dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := &blockedRotationHandler{entered: make(chan struct{}), release: make(chan struct{})}
	mustRegister(t, mi, handler)
	probe.awaitNext(t)
	createPod(t, dyn, "default", "blocked-rotation")
	select {
	case <-handler.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("old generation handler did not start")
	}
	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- pool.RefreshClusterCredential(context.Background(), reviveTestCluster, true)
	}()
	if !waitFor(t, time.Second, func() bool { return stopChClosed(mi) }) {
		close(handler.release)
		t.Fatal("old reflector was not stopped")
	}
	select {
	case err := <-refreshDone:
		close(handler.release)
		t.Fatalf("refresh returned before old callback drained: %v", err)
	default:
	}
	close(handler.release)
	select {
	case err := <-refreshDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not resume after old callback finished")
	}
}

func TestRefreshClusterCredential_PreservesActiveHolderAcrossTwoRotations(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	probe := installReviveWatchRegistrationProbe(t, dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := newMockRegularHandler()
	mustRegister(t, mi, handler)
	probe.awaitNext(t)
	initialRef := mi.GetRefCount()
	for rotation := 1; rotation <= 2; rotation++ {
		if err := pool.RefreshClusterCredential(context.Background(), reviveTestCluster, false); err != nil {
			t.Fatalf("hold rotation %d: %v", rotation, err)
		}
		if !stopChClosed(mi) || pool.Peek(reviveTestCluster, "pods", "", "") != mi {
			t.Fatalf("rotation %d must retain the stopped holder", rotation)
		}
		if err := pool.RefreshClusterCredential(context.Background(), reviveTestCluster, true); err != nil {
			t.Fatalf("rebuild rotation %d: %v", rotation, err)
		}
		if stopChClosed(mi) || mi.GetRefCount() != initialRef {
			t.Fatalf("rotation %d changed holder identity or refCount", rotation)
		}
		mi.mutex.RLock()
		inner := mi.informer
		mi.mutex.RUnlock()
		if err := pool.RetryClusterCredential(context.Background(), reviveTestCluster, true); err != nil {
			t.Fatalf("retry rotation %d: %v", rotation, err)
		}
		mi.mutex.RLock()
		sameInner := mi.informer == inner
		mi.mutex.RUnlock()
		if !sameInner {
			t.Fatalf("rotation %d retry rebuilt a healthy informer", rotation)
		}
		if !waitFor(t, 5*time.Second, mi.HasSynced) {
			t.Fatalf("rotation %d informer never synced", rotation)
		}
		probe.awaitNext(t)
		podName := fmt.Sprintf("rotation-pod-%d", rotation)
		createPod(t, dyn, "default", podName)
		if !waitFor(t, 5*time.Second, func() bool {
			handler.mu.Lock()
			defer handler.mu.Unlock()
			for _, event := range handler.addedEvents {
				if pod, ok := event.(*unstructured.Unstructured); ok && pod.GetName() == podName {
					return true
				}
			}
			return false
		}) {
			t.Fatalf("rotation %d handler stopped receiving events", rotation)
		}
	}
}
