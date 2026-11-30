// Package informer - managed_informer.go
//
// ManagedInformer: per-resource informer wrapper with lifecycle tracking,
// ref-counting semantics, TTL management, and resilience error/recovery
// broadcasting. All ManagedInformer methods live here (getters, sync/
// recovery waits, event-handler registration) along with:
//
//   - errorState: private struct tracking error broadcast state
//   - deepCopyObject: safety helper copying objects BEFORE handler dispatch
//     (shared informers hand out one pointer to N handlers → concurrent
//     mutation hazard without copy)
//
// Pool-level operations (InformerPool struct + methods) and supporting
// types (EventHandler interfaces, InformerStatus enum, InformerInfo,
// PoolStats) live in pool.go. Metrics type and wiring in pool_metrics.go.
// Informer creation / TTL lifecycle in pool_informer.go.
package informer

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/observability/ops"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// errorState holds the informer's error state for the resilience mechanism.
// Used to track errors and broadcast them to all subscribed handlers.
type errorState struct {
	// isInError - whether the informer is in an error state
	isInError bool

	// firstErrorTime - time of the first error (to compute downtime)
	firstErrorTime time.Time

	// lastError - the last error
	lastError error

	// errorCount - number of consecutive errors
	errorCount int
}

// classifiedInformerError binds an informer error to the immutable request
// identity and lifecycle callbacks of the ListWatch generation that produced it.
// An old List call may finish after revive has installed a new client; carrying
// the generation here prevents that stale result from being classified or
// projected through the new client's identity.
type classifiedInformerError struct {
	result                   kubernetes.AuthFailureResult
	generation               uint64
	onSignInExpired          func(error)
	onBaseCredentialsFailure func(kubernetes.AuthFailureResult)
	handleOnce               sync.Once
}

func (e *classifiedInformerError) Error() string { return e.result.Err.Error() }
func (e *classifiedInformerError) Unwrap() error { return e.result.Err }

// resourceBinding is the reflector's client together with the error generation of the
// build it belongs to.
type resourceBinding struct {
	generation uint64
	client     resourceClient
}

// registeredHandler tracks a WithRegistration EventHandler across revive cycles
// holder is the handle AddEventHandlerWithRegistration returned —
// the STABLE lookup key, so a later RemoveEventHandler(holder) always resolves (the
// aggregator stores and passes back exactly this value). It carries the CURRENT inner
// SharedIndexInformer registration: reregisterHandlersUnderLock swaps it on each revive,
// and RemoveEventHandler detaches the handler there before pruning the entry. The holder
// is never an inner registration itself — that one pins its informer.
type registeredHandler struct {
	holder  *stableRegistration
	handler EventHandler
}

