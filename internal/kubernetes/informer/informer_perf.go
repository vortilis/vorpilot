// informer_perf.go — level A performance counters of one ManagedInformer.
// The per-resource children are resolved once per informer, so the
// hot paths (watch events, cache reads, handler deliveries) only increment.
package informer

import (
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/observability/ops"
	"vortilis.com/vorpilot/internal/observability/perf"
)

type informerPerf struct {
	watchEvents map[watch.EventType]prometheus.Counter
	watchOther  prometheus.Counter
	reads       map[string]prometheus.Counter
	readObjects map[string]prometheus.Counter
	// copies: objects the event bridge — or a NamespaceSet's forwarder, per
	// consumer — built for a handler, by consumer and stage;
	// resolved once, so a delivery hashes no labels.
	copies map[copyKey]prometheus.Counter
}

type copyKey struct{ consumer, stage string }

// bridgeCopyStages are the stages the delivery functions count (deliverAdd /
// deliverUpdate / deliverDelete: the bridge and a NamespaceSet's forwarder).
var bridgeCopyStages = []string{perf.CopyStageAdd, perf.CopyStageUpdateOld, perf.CopyStageUpdateNew, perf.CopyStageResync, perf.CopyStageDelete}

func newInformerPerf(resource string) *informerPerf {
	p := &informerPerf{
		watchEvents: make(map[watch.EventType]prometheus.Counter, 5),
		watchOther:  perf.InformerWatchEvents.WithLabelValues(resource, "OTHER"),
		reads:       make(map[string]prometheus.Counter, 5),
		readObjects: make(map[string]prometheus.Counter, 5),
		copies:      make(map[copyKey]prometheus.Counter, 10),
	}
	// Typed pods exist only on a pods informer: no zero series elsewhere.
	consumers := []string{perf.CopyConsumerHandler}
	if resource == "pods" {
		consumers = append(consumers, perf.CopyConsumerTypedPod)
	}
	for _, consumer := range consumers {
		for _, stage := range bridgeCopyStages {
			p.copies[copyKey{consumer, stage}] = perf.EventObjectCopies.WithLabelValues(resource, consumer, stage)
		}
	}
	for _, t := range []watch.EventType{watch.Added, watch.Modified, watch.Deleted, watch.Bookmark, watch.Error} {
		p.watchEvents[t] = perf.InformerWatchEvents.WithLabelValues(resource, string(t))
	}
	for _, op := range []string{perf.ReadListCopies, perf.ReadPodSummaries, perf.ReadPodPlacements, perf.ReadGetObject, perf.ReadGetField, perf.ReadExists, perf.ReadHandlerCall} {
		p.reads[op] = perf.CacheReads.WithLabelValues(resource, op)
		// A delivery hands one object (two for an update) by definition: no
		// objects series for it, so none sits at zero.
		if op != perf.ReadHandlerCall {
			p.readObjects[op] = perf.CacheReadObjects.WithLabelValues(resource, op)
		}
	}
	return p
}

// perfCounters returns the informer's counters; created on first use, so a
// hand-built ManagedInformer (tests) needs no setup.
func (mi *ManagedInformer) perfCounters() *informerPerf {
	mi.perfOnce.Do(func() { mi.perf = newInformerPerf(mi.resourceType) })
	return mi.perf
}

// countRead records one cache read handing out objects objects.
func (mi *ManagedInformer) countRead(op string, objects int) {
	p := mi.perfCounters()
	p.reads[op].Inc()
	if objects > 0 {
		p.readObjects[op].Add(float64(objects))
	}
}

// countWatchEvent records one watch event received by the informer.
func (mi *ManagedInformer) countWatchEvent(t watch.EventType) {
	p := mi.perfCounters()
	if c, ok := p.watchEvents[t]; ok {
		c.Inc()
		return
	}
	p.watchOther.Inc()
}

// countCopy records an object a delivery built for handler at stage; nothing
// when the handler took the stored object itself (copied false). Nil-safe: a
// hand-built namespace set member (tests) has no counters.
func (p *informerPerf) countCopy(handler EventHandler, stage string, copied bool) {
	if p == nil || !copied {
		return
	}
	consumer := perf.CopyConsumerHandler
	if _, typed := handler.(TypedPodHandler); typed {
		consumer = perf.CopyConsumerTypedPod
	}
	// A pair without a series (a typed handler off a pods informer) is not
	// counted rather than a nil counter on the event path.
	if counter, ok := p.copies[copyKey{consumer, stage}]; ok {
		counter.Inc()
	}
}

// countList records one LIST page of the informer's reflector, and its duration
// when level B is on (started from perf.Start).
func countList(mi *ManagedInformer, list runtime.Object, format string, started time.Time) {
	objects := meta.LenList(list)
	perf.InformerLists.WithLabelValues(mi.resourceType, format).Inc()
	perf.InformerListObjects.WithLabelValues(mi.resourceType, format).Add(float64(objects))
	perf.ObserveSince(perf.InformerListDuration, started, ops.ClusterName(mi.clusterName), mi.resourceType, format)
}

