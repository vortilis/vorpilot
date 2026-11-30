// live_decode_bench_test.go — what one live event costs the
// subscriptions of one informer, in bytes per event, for 1, 3 and 10
// subscriptions. Each subscription runs on its own goroutine, as client-go
// runs each handler on its own listener, and every event carries a fresh
// stored object. own: each decodes its own copy (the path before the shared
// decode, today the replay and drain); shared: the live path.
//
//	go test ./internal/core/subscription/ -bench=LiveDecode -benchmem -run='^$' -count=10
package subscription

import (
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func benchStoredPod(b *testing.B) runtime.Object {
	b.Helper()
	mi := informer.NewTestManagedInformer([]interface{}{makePodWithRV("uid-1", "10", "pod-1", "default", map[string]string{"app": "a"})})
	obj, ok := mi.StoredObjectForTest("default/pod-1")
	if !ok {
		b.Fatal("no stored pod")
	}
	return obj.(runtime.Object)
}

func BenchmarkLiveDecode(b *testing.B) {
	stored := benchStoredPod(b)
	for _, path := range []struct {
		name string
		path decodePath
	}{{"own", decodeDrain}, {"shared", decodeLive}} {
		for _, subscriptions := range []int{1, 3, 10} {
			b.Run(fmt.Sprintf("%s/subscriptions_%d", path.name, subscriptions), func(b *testing.B) {
				events := make([]runtime.Object, b.N)
				for i := range events {
					events[i] = stored.DeepCopyObject()
				}
				inbox := make([]chan runtime.Object, subscriptions)
				held := make([]interface{}, subscriptions)
				done := make(chan struct{}, subscriptions)
				for w := range inbox {
					inbox[w] = make(chan runtime.Object, 1)
					go func() {
						for obj := range inbox[w] {
							event, _ := decodedForSend(ResourceEvent{Type: "MODIFIED", Object: obj}, "bench-pods", path.path)
							held[w] = event.Object
							done <- struct{}{}
						}
					}()
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					for w := range inbox {
						inbox[w] <- events[i]
					}
					for range inbox {
						<-done
					}
				}
				b.StopTimer()
				for _, ch := range inbox {
					close(ch)
				}
			})
		}
	}
}
