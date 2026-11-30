// Package informer manages a pool of Kubernetes informers
// with an automatic lifecycle and TTL to save resources.
//
// Files of the package:
//   - pool.go            (this file): InformerPool struct, InformerKey,
//     NewInformerPool, generateKey, Peek, InvalidateCluster,
//     Stop, accessors. Shared types: EventHandler interfaces,
//     InformerStatus enum, InformerInfo, PoolStats.
//   - pool_informer.go:   GetOrCreate / createNewInformer / Release / TTL
//     lifecycle / GetInformerInfo / ListAllInformers / GetStats
//   - pool_metrics.go:    PoolMetrics struct + NewPoolMetrics + Register + UpdateStats
//   - managed_informer.go: ManagedInformer struct + errorState + all methods +
//     deepCopyObject helper
//   - error_monitoring.go: error broadcast / watch monitor goroutines
//   - protobuf_client.go:  LIST/WATCH of built-in types in protobuf
//   - compact_object.go:   the compact cached form and its decoding
//   - cache_lists.go:      typed and namespace-filtered listings
package informer

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/dynamic"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// EventHandler defines the interface for handling informer events
type EventHandler interface {
	OnAdd(obj interface{})
	OnUpdate(oldObj, newObj interface{})
	OnDelete(obj interface{})
}

// ErrorAwareEventHandler extends EventHandler to receive error notifications.
// Handlers can implement this interface to be told about informer failures
// and recovery.
//
// Backward Compatibility:
// Existing EventHandlers keep working unchanged.
// Only handlers that implement ErrorAwareEventHandler receive OnError/OnRecovery calls.
type ErrorAwareEventHandler interface {
	EventHandler
	// OnError is called when the informer hits an error (broadcast to ALL handlers).
	// Errors can be: connection failures, API server errors, auth failures, etc.
	OnError(err error)
	// OnRecovery is called when the informer recovered from an error (broadcast to ALL handlers).
	// After recovery a full resync is recommended for consistency.
	OnRecovery()
}

// RetryAwareEventHandler extends ErrorAwareEventHandler with a retry notification.
// Handlers that implement this interface get OnRetrying() on every
// later error (a retry attempt), which lets them track retry activity.
type RetryAwareEventHandler interface {
	ErrorAwareEventHandler
	OnRetrying(err error)
}

// InformerStatus is the state of an informer
type InformerStatus int32

const (
	// ACTIVE - the informer is in use (refCount > 0)
	ACTIVE InformerStatus = iota
	// STALE - the informer is idle (refCount = 0), waiting for its TTL
	STALE
)

// String returns the string form of the status
func (s InformerStatus) String() string {
	switch s {
	case ACTIVE:
		return "ACTIVE"
	case STALE:
		return "STALE"
	default:
		return "UNKNOWN"
	}
}

