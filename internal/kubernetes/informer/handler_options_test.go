// handler_options_test.go — a handler that declines the resync gets
// none on a real SharedIndexInformer, real updates still reach it, and revive
// registers it with the same options.
package informer

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
	fcache "k8s.io/client-go/tools/cache/testing"
)

// resyncRecorder counts updates whose old and new share a resourceVersion
// (resyncs) and the others.
type resyncRecorder struct {
	declines bool
	mu       sync.Mutex
	resyncs  int
	updates  int
}

func (r *resyncRecorder) OnAdd(interface{})    {}
func (r *resyncRecorder) OnDelete(interface{}) {}
func (r *resyncRecorder) OnUpdate(oldObj, newObj interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if oldObj.(*corev1.Pod).ResourceVersion == newObj.(*corev1.Pod).ResourceVersion {
		r.resyncs++
	} else {
		r.updates++
	}
}
func (r *resyncRecorder) DeclinesResync() bool { return r.declines }

func (r *resyncRecorder) counts() (resyncs, updates int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resyncs, r.updates
}

func TestHandlerOptions(t *testing.T) {
	assert.Nil(t, handlerOptions(benchHandler{}).ResyncPeriod, "a handler that cannot decline keeps the default")
	assert.Nil(t, handlerOptions(&resyncRecorder{}).ResyncPeriod)
	period := handlerOptions(&resyncRecorder{declines: true}).ResyncPeriod
	require.NotNil(t, period)
	assert.Zero(t, *period)
}

// runResyncInformer starts a 1 s resync informer over source, with keeper (a
// handler that keeps the resync) registered before register adds the others.
func runResyncInformer(t *testing.T, source *fcache.FakeControllerSource, register func(cache.SharedIndexInformer)) *resyncRecorder {
	t.Helper()
	inner := cache.NewSharedIndexInformer(source, &corev1.Pod{}, time.Second, cache.Indexers{})
	mi := &ManagedInformer{resourceType: "pods"}
	keeper := &resyncRecorder{}
	_, err := mi.attachHandler(inner, keeper, newDispatchGeneration())
	require.NoError(t, err)
	register(inner)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go inner.Run(stop)
	require.True(t, cache.WaitForCacheSync(stop, inner.HasSynced))
	require.Eventually(t, func() bool { resyncs, _ := keeper.counts(); return resyncs >= 2 },
		10*time.Second, 50*time.Millisecond, "the informer never resynced")
	return keeper
}

func TestAttachHandler_ADeclinerGetsNoResyncButEveryUpdate(t *testing.T) {
	source := fcache.NewFakeControllerSource()
	source.Add(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"}})
	registered := &resyncRecorder{declines: true}
	runResyncInformer(t, source, func(inner cache.SharedIndexInformer) {
		mi := &ManagedInformer{resourceType: "pods", informer: inner, dispatch: newDispatchGeneration()}
		_, err := mi.AddEventHandlerWithRegistration(registered)
		require.NoError(t, err)
	})

	resyncs, _ := registered.counts()
	assert.Zero(t, resyncs, "the decliner got a resync")
	source.Modify(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default", Labels: map[string]string{"v": "2"}}})
	require.Eventually(t, func() bool { _, updates := registered.counts(); return updates == 1 },
		5*time.Second, 20*time.Millisecond, "a real update did not reach the decliner")
}

func TestReregisterHandlers_KeepTheDeclinedResync(t *testing.T) {
	source := fcache.NewFakeControllerSource()
	source.Add(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"}})
	registered := &resyncRecorder{declines: true}
	runResyncInformer(t, source, func(inner cache.SharedIndexInformer) {
		mi := &ManagedInformer{
			resourceType: "pods", informer: inner, dispatch: newDispatchGeneration(),
			withRegistrationHandlers: registeredForTest(registered),
		}
		mi.reregisterHandlersUnderLock()
	})

	resyncs, _ := registered.counts()
	assert.Zero(t, resyncs, "revive registered the decliner with a resync")
}