// ManagedInformer is an informer with a managed lifecycle
type ManagedInformer struct {
	// informer - the client-go SharedIndexInformer that watches resources
	informer cache.SharedIndexInformer
	dispatch *dispatchGeneration // current callback generation; guarded by mutex
	// closeIdle owns only the current reflector's private base transport. After a
	// client swap it also closes the retired transports (closeIdleAndRetired).
	closeIdle func()
	// resource is the client the reflector's List and Watch resolve on every call, so
	// a routine credential renewal swaps it without a rebuild. It is bound
	// to the reflector generation it was built for: a retired reflector's late pages
	// are refused instead of going out through its successor's client.
	resource atomic.Pointer[resourceBinding]
	// retiredCloseIdle closes the transports of swapped-out clients. A swap cannot close
	// them at once — the running watch still holds its connection — so the next List or
	// Watch does, after that watch ended. Guarded by retiredMu, the innermost lock (it is
	// taken under mi.mutex by the stop paths that call closeIdle).
	retiredMu        sync.Mutex
	retiredCloseIdle []func()

	// perf holds this informer's level A counters (informer_perf.go).
	perfOnce sync.Once
	perf     *informerPerf

	// refCount - atomic reference counter of the informer
	refCount int32

	// ttlTimer - timer that automatically removes an unused informer
	ttlTimer *time.Timer

	// ttlDuration - lifetime of an unused informer (copy from the pool)
	ttlDuration time.Duration

	// ttlStartedAt - time the TTL timer was started (to compute the remaining time)
	ttlStartedAt time.Time

	// status - the informer's current status (ACTIVE/STALE)
	status InformerStatus

	// cacheSize - size of the informer's cache (number of objects)
	cacheSize int32

	// mutex - guards access to the fields
	mutex sync.RWMutex

	// stopCh - channel that stops the informer
	stopCh chan struct{}

	// key - the informer's unique key
	key string

	// createdAt - time the informer was created
	createdAt time.Time

	// resourceType - resource type (pods, services, etc)
	resourceType string

	// namespace - the resource's namespace (empty for cluster-scoped)
	namespace string

	// clusterName - cluster name
	clusterName string

	// Immutable identity this informer reads as, used for every rebuild
	// (revive, a remote cluster's credential rotation) via identityContext, and its key
	// suffix (Identity.Key). Set at creation from the identity the caller
	// chose (GetOrCreateAs); empty for a hash-less key, which reads as Scout's
	// own credential. Written before the entry is published, never rewritten.
	// Never retain the request context or bearer token.
	identityKey    string
	identityUser   string
	identityGroups []string

	// projection, when set, replaces the default transform of every object
	// entering the store: the entry keeps only what its one
	// internal reader needs. Set at creation, kept across revives, never
	// rewritten. Only AcquireProjection creates such entries, under keys no
	// request can name.
	projection projectionFunc

	// fieldSelector, when set, goes to the API server on every LIST and WATCH
	// (one object for a detail page). Set at creation by
	// GetOrCreateObject, kept across revives and credential swaps (both build
	// the ListWatch from mi), never rewritten. It makes the entry an object
	// entry (objectEntry), which decides its TTL and that its cache keeps the
	// whole object (trimsForList).
	fieldSelector string

	// logger - logger for error monitoring
	logger *logpkg.Logger

	// handlersMutex - guards the event handlers
	handlersMutex sync.RWMutex

	// reviveMu serializes a revive-in-place rebuild — and ONLY that.
	// It is NOT a reader lock. Two concurrent GetOrCreate on the same dead key
	// must produce exactly ONE rebuild; reviveMu guarantees the second caller blocks,
	// then observes the now-open stopCh and takes the alive branch. The field REBIND of
	// mi.informer/mi.stopCh happens under mi.mutex — the field lock every cache
	// reader already holds (ListCachedObjects, GetIndexer, GetCachedFieldByKey,
	// ListCachedKeys, HasSynced) and under which SuspendCluster closes stopCh.
	// Do NOT take reviveMu in cache readers; do NOT migrate
	// mi.informer/mi.stopCh to atomic.Pointer (rejected:
	// mi.mutex already covers the read path). Lock order inside reviveLocked: reviveMu
	// (held by GetOrCreate) → mi.mutex (brief, for the rebind) → never reversed.
	reviveMu sync.Mutex

	// withRegistrationHandlers tracks every registered handler for central
	// re-registration on revive and for the error/recovery fan-out: the
	// registration binds to the inner SharedIndexInformer that revive replaces, so
	// without tracking the handlers' callbacks would silently stop after a revive.
	// STABLE-KEYED by the holder handle, which carries the MUTABLE inner
	// registration, so the set stays BOUNDED and prunes CORRECTLY across revive: the
	// aggregators re-register on every source reconcile and revive never
	// deletes this *ManagedInformer. RemoveEventHandler prunes by the holder
	// the owner passes back; reregisterHandlersUnderLock swaps only the
	// holder's inner registration on revive, so a later RemoveEventHandler(holder) still
	// resolves. Guarded by handlersMutex.
	withRegistrationHandlers []registeredHandler
	// handlerCount mirrors len(withRegistrationHandlers) for the scrape
	// (HandlersByResource), which must not wait on handlersMutex.
	handlerCount atomic.Int32

	// errorState - the informer's error state (for resilience)
	errorState *errorState

	// errorStateMu - guards the error state
	errorStateMu sync.RWMutex

	// watchTerminated - atomic flag: previous watch terminated with error (primary race fix).
	// Set by monitor() goroutine BEFORE sending to errorCh.
	// Consumed by WatchFunc to ensure isInError=true before handleRecovery().
	watchTerminated atomic.Bool

	// watchTerminatedErr - error from terminated watch.
	// Must be stored BEFORE watchTerminated flag (happens-before guarantee).
	watchTerminatedErr atomic.Pointer[error]

	// watchGeneration - incremented on each WatchFunc call (secondary race fix).
	// Stale monitorErrors goroutines detect generation mismatch and exit.
	watchGeneration atomic.Int64

	// errorGeneration identifies the create/revive ListWatch generation whose
	// immutable auth classifier may update this ManagedInformer. It is independent
	// from watchGeneration because an old LIST may finish after revive, before any
	// watch exists. Incremented once by every successful buildSharedInformer.
	errorGeneration atomic.Uint64

	// watchCloseGrace - grace window before a benign bare watch-close
	// (errWatchClosed) is promoted to a client ERROR. Set from pool.graceDuration
	// in createNewInformer (construction) and re-affirmed in startTTL; the revive
	// path preserves it (same *ManagedInformer identity, field never zeroed).
	// Read-only on the hot path thereafter (no atomic needed — happens-before
	// createNewInformer publishes the *ManagedInformer). armWatchCloseGrace reads
	// it to arm the generation-gated grace timer. Effectively
	// immutable config, so it does not participate in the watchTerminated/
	// watchGeneration atomic ordering — it is config, not mutated state.
	watchCloseGrace time.Duration

	// onSignInExpired is a fallback used by hand-built tests/legacy callers that
	// invoke handleError with an unclassified sign-in error. Production ListWatch
	// errors carry their generation-specific callback in classifiedInformerError,
	// so revive never rewrites a callback that an old request may still read.
	onSignInExpired func(error)
}