// InformerPool manages a pool of Kubernetes informers with a TTL
type InformerPool struct {
	// informers - concurrent map that stores informers by key
	informers sync.Map
	// A credential refresh must observe every informer whose client was built
	// before it. Creation holds the read side through publication; refresh holds
	// the write side through its map sweep.
	credentialMu sync.RWMutex

	// logger - logger for debugging
	logger *logpkg.Logger

	// ttlDuration - lifetime of an unused informer
	ttlDuration time.Duration

	// objectTTL is the idle lifetime of an object entry (GetOrCreateObject):
	// short, it holds a connection of its own.
	objectTTL time.Duration

	// objectSelectorChecked caches, per cluster/GVR of a non-built-in type,
	// whether its API server serves a metadata.name field selector (a CRD does,
	// an aggregated API may not): one probe LIST each. Bounded by clusters ×
	// resource types; never cleared, a restart probes again.
	objectSelectorChecked sync.Map // key "cluster|gvr" → bool (supported)

	// graceDuration - watch-close grace window threaded to each ManagedInformer
	// as mi.watchCloseGrace. Default ~5s when cfg nil / unset (mirrors ttlDuration).
	graceDuration time.Duration

	// ctx - context for graceful shutdown
	ctx context.Context

	// cancel - context cancel function
	cancel context.CancelFunc

	// clusterManager - cluster manager used to get clients
	clusterManager *kubernetes.ClusterManager

	// shutdownOnce - guarantees a single shutdown
	shutdownOnce sync.Once

	// metrics - metrics system for monitoring
	metrics *PoolMetrics

	// testClients - FOR TESTS ONLY: fake dynamic clients per cluster
	// Key: clusterName, Value: dynamic.Interface
	testClients sync.Map

	// protobufRefused records the cluster/GVR pairs whose protobuf LIST or WATCH
	// failed on the format: they read JSON for the rest of the process.
	// Bounded by clusters × resource types; never cleared, a restart retries.
	protobufRefused sync.Map

	// compact: cached objects are compactObject (wire bytes) instead of
	// Unstructured (SCOUT_INFORMER_COMPACT_CACHE).
	compact bool

	// suspendMu guards suspended. suspended records, keyed by clusterName, whether
	// a cluster is soft-held due to sign-in expiry: its reflectors are
	// stopped but the indexer cache is retained for stale display. PER-CLUSTER
	// (not a global flag) so concurrent sign-in-expiry of sibling clusters does
	// not cross-talk (a guarded map, NOT a bare atomic.Bool beside
	// a mutated field). Cleared on ResumeCluster / Stop. The map is bounded by the
	// number of registered clusters (entry removed on resume), so it cannot grow
	// unboundedly (memory-efficiency priority).
	suspendMu sync.Mutex
	suspended map[string]bool

	// namespaceSets — live NamespaceSetInformers, keyed by pointer.
	// Stop closes them before stopping informers, so their run goroutines
	// release members and exit.
	namespaceSets sync.Map

	// invalidatedListeners are told after InvalidateCluster removed a
	// cluster's entries: a holder of a long-lived entry —
	// the access registry's RoleBinding projection — acquires a fresh one then.
	// The cluster manager's own invalidation callbacks run before the pool is
	// cleared, too early for that.
	invalidatedMu        sync.Mutex
	invalidatedListeners []func(clusterName string)
}

// OnClusterInvalidated registers fn, called after InvalidateCluster removed
// clusterName's entries, without pool locks held.
func (p *InformerPool) OnClusterInvalidated(fn func(clusterName string)) {
	if fn == nil {
		return
	}
	p.invalidatedMu.Lock()
	p.invalidatedListeners = append(p.invalidatedListeners, fn)
	p.invalidatedMu.Unlock()
}

func (p *InformerPool) notifyClusterInvalidated(clusterName string) {
	p.invalidatedMu.Lock()
	listeners := append([]func(string){}, p.invalidatedListeners...)
	p.invalidatedMu.Unlock()
	for _, listener := range listeners {
		listener(clusterName)
	}
}

// InformerKey is the key that identifies an informer
type InformerKey struct {
	ClusterName  string
	ResourceType string
	Namespace    string
	IdentityKey  string // the identity's key, Identity.Key ("" = Scout's own credential)
	// Name, when set, keys an entry that watches this one object
	// (a detail page); "" — the whole namespace or cluster.
	Name string
}

// String returns the string form of the key.
// Format: cluster/namespace/resourceType[/name=X][/identityKey] or
// cluster/resourceType[/name=X][/identityKey].
// An empty identityKey (Scout's own credential) adds no segment, no trailing slash.
func (k InformerKey) String() string {
	resource := k.ResourceType
	if k.Name != "" {
		resource += "/name=" + k.Name
	}
	if k.Namespace == "" {
		base := fmt.Sprintf("%s/%s", k.ClusterName, resource)
		if k.IdentityKey != "" {
			return base + "/" + k.IdentityKey
		}
		return base
	}
	base := fmt.Sprintf("%s/%s/%s", k.ClusterName, k.Namespace, resource)
	if k.IdentityKey != "" {
		return base + "/" + k.IdentityKey
	}
	return base
}

// InformerInfo holds information about an informer for debugging
type InformerInfo struct {
	Key          string
	RefCount     int32
	Status       InformerStatus
	CacheSize    int32
	CreatedAt    time.Time
	ResourceType string
	Namespace    string
	ClusterName  string
	TTLRemaining time.Duration
}

// PoolStats holds statistics of the informer pool
type PoolStats struct {
	ActiveInformers int32
	StaleInformers  int32
	TotalCacheSize  int32
	TTLDuration     time.Duration
}

