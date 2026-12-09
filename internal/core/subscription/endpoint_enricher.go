// Package subscription provides EndpointEnricher for caching endpoint data.
// EndpointEnricher watches Endpoints and EndpointSlices resources to provide
// real-time endpoint information for service enrichment in structured_data.
//
// One cache serves every watch: a services subscription on all namespaces
// watches the cluster, one on a namespace (or a limited one, per namespace)
// watches that namespace, and both write the same service entries. A
// namespace's entries are therefore cleared only when no watch covers it any
// more — neither its own nor the cluster's — and a watch covers only once
// listed. A released watch's handler writes nothing.
package subscription

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/core/objnum"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// EndpointEnricher caches endpoint data for service enrichment.
// Similar to PodEnricher pattern for metrics.
// Thread-safe for concurrent access.
type EndpointEnricher struct {
	mu           sync.RWMutex
	informerPool *informer.InformerPool
	logger       *logpkg.Logger

	// cache: a service's addresses from the legacy Endpoints API (one object
	// per service).
	cache map[endpointKey][]EndpointAddress

	// sliceCache: a service's addresses per EndpointSlice (EndpointSlices API,
	// several slices per service), sorted by slice name, merged on read. A
	// sorted slice, not a map per service: a few hundred bytes less each.
	sliceCache map[endpointKey][]namedSlice

	// refCount per clusterID/namespace (for both endpoints and endpointslices);
	// "clusterID/" is the watch on the whole cluster.
	namespaceRefs map[string]int

	// Track managed informers and handler registrations for proper release
	// the handlers come off and exactly the acquired
	// informers are released, so a re-Acquire before the TTL adds no duplicate.
	managedInformers map[string]*endpointWatch

	// onChange is called when endpoint data changes (debounced via triggerOnChange).
	// Set once via SetOnChange after SM creation, before first Acquire.
	onChange func(clusterID, namespace, serviceName string)

	// Debounce per-service: coalesce rapid endpoint changes (e.g., rolling update)
	debounceDelay  time.Duration               // default 300ms, overridden from config via SetDebounceDelay
	debounceTimers map[endpointKey]*time.Timer // per service
	debounceMu     sync.Mutex
}

// endpointKey names one service. A struct, not a joined string: a cluster
// name may itself contain "/" (an EKS context's ARN), and a prefix match on
// "cluster/" would reach another cluster's entries.
type endpointKey struct {
	cluster, namespace, service string
}

// namedSlice is one EndpointSlice's addresses.
type namedSlice struct {
	name      string
	addresses []EndpointAddress
}

// EndpointAddress represents a single endpoint address with port and status.
type EndpointAddress struct {
	IP       string
	Port     int32
	Protocol string
	Ready    bool
	PodName  string // optional, from targetRef
}

// NewEndpointEnricher creates a new EndpointEnricher instance.
func NewEndpointEnricher(informerPool *informer.InformerPool, logger *logpkg.Logger) *EndpointEnricher {
	return &EndpointEnricher{
		informerPool:     informerPool,
		logger:           logger,
		cache:            make(map[endpointKey][]EndpointAddress),
		sliceCache:       make(map[endpointKey][]namedSlice),
		namespaceRefs:    make(map[string]int),
		managedInformers: make(map[string]*endpointWatch),
		debounceDelay:    300 * time.Millisecond, // safety fallback (canonical default: lifecycle.go EndpointEnricherDebounce)
		debounceTimers:   make(map[endpointKey]*time.Timer),
	}
}

// SetOnChange sets the callback invoked when endpoint data changes.
// Called ONCE after SM creation, BEFORE first Acquire. Not thread-safe by design.
func (e *EndpointEnricher) SetOnChange(fn func(clusterID, namespace, serviceName string)) {
	e.onChange = fn
}

// SetDebounceDelay sets debounce delay. Called ONCE after SM creation, BEFORE first Acquire.
// Not thread-safe by design (initialization-time only).
func (e *EndpointEnricher) SetDebounceDelay(d time.Duration) {
	e.debounceDelay = d
}