// objectEntry reports an entry on one object (GetOrCreateObject): it leaves
// after the short object TTL, and its cache keeps the whole object. Reads only
// fields set at creation and never rewritten, so revives, refreshes and
// credential swaps all see the same answer.
func (mi *ManagedInformer) objectEntry() bool { return mi.fieldSelector != "" }

// trimsForList reports an entry whose cache drops what a list never shows
// (list_trim.go): a list entry. A projection entry builds its own
// reduced object and is left to it.
func (mi *ManagedInformer) trimsForList() bool { return !mi.objectEntry() && mi.projection == nil }

// GetRefCount returns the informer's current refCount (for tests)
func (mi *ManagedInformer) GetRefCount() int32 {
	return atomic.LoadInt32(&mi.refCount)
}

// WithRegistrationHandlerCountForTesting returns len(withRegistrationHandlers) under
// handlersMutex.RLock — FOR TESTS ONLY (cross-package bounded-handler-count
// len() assertion from the subscription package, which cannot read the unexported field).
func (mi *ManagedInformer) WithRegistrationHandlerCountForTesting() int {
	mi.handlersMutex.RLock()
	defer mi.handlersMutex.RUnlock()
	return len(mi.withRegistrationHandlers)
}

// GetStatus returns the informer's current status
func (mi *ManagedInformer) GetStatus() InformerStatus {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	return mi.status
}

// GetCacheSize returns the size of the informer's cache
func (mi *ManagedInformer) GetCacheSize() int32 {
	return atomic.LoadInt32(&mi.cacheSize)
}

// GetCreatedAt returns the time the informer was created
func (mi *ManagedInformer) GetCreatedAt() time.Time {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	return mi.createdAt
}

// GetKey returns the informer's key
func (mi *ManagedInformer) GetKey() string {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	return mi.key
}

// GetTTLRemaining returns the remaining TTL (0 if inactive)
func (mi *ManagedInformer) GetTTLRemaining() time.Duration {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()

	if mi.status != STALE || mi.ttlTimer == nil {
		return 0
	}

	// Computed from the time the TTL timer started
	elapsed := time.Since(mi.ttlStartedAt)
	if elapsed >= mi.ttlDuration {
		return 0
	}
	return mi.ttlDuration - elapsed
}

// updateCacheSize updates the cache size.
// It reads mi.informer under mi.mutex.RLock — the revive write rebinds
// mi.informer under mi.mutex, so this previously-unlocked read is now race-prone.
func (mi *ManagedInformer) updateCacheSize() {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	if mi.informer != nil && mi.informer.GetStore() != nil {
		size := int32(len(mi.informer.GetStore().List()))
		atomic.StoreInt32(&mi.cacheSize, size)
	}
}