// NewInformerPool creates a new informer pool
//
// Parameters:
//   - cfg: InformerPool configuration (TTL for unused informers)
//   - clusterManager: cluster manager used to get K8s clients
//   - logger: structured logger
//
// The TTL comes from cfg.TTL. If cfg == nil, the default of 5 minutes is used.
func NewInformerPool(cfg *config.InformerPoolConfig, clusterManager *kubernetes.ClusterManager, logger *logpkg.Logger) *InformerPool {
	ctx, cancel := context.WithCancel(context.Background())

	// Default TTL if no config is provided
	ttl := 5 * time.Minute
	if cfg != nil && cfg.TTL > 0 {
		ttl = cfg.TTL
	}

	// Default watch-close grace if no config is provided (mirrors TTL above)
	grace := 5 * time.Second
	if cfg != nil && cfg.WatchCloseGrace > 0 {
		grace = cfg.WatchCloseGrace
	}

	// The compact cache is on unless the config turns it off.
	compact := cfg == nil || cfg.CompactCache

	// Object entries leave after a short idle TTL.
	objectTTL := 20 * time.Second
	if cfg != nil && cfg.ObjectTTL > 0 {
		objectTTL = cfg.ObjectTTL
	}

	pool := &InformerPool{
		clusterManager: clusterManager,
		logger:         logger,
		ttlDuration:    ttl,
		objectTTL:      objectTTL,
		graceDuration:  grace,
		compact:        compact,
		ctx:            ctx,
		cancel:         cancel,
		metrics:        NewPoolMetrics(),
		suspended:      make(map[string]bool), // soft-hold state (guarded)
	}

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"ttl":     ttl,
		"grace":   grace,
		"compact": compact,
	}).Info("InformerPool initialized")
	return pool
}

// generateKey creates a unique key for an informer
func (p *InformerPool) generateKey(clusterName, resourceType, namespace, identityKey string) string {
	key := InformerKey{
		ClusterName:  clusterName,
		ResourceType: resourceType,
		Namespace:    namespace,
		IdentityKey:  identityKey,
	}
	return key.String()
}

// GenerateKey creates a unique key for an informer (public method)
func (p *InformerPool) GenerateKey(clusterName, resourceType, namespace, identityKey string) string {
	return p.generateKey(clusterName, resourceType, namespace, identityKey)
}

// CallerKeyFor is the ClusterManager's caller-credential key for ctx
// (CallerKey): non-empty when the extension acts as the caller, whose
// caller-facing informers must then read as an identity, never as Scout's own
// credential (checkChosenIdentity). "" without a ClusterManager (unit-test
// pools), like a deployment that never acts as a caller.
func (p *InformerPool) CallerKeyFor(ctx context.Context) string {
	return p.clusterManager.CallerKey(ctx)
}

// parseResourceType was removed: its job is centralized in
// ClusterManager.ParseGVRContext, see internal/kubernetes/gvr_resolve.go

// Peek returns ManagedInformer if it exists, without changing refCount.
// Returns nil if informer doesn't exist (including removed by TTL).
// Thread-safe via sync.Map.Load(), read-only -- no side effects.
//
// Tests and diagnostics only: fan-out must not look an informer up by key — a
// subscriber is served from its own cache, and a key lookup can
// land on an informer read with someone else's permissions.
func (p *InformerPool) Peek(clusterName, resourceType, namespace, identityKey string) *ManagedInformer {
	key := p.generateKey(clusterName, resourceType, namespace, identityKey)

	value, exists := p.informers.Load(key)
	if !exists {
		return nil
	}
	return value.(*ManagedInformer)
}

// Informer creation (GetOrCreate, createNewInformer), lifecycle (Release, TTL),
// and stats (GetInformerInfo, ListAllInformers, GetStats) live in pool_informer.go.