// triggerOnChange schedules debounced callback for service endpoint change.
func (e *EndpointEnricher) triggerOnChange(clusterID, namespace, serviceName string) {
	if e.onChange == nil {
		return
	}

	key := endpointKey{clusterID, namespace, serviceName}

	e.debounceMu.Lock()
	defer e.debounceMu.Unlock()

	if timer, exists := e.debounceTimers[key]; exists {
		timer.Reset(e.debounceDelay)
		return
	}

	e.debounceTimers[key] = time.AfterFunc(e.debounceDelay, func() {
		e.debounceMu.Lock()
		delete(e.debounceTimers, key)
		e.debounceMu.Unlock()

		e.onChange(clusterID, namespace, serviceName)
	})
}

// cancelDebounceTimers stops the pending debounce timers of the services
// uncovered selects.
// Lock ordering: caller (Release) holds e.mu → this method takes e.debounceMu.
// Safe: timer callback uses debounceMu → onChange (no e.mu), no circular dependency.
func (e *EndpointEnricher) cancelDebounceTimers(uncovered func(endpointKey) bool) {
	e.debounceMu.Lock()
	defer e.debounceMu.Unlock()
	for key, timer := range e.debounceTimers {
		if uncovered(key) {
			timer.Stop()
			delete(e.debounceTimers, key)
		}
	}
}

// endpointCacheSyncTimeout is the timeout for waiting endpoint informer cache sync.
// 5 seconds should be plenty for initial cache sync.
const endpointCacheSyncTimeout = 5 * time.Second

// Acquire starts watching endpoints/endpointslices for namespace.
// Internally calls informerPool.GetOrCreate for both resource types.
// Uses reference counting to avoid duplicate watches.
// Waits for cache sync before returning to ensure GetEndpoints() has data.
func (e *EndpointEnricher) Acquire(clusterID, namespace string) error {
	return e.acquire(clusterID, namespace, true)
}

// AcquireNoWait is Acquire without the cache-sync wait, for the per-namespace
// hooks of a limited services subscription: they run on
// the namespace set's goroutine, where a wait of up to 2×5 s per namespace
// would hold back the set's first sync. Endpoints that arrive later re-send
// their service's row through onChange, as any endpoint change does.
func (e *EndpointEnricher) AcquireNoWait(clusterID, namespace string) error {
	return e.acquire(clusterID, namespace, false)
}

func (e *EndpointEnricher) acquire(clusterID, namespace string, wait bool) error {
	e.mu.Lock()

	key := clusterID + "/" + namespace
	e.namespaceRefs[key]++
	if e.namespaceRefs[key] > 1 {
		e.mu.Unlock()
		return nil // Already watching
	}

	watch, err := e.startWatch(clusterID, namespace)
	if err != nil {
		e.namespaceRefs[key]--
		if e.namespaceRefs[key] == 0 {
			delete(e.namespaceRefs, key)
		}
		e.mu.Unlock()
		return err
	}
	e.managedInformers[key] = watch
	endpointsInformer, endpointSlicesInformer := watch.endpoints, watch.slices

	e.mu.Unlock() // Release lock before waiting for cache sync

	if !wait {
		return nil
	}

	// Wait for cache sync to ensure GetEndpoints() has data
	// This prevents race condition where bulk sync happens before cache is populated
	ctx := context.Background()
	syncedEndpoints := endpointsInformer.WaitForCacheSync(ctx, endpointCacheSyncTimeout)
	syncedSlices := endpointSlicesInformer.WaitForCacheSync(ctx, endpointCacheSyncTimeout)

	if syncedEndpoints && syncedSlices {
		e.logger.TypedInfof(logpkg.LogTypeSubscription, "EndpointEnricher acquired and synced: cluster=%s namespace=%s", clusterID, namespace)
	} else {
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster":          clusterID,
			"namespace":        namespace,
			"endpoints_synced": syncedEndpoints,
			"slices_synced":    syncedSlices,
		}).Warn("EndpointEnricher acquired but cache sync timed out")
	}

	return nil
}

// Release decrements refcount, releases informers when 0.
func (e *EndpointEnricher) Release(clusterID, namespace string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	key := clusterID + "/" + namespace
	e.namespaceRefs[key]--
	if e.namespaceRefs[key] > 0 {
		return // Still has references
	}

	// Detach the handlers and release exactly the acquired informers. A handler
	// call already under way still waits for e.mu: released makes it write
	// nothing.
	watch := e.managedInformers[key]
	watch.release()
	watch.stop(e.informerPool)

	delete(e.namespaceRefs, key)
	delete(e.managedInformers, key)

	// Drop what no remaining watch maintains: the timers first, then the
	// entries. Covered entries stay — another watch keeps them current and
	// would send them again only on a change.
	uncovered := e.uncoveredBy(clusterID, namespace)
	e.cancelDebounceTimers(uncovered)
	e.clearCache(uncovered)

	e.logger.TypedInfof(logpkg.LogTypeSubscription, "EndpointEnricher released: cluster=%s namespace=%s", clusterID, namespace)
}