// ListCachedObjects returns all objects from the informer's cache.
//
// SAFETY: every element is a copy of the object from the cache store (a compact
// object is decoded). The caller fully owns the returned objects;
// mutations are safe. This is symmetric with the event-handler dispatch path
// (deepCopyObject before handing the object to a handler).
//
// Memory: a transient spike — the decoded cache at the call. For a bulk sync
// that is acceptable (a burst operation). Lookups use GetCachedObject / Exists /
// GetCachedFieldByKey; a pass over pods uses PodSummaries or PodPlacements
// (cache_lists.go).
//
// Prevents the concurrent map read/write fatal error. It used to return
// store.List() directly — shared pointers that were mutated downstream
// (for example the _scout_metrics injection in the streaming manager) while
// other subscriptions read the same object through GetLabels().
func (mi *ManagedInformer) ListCachedObjects() []interface{} {
	raw := mi.storeList()
	if raw == nil {
		return nil
	}
	safe := make([]interface{}, 0, len(raw))
	for _, obj := range raw {
		if copied := deepCopyObject(obj); copied != nil {
			safe = append(safe, copied)
		}
	}
	mi.countRead(perf.ReadListCopies, len(safe))
	return safe
}

// storeList returns the store's objects, taken under mi.mutex and released
// before anyone copies or decodes them: decoding a large cache
// under the read lock would stall a waiting writer (unsubscribe, credential
// swap, revive) and, through it, every other reader. Safe: the store never
// mutates a stored object, an update replaces the pointer.
func (mi *ManagedInformer) storeList() []interface{} {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	if mi.informer == nil || mi.informer.GetStore() == nil {
		return nil
	}
	return mi.informer.GetStore().List()
}

// storeGet is storeList for one key.
func (mi *ManagedInformer) storeGet(key string) (interface{}, bool, error) {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	if mi.informer == nil || mi.informer.GetStore() == nil {
		return nil, false, nil
	}
	return mi.informer.GetStore().GetByKey(key)
}

// GetCachedObject returns a copy of the cached object at key, owned by the
// caller (the Source contract — a compact object is decoded, any
// other is deep-copied). Lookup uses the Store, so the fake test informer
// answers too. For "is it there", use Exists: it decodes nothing.
func (mi *ManagedInformer) GetCachedObject(key string) (interface{}, bool) {
	obj, found, err := mi.storeGet(key)
	if err != nil || !found {
		mi.countRead(perf.ReadGetObject, 0)
		return nil, false
	}
	copied := deepCopyObject(obj)
	if copied == nil {
		mi.countRead(perf.ReadGetObject, 0)
		return nil, false
	}
	mi.countRead(perf.ReadGetObject, 1)
	return copied, true
}

// Exists reports whether key is cached, without decoding or copying anything:
// the per-metric "is it still there" check of subscriptions.
func (mi *ManagedInformer) Exists(key string) bool {
	_, found, err := mi.storeGet(key)
	found = found && err == nil
	if found {
		mi.countRead(perf.ReadExists, 1)
	} else {
		mi.countRead(perf.ReadExists, 0)
	}
	return found
}