// InvalidateCluster stops all informers of a cluster
func (p *InformerPool) InvalidateCluster(clusterName string) error {
	// Find the cluster's informers (WITHOUT a lock, so they can be stopped afterwards)
	var toStop []*ManagedInformer
	var keys []string

	p.informers.Range(func(key, value interface{}) bool {
		keyStr := key.(string)
		// Check whether the key starts with clusterName/
		if len(keyStr) > len(clusterName) && keyStr[:len(clusterName)+1] == clusterName+"/" {
			managedInformer := value.(*ManagedInformer)
			toStop = append(toStop, managedInformer)
			keys = append(keys, keyStr)
		}
		return true
	})

	// Stop the informers WITHOUT a lock (to avoid a deadlock)
	for i, managedInformer := range toStop {
		managedInformer.mutex.Lock()

		// Cancel the TTL timer if it is running
		if managedInformer.ttlTimer != nil {
			managedInformer.ttlTimer.Stop()
			managedInformer.ttlTimer = nil
		}

		// Close stopCh if it is not closed yet
		select {
		case <-managedInformer.stopCh:
			// The channel is already closed
		default:
			close(managedInformer.stopCh)
		}
		if managedInformer.closeIdle != nil {
			managedInformer.closeIdle()
		}

		managedInformer.mutex.Unlock()

		// Remove from the pool
		p.informers.Delete(keys[i])
	}

	p.logger.TypedInfof(logpkg.LogTypeInformer,
		"Invalidated %d informers for cluster: %s", len(toStop), clusterName)

	p.notifyClusterInvalidated(clusterName)
	return nil
}

// RefreshClusterCredential keeps existing holders and handlers while replacing
// their reflector clients after a remote cluster's credential changes. A
// missing current credential stops the old reflectors; a later available
// snapshot revives only actively held entries. Idle entries revive lazily on
// the next GetOrCreate. It is intentionally not the sign-in soft-hold path: a
// remote cluster's credential does not represent an interactive user session.
func (p *InformerPool) RefreshClusterCredential(ctx context.Context, clusterName string, available bool) error {
	return p.refreshClusterCredential(ctx, clusterName, available, true)
}

// RetryClusterCredential revives only entries left stopped by a failed rebuild;
// healthy entries are not torn down again on every backoff interval.
func (p *InformerPool) RetryClusterCredential(ctx context.Context, clusterName string, available bool) error {
	return p.refreshClusterCredential(ctx, clusterName, available, false)
}

func (p *InformerPool) refreshClusterCredential(ctx context.Context, clusterName string, available, force bool) error {
	p.credentialMu.Lock()
	defer p.credentialMu.Unlock()
	var refreshErr error
	p.informers.Range(func(key, value interface{}) bool {
		mi := value.(*ManagedInformer)
		if mi.clusterName == clusterName {
			refreshErr = errors.Join(refreshErr, p.refreshManagedInformer(ctx, key, mi, available, force))
		}
		// Even if one rebuild times out, fence every old reflector. Retry then
		// revives only the stopped entries instead of leaving an unvisited one
		// running indefinitely with the invalidated credential.
		return true
	})
	return errors.Join(refreshErr, ctx.Err())
}

func (p *InformerPool) refreshManagedInformer(ctx context.Context, key interface{}, mi *ManagedInformer, available, force bool) error {
	mi.reviveMu.Lock()
	defer mi.reviveMu.Unlock()
	// TTL removal can race the map snapshot. Never resurrect a detached entry.
	if current, ok := p.informers.Load(key); !ok || current != mi {
		return nil
	}
	mi.mutex.Lock()
	closed := false
	select {
	case <-mi.stopCh:
		closed = true
	default:
		if force {
			close(mi.stopCh)
			closed = true
		}
	}
	oldCloseIdle := mi.closeIdle
	mi.mutex.Unlock()
	if !closed {
		return nil
	}
	if oldCloseIdle != nil {
		oldCloseIdle()
	}
	// A late LIST from the retired reflector must not project auth errors
	// while the replacement credential is being resolved.
	if force {
		mi.errorGeneration.Add(1)
	}
	// Counted where the reflector is rebuilt: without a consumer the rebuild
	// happens later in GetOrCreate and counts as a revive there.
	if available && atomic.LoadInt32(&mi.refCount) > 0 {
		mi.countRebuild(perf.RebuildRefresh)
		informerKey := key.(string)
		if err := p.reviveLocked(mi.identityContext(ctx), mi, mi.clusterName, mi.resourceType, mi.namespace, mi.identityKey, informerKey); err != nil {
			return fmt.Errorf("refresh informer %s: %w", informerKey, err)
		}
	}
	return nil
}