// countListError records one failed LIST page; its duration goes to the same
// histogram, so timed-out LISTs show at the top of it.
func countListError(mi *ManagedInformer, format string, started time.Time) {
	perf.InformerListErrors.WithLabelValues(mi.resourceType, format).Inc()
	perf.ObserveSince(perf.InformerListDuration, started, ops.ClusterName(mi.clusterName), mi.resourceType, format)
}

// CacheObjectsByResource counts the objects cached by every informer of the
// pool, summed per resource type. Called when /metrics is scraped,
// so the hot paths pay nothing for it.
func (p *InformerPool) CacheObjectsByResource() map[string]int {
	out := make(map[string]int)
	p.informers.Range(func(_, value interface{}) bool {
		mi := value.(*ManagedInformer)
		mi.mutex.RLock()
		if mi.informer != nil && mi.informer.GetStore() != nil {
			out[mi.resourceType] += len(mi.informer.GetStore().ListKeys())
		}
		mi.mutex.RUnlock()
		return true
	})
	return out
}

// HandlersByResource counts the handlers registered on the pool's informers,
// per resource type: a count that grows while the subscriptions and
// aggregators of a cluster do not is a handler left behind by its owner. Reads
// an atomic per informer — a scrape waits for no registration. A namespace
// set's consumers show as one forwarder per member informer; an informer
// already removed from the pool is not counted. Called when /metrics is scraped.
func (p *InformerPool) HandlersByResource() map[string]int {
	out := make(map[string]int)
	p.informers.Range(func(_, value interface{}) bool {
		mi := value.(*ManagedInformer)
		out[mi.resourceType] += int(mi.handlerCount.Load())
		return true
	})
	return out
}

// EntriesByIdentity counts the pool's entries per identity kind:
// scout (Scout's own credential), shared, personal and full; other for a key
// of an unknown kind (none is built today). Called when /metrics is scraped.
func (p *InformerPool) EntriesByIdentity() map[string]int {
	out := make(map[string]int)
	p.informers.Range(func(_, value interface{}) bool {
		out[identityKindLabel(value.(*ManagedInformer).identityKey)]++
		return true
	})
	return out
}

// identityKindLabel names the kind of an entry's key suffix: "" or an
// Identity.Key, "<kind>:<hash>".
func identityKindLabel(keySuffix string) string {
	if keySuffix == "" {
		return "scout"
	}
	kind, _, _ := strings.Cut(keySuffix, ":")
	switch IdentityKind(kind) {
	case IdentityShared:
		return "shared"
	case IdentityPersonal:
		return "personal"
	case IdentityFull:
		return "full"
	default:
		// Never "scout": a caller's entry must not read as Scout's own.
		return "other"
	}
}

// PodSummaryCount counts the compact pods of the pool's caches that hold a
// summary, failed ones aside: with a summary's size it gives what
// the summaries hold. Called when /metrics is scraped; only pods informers are
// walked.
func (p *InformerPool) PodSummaryCount() int {
	n := 0
	p.informers.Range(func(_, value interface{}) bool {
		mi := value.(*ManagedInformer)
		if mi.resourceType != "pods" {
			return true
		}
		for _, obj := range mi.storeList() {
			if c, ok := obj.(*compactObject); ok {
				if s := c.summary.Load(); s != nil && s != failedPodSummary {
					n++
				}
			}
		}
		return true
	})
	return n
}

// CacheBytesKey labels scout_informer_cache_bytes.
type CacheBytesKey struct{ Resource, Format string }

// CacheBytesByResource sums the wire bytes of the compact objects cached by
// every informer of the pool, per resource type and format. Called
// when /metrics is scraped; the store slice is taken under the lock, the sizes
// read after. Unstructured objects (projections, kill switch) are not counted.
func (p *InformerPool) CacheBytesByResource() map[CacheBytesKey]int64 {
	out := make(map[CacheBytesKey]int64)
	p.informers.Range(func(_, value interface{}) bool {
		mi := value.(*ManagedInformer)
		for _, obj := range mi.storeList() {
			if c, ok := obj.(*compactObject); ok {
				out[CacheBytesKey{Resource: mi.resourceType, Format: c.format.String()}] += int64(len(c.raw))
			}
		}
		return true
	})
	return out
}

// CacheBytesByCluster sums the same wire bytes per cluster: the memory a
// replica spends on a cluster, to read against that cluster's size. Called
// when /metrics is scraped.
func (p *InformerPool) CacheBytesByCluster() map[string]int64 {
	out := make(map[string]int64)
	p.informers.Range(func(_, value interface{}) bool {
		mi := value.(*ManagedInformer)
		for _, obj := range mi.storeList() {
			if c, ok := obj.(*compactObject); ok {
				out[mi.clusterName] += int64(len(c.raw))
			}
		}
		return true
	})
	return out
}

// countRebuild records a reflector rebuild or client swap.
func (mi *ManagedInformer) countRebuild(reason string) {
	perf.InformerRebuilds.WithLabelValues(mi.resourceType, reason).Inc()
}