// GetCachedFieldByKey returns a DeepCopy of a nested field from the cached object at `key`.
//
// SAFETY: only the extracted value is copied (via unstructured.NestedFieldCopy).
// The rest of the shared object is NOT copied. This is the cheap, safe primitive
// for reading 1–2 specific fields from the informer cache without the
// full-object DeepCopy cost of ListCachedObjects.
//
// Return semantics:
//   - (nil, false, nil)    — key not found OR informer nil OR store nil OR object not *unstructured.Unstructured OR field missing
//   - (nil, false, err)    — NestedFieldCopy or store lookup returned an error
//   - (value, true, nil)   — field extracted (deep-copied if it is a map/slice leaf)
//
// Example (metrics module):
//
//	val, found, err := mi.GetCachedFieldByKey(key, "spec", "nodeName")
//	if err != nil || !found {
//	    continue
//	}
//	nodeName, _ := val.(string)
//
// Avoids the concurrent map read/write race for targeted field reads without
// paying the cost of full-object DeepCopy.
//
// Implementation note: uses cache.Store.GetByKey (not cache.Indexer.GetByKey)
// because the two are equivalent for key lookup and Store is populated in the
// fake test informer while Indexer is nil there. See test_helpers.go.
func (mi *ManagedInformer) GetCachedFieldByKey(key string, fields ...string) (any, bool, error) {
	obj, found, err := mi.storeGet(key)
	if err != nil || !found {
		mi.countRead(perf.ReadGetField, 0)
		return nil, found, err
	}
	mi.countRead(perf.ReadGetField, 1)
	// A compact object decodes whole — fine for a single read; a
	// pass over many pods reads PodPlacements or PodSummaries instead.
	if c, ok := obj.(*compactObject); ok {
		u, err := c.unstructured()
		if err != nil {
			return nil, false, err
		}
		return unstructured.NestedFieldNoCopy(u.Object, fields...)
	}
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, false, nil
	}
	// NestedFieldCopy deep-copies ONLY the extracted leaf. The rest of
	// u.Object is never traversed past the requested path.
	return unstructured.NestedFieldCopy(u.Object, fields...)
}

// ListCachedKeys returns all keys in the informer cache store.
//
// SAFETY: zero-allocation relative to the cached objects — returns only the
// key strings from the store's internal index. Safe for use on the metrics
// hot path where only names are needed (e.g., getAllNodeNames).
//
// Key format (from cache.MetaNamespaceKeyFunc): "namespace/name" for
// namespaced resources, bare "name" for cluster-scoped resources.
//
// Use when the caller needs only namespace/name identification and NOT the
// object contents. For field reads, prefer GetCachedFieldByKey. For full
// objects, use ListCachedObjects.
func (mi *ManagedInformer) ListCachedKeys() []string {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()

	if mi.informer == nil || mi.informer.GetStore() == nil {
		return nil
	}
	return mi.informer.GetStore().ListKeys()
}

// HasSynced returns true if the informer's cache is synced
func (mi *ManagedInformer) HasSynced() bool {
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()

	if mi.informer == nil {
		return false
	}

	return mi.informer.HasSynced()
}

// WaitForCacheSync waits for informer cache to sync or timeout.
// Returns true if cache synced, false if timeout or context cancelled.
// Thread-safe.
//
// Polling interval: 100ms (fast enough for startup, low CPU overhead).
func (mi *ManagedInformer) WaitForCacheSync(ctx context.Context, timeout time.Duration) bool {
	if mi.HasSynced() {
		return true // already synced
	}

	deadline := time.After(timeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-deadline:
			return false // timeout
		case <-ctx.Done():
			return false // cancelled
		case <-ticker.C:
			if mi.HasSynced() {
				return true // synced!
			}
		}
	}
}

// IsInError returns true if the informer is in an error state.
// Thread-safe: uses errorStateMu for synchronization.
//
// Stale cache fix: lets new subscriptions check the error state.
func (mi *ManagedInformer) IsInError() bool {
	mi.errorStateMu.RLock()
	defer mi.errorStateMu.RUnlock()

	if mi.errorState == nil {
		return false
	}

	return mi.errorState.isInError
}

// lastErrorIsForbidden reports whether the informer is in an error episode
// whose latest error is an RBAC Forbidden — a refusal that relisting
// cannot fix. Thread-safe under errorStateMu.
func (mi *ManagedInformer) lastErrorIsForbidden() bool {
	mi.errorStateMu.RLock()
	defer mi.errorStateMu.RUnlock()
	return mi.errorState != nil && mi.errorState.isInError && apierrors.IsForbidden(mi.errorState.lastError)
}

// RefusedByRBAC is lastErrorIsForbidden for other packages: a reader of a
// projection tells a list Scout may not read (a configuration) from one that
// is failing for now.
func (mi *ManagedInformer) RefusedByRBAC() bool { return mi.lastErrorIsForbidden() }