// SuspendCluster soft-holds a cluster's informers on sign-in expiry:
// stops each reflector (close stopCh → informer.Run returns) so it STOPS
// relisting — the storm kill — while KEEPING the ManagedInformer entry and its
// indexer cache in p.informers (so the front-end can still read last-known data;
// contrast with InvalidateCluster, which Delete()s and drops the cache). Marks
// the cluster suspended in the guarded map. Idempotent. Does NOT Release /
// decrement refcount (suspend != release) — the stopCh-closed entry is REVIVED
// IN PLACE on the next GetOrCreate after resume (same object
// rebuilt, identity/refCount preserved; driven by the frontend re-subscribe),
// not by ResumeCluster itself. Reflectors of a
// suspended cluster must not be
// silently TTL-reaped before resume — startTTL consults IsSuspended and skips
// scheduling a TTL for a suspended cluster, so the indexer cache survives until
// an explicit ProbeCluster resumes it.
func (p *InformerPool) SuspendCluster(clusterName string) error {
	p.suspendMu.Lock()
	if p.suspended[clusterName] {
		p.suspendMu.Unlock()
		return nil // already suspended — idempotent
	}
	p.suspended[clusterName] = true
	p.suspendMu.Unlock()

	// Stop each of this cluster's reflectors WITHOUT deleting the ManagedInformer
	// (the indexer cache stays available for stale display). We close
	// stopCh (stops informer.Run → reflector List/Watch loop) and cancel the TTL
	// timer, but DO NOT p.informers.Delete and DO NOT Release. The cached store
	// on mi.informer remains readable.
	var suspended int
	p.informers.Range(func(key, value interface{}) bool {
		keyStr := key.(string)
		if len(keyStr) > len(clusterName) && keyStr[:len(clusterName)+1] == clusterName+"/" {
			mi := value.(*ManagedInformer)
			mi.mutex.Lock()
			if mi.ttlTimer != nil {
				mi.ttlTimer.Stop()
				mi.ttlTimer = nil
			}
			select {
			case <-mi.stopCh:
				// already stopped
			default:
				close(mi.stopCh)
			}
			if mi.closeIdle != nil {
				mi.closeIdle()
			}
			mi.mutex.Unlock()
			suspended++
		}
		return true
	})

	p.logger.TypedInfof(logpkg.LogTypeInformer,
		"Soft-held (suspended) %d informers for cluster %s (sign-in expired) — reflectors stopped, cache retained", suspended, clusterName)
	return nil
}

// ResumeCluster clears the soft-hold flag and marks the cluster eligible for a
// fresh acquire; it is called on ProbeCluster success. Clearing the flag
// is ALL the pool side does — it performs NO proactive watch rebuild. Each
// suspended (stopCh-closed) ManagedInformer entry is REVIVED IN PLACE on the NEXT
// GetOrCreate for its key: the existing *ManagedInformer is
// retained (identity/refCount/map entry preserved), its inner SharedIndexInformer
// and stopCh are rebuilt, errorState is cleared, and BOTH tracked handler sets
// (AddEventHandler + AddEventHandlerWithRegistration) are re-registered onto the
// fresh informer — so all co-holders, including the Namespace/Workload metrics
// aggregators, recover centrally without per-aggregator changes. The revive is
// lazy: it fires only when a holder re-asks via GetOrCreate (driven by the vorp
// frontend re-subscribe after the cluster returns green), so there is
// no proactive re-watch of resources nobody is viewing. Until that re-subscribe,
// the retained indexer cache continues to serve last-known data. Idempotent.
func (p *InformerPool) ResumeCluster(clusterName string) {
	p.suspendMu.Lock()
	delete(p.suspended, clusterName)
	p.suspendMu.Unlock()
	p.logger.TypedInfof(logpkg.LogTypeInformer,
		"Resumed (cleared soft-hold) for cluster %s", clusterName)
}

// IsSuspended reports the soft-hold state. Consulted by startTTL to skip
// TTL-reaping a suspended cluster's informers (the indexer cache must survive for
// stale display until an explicit ProbeCluster resumes the cluster).
func (p *InformerPool) IsSuspended(clusterName string) bool {
	p.suspendMu.Lock()
	defer p.suspendMu.Unlock()
	return p.suspended[clusterName]
}

// Stop gracefully shuts down all informers in the pool
func (p *InformerPool) Stop(timeout time.Duration) error {
	var shutdownErr error
	p.shutdownOnce.Do(func() {
		shutdownErr = p.stopInformers(timeout)
	})
	return shutdownErr
}

