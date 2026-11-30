// shared_decode_test.go — the readers of one event share one decode
// of a stored object; a failure is shared too and never retried in a loop; a
// decode the GC has taken is replaced once. Not parallel: DecodesForTest is
// process-wide.
package informer

import (
	"reflect"
	"runtime"
	"sync"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"
)

func sharedDecodePod(t *testing.T) *compactObject {
	t.Helper()
	c, err := cachedForm(buildUnstructuredPod("pod-1"), nil, true, false)
	require.NoError(t, err)
	return c.(*compactObject)
}

// readTogether has n goroutines read obj at once, behind a barrier.
func readTogether(obj interface{}, n int) []SharedDecode {
	out := make([]SharedDecode, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out[i] = DecodedShared(obj)
		}()
	}
	close(start)
	wg.Wait()
	return out
}

func TestDecodedShared_ConcurrentReadersShareOneDecode(t *testing.T) {
	c := sharedDecodePod(t)
	before := DecodesForTest()
	results := readTogether(c, 16)

	assert.Equal(t, int64(1), DecodesForTest()-before, "one decode for every reader")
	decoders := 0
	for _, r := range results {
		require.False(t, r.Failed())
		assert.Same(t, results[0].Object, r.Object)
		assert.False(t, r.Collected)
		if r.Decoded {
			decoders++
		}
	}
	assert.Equal(t, 1, decoders, "exactly one reader decoded")
	assert.Equal(t, "pod-1", results[0].Object.(*unstructured.Unstructured).GetName())
}

func TestDecodedShared_AFailureIsSharedAndNotRetried(t *testing.T) {
	broken := BrokenStoredObjectForTest("default", "pod-1", "uid-1", "10").(*compactObject)
	before := DecodesForTest()
	results := readTogether(broken, 8)
	results = append(results, DecodedShared(broken))

	assert.Equal(t, int64(1), DecodesForTest()-before, "the failure is remembered")
	decoders := 0
	for _, r := range results {
		assert.True(t, r.Failed())
		assert.False(t, r.Collected)
		if r.Decoded {
			decoders++
		}
	}
	assert.Equal(t, 1, decoders)
}

func TestDecodedShared_APanickingDecodeLeavesTheMemoFailed(t *testing.T) {
	saved := memoDecode
	t.Cleanup(func() { memoDecode = saved })
	memoDecode = func(*compactObject) (*unstructured.Unstructured, error) { panic("decode") }
	c := sharedDecodePod(t)

	assert.Panics(t, func() { DecodedShared(c) }, "the decoder's panic is its own")
	memoDecode = saved
	before := DecodesForTest()
	r := DecodedShared(c)
	assert.True(t, r.Failed(), "the others take it as a failure")
	assert.False(t, r.Decoded)
	assert.Zero(t, DecodesForTest()-before, "not mistaken for a collected decode")
}

// decodeAndDrop decodes c and lets the result go, out of the caller's frame so
// nothing keeps it alive.
//
//go:noinline
func decodeAndDrop(c *compactObject) bool {
	return !DecodedShared(c).Failed()
}

func TestDecodedShared_ACollectedDecodeIsReplacedOnce(t *testing.T) {
	c := sharedDecodePod(t)
	require.True(t, decodeAndDrop(c))
	for i := 0; i < 10 && c.memo.Load().ref.Value() != nil; i++ {
		runtime.GC()
	}
	require.Nil(t, c.memo.Load().ref.Value(), "the GC did not free the decode")

	before := DecodesForTest()
	results := readTogether(c, 8)
	assert.Equal(t, int64(1), DecodesForTest()-before, "one new decode for every reader")
	collected := 0
	for _, r := range results {
		require.False(t, r.Failed())
		assert.Same(t, results[0].Object, r.Object)
		if r.Collected {
			collected++
		}
	}
	assert.Equal(t, 1, collected, "only the reader that replaced the memo counts it")
}

func TestDecodedShared_TombstonesKeepTheirWrapper(t *testing.T) {
	c := sharedDecodePod(t)
	tombstone := cache.DeletedFinalStateUnknown{Key: "default/pod-1", Obj: c}

	first, second := DecodedShared(tombstone), DecodedShared(tombstone)
	a, ok := first.Object.(cache.DeletedFinalStateUnknown)
	require.True(t, ok)
	b, ok := second.Object.(cache.DeletedFinalStateUnknown)
	require.True(t, ok)
	assert.Equal(t, "default/pod-1", a.Key)
	assert.Same(t, a.Obj, b.Obj, "the decode inside is shared")
	assert.Same(t, c, tombstone.Obj, "the caller's tombstone is untouched")

	broken := cache.DeletedFinalStateUnknown{Key: "default/pod-1", Obj: BrokenStoredObjectForTest("default", "pod-1", "uid-1", "10")}
	assert.True(t, DecodedShared(broken).Failed())
}

func TestDecodedShared_AnythingElsePassesAsItIs(t *testing.T) {
	u := buildUnstructuredPod("pod-1")
	r := DecodedShared(u)
	assert.Same(t, u, r.Object)
	assert.False(t, r.Decoded)
}

// DeepCopyObject copies field by field: a field added to compactObject must be
// added there too, or copies lose it silently.
func TestCompactObject_DeepCopyCopiesEveryFieldButTheMemo(t *testing.T) {
	c, err := toCompact(testPod("a"), corev1.SchemeGroupVersion, false)
	require.NoError(t, err)
	_ = c.podSummary() // the summary is shared with the copy
	// readable gives an unexported field's value too.
	readable := func(v reflect.Value) interface{} {
		return reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Interface()
	}
	copied := reflect.ValueOf(c.DeepCopyObject()).Elem()
	original := reflect.ValueOf(c).Elem()
	for i := 0; i < original.NumField(); i++ {
		name := original.Type().Field(i).Name
		if name == "memo" {
			continue
		}
		require.False(t, original.Field(i).IsZero(), "the fixture leaves %s empty", name)
		assert.Equal(t, readable(original.Field(i)), readable(copied.Field(i)), "DeepCopyObject drops %s", name)
	}
}

// DeepCopyObject leaves the memo behind and races no reader (-race).
func TestCompactObject_DeepCopyRacesNoSharedDecode(t *testing.T) {
	c := sharedDecodePod(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); DecodedShared(c) }()
		go func() {
			defer wg.Done()
			assert.Nil(t, c.DeepCopyObject().(*compactObject).memo.Load(), "a copy starts without a memo")
		}()
	}
	wg.Wait()
}