// WaitForRecovery waits for the informer to recover or time out.
// Returns true if it recovered, false on timeout or context cancelled.
// Thread-safe.
//
// Polling interval: 200ms (a balance between latency and CPU usage).
//
// Stale cache fix: waits for recovery before BULK_SYNC.
func (mi *ManagedInformer) WaitForRecovery(ctx context.Context, timeout time.Duration) bool {
	if !mi.IsInError() {
		return true // already OK
	}

	deadline := time.After(timeout)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-deadline:
			return false // timeout
		case <-ctx.Done():
			return false // cancelled
		case <-ticker.C:
			if !mi.IsInError() {
				return true // recovered!
			}
		}
	}
}

// deepCopyObject makes a deep copy of an object from the informer cache.
// A shared informer hands one pointer to the object to all handlers,
// which causes a concurrent map read/write under parallel access.
// This function MUST be called before an object is handed to a handler.
// The exception is the immutable compact object, which a StoredObjectHandler
// gets as is (handler_copy.go).
func deepCopyObject(obj interface{}) interface{} {
	if obj == nil {
		return nil
	}

	// Handle DeletedFinalStateUnknown: copy inner object, keep wrapper.
	// IMPORTANT: DeletedFinalStateUnknown is a value type (a struct, not a pointer).
	// The type assertion makes a copy of the struct, so modifying tombstone.Obj
	// does NOT touch the original in the informer cache. This is safe.
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		tombstone.Obj = deepCopyObject(tombstone.Obj)
		return tombstone
	}

	// A compact cached object is decoded — the result is fresh, so
	// decoding is the copy. A decode failure of our own bytes (a bug) yields nil;
	// callers skip nil.
	if c, ok := obj.(*compactObject); ok {
		u, err := c.unstructured()
		if err != nil {
			return nil
		}
		return u
	}

	// Handle *unstructured.Unstructured (most common path)
	if u, ok := obj.(*unstructured.Unstructured); ok {
		return u.DeepCopy()
	}

	// Handle any runtime.Object
	if rObj, ok := obj.(runtime.Object); ok {
		return rObj.DeepCopyObject()
	}

	// Fallback: return as-is (non-K8s objects, shouldn't happen)
	return obj
}

// AddEventHandlerWithRegistration registers an event handler and returns
// a ResourceEventHandlerRegistration for later removal via RemoveEventHandler —
// the only way to register: a handler for "the informer's whole life" outlived
// its owner whenever the informer outlived it (the node aggregator).
//
// Catch-up: a new ErrorAwareEventHandler of an informer in error gets
// OnError(lastError) at once, under handlersMutex, so broadcastRecovery cannot
// overtake it. Lock order: handlersMutex → errorStateMu.RLock; handleError /
// handleRecovery take errorStateMu, release it, then handlersMutex.RLock.
//
// The handler is ALSO recorded in mi.withRegistrationHandlers as
// {holder, handler}. The returned value is that holder — a stable handle carrying the
// inner registration obtained here — and the caller passes it back to
// RemoveEventHandler. A revive-in-place (pool_revive.go) re-attaches the handler onto the
// rebuilt inner SharedIndexInformer and swaps ONLY the holder's inner registration.
// RemoveEventHandler prunes by the holder, so the set stays BOUNDED and
// prunes CORRECTLY across the aggregators' invalidation-recovery AND revive-while-live
// cycles — no unbounded growth, no duplicate OnAdd on revive. The holder answers
// HasSynced for the current inner informer. Returning client-go's own registration
// instead kept the first inner informer, and its whole store, reachable after every
// revive (its sync checker points at the informer).
//
// The catch-up OnError above is a no-op (type-assert fails) for
// non-ErrorAware handlers.
func (mi *ManagedInformer) AddEventHandlerWithRegistration(handler EventHandler) (cache.ResourceEventHandlerRegistration, error) {
	mi.handlersMutex.Lock()
	defer mi.handlersMutex.Unlock()

	// mi.informer is rebindable by revive (written under mi.mutex). Capture it
	// under mi.mutex.RLock before dereferencing — a
	// handlersMutex-only read races the rebind. Lock order
	// handlersMutex→mi.mutex.RLock matches revive's publication lock order.
	mi.mutex.RLock()
	inner := mi.informer
	dispatch := mi.dispatch
	mi.mutex.RUnlock()

	if inner == nil {
		return nil, fmt.Errorf("informer not yet created, registration unavailable")
	}
	return mi.addEventHandlerToInner(inner, handler, dispatch)
}

