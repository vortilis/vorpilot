// namespace_set_bench_test.go — how long one member event holds a
// namespace set's fwdMu, with a consumer of each kind — a subscription (takes
// the compact object, decodes it to send: DecodedShared), a metrics aggregator
// (typed pods) and a plain handler (decoded copy).
//
//   - before: what ran under fwdMu when the member bridge decoded the event for
//     the forwarder — a deep copy of old and new for every consumer but the
//     first (the consumers' own work not counted);
//   - after: the forwarder's whole call — each consumer's form and the
//     subscription's decode.
//
// The hold does not depend on the number of members: an event is one member's.
//
//	go test ./internal/kubernetes/informer/ -bench=NamespaceSetEvent -benchmem -run='^$' -count=10
package informer

import (
	"fmt"
	"testing"
)

// benchSubscription decodes a stored object as the subscription's live path
// does.
type benchSubscription struct{ benchHandler }

func (benchSubscription) WantsStoredObjects() {}
func (benchSubscription) OnUpdate(_, newObj interface{}) {
	if IsStored(newObj) {
		benchSink = DecodedShared(newObj).Object
	}
}

func BenchmarkNamespaceSetEvent(b *testing.B) {
	pods := eventBenchPods(b)

	b.Run("before", func(b *testing.B) {
		olds, news := make([]interface{}, len(pods)), make([]interface{}, len(pods))
		for i, pod := range pods {
			olds[i], news[i] = deepCopyObject(pod), deepCopyObject(pod)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			for consumer := 1; consumer < 3; consumer++ {
				benchSink = deepCopyObject(olds[i%len(olds)])
				benchSink = deepCopyObject(news[i%len(news)])
			}
		}
	})

	b.Run("after", func(b *testing.B) {
		benchForward(b, pods, benchSubscription{}, benchTypedHandler{}, benchHandler{})
	})

	// A set usually has one consumer — every subscription and aggregator takes
	// its own: before, it took the bridge's copy and nothing ran under fwdMu
	// but its own work; after, a subscription decodes there.
	b.Run("subscription_only/after", func(b *testing.B) {
		benchForward(b, pods, benchSubscription{})
	})
}

// BenchmarkNamespaceSetReplay: a consumer's registration on a set of 50
// namespaces × 100 pods — the replay runs under fwdMu, one object at a time: a
// subscription takes the compact objects, a typed consumer decodes each.
//
//	go test ./internal/kubernetes/informer/ -bench=NamespaceSetReplay -benchmem -run='^$' -count=5
func BenchmarkNamespaceSetReplay(b *testing.B) {
	pods := eventBenchPods(b)
	set := &NamespaceSetInformer{members: map[string]*setMember{}, consumers: map[*setRegistration]setConsumer{}}
	for n := 0; n < 50; n++ {
		namespace := fmt.Sprintf("team-%02d", n)
		objects := make([]interface{}, 0, 100)
		for i, c := range freshCopies(pods, 100) {
			c.Namespace, c.Name = namespace, fmt.Sprintf("pod-%03d", i)
			objects = append(objects, c)
		}
		set.members[namespace] = &setMember{namespace: namespace, mi: NewTestManagedInformer(objects), sent: map[string]sentRef{}}
	}
	for name, handler := range map[string]EventHandler{"subscription": benchSubscription{}, "typed": benchTypedHandler{}} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				reg, err := set.AddEventHandlerWithRegistration(handler)
				if err != nil {
					b.Fatal(err)
				}
				_ = set.RemoveEventHandler(reg)
			}
		})
	}
}

func benchForward(b *testing.B, pods []*compactObject, handlers ...EventHandler) {
	set := &NamespaceSetInformer{consumers: map[*setRegistration]setConsumer{}}
	for _, handler := range handlers {
		set.consumers[&setRegistration{set: set}] = setConsumer{handler: handler}
	}
	forwarder := &memberForwarder{set: set, member: &setMember{sent: map[string]sentRef{}}}
	olds, news := freshCopies(pods, b.N), freshCopies(pods, b.N)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		forwarder.OnUpdate(olds[i], news[i])
	}
}