// uncoveredBy selects the services the released watch of namespace (""
// for the whole cluster) maintained and no remaining watch covers: for a
// namespace, its services unless the cluster's watch covers them; for the
// cluster, its services in every namespace without a covering watch of its
// own. Caller holds e.mu.
func (e *EndpointEnricher) uncoveredBy(clusterID, namespace string) func(endpointKey) bool {
	if namespace != "" {
		clusterCovers := e.managedInformers[clusterID+"/"].covers()
		return func(key endpointKey) bool {
			return !clusterCovers && key.cluster == clusterID && key.namespace == namespace
		}
	}
	return func(key endpointKey) bool {
		return key.cluster == clusterID && !e.managedInformers[clusterID+"/"+key.namespace].covers()
	}
}

// endpointWatchAcquireTimeout bounds taking a watch's informers, which runs
// under e.mu: reviving a held informer waits for its old notifications, and
// one of them may be this enricher's handler waiting for e.mu.
const endpointWatchAcquireTimeout = 10 * time.Second

// endpointWatch is one namespace's endpoints and endpointslices informers with
// the enricher's handler registrations on them.
type endpointWatch struct {
	endpoints, slices       *informer.ManagedInformer
	endpointsReg, slicesReg cache.ResourceEventHandlerRegistration
	// synced reports both informers listed; nil while none is held.
	synced func() bool
	// released: Release or a failed start gave the watch up; its handlers'
	// calls still under way write nothing. Under e.mu.
	released bool
}

// covers reports a watch that keeps its namespace's entries current: held
// and listed. One that has not listed yet — or never will, its list refused —
// covers nothing: what it does not maintain is cleared, and its first list
// fills it again. Nil-safe; caller holds e.mu.
func (w *endpointWatch) covers() bool {
	return w != nil && !w.released && w.synced != nil && w.synced()
}

// release marks the watch given up. Nil-safe; caller holds e.mu.
func (w *endpointWatch) release() {
	if w != nil {
		w.released = true
	}
}

// writes reports a watch whose handler may still write: not released.
// Nil-safe (a write tied to no watch); caller holds e.mu.
func (w *endpointWatch) writes() bool {
	return w == nil || !w.released
}

// startWatch acquires both informers and registers removable handlers; on any
// failure it undoes what it took. Caller holds e.mu.
func (e *EndpointEnricher) startWatch(clusterID, namespace string) (*endpointWatch, error) {
	ctx, cancel := context.WithTimeout(context.Background(), endpointWatchAcquireTimeout)
	defer cancel()
	watch := &endpointWatch{}
	fail := func(err error) (*endpointWatch, error) {
		watch.release()
		watch.stop(e.informerPool)
		return nil, err
	}
	var err error
	if watch.endpoints, err = e.informerPool.GetOrCreate(ctx, clusterID, "endpoints", namespace); err != nil {
		return fail(fmt.Errorf("failed to create endpoints informer: %w", err))
	}
	if watch.slices, err = e.informerPool.GetOrCreate(ctx, clusterID, "endpointslices", namespace); err != nil {
		return fail(fmt.Errorf("failed to create endpointslices informer: %w", err))
	}
	if watch.endpointsReg, err = watch.endpoints.AddEventHandlerWithRegistration(e.endpointsHandler(clusterID, watch)); err != nil {
		return fail(fmt.Errorf("failed to register endpoints handler: %w", err))
	}
	if watch.slicesReg, err = watch.slices.AddEventHandlerWithRegistration(e.endpointSlicesHandler(clusterID, watch)); err != nil {
		return fail(fmt.Errorf("failed to register endpointslices handler: %w", err))
	}
	endpoints, endpointSlices := watch.endpoints, watch.slices
	watch.synced = func() bool { return endpoints.HasSynced() && endpointSlices.HasSynced() }
	return watch, nil
}