func (mi *ManagedInformer) addEventHandlerToInner(
	inner cache.SharedIndexInformer,
	handler EventHandler,
	dispatch *dispatchGeneration,
) (cache.ResourceEventHandlerRegistration, error) {
	reg, err := mi.attachHandler(inner, handler, dispatch)
	if err != nil {
		return nil, err
	}
	holder := newStableRegistration(reg)
	mi.withRegistrationHandlers = append(mi.withRegistrationHandlers, registeredHandler{
		holder: holder, handler: handler,
	})
	mi.handlerCount.Add(1)
	mi.catchUpErrorHandler(handler)
	return holder, nil
}

func (mi *ManagedInformer) catchUpErrorHandler(handler EventHandler) {
	errorAware, ok := handler.(ErrorAwareEventHandler)
	if !ok {
		return
	}
	mi.errorStateMu.RLock()
	inError := mi.errorState != nil && mi.errorState.isInError
	var lastErr error
	if inError {
		lastErr = mi.errorState.lastError
	}
	mi.errorStateMu.RUnlock()
	if !inError || lastErr == nil {
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			ops.CountRecoveredPanic("informer_handler")
			mi.logger.TypedError(logpkg.LogTypeInformer,
				fmt.Sprintf("Handler panicked in catch-up OnError: %v", recovered))
		}
	}()
	errorAware.OnError(lastErr)
}

// RemoveEventHandler removes a previously registered handler using the holder
// returned by AddEventHandlerWithRegistration. Uses K8s 1.27+ API.
//
// It looks up the {holder, handler} entry by the holder the caller passes
// (the aggregators store and re-pass exactly this value), detaches the handler via the
// holder's CURRENT inner registration, then drops the entry — so the tracked set stays
// bounded AND prunes correctly across revive (the aggregators call this on every
// invalidation-recovery; the revive-while-live ordering would orphan a reg-keyed set,
// hence the stable holder key). It reads mi.informer under mi.mutex.Lock — the
// revive write rebinds mi.informer under mi.mutex, so an unlocked read would be
// race-prone.
func (mi *ManagedInformer) RemoveEventHandler(registration cache.ResourceEventHandlerRegistration) error {
	if registration == nil {
		return nil
	}

	// Find the entry by its holder, capture its current inner reg, prune
	// the entry (under handlersMutex, matching the append). An untracked holder (already
	// removed) still names its last inner registration; anything else is detached as is.
	mi.handlersMutex.Lock()
	innerReg := registration
	if holder, ok := registration.(*stableRegistration); ok {
		holder.markRemoved()
		innerReg = holder.current()
		for i, rh := range mi.withRegistrationHandlers {
			if rh.holder == holder {
				// slices.Delete zeroes the vacated tail slot: an append-shift would leave
				// the removed holder there, out of reach of reregisterHandlersUnderLock,
				// pinning the informer of its last inner registration.
				mi.withRegistrationHandlers = slices.Delete(mi.withRegistrationHandlers, i, i+1)
				mi.handlerCount.Add(-1) // only an entry actually removed: a second Remove finds none
				break
			}
		}
	}
	mi.handlersMutex.Unlock()
	if innerReg == nil { // the last revive could not attach it: nothing to detach
		return nil
	}

	// Read mi.informer under mi.mutex — revive rebinds it under the same lock.
	mi.mutex.Lock()
	defer mi.mutex.Unlock()
	if mi.informer == nil {
		return fmt.Errorf("informer not available")
	}
	return mi.informer.RemoveEventHandler(innerReg)
}

