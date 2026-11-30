// handler_copy_test.go — what each kind of handler gets of a
// stored object.
package informer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"
)

type plainHandler struct{}

func (plainHandler) OnAdd(interface{})                 {}
func (plainHandler) OnUpdate(interface{}, interface{}) {}
func (plainHandler) OnDelete(interface{})              {}

type storedHandler struct{ plainHandler }

func (storedHandler) WantsStoredObjects() {}

type typedHandler struct{ plainHandler }

func (typedHandler) WantsTypedPods() {}

func storedTestPod(t *testing.T) (*compactObject, *unstructured.Unstructured) {
	t.Helper()
	pod := &unstructured.Unstructured{}
	pod.SetAPIVersion("v1")
	pod.SetKind("Pod")
	pod.SetNamespace("default")
	pod.SetName("p1")
	pod.SetUID("uid-1")
	pod.SetResourceVersion("7")
	stored, err := cachedForm(pod.DeepCopy(), nil, true, false)
	require.NoError(t, err)
	return stored.(*compactObject), pod
}

func TestHandlerCopy_StoredObjectHandlerGetsTheCachedObject(t *testing.T) {
	stored, _ := storedTestPod(t)
	before := DecodesForTest()
	same, copied := handlerCopy(storedHandler{}, stored)
	assert.Same(t, stored, same)
	assert.False(t, copied)
	tombstone := cache.DeletedFinalStateUnknown{Key: "default/p1", Obj: stored}
	out, copied := handlerCopy(storedHandler{}, tombstone)
	got, ok := out.(cache.DeletedFinalStateUnknown)
	require.True(t, ok)
	assert.Same(t, stored, got.Obj)
	assert.False(t, copied)
	assert.Equal(t, before, DecodesForTest(), "nothing is decoded for a StoredObjectHandler")
}

func TestHandlerCopy_OthersStillGetTheirOwnCopy(t *testing.T) {
	stored, pod := storedTestPod(t)
	out, copied := handlerCopy(plainHandler{}, stored)
	_, isUnstructured := out.(*unstructured.Unstructured)
	assert.True(t, isUnstructured && copied, "a plain handler gets the decoded object")
	out, copied = handlerCopy(typedHandler{}, stored)
	_, isPod := out.(*corev1.Pod)
	assert.True(t, isPod && copied, "a TypedPodHandler gets a typed pod")

	// A store holding Unstructured (kill switch): a copy even for a
	// StoredObjectHandler — only the immutable compact form is shared.
	got, copied := handlerCopy(storedHandler{}, pod)
	assert.NotSame(t, pod, got)
	assert.False(t, IsStored(got))
	assert.True(t, copied)
}

func TestDecoded_StoredObjectsOnly(t *testing.T) {
	stored, pod := storedTestPod(t)
	decoded, ok := Decoded(stored).(*unstructured.Unstructured)
	require.True(t, ok)
	assert.Equal(t, "p1", decoded.GetName())
	assert.Same(t, pod, Decoded(pod), "a handler's own copy is returned as it is")
	assert.Nil(t, Decoded(BrokenStoredObjectForTest("default", "p1", "uid-1", "7")))
}

func TestMetaOnly_CarriesTypeAndIdentity(t *testing.T) {
	identity := MetaOnly(BrokenStoredObjectForTest("default", "p1", "uid-1", "7"))
	require.NotNil(t, identity)
	assert.Equal(t, "v1", identity.GetAPIVersion())
	assert.Equal(t, "Pod", identity.GetKind())
	assert.Equal(t, "default", identity.GetNamespace())
	assert.Equal(t, "p1", identity.GetName())
	assert.EqualValues(t, "uid-1", identity.GetUID())
	assert.Equal(t, "7", identity.GetResourceVersion())
}
