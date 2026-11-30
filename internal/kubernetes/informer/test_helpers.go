// Package informer - test helpers for creating ManagedInformer instances in tests.
//
// Provides NewTestManagedInformer for use in unit tests across packages
// that need a ManagedInformer with pre-populated cache objects.
package informer

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"
)

// fakeSharedIndexInformer is a minimal SharedIndexInformer implementation for testing.
// Only GetStore() is functional; all other methods are no-ops.
type fakeSharedIndexInformer struct {
	store cache.Store
}

func (f *fakeSharedIndexInformer) GetStore() cache.Store {
	return f.store
}

// Minimal interface compliance (all no-ops):
func (f *fakeSharedIndexInformer) AddEventHandler(handler cache.ResourceEventHandler) (cache.ResourceEventHandlerRegistration, error) {
	return nil, nil
}
func (f *fakeSharedIndexInformer) AddEventHandlerWithResyncPeriod(handler cache.ResourceEventHandler, resyncPeriod time.Duration) (cache.ResourceEventHandlerRegistration, error) {
	return nil, nil
}
func (f *fakeSharedIndexInformer) RemoveEventHandler(handle cache.ResourceEventHandlerRegistration) error {
	return nil
}
func (f *fakeSharedIndexInformer) GetController() cache.Controller    { return nil }
func (f *fakeSharedIndexInformer) Run(stopCh <-chan struct{})         {}
func (f *fakeSharedIndexInformer) RunWithContext(ctx context.Context) {}
func (f *fakeSharedIndexInformer) HasSynced() bool                    { return true }
func (f *fakeSharedIndexInformer) HasSyncedChecker() cache.DoneChecker {
	return SyncedChecker("test informer")
}
func (f *fakeSharedIndexInformer) LastSyncResourceVersion() string { return "" }
func (f *fakeSharedIndexInformer) SetWatchErrorHandler(handler cache.WatchErrorHandler) error {
	return nil
}
func (f *fakeSharedIndexInformer) SetWatchErrorHandlerWithContext(handler cache.WatchErrorHandlerWithContext) error {
	return nil
}
func (f *fakeSharedIndexInformer) SetTransform(handler cache.TransformFunc) error { return nil }
func (f *fakeSharedIndexInformer) AddEventHandlerWithOptions(handler cache.ResourceEventHandler, options cache.HandlerOptions) (cache.ResourceEventHandlerRegistration, error) {
	return nil, nil
}
func (f *fakeSharedIndexInformer) AddIndexers(indexers cache.Indexers) error { return nil }
func (f *fakeSharedIndexInformer) GetIndexer() cache.Indexer                 { return nil }
func (f *fakeSharedIndexInformer) IsStopped() bool                           { return false }

// NewTestManagedInformer creates a ManagedInformer with pre-populated cache objects for testing.
// Objects must implement cache.MetaNamespaceKeyFunc requirements (have ObjectMeta with Name/Namespace).
// Unstructured objects are stored in the compact form a production informer
// keeps (a copy — the caller's fixture is untouched); typed objects
// are stored as given.
func NewTestManagedInformer(objects []interface{}) *ManagedInformer {
	store := cache.NewStore(cache.MetaNamespaceKeyFunc)
	for _, obj := range objects {
		if u, ok := obj.(*unstructured.Unstructured); ok {
			if stored, err := cachedForm(u.DeepCopy(), nil, true, false); err == nil {
				obj = stored
			}
		}
		_ = store.Add(obj)
	}

	return &ManagedInformer{
		informer:   &fakeSharedIndexInformer{store: store},
		status:     ACTIVE,
		stopCh:     make(chan struct{}),
		errorState: &errorState{},
	}
}

// BrokenStoredObjectForTest is a stored compact pod whose bytes do not decode,
// for tests of what a reader does when decoding fails.
func BrokenStoredObjectForTest(namespace, name, uid, resourceVersion string) interface{} {
	return &compactObject{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name, UID: types.UID(uid), ResourceVersion: resourceVersion,
		},
		format: compactJSON, raw: []byte("{"),
	}
}

// BrokenPlacedPodForTest is BrokenStoredObjectForTest with the placement a
// production informer records (node, Running): its pod record needs no decode,
// its summary fails.
func BrokenPlacedPodForTest(namespace, name, uid, node string) interface{} {
	c := BrokenStoredObjectForTest(namespace, name, uid, "1").(*compactObject)
	c.setPlacement(node, corev1.PodRunning)
	return c
}

// TypedPodDecodesForTest is the number of compact pods decoded typed so far in
// the process; same rules as DecodesForTest.
func TypedPodDecodesForTest() int64 { return typedPodDecodes.Load() }

// DecodesForTest is the number of compact objects decoded to Unstructured so
// far in the process; tests compare it before and after a path. The count is
// process-wide: such tests must not run with t.Parallel, nor while another
// test's informers still decode.
func DecodesForTest() int64 { return unstructuredDecodes.Load() }

// StoredObjectForTest returns the store's own object at key — the compact form
// with the compact cache — for tests that assert readers never get it.
func (mi *ManagedInformer) StoredObjectForTest(key string) (interface{}, bool) {
	obj, found, err := mi.storeGet(key)
	return obj, found && err == nil
}