func (p *InformerPool) stopInformers(timeout time.Duration) error {
	p.logger.TypedInfo(logpkg.LogTypeKubernetes, "Starting InformerPool graceful shutdown")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	p.closeNamespaceSets(ctx)
	informers, keys := p.informerSnapshot()
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"count": len(informers)}).Info("Stopping informers")
	p.cancel()

	var wg sync.WaitGroup
	shutdownErrors := make(chan error, len(informers))
	for index, managedInformer := range informers {
		wg.Add(1)
		go p.stopManagedInformer(ctx, managedInformer, keys[index], &wg, shutdownErrors)
	}
	shutdownErr := p.waitForInformerShutdown(ctx, &wg)
	close(shutdownErrors)
	errors := collectShutdownErrors(shutdownErrors)
	if len(errors) > 0 && shutdownErr == nil {
		shutdownErr = fmt.Errorf("shutdown errors: %v", errors)
	}
	p.clearInformers()
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"stopped_count": len(informers), "errors": len(errors),
	}).Info("InformerPool shutdown completed")
	return shutdownErr
}

func (p *InformerPool) informerSnapshot() ([]*ManagedInformer, []string) {
	var informers []*ManagedInformer
	var keys []string
	p.informers.Range(func(key, value interface{}) bool {
		informers = append(informers, value.(*ManagedInformer))
		keys = append(keys, key.(string))
		return true
	})
	return informers, keys
}

func (p *InformerPool) stopManagedInformer(
	ctx context.Context,
	mi *ManagedInformer,
	key string,
	wg *sync.WaitGroup,
	shutdownErrors chan<- error,
) {
	defer wg.Done()
	mi.mutex.Lock()
	defer mi.mutex.Unlock()
	if mi.ttlTimer != nil {
		mi.ttlTimer.Stop()
		mi.ttlTimer = nil
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Debug("Cancelled TTL timer during shutdown")
	}
	select {
	case <-mi.stopCh:
	default:
		close(mi.stopCh)
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Debug("Closed stopCh during shutdown")
	}
	if mi.closeIdle != nil {
		mi.closeIdle()
	}
	if mi.informer == nil {
		return
	}
	select {
	case <-ctx.Done():
		shutdownErrors <- fmt.Errorf("timeout stopping informer %s", key)
	default:
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Debug("Informer stopped")
	}
}

func (p *InformerPool) waitForInformerShutdown(ctx context.Context, wg *sync.WaitGroup) error {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		p.logger.TypedInfo(logpkg.LogTypeKubernetes, "All informers stopped successfully")
		return nil
	case <-ctx.Done():
		err := fmt.Errorf("shutdown timeout exceeded")
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"error": err}).Error("Shutdown timeout exceeded")
		return err
	}
}

func collectShutdownErrors(shutdownErrors <-chan error) []string {
	var errors []string
	for err := range shutdownErrors {
		if err != nil {
			errors = append(errors, err.Error())
		}
	}
	return errors
}

func (p *InformerPool) clearInformers() {
	p.informers.Range(func(key, _ interface{}) bool {
		p.informers.Delete(key)
		return true
	})
}

// RegisterMetrics registers the pool's metrics in the Prometheus registry
func (p *InformerPool) RegisterMetrics(registry prometheus.Registerer) error {
	return p.metrics.Register(registry)
}

// GetMetrics returns the metrics object, for access to the Prometheus collectors
func (p *InformerPool) GetMetrics() *PoolMetrics {
	return p.metrics
}

// GetClusterManager returns the ClusterManager, for access to clusters
func (p *InformerPool) GetClusterManager() *kubernetes.ClusterManager {
	return p.clusterManager
}

// SetDynamicClientForTesting - FOR TESTS ONLY
// Injects a fake dynamic client for the given cluster
//
// Used in unit/integration tests to emulate the Kubernetes API
// without a real cluster.
//
// Parameters:
// - clusterName: name of the cluster the fake client is set for
// - client: fake dynamic.Interface (for example from dynamicfake.NewSimpleDynamicClient)
//
// After this call, all informers of the given cluster use the provided
// fake client instead of creating a real one.
func (p *InformerPool) SetDynamicClientForTesting(clusterName string, client dynamic.Interface) {
	p.testClients.Store(clusterName, client)
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": clusterName,
	}).Debug("Test dynamic client set for cluster")
}