// stop detaches the handlers and releases the informers it holds. Nil-safe.
func (w *endpointWatch) stop(pool *informer.InformerPool) {
	if w == nil {
		return
	}
	if w.endpoints != nil {
		_ = w.endpoints.RemoveEventHandler(w.endpointsReg)
		_ = pool.ReleaseInformer(w.endpoints)
	}
	if w.slices != nil {
		_ = w.slices.RemoveEventHandler(w.slicesReg)
		_ = pool.ReleaseInformer(w.slices)
	}
}

// GetEndpoints returns cached endpoints for service.
// Merges data from both legacy Endpoints API (cache) and EndpointSlices API (sliceCache).
// EndpointSlices take precedence if both exist (modern K8s 1.21+).
func (e *EndpointEnricher) GetEndpoints(clusterID, namespace, serviceName string) []EndpointAddress {
	e.mu.RLock()
	defer e.mu.RUnlock()

	key := endpointKey{clusterID, namespace, serviceName}
	// First the service's slices (EndpointSlices API - preferred), kept in
	// slice name order.
	switch byName := e.sliceCache[key]; len(byName) {
	case 0:
	case 1:
		return byName[0].addresses
	default:
		var sliceAddresses []EndpointAddress
		for _, slice := range byName {
			sliceAddresses = append(sliceAddresses, slice.addresses...)
		}
		return sliceAddresses
	}

	// Fallback to legacy Endpoints API
	return e.cache[key]
}

// EndpointAddressToMap converts EndpointAddress to map for proto serialization.
// structpb.NewStruct requires map[string]any, not struct.
func EndpointAddressToMap(addr EndpointAddress) map[string]any {
	return map[string]any{
		"ip":       addr.IP,
		"port":     addr.Port,
		"protocol": addr.Protocol,
		"ready":    addr.Ready,
		"podName":  addr.PodName,
	}
}

// EndpointAddressesToMaps converts slice for proto serialization.
func EndpointAddressesToMaps(addrs []EndpointAddress) []any {
	result := make([]any, len(addrs))
	for i, addr := range addrs {
		result[i] = EndpointAddressToMap(addr)
	}
	return result
}

// Helper functions for parsing K8s objects

// extractObjectMap extracts map[string]any from informer object.
// Informers pass *unstructured.Unstructured, not map[string]any directly.
// Handles DeletedFinalStateUnknown tombstones (informer reconnect scenarios).
// pool.go:deepCopyObject preserves tombstone wrapper — unwrap before extraction.
func extractObjectMap(obj interface{}) map[string]any {
	// Handle DeletedFinalStateUnknown tombstone
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		if tombstone.Obj == nil {
			return nil // nil inner object — skip (analogous to manager_event_handler.go)
		}
		return extractObjectMap(tombstone.Obj)
	}
	// Handle *unstructured.Unstructured (from dynamic informer)
	if unstruct, ok := obj.(*unstructured.Unstructured); ok {
		return unstruct.Object
	}
	// Fallback to direct map (for tests or other cases)
	if objMap, ok := obj.(map[string]any); ok {
		return objMap
	}
	return nil
}

func endpointExtractName(obj map[string]any) string {
	metadata, _ := obj["metadata"].(map[string]any)
	name, _ := metadata["name"].(string)
	return name
}

func endpointExtractNamespace(obj map[string]any) string {
	metadata, _ := obj["metadata"].(map[string]any)
	ns, _ := metadata["namespace"].(string)
	return ns
}

func endpointExtractLabelsMap(obj map[string]any) map[string]string {
	metadata, _ := obj["metadata"].(map[string]any)
	labels, _ := metadata["labels"].(map[string]any)
	result := make(map[string]string, len(labels))
	for k, v := range labels {
		if s, ok := v.(string); ok {
			result[k] = s
		}
	}
	return result
}

func extractTargetRefPodName(addr map[string]any) string {
	targetRef, ok := addr["targetRef"].(map[string]any)
	if !ok {
		return ""
	}
	if kind, _ := targetRef["kind"].(string); kind != "Pod" {
		return ""
	}
	name, _ := targetRef["name"].(string)
	return name
}

// Cache helper methods