// reregisterHandlersUnderLock re-attaches every tracked handler onto the CURRENT
// mi.informer without appending to the tracked set (revive), so all co-holders'
// event callbacks resume on the rebuilt inner informer. For each entry it swaps ONLY
// the holder's inner registration and keeps the holder itself (the
// stable key the caller still references) — so a later RemoveEventHandler(holder)
// still resolves and prunes correctly. Only
// currently-live entries are re-attached — 0 stale handlers (no duplicate OnAdd).
// errorState MUST already be cleared by the caller so no OnError catch-up replays.
//
// Precondition: reviveMu and handlersMutex held by caller; mi.informer points at the fresh informer.
//
// Reader-sweep status: this helper reads the freshly-rebound mi.informer under
// handlersMutex, not mi.mutex — but it runs INSIDE reviveLocked AFTER step 3 wrote
// mi.informer under mi.mutex, and reviveMu serializes revives, so no concurrent revive can
// re-rebind during the re-attach. It is the documented revive-side exception in the
// reader-completeness test's allow-list (single-writer under reviveMu), NOT a racy reader.
func (mi *ManagedInformer) reregisterHandlersUnderLock() {
	// Stable-key set: re-attach exactly the live
	// entries onto the NEW inner informer and swap ONLY the holder's inner registration —
	// the old one belongs to the dead informer and must not stay reachable. The holder is
	// the STABLE key the caller still passes to RemoveEventHandler; it MUST NOT change.
	// Do NOT append new entries.
	for _, rh := range mi.withRegistrationHandlers {
		newInnerReg, err := mi.attachHandler(mi.informer, rh.handler, mi.dispatch)
		if err != nil {
			// The fresh informer has not started, so client-go does not refuse here; if
			// it ever does, the holder reports unsynced rather than keep the dead inner.
			mi.logger.TypedErrorf(logpkg.LogTypeInformer,
				"Re-attaching a registered handler on revive of %s failed: %v", mi.key, err)
			newInnerReg = nil
		}
		rh.holder.set(newInnerReg)
	}
}

// bridgeForGeneration builds the deepCopy event-handler bridge every registration
// attaches (attachHandler). The deepCopyObject copy is the concurrent-mutation safety guarantee
// (shared informer hands one pointer to N handlers); handlerCopy (handler_copy.go)
// decides what each handler gets.
func bridgeForGeneration(handler EventHandler, dispatch *dispatchGeneration, p *informerPerf) cache.ResourceEventHandlerFuncs {
	delivered := p.reads[perf.ReadHandlerCall]
	return cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if !dispatch.enter() {
				return
			}
			defer dispatch.leave()
			delivered.Inc()
			deliverAdd(handler, obj, p)
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			if !dispatch.enter() {
				return
			}
			defer dispatch.leave()
			delivered.Inc()
			deliverUpdate(handler, oldObj, newObj, p)
		},
		DeleteFunc: func(obj interface{}) {
			if !dispatch.enter() {
				return
			}
			defer dispatch.leave()
			delivered.Inc()
			deliverDelete(handler, obj, p)
		},
	}
}

// deliverAdd, deliverUpdate and deliverDelete hand handler its form of a
// stored object (handlerCopy) and count the copy — for the event bridge and,
// per consumer, a namespace set's forwarder, so both deliver the
// same forms. They do no dispatch gating or delivery counting: that is the
// bridge's.
func deliverAdd(handler EventHandler, obj interface{}, p *informerPerf) {
	out, copied := handlerCopy(handler, obj)
	p.countCopy(handler, perf.CopyStageAdd, copied)
	handler.OnAdd(out)
}

func deliverUpdate(handler EventHandler, oldObj, newObj interface{}, p *informerPerf) {
	// A resync hands the same stored object as old and new: decode once.
	if oldObj == newObj {
		oldCopy, copied := handlerCopy(handler, oldObj)
		p.countCopy(handler, perf.CopyStageResync, copied)
		newCopy, copied := handlerCopyOf(oldCopy)
		p.countCopy(handler, perf.CopyStageResync, copied)
		handler.OnUpdate(oldCopy, newCopy)
		return
	}
	oldCopy, copied := handlerCopy(handler, oldObj)
	p.countCopy(handler, perf.CopyStageUpdateOld, copied)
	newCopy, copied := handlerCopy(handler, newObj)
	p.countCopy(handler, perf.CopyStageUpdateNew, copied)
	handler.OnUpdate(oldCopy, newCopy)
}

func deliverDelete(handler EventHandler, obj interface{}, p *informerPerf) {
	out, copied := handlerCopy(handler, obj)
	p.countCopy(handler, perf.CopyStageDelete, copied)
	handler.OnDelete(out)
}
