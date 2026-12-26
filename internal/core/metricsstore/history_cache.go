// history_cache.go — the caches and flights of the usage history:
// histories by object, window and step-aligned end (a key lives one step, so
// no TTL is kept); pod sets by object for PodSetTTL; one flight per history
// key; a per-cluster bound on the histories computed at once.
//
// Lock order: Store.mu, then historyCache.mu — never the other way round, and
// no call out of the package (cluster layer, Watch, I/O) under either.
// A key carries the generation of its cluster's entry, so what a
// flight started before an Invalidate computed never reaches the new entry;
// Invalidate and the idle sweep also drop the cluster's keys at once.
package metricsstore

import (
	"fmt"
	"sync"

	"github.com/hashicorp/golang-lru/v2/simplelru"
	"golang.org/x/sync/singleflight"
)

// historyKey names one history. pattern is a hash of the object's pod
// pattern: a pod set rebuilt with other ReplicaSets is another history.
type historyKey struct {
	cluster   string
	gen       uint64
	kind      TargetKind
	namespace string
	name      string
	uid       string
	window    int64 // seconds
	end       int64 // Unix seconds
	pattern   uint64
}

// podSetKey names one object's pod set; the name is in it besides the UID,
// so an object without a UID (a nonstandard proxy) never takes another's
// pods.
type podSetKey struct {
	cluster   string
	gen       uint64
	kind      TargetKind
	namespace string
	name      string
	uid       string
}

// String keys the single-flight of pod-set builds.
func (k podSetKey) String() string {
	return fmt.Sprintf("%s\x00%d\x00%d\x00%s\x00%s\x00%s", k.cluster, k.gen, k.kind, k.namespace, k.name, k.uid)
}

// clusterSlots bound one cluster's flights: running holds a token per flight
// computing, waiting counts flights started but not yet holding one.
// waiting is guarded by historyCache.mu.
type clusterSlots struct {
	running chan struct{}
	waiting int
}

// historyFlight is one history being computed; waiters read the outcome
// after done is closed.
type historyFlight struct {
	done    chan struct{}
	history *History
	err     error
}

type historyCache struct {
	mu      sync.Mutex
	results *simplelru.LRU[historyKey, *History]
	podSets *simplelru.LRU[podSetKey, *podSet]
	flights map[historyKey]*historyFlight
	// slots bound the histories computed at once per cluster (created on
	// first use, dropped with the cluster).
	slots map[string]*clusterSlots
	// podSetBuilds: one build per object at a time; its own lock.
	podSetBuilds singleflight.Group
	// nodeLabels: the nodes' labels per cluster, reused for NodeLabelsTTL and
	// dropped with the cluster; nodeLabelBuilds as podSetBuilds.
	nodeLabels      map[string]*nodeLabelsEntry
	nodeLabelBuilds singleflight.Group
}

func newHistoryCache(entries, podSets int) *historyCache {
	results, _ := simplelru.NewLRU[historyKey, *History](max(entries, 1), nil) // never fails for a positive size
	sets, _ := simplelru.NewLRU[podSetKey, *podSet](max(podSets, 1), nil)
	return &historyCache{
		results: results, podSets: sets,
		flights: make(map[historyKey]*historyFlight), slots: make(map[string]*clusterSlots),
		nodeLabels: make(map[string]*nodeLabelsEntry),
	}
}

// slotsLocked returns the cluster's slots; c.mu held.
func (c *historyCache) slotsLocked(cluster string, size int) *clusterSlots {
	slots := c.slots[cluster]
	if slots == nil {
		slots = &clusterSlots{running: make(chan struct{}, max(size, 1))}
		c.slots[cluster] = slots
	}
	return slots
}

// dropCluster forgets a cluster's histories, pod sets, node labels and slots. A flight of
// it still running keeps its own slots and publishes nothing (its key
// generation is gone).
func (c *historyCache) dropCluster(cluster string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, key := range c.results.Keys() {
		if key.cluster == cluster {
			c.results.Remove(key)
		}
	}
	for _, key := range c.podSets.Keys() {
		if key.cluster == cluster {
			c.podSets.Remove(key)
		}
	}
	delete(c.slots, cluster)
	delete(c.nodeLabels, cluster)
}

// addNewestLocked keeps history as the only result of key's object and window:
// nobody asks for an earlier end again, and one that took longer than a step to
// compute does not replace a later one. Other histories leave with the LRU; a
// node-groups result is tens of them in size. c.mu held.
func (c *historyCache) addNewestLocked(key historyKey, history *History) {
	for _, other := range c.results.Keys() {
		same := other
		same.end = key.end
		if same != key {
			continue
		}
		if other.end > key.end {
			return
		}
		c.results.Remove(other)
	}
	c.results.Add(key, history)
}

// clear forgets everything (Close).
func (c *historyCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.results.Purge()
	c.podSets.Purge()
	c.slots = make(map[string]*clusterSlots)
	c.nodeLabels = make(map[string]*nodeLabelsEntry)
}

// countCluster is the number of cached histories of a cluster (debug).
func (c *historyCache) countCluster(cluster string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, key := range c.results.Keys() {
		if key.cluster == cluster {
			n++
		}
	}
	return n
}