// endpointsEqual compares two endpoint slices for equality regardless of order.
// Returns true if both slices contain the same endpoint data.
// Handles nil vs nil (true), nil vs empty (true), different lengths (false).
// Clones before sorting to avoid mutating cache data.
// Uses slices.Equal after sorting — EndpointAddress is fully comparable (all fields: string, int32, bool).
func endpointsEqual(a, b []EndpointAddress) bool {
	if len(a) == 0 && len(b) == 0 {
		return true // nil==nil, nil==empty, empty==empty
	}
	if len(a) != len(b) {
		return false
	}

	// Clone before sort to avoid mutating cache slices
	sortedA := slices.Clone(a)
	sortedB := slices.Clone(b)

	compareEndpoints := func(x, y EndpointAddress) int {
		if c := cmp.Compare(x.IP, y.IP); c != 0 {
			return c
		}
		if c := cmp.Compare(x.Port, y.Port); c != 0 {
			return c
		}
		if c := cmp.Compare(x.Protocol, y.Protocol); c != 0 {
			return c
		}
		if c := cmp.Compare(x.PodName, y.PodName); c != 0 {
			return c
		}
		// Ready: false < true (deterministic order for all 5 fields)
		if !x.Ready && y.Ready {
			return -1
		}
		if x.Ready && !y.Ready {
			return 1
		}
		return 0
	}

	slices.SortFunc(sortedA, compareEndpoints)
	slices.SortFunc(sortedB, compareEndpoints)

	// EndpointAddress is comparable (string, int32, bool fields) — slices.Equal works after sorting.
	return slices.Equal(sortedA, sortedB)
}

// updateCache replaces all endpoints for a service (used by Endpoints API),
// written by watch's handler (nil: by no watch). Returns true if endpoint data
// actually changed.
func (e *EndpointEnricher) updateCache(watch *endpointWatch, clusterID, namespace, serviceName string, addresses []EndpointAddress) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !watch.writes() {
		return false
	}

	key := endpointKey{clusterID, namespace, serviceName}
	old := e.cache[key]

	if endpointsEqual(old, addresses) {
		return false // no change
	}

	if len(addresses) == 0 {
		delete(e.cache, key)
	} else {
		e.cache[key] = addresses
	}
	return true
}

// mergeSliceCache merges endpoints from a single EndpointSlice, written by
// watch's handler (nil: by no watch). Multiple slices can exist per service,
// so we track by sliceName. Returns true if data changed for this specific
// slice.
func (e *EndpointEnricher) mergeSliceCache(watch *endpointWatch, clusterID, namespace, serviceName, sliceName string, addresses []EndpointAddress) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !watch.writes() {
		return false
	}

	// Track slices separately, merge on read
	key := endpointKey{clusterID, namespace, serviceName}
	byName := e.sliceCache[key]
	i, found := slices.BinarySearchFunc(byName, sliceName, func(slice namedSlice, name string) int {
		return cmp.Compare(slice.name, name)
	})
	var old []EndpointAddress
	if found {
		old = byName[i].addresses
	}

	if endpointsEqual(old, addresses) {
		return false // no change
	}

	switch {
	case len(addresses) == 0:
		if byName = slices.Delete(byName, i, i+1); len(byName) == 0 {
			delete(e.sliceCache, key)
		} else {
			e.sliceCache[key] = byName
		}
	case found:
		byName[i].addresses = addresses
	default:
		e.sliceCache[key] = slices.Insert(byName, i, namedSlice{name: sliceName, addresses: addresses})
	}
	return true
}

// clearCache drops the entries of the services uncovered selects. Caller
// holds e.mu.
func (e *EndpointEnricher) clearCache(uncovered func(endpointKey) bool) {
	for key := range e.cache {
		if uncovered(key) {
			delete(e.cache, key)
		}
	}
	for key := range e.sliceCache {
		if uncovered(key) {
			delete(e.sliceCache, key)
		}
	}
}

// Handler wrappers (return informer.EventHandler interface)

// The handlers keep the informers' resync: two watches — the
// cluster's and a namespace's — write the same entries, and a handler call
// under way when its watch's Release came, or a lagging informer's last
// write, may leave an older version behind; the resync writes the covering
// informer's current one again.

func (e *EndpointEnricher) endpointsHandler(clusterID string, watch *endpointWatch) informer.EventHandler {
	return &endpointsEventHandler{enricher: e, clusterID: clusterID, watch: watch}
}

func (e *EndpointEnricher) endpointSlicesHandler(clusterID string, watch *endpointWatch) informer.EventHandler {
	return &endpointSlicesEventHandler{enricher: e, clusterID: clusterID, watch: watch}
}

// endpointsEventHandler implements informer.EventHandler for Endpoints
type endpointsEventHandler struct {
	enricher  *EndpointEnricher
	clusterID string
	watch     *endpointWatch // the watch it writes for
}

func (h *endpointsEventHandler) OnAdd(obj interface{}) {
	if objMap := extractObjectMap(obj); objMap != nil {
		if changed := h.enricher.onEndpointsUpdate(h.watch, h.clusterID, objMap); changed {
			name := endpointExtractName(objMap)
			namespace := endpointExtractNamespace(objMap)
			h.enricher.triggerOnChange(h.clusterID, namespace, name)
		}
	}
}

func (h *endpointsEventHandler) OnUpdate(oldObj, newObj interface{}) {
	if objMap := extractObjectMap(newObj); objMap != nil {
		if changed := h.enricher.onEndpointsUpdate(h.watch, h.clusterID, objMap); changed {
			name := endpointExtractName(objMap)
			namespace := endpointExtractNamespace(objMap)
			h.enricher.triggerOnChange(h.clusterID, namespace, name)
		}
	}
}

func (h *endpointsEventHandler) OnDelete(obj interface{}) {
	if objMap := extractObjectMap(obj); objMap != nil {
		name := endpointExtractName(objMap)
		namespace := endpointExtractNamespace(objMap)
		if changed := h.enricher.updateCache(h.watch, h.clusterID, namespace, name, nil); changed {
			h.enricher.triggerOnChange(h.clusterID, namespace, name)
		}
	}
}

// endpointSlicesEventHandler implements informer.EventHandler for EndpointSlices
type endpointSlicesEventHandler struct {
	enricher  *EndpointEnricher
	clusterID string
	watch     *endpointWatch // the watch it writes for
}

func (h *endpointSlicesEventHandler) OnAdd(obj interface{}) {
	if objMap := extractObjectMap(obj); objMap != nil {
		if changed := h.enricher.onEndpointSliceUpdate(h.watch, h.clusterID, objMap); changed {
			labels := endpointExtractLabelsMap(objMap)
			serviceName := labels["kubernetes.io/service-name"]
			if serviceName != "" {
				namespace := endpointExtractNamespace(objMap)
				h.enricher.triggerOnChange(h.clusterID, namespace, serviceName)
			}
		}
	}
}

// OnUpdate also clears the slice from its former service's row when the
// kubernetes.io/service-name label moved or went away: the new object alone no
// longer names that row, and neither resync nor a later event would.
func (h *endpointSlicesEventHandler) OnUpdate(oldObj, newObj interface{}) {
	if oldMap := extractObjectMap(oldObj); oldMap != nil {
		oldService := endpointExtractLabelsMap(oldMap)["kubernetes.io/service-name"]
		newService := ""
		if newMap := extractObjectMap(newObj); newMap != nil {
			newService = endpointExtractLabelsMap(newMap)["kubernetes.io/service-name"]
		}
		if oldService != "" && oldService != newService {
			h.OnDelete(oldObj)
		}
	}
	if objMap := extractObjectMap(newObj); objMap != nil {
		if changed := h.enricher.onEndpointSliceUpdate(h.watch, h.clusterID, objMap); changed {
			labels := endpointExtractLabelsMap(objMap)
			serviceName := labels["kubernetes.io/service-name"]
			if serviceName != "" {
				namespace := endpointExtractNamespace(objMap)
				h.enricher.triggerOnChange(h.clusterID, namespace, serviceName)
			}
		}
	}
}

// OnDelete handles EndpointSlice deletion.
// NOTE: serviceName from labels, sliceName from endpointExtractName (slice name, NOT service).
func (h *endpointSlicesEventHandler) OnDelete(obj interface{}) {
	if objMap := extractObjectMap(obj); objMap != nil {
		labels := endpointExtractLabelsMap(objMap)
		serviceName := labels["kubernetes.io/service-name"]
		if serviceName == "" {
			return // no service association — skip (consistent with onEndpointSliceUpdate early return)
		}
		sliceName := endpointExtractName(objMap) // slice name, NOT service
		namespace := endpointExtractNamespace(objMap)
		if changed := h.enricher.mergeSliceCache(h.watch, h.clusterID, namespace, serviceName, sliceName, nil); changed {
			h.enricher.triggerOnChange(h.clusterID, namespace, serviceName)
		}
	}
}

// onEndpointsUpdate processes Endpoints API events (legacy API).
// Parses subsets[].addresses[] and subsets[].ports[] to extract endpoint addresses.
// Returns true if endpoint data actually changed.
func (e *EndpointEnricher) onEndpointsUpdate(watch *endpointWatch, clusterID string, obj map[string]any) bool {
	name := endpointExtractName(obj) // service name
	namespace := endpointExtractNamespace(obj)
	var addresses []EndpointAddress
	subsets, _ := obj["subsets"].([]any)
	for _, subset := range subsets {
		s, ok := subset.(map[string]any)
		if !ok {
			continue
		}
		ports := endpointPorts(s["ports"])
		addresses = append(addresses, legacyEndpointAddresses(s["addresses"], ports, true)...)
		addresses = append(addresses, legacyEndpointAddresses(s["notReadyAddresses"], ports, false)...)
	}
	return e.updateCache(watch, clusterID, namespace, name, addresses)
}

// onEndpointSliceUpdate processes EndpointSlices API events (modern API, K8s 1.21+).
// Parses endpoints[].addresses[] and ports[] to extract endpoint addresses.
// Returns true if endpoint data actually changed.
func (e *EndpointEnricher) onEndpointSliceUpdate(watch *endpointWatch, clusterID string, obj map[string]any) bool {
	// Get service name from label
	labels := endpointExtractLabelsMap(obj)
	serviceName := labels["kubernetes.io/service-name"]
	if serviceName == "" {
		return false // no service association — no change
	}
	sliceName := endpointExtractName(obj)
	namespace := endpointExtractNamespace(obj)

	endpoints, _ := obj["endpoints"].([]any)
	ports := endpointPorts(obj["ports"])
	var addresses []EndpointAddress
	for _, ep := range endpoints {
		endpoint, ok := ep.(map[string]any)
		if !ok {
			continue
		}
		addresses = append(addresses, sliceEndpointAddresses(endpoint, ports)...)
	}
	return e.mergeSliceCache(watch, clusterID, namespace, serviceName, sliceName, addresses)
}

type endpointPort struct {
	number   int32
	protocol string
}

func endpointPorts(value any) []endpointPort {
	items, _ := value.([]any)
	ports := make([]endpointPort, 0, len(items))
	for _, item := range items {
		port, ok := item.(map[string]any)
		if !ok {
			continue
		}
		// int64 from the informer, float64 from JSON.
		number, _ := objnum.Int64(port["port"])
		protocol, _ := port["protocol"].(string)
		if protocol == "" {
			protocol = "TCP"
		}
		ports = append(ports, endpointPort{number: int32(number), protocol: protocol})
	}
	return ports
}

func legacyEndpointAddresses(value any, ports []endpointPort, ready bool) []EndpointAddress {
	items, _ := value.([]any)
	var addresses []EndpointAddress
	for _, item := range items {
		address, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ip, _ := address["ip"].(string)
		addresses = appendEndpointPorts(addresses, ip, extractTargetRefPodName(address), ports, ready)
	}
	return addresses
}

func sliceEndpointAddresses(endpoint map[string]any, ports []endpointPort) []EndpointAddress {
	items, _ := endpoint["addresses"].([]any)
	ready := true
	if conditions, ok := endpoint["conditions"].(map[string]any); ok {
		if value, ok := conditions["ready"].(bool); ok {
			ready = value
		}
	}
	var addresses []EndpointAddress
	for _, item := range items {
		if ip, ok := item.(string); ok {
			addresses = appendEndpointPorts(addresses, ip, extractTargetRefPodName(endpoint), ports, ready)
		}
	}
	return addresses
}

func appendEndpointPorts(
	addresses []EndpointAddress,
	ip string,
	podName string,
	ports []endpointPort,
	ready bool,
) []EndpointAddress {
	for _, port := range ports {
		addresses = append(addresses, EndpointAddress{
			IP: ip, Port: port.number, Protocol: port.protocol, Ready: ready, PodName: podName,
		})
	}
	return addresses
}
