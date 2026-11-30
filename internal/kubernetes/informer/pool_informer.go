// pool_informer.go implements informer creation, GetOrCreate with ref counting
// (behind the cluster visibility gate), projection entries for Scout's
// internal readers (AcquireProjection), Release with TTL
// scheduling, and pool statistics for InformerPool.
package informer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
	_ "vortilis.com/vorpilot/internal/kubernetes/kubefeatures" // reflectors: initial LIST, not streaming list
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// restConfigError is the one wrapping of a failed rest.Config build. The
// visibility refusal at the top of GetOrCreate uses it too, so a hidden
// cluster's error reads exactly like an absent context's natural chain.
func restConfigError(clusterName string, err error) error {
	return fmt.Errorf("failed to get rest config for cluster %s: %w", clusterName, err)
}

type informerErrorCallbacks struct {
	generation uint64
	classify   func(error) error
	publish    func(error, int64) error
}

// informerClients are the clients of one informer build: the dynamic client
// (JSON), and the rest config and HTTP client a protobuf client is built from
// over the same transport. A test client has neither: JSON only.
type informerClients struct {
	dynamic    dynamic.Interface
	restConfig *rest.Config
	httpClient *http.Client
}

func (p *InformerPool) informerDynamicClient(
	ctx context.Context,
	clusterName string,
) (informerClients, func(), kubernetes.AuthRequestInfo, error) {
	if testClient, exists := p.testClients.Load(clusterName); exists {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
		}).Debug("Using test dynamic client")
		return informerClients{dynamic: testClient.(dynamic.Interface)}, nil, kubernetes.AuthRequestInfo{}, nil
	}
	restConfig, err := p.clusterManager.GetExecRestConfigLongLived(
		ctx, clusterName, kubernetes.ExecIntentBackground,
	)
	if err != nil {
		return informerClients{}, nil, kubernetes.AuthRequestInfo{}, restConfigError(clusterName, err)
	}
	var closeIdle func()
	if restConfig.Transport == nil && (restConfig.Proxy != nil || restConfig.Dial != nil) {
		closeIdle = kubernetes.CapturePrivateTransport(restConfig)
	}
	httpClient, err := rest.HTTPClientFor(restConfig)
	if err != nil {
		return informerClients{}, nil, kubernetes.AuthRequestInfo{}, fmt.Errorf("failed to create informer HTTP client: %w", err)
	}
	client, err := dynamic.NewForConfigAndClient(restConfig, httpClient)
	if err != nil {
		if closeIdle != nil {
			closeIdle()
		}
		return informerClients{}, nil, kubernetes.AuthRequestInfo{}, fmt.Errorf("failed to create dynamic client: %w", err)
	}
	clients := informerClients{dynamic: client, restConfig: restConfig, httpClient: httpClient}
	return clients, closeIdle, kubernetes.AuthRequestInfoFromConfig(restConfig), nil
}

// informerResourceInterface returns the reflector's client for one resource:
// protobuf for a built-in type (falling back to JSON per cluster/GVR), the
// dynamic client's JSON for CRDs, aggregated APIs and test clients. mi decides
// whether the protobuf client trims (trimsForList); both builders of a client
// — the informer build and the credential swap — pass the entry itself.
func (p *InformerPool) informerResourceInterface(
	ctx context.Context,
	clients informerClients,
	mi *ManagedInformer,
	clusterName, resourceType, namespace string,
) (resourceClient, error) {
	gvr, err := p.clusterManager.ParseGVRContext(ctx, clusterName, resourceType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse resource type %q: %w", resourceType, err)
	}
	var dynamicResource dynamic.ResourceInterface = clients.dynamic.Resource(gvr)
	if namespace != "" {
		dynamicResource = clients.dynamic.Resource(gvr).Namespace(namespace)
	}
	json := jsonClient{dynamicResource}
	if clients.restConfig == nil || !protobufBuiltIn(gvr.GroupVersion()) {
		return json, nil
	}
	refusedKey := clusterName + "|" + gvr.String()
	if _, refused := p.protobufRefused.Load(refusedKey); refused {
		return json, nil
	}
	restClient, err := newProtobufRESTClient(clients.restConfig, clients.httpClient, gvr.GroupVersion())
	if err != nil {
		return nil, fmt.Errorf("failed to create protobuf client for %s: %w", gvr, err)
	}
	return &protobufClient{
		rest: restClient, gv: gvr.GroupVersion(), resource: gvr.Resource, namespace: namespace, json: json,
		compact: p.compact, trim: mi.trimsForList(),
		refused: func() bool {
			_, refused := p.protobufRefused.Load(refusedKey)
			return refused
		},
		refuse: func(reason string, err error) {
			if _, loaded := p.protobufRefused.LoadOrStore(refusedKey, reason); loaded {
				return
			}
			perf.InformerProtobufFallbacks.WithLabelValues(resourceType, reason).Inc()
			p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
				"cluster": clusterName, "resource": gvr.String(), "reason": reason, "error": err.Error(),
			}).Warn("Informer reads JSON instead of protobuf for this resource")
		},
	}, nil
}

func (p *InformerPool) bindInformerErrorCallbacks(
	mi *ManagedInformer,
	clusterName string,
	requestInfo kubernetes.AuthRequestInfo,
) informerErrorCallbacks {
	mi.mutex.Lock()
	errorGeneration := mi.errorGeneration.Add(1)
	mi.mutex.Unlock()
	newClassifiedError := func(result kubernetes.AuthFailureResult) error {
		return &classifiedInformerError{
			result: result, generation: errorGeneration,
			onSignInExpired: func(cause error) {
				if p.clusterManager.IsSilentClass(clusterName) {
					p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
						"cluster": clusterName,
					}).Info("Silent routine sign-in-expiry (informer relist): cluster stays OK, projection skipped")
					return
				}
				if err := p.SuspendCluster(clusterName); err != nil {
					p.logger.TypedErrorf(logpkg.LogTypeInformer,
						"sign-in-expired soft-hold failed for cluster %s: %v", clusterName, err)
				}
				p.clusterManager.RecordProbeResult(clusterName, cause)
			},
			onBaseCredentialsFailure: func(result kubernetes.AuthFailureResult) {
				p.clusterManager.ProjectDataPathAuthFailure(clusterName, result)
			},
		}
	}
	classify := func(err error) error {
		if err == nil || p.clusterManager == nil {
			return err
		}
		mi.mutex.RLock()
		if mi.errorGeneration.Load() != errorGeneration {
			mi.mutex.RUnlock()
			return nil
		}
		result := p.clusterManager.ClassifyAuthFailure(err, clusterName, requestInfo)
		mi.mutex.RUnlock()
		return newClassifiedError(result)
	}
	publish := func(err error, watchGeneration int64) error {
		return mi.publishWatchErrorForGeneration(err, errorGeneration, watchGeneration, func(err error) error {
			if p.clusterManager == nil {
				return err
			}
			return newClassifiedError(p.clusterManager.ClassifyAuthFailure(err, clusterName, requestInfo))
		})
	}
	return informerErrorCallbacks{generation: errorGeneration, classify: classify, publish: publish}
}

func (p *InformerPool) informerListWatch(
	mi *ManagedInformer,
	callbacks informerErrorCallbacks,
	key string,
) *cache.ListWatch {
	// Both resolve the client on every call (SwapClusterCredential replaces it), but
	// only their own generation's: a retired reflector's pager keeps fetching pages
	// after its stopCh closed, and must not do so through its successor's client.
	client := func() (resourceClient, error) {
		mi.closeRetiredTransports()
		binding := mi.resource.Load()
		if binding == nil || binding.generation != callbacks.generation {
			return nil, fmt.Errorf("retired informer generation for %s", key)
		}
		return binding.client, nil
	}
	return &cache.ListWatch{
		// The list keeps its own 10 s budget, not the reflector's context: a
		// list cancelled by a stopping reflector (a soft-held cluster keeps its
		// handlers) would reach handleError and report "context canceled" to
		// them as the informer's error.
		ListWithContextFunc: func(_ context.Context, options metav1.ListOptions) (runtime.Object, error) {
			resourceInterface, err := client()
			if err != nil {
				return nil, err
			}
			if mi.fieldSelector != "" {
				options.FieldSelector = mi.fieldSelector
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			started := perf.Start()
			list, err := resourceInterface.List(ctx, options)
			// Read after the call: a format failure inside it switches to JSON.
			format := clientFormat(resourceInterface)
			if err != nil {
				countListError(mi, format, started)
				mi.handleError(callbacks.classify(err))
				return nil, err
			}
			countList(mi, list, format, started)
			return list, nil
		},
		// A watch keeps the pool's context and its own lifetime
		// (startInformerWatch); the reflector ends it through Stop().
		WatchFuncWithContext: func(_ context.Context, options metav1.ListOptions) (watch.Interface, error) {
			resourceInterface, err := client()
			if err != nil {
				return nil, err
			}
			if mi.fieldSelector != "" {
				options.FieldSelector = mi.fieldSelector
			}
			return p.startInformerWatch(resourceInterface, mi, callbacks, key, options)
		},
	}
}

func (p *InformerPool) startInformerWatch(
	resourceInterface resourceClient,
	mi *ManagedInformer,
	callbacks informerErrorCallbacks,
	key string,
	options metav1.ListOptions,
) (watch.Interface, error) {
	watchCtx, watchCancel := context.WithTimeout(p.ctx, 30*time.Minute)
	inner, err := resourceInterface.Watch(watchCtx, options)
	if err != nil {
		watchCancel()
		mi.handleError(callbacks.classify(err))
		return nil, err
	}
	currentGen, terminated, termErr, current :=
		mi.advanceWatchGenerationAndCaptureTermination(callbacks.generation)
	if !current {
		return nil, discardInformerWatch(inner, watchCancel, key)
	}
	if terminated {
		mi.handleError(termErr)
	}
	mi.reviveMu.Lock()
	if mi.errorGeneration.Load() != callbacks.generation {
		mi.reviveMu.Unlock()
		return nil, discardInformerWatch(inner, watchCancel, key)
	}
	mi.handleRecovery()
	wrapper := newErrorMonitoringWatchWrapperForGeneration(
		inner, mi, currentGen, callbacks.classify,
		func(err error) error { return callbacks.publish(err, currentGen) },
	)
	wrapper.watchCtxCancel = watchCancel
	mi.startErrorMonitoring(wrapper, currentGen)
	mi.reviveMu.Unlock()
	return wrapper, nil
}

func discardInformerWatch(inner watch.Interface, cancel context.CancelFunc, key string) error {
	inner.Stop()
	cancel()
	return fmt.Errorf("discarded stale informer watch for %s", key)
}

// GetOrCreate gets an existing informer or creates a new one, reading as
// Scout's own credential whatever ctx carries — the informer of background
// readers (enrichers, aggregators) and of callers Scout does not act as. A
// caller-facing informer of a caller an extension acts as goes through
// GetOrCreateAs with the identity the extension chose.
//
// The visibility gate runs first, before the cache lookup — a live
// entry hit never builds a rest.Config, so without this check a caller could
// share an informer of a cluster hidden from them (the key is not per
// policy). Background callers carry no identity in ctx and pass.
func (p *InformerPool) GetOrCreate(ctx context.Context, clusterName, resourceType, namespace string) (*ManagedInformer, error) {
	// Increment the GetOrCreate call counter
	p.metrics.GetOrCreateCalls.Inc()

	// A projection key carries the separator, which no resource type has:
	// refused before any lookup, so no request reaches a projection entry.
	if strings.Contains(resourceType, projectionSeparator) {
		return nil, fmt.Errorf("invalid resource type %q", resourceType)
	}
	key := p.generateKey(clusterName, resourceType, namespace, "")
	return p.getOrCreate(ctx, clusterName, resourceType, namespace, "", key, entryOptions{})
}

// reviveError wraps a failed revive of the entry under key. A refusal
// (ErrIdentityNotActed) reaches callers' clients as it is: the key, an
// identity's hash, stays out of it.
func reviveError(key string, err error) error {
	if errors.Is(err, ErrIdentityNotActed) {
		return err
	}
	return fmt.Errorf("revive soft-held informer %s: %w", key, err)
}

// entryOptions shape a new pool entry; they are set at creation only.
type entryOptions struct {
	projection    projectionFunc
	fieldSelector string // pushed to the API server on LIST and WATCH
	// identity: the identity a caller-facing entry reads as (GetOrCreateAs);
	// nil — Scout's own credential.
	identity *Identity
}

// projectionSeparator joins a resource type and a projection name in a pool
// key (AcquireProjection); no resource type contains it.
const projectionSeparator = "#"

// projectionFunc reduces an object entering a projection entry's store; it
// returns a new object.
type projectionFunc func(*unstructured.Unstructured) *unstructured.Unstructured

// AcquireProjection returns the cluster-wide informer of resourceType whose
// store keeps objects as projection reduces them (projection must return a new
// object), read with Scout's own credential whatever ctx carries, with one
// reference the caller gives back through ReleaseInformer.
// Its key, "<cluster>/<resourceType>#<name>", is out of GetOrCreate's reach,
// so no subscription ever shares it; invalidation, suspension, revive and
// credential refresh treat it as any other entry.
func (p *InformerPool) AcquireProjection(
	ctx context.Context,
	clusterName, resourceType, name string,
	projection projectionFunc,
) (*ManagedInformer, error) {
	p.metrics.GetOrCreateCalls.Inc()
	key := p.generateKey(clusterName, resourceType+projectionSeparator+name, "", "")
	return p.getOrCreate(identity.ContextWithoutIdentity(ctx), clusterName, resourceType, "", "", key, entryOptions{projection: projection})
}

// getOrCreate is GetOrCreate for a given key; opts apply to a new entry only.
func (p *InformerPool) getOrCreate(
	ctx context.Context,
	clusterName, resourceType, namespace, identityKey, key string,
	opts entryOptions,
) (*ManagedInformer, error) {
	if err := p.clusterManager.CheckAccess(ctx, clusterName); err != nil {
		return nil, restConfigError(clusterName, err)
	}

	// Try to find an existing informer
	if value, exists := p.informers.Load(key); exists {
		managedInformer := value.(*ManagedInformer)

		// Liveness gate. A soft-held (suspended) entry has a CLOSED stopCh; its
		// reflector is dead and GetOrCreate must NOT return it as-is. reviveMu
		// SERIALIZES concurrent callers so exactly one revive runs — the second
		// blocks then observes the now-open stopCh and takes the alive branch.
		// reviveMu is serialization only; the stopCh read here + the rebind inside
		// reviveLocked synchronize with cache readers via mi.mutex, not reviveMu.
		managedInformer.reviveMu.Lock()
		if current, ok := p.informers.Load(key); !ok || current != managedInformer {
			managedInformer.reviveMu.Unlock()
			return p.getOrCreate(ctx, clusterName, resourceType, namespace, identityKey, key, opts)
		}
		select {
		case <-managedInformer.stopCh:
			// DEAD — revive in place (rebuild inner informer + stopCh on the same object),
			// as the informer's own identity: the caller merely found it dead.
			// Counted here, not in reviveLocked: a refresh revives too, under its own reason.
			managedInformer.countRebuild(perf.RebuildRevive)
			if err := p.reviveLocked(managedInformer.identityContext(ctx), managedInformer, clusterName, resourceType, namespace, identityKey, key); err != nil {
				managedInformer.reviveMu.Unlock()
				return nil, reviveError(key, err)
			}
		default:
			// ALIVE — existing reflector still running; reuse as-is.
		}
		// Keep reviveMu through acquisition: a credential rotation must see the
		// new holder count before deciding whether this entry is idle.
		newRefCount := atomic.AddInt32(&managedInformer.refCount, 1)

		p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"key":      key,
			"refCount": newRefCount,
		}).Debug("Retrieved existing informer")

		// Cancel the TTL if it is active and switch to ACTIVE
		managedInformer.mutex.Lock()
		if managedInformer.ttlTimer != nil {
			managedInformer.ttlTimer.Stop()
			managedInformer.ttlTimer = nil
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Debug("Cancelled TTL timer for existing informer")
		}
		managedInformer.status = ACTIVE
		managedInformer.mutex.Unlock()
		managedInformer.reviveMu.Unlock()

		return managedInformer, nil
	}

	// Create a new informer
	return p.createNewInformer(ctx, clusterName, resourceType, namespace, identityKey, key, opts)
}

// buildSharedInformer constructs the inner SharedIndexInformer (ListWatch + reflector
// error-monitoring wiring + the SetTransform that drops managedFields and trims a list
// entry, list_trim.go) and immutable per-generation
// auth classification callbacks on the ALREADY-ALLOCATED *ManagedInformer, and
// returns the informer together with a FRESH OPEN stopCh — WITHOUT publishing them.
//
// Shared by createNewInformer (initial create) and reviveLocked (revive-in-place,
// pool_revive.go) so the ListWatch closures, the 10s List / 30m Watch / 10m resync
// timeouts, the SetTransform, and the auth classification/projection wiring are
// NOT duplicated between create and revive. The closures capture the passed-in mi, so a
// revived informer that hits sign-in expiry again re-arms the soft-hold correctly.
//
// The caller assigns mi.informer / mi.stopCh from the return values (under mi.mutex on the
// revive path; pre-publish on the create path). buildSharedInformer introduces no new
// ENV/timeout/buffer constant (parameterization-env-vars applies:false).
//
// A hash-less key is Scout's own (ServiceAccount) informer, shared with the
// background enrichers, so it is built without any caller identity — on create and on
// every revive, whoever triggers them. A key with an identity is built only by a
// client that reads as it (checkIdentityActed, pool_identity.go). This is the one
// place all three paths meet.
func (p *InformerPool) buildSharedInformer(ctx context.Context, mi *ManagedInformer, clusterName, resourceType, namespace, identityKey, key string) (cache.SharedIndexInformer, chan struct{}, func(), error) {
	if identityKey == "" {
		ctx = identity.ContextWithoutIdentity(ctx)
	}
	dynamicClient, closeIdle, requestInfo, err := p.informerDynamicClient(ctx, clusterName)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := checkIdentityActed(dynamicClient, mi, clusterName, requestInfo); err != nil {
		if closeIdle != nil {
			closeIdle()
		}
		return nil, nil, nil, err
	}
	resourceInterface, err := p.informerResourceInterface(ctx, dynamicClient, mi, clusterName, resourceType, namespace)
	if err != nil {
		if closeIdle != nil {
			closeIdle()
		}
		return nil, nil, nil, err
	}

	// Fresh open stopCh for this reflector generation (revive rebuilds it each time).
	stopCh := make(chan struct{})

	// Bind every callback to the actual client config and this successful build.
	// An old LIST may outlive stopCh closure because its timeout context is rooted at
	// Background. The generation carried by the classified error makes that late
	// callback a no-op after revive, instead of reclassifying it with the new client.
	callbacks := p.bindInformerErrorCallbacks(mi, clusterName, requestInfo)

	// Create the shared informer with error monitoring. Its List and Watch resolve mi.resource
	// on every call (SwapClusterCredential replaces it), bound to this build's error
	// generation: the previous reflector's late calls carry the old one and are refused,
	// so publishing the new client here, before the rebind, is safe.
	mi.resource.Store(&resourceBinding{generation: callbacks.generation, client: resourceInterface})
	informer := cache.NewSharedIndexInformer(
		p.informerListWatch(mi, callbacks, key),
		nil, // object type - use unstructured
		// Default resync for every handler that does not decline it (handler_options.go):
		// the node and workload aggregators rebuild their pod indexes from it, the endpoints
		// enricher gets back entries a Release wiped, the quota and node rows refresh with
		// it, a filtered subscription or one without periodic repair finds what it missed,
		// a namespace set's forwarders keep it for their consumers.
		10*time.Minute,
		cache.Indexers{},
	)

	// The store keeps the object the reflector decoded, minus managedFields: nothing in
	// Scout reads them from cached objects (the manifest view is a live GET), and they are
	// about half of a pod. Watch streams therefore carry objects without managedFields.
	// The transform runs on the reflector's goroutine when the object is queued, before
	// anyone else sees it, so the in-place edit races nothing; objects already in the store
	// are never edited (resync and tombstones skip the transform, an update replaces the
	// pointer), and handlers get their own copies from bridgeForGeneration — except a
	// StoredObjectHandler, which reads the immutable compact object and shares its live
	// decode with the other such handlers (shared_decode.go).
	// This transform used to deep-copy every object; the writer
	// behind the crash that motivated it was a consumer mutating a cached object (fixed
	// there), so the copy only doubled every LIST and watch allocation.
	// A projection entry stores its own reduced copy instead.
	// With the compact cache the stored form is a compactObject (cachedForm).
	// A list entry's cache drops what a list never shows (list_trim.go). The
	// protobuf client trims what it compacts; the transform trims every Unstructured — JSON,
	// both fallbacks from protobuf, the kill switch.
	projection, compact, trim := mi.projection, p.compact, mi.trimsForList()
	if err := informer.SetTransform(func(obj interface{}) (interface{}, error) {
		return cachedForm(obj, projection, compact, trim)
	}); err != nil {
		if closeIdle != nil {
			closeIdle()
		}
		return nil, nil, nil, fmt.Errorf("set transform: %w", err)
	}

	return informer, stopCh, closeIdle, nil
}

// createNewInformer creates a new ManagedInformer.
// A key with an identity keeps the identity its caller chose (read as on every
// build and revive); a hash-less key keeps none (Scout's own credential).
func (p *InformerPool) createNewInformer(ctx context.Context, clusterName, resourceType, namespace, identityKey, key string, opts entryOptions) (*ManagedInformer, error) {
	p.credentialMu.RLock()
	defer p.credentialMu.RUnlock()
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": clusterName, "resourceType": resourceType, "namespace": namespace, "key": key,
	}).Info("Creating new informer")

	identityUser, identityGroups := entryIdentity(opts.identity)

	// Create the ManagedInformer struct up front so the ListWatch closures can use it
	// (it is fully initialized below). errorState/logger are set here;
	// stopCh + informer are built by buildSharedInformer (shared with reviveLocked).
	managedInformer := &ManagedInformer{
		errorState:     &errorState{},
		logger:         p.logger, // for error logging
		identityKey:    identityKey,
		identityUser:   identityUser,
		identityGroups: identityGroups,
		projection:     opts.projection,
		fieldSelector:  opts.fieldSelector,
	}

	// Build the inner informer + fresh stopCh + lifecycle closures (shared with revive).
	// The first build reads as the entry's identity, as revive and refresh do —
	// never as the creating caller's context (a shared key built
	// from the caller's full identity would serve that caller's permissions to the set).
	informer, stopCh, closeIdle, err := p.buildSharedInformer(managedInformer.identityContext(ctx), managedInformer, clusterName, resourceType, namespace, identityKey, key)
	if err != nil {
		return nil, err
	}

	// Initialize the remaining fields of the ManagedInformer.
	managedInformer.informer = informer
	managedInformer.dispatch = newDispatchGeneration()
	managedInformer.closeIdle = closeIdle
	managedInformer.stopCh = stopCh
	managedInformer.refCount = 1 // Start with 1 reference
	managedInformer.status = ACTIVE
	managedInformer.key = key
	managedInformer.createdAt = time.Now()
	managedInformer.resourceType = resourceType
	managedInformer.namespace = namespace
	managedInformer.clusterName = clusterName
	// Thread the env-sourced grace window onto the informer at CONSTRUCTION,
	// not just in startTTL — armWatchCloseGrace runs while the informer is ACTIVE
	// (refCount>0), which is exactly when a benign LB watch-close happens. Without
	// this, an ACTIVE informer had watchCloseGrace==0 and armWatchCloseGrace fell
	// back to a hardcoded 5s, silently ignoring SCOUT_INFORMER_WATCH_CLOSE_GRACE.
	// Set ONCE here; startTTL re-affirms it from the
	// same p.graceDuration when the informer goes STALE.
	managedInformer.watchCloseGrace = p.graceDuration

	// Store in the map with LoadOrStore for race condition safety
	if actual, loaded := p.informers.LoadOrStore(key, managedInformer); loaded {
		if closeIdle != nil {
			closeIdle()
		}
		// Another goroutine already created the informer
		actualInformer := actual.(*ManagedInformer)
		newRefCount := atomic.AddInt32(&actualInformer.refCount, 1)

		p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"key":      key,
			"refCount": newRefCount,
		}).Debug("Used informer created by another goroutine")

		// Cancel the TTL if it is active
		actualInformer.mutex.Lock()
		if actualInformer.ttlTimer != nil {
			actualInformer.ttlTimer.Stop()
			actualInformer.ttlTimer = nil
		}
		actualInformer.status = ACTIVE
		actualInformer.mutex.Unlock()

		return actualInformer, nil
	}

	// Run the informer in a separate goroutine.
	// Pass the LOCAL stopCh (the exact channel buildSharedInformer
	// returned, captured before publication), NOT managedInformer.stopCh — the latter is
	// the rebindable field a revive rewrites under mi.mutex, so an unlocked field read here
	// would race the revive write. The local is race-free.
	go func() {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Debug("Starting informer")
		informer.Run(stopCh)
	}()

	// Wait for the cache to sync
	go func() {
		if cache.WaitForCacheSync(stopCh, informer.HasSynced) {
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Info("Informer cache synced successfully")
			managedInformer.updateCacheSize()
		} else {
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Error("Failed to sync informer cache")
		}
	}()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"key":      key,
		"refCount": 1,
	}).Info("Created and started new informer")

	return managedInformer, nil
}

// Release decrements the informer's refCount and starts the TTL when it reaches 0
func (p *InformerPool) Release(clusterName, resourceType, namespace, identityKey string) error {
	key := p.generateKey(clusterName, resourceType, namespace, identityKey)
	return p.ReleaseByKey(key)
}

// ReleaseByKey decrements the informer's refCount by key
func (p *InformerPool) ReleaseByKey(key string) error {
	// Increment the Release call counter
	p.metrics.ReleaseCalls.Inc()

	value, exists := p.informers.Load(key)
	if !exists {
		return fmt.Errorf("informer with key %s not found", key)
	}

	return p.releaseEntry(value.(*ManagedInformer), key, false)
}

// ReleaseInformer drops one reference to exactly the informer a holder acquired.
// Releasing by a regenerated key would decrement whatever entry now
// sits under that key: after InvalidateCluster removed the holder's informer and
// someone else created a fresh one, a stale holder would steal the new entry's
// reference and could TTL it away under live subscribers. The
// release is a no-op when the pool no longer holds this very informer — its
// stopCh is already closed by the invalidation that removed it.
func (p *InformerPool) ReleaseInformer(mi *ManagedInformer) error {
	if mi == nil {
		return nil
	}
	p.metrics.ReleaseCalls.Inc()
	key := mi.GetKey()
	value, exists := p.informers.Load(key)
	if !exists || value.(*ManagedInformer) != mi {
		return fmt.Errorf("informer %s is no longer in the pool", key)
	}
	return p.releaseEntry(mi, key, false)
}

// EntryState reports whether mi is still the pool's entry under its key
// (current) and whether its reflector runs (running: its stop channel is
// open). current=false after InvalidateCluster removed it; running=false while
// it is soft-held (SuspendCluster) or stopped otherwise.
func (p *InformerPool) EntryState(mi *ManagedInformer) (current, running bool) {
	if mi == nil {
		return false, false
	}
	value, exists := p.informers.Load(mi.GetKey())
	if !exists || value.(*ManagedInformer) != mi {
		return false, false
	}
	mi.mutex.RLock()
	stopCh := mi.stopCh
	mi.mutex.RUnlock()
	select {
	case <-stopCh:
		return true, false
	default:
		return true, true
	}
}

// releaseEntry decrements managedInformer's refCount and arms its TTL at zero;
// now stops it at zero instead (ReleaseInformerNow).
func (p *InformerPool) releaseEntry(managedInformer *ManagedInformer, key string, now bool) error {
	// Atomically decrement refCount
	newRefCount := atomic.AddInt32(&managedInformer.refCount, -1)

	p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
		"key":      key,
		"refCount": newRefCount,
	}).Debug("Released informer reference")

	// Check whether refCount went negative (protection against a double release)
	if newRefCount < 0 {
		// Restore refCount and return an error
		atomic.StoreInt32(&managedInformer.refCount, 0)
		return fmt.Errorf("informer %s has negative refCount, possible double release", key)
	}

	// If refCount reached 0, start the TTL
	if newRefCount == 0 {
		if (now || managedInformer.lastErrorIsForbidden()) && !p.IsSuspended(managedInformer.clusterName) {
			// An informer RBAC refuses holds an empty cache and only
			// keeps re-listing into 403 — nobody gains from keeping it warm for
			// the TTL; nor does one its last holder left for another informer.
			// Stop it now, but asynchronously: a release may run
			// inside an error broadcast that holds this informer's reviveMu,
			// which executeTTL takes; executeTTL re-checks the refCount.
			p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{"key": key, "moved": now}).
				Info("Released informer stopped now, no TTL")
			time.AfterFunc(0, func() { p.executeTTL(managedInformer, key) })
			return nil
		}
		p.startTTL(managedInformer, key)
	}

	return nil
}

// startTTL starts the TTL timer for an informer
func (p *InformerPool) startTTL(managedInformer *ManagedInformer, key string) {
	// Soft-hold guard: a suspended cluster (sign-in expired) must NOT be
	// TTL-reaped — its reflector is already stopped but the indexer cache is
	// retained for stale display until an explicit ProbeCluster resumes it
	// (SuspendCluster cleared the prior TTL; this prevents a post-suspend Release
	// from re-arming one and silently Delete()-ing the cache before resume).
	if p.IsSuspended(managedInformer.clusterName) {
		p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{"key": key}).Debug("Skipping TTL for suspended (soft-held) cluster — cache retained until resume")
		return
	}

	managedInformer.mutex.Lock()
	defer managedInformer.mutex.Unlock()

	// Check that the TTL is not running yet
	if managedInformer.ttlTimer != nil {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Debug("TTL timer already running")
		return
	}

	// Set the STALE status
	managedInformer.status = STALE

	// Save the TTL parameters for GetTTLRemaining(). An object entry (a detail
	// page) holds its own API connection — on a remote cluster a stream of
	// its connection — so it leaves after a short TTL, not the list one.
	ttl := p.ttlDuration
	if managedInformer.objectEntry() {
		ttl = p.objectTTL
	}
	managedInformer.ttlDuration = ttl
	managedInformer.watchCloseGrace = p.graceDuration // per-informer grace for armWatchCloseGrace
	managedInformer.ttlStartedAt = time.Now()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"key":         key,
		"ttlDuration": ttl,
	}).Info("Starting TTL timer for informer")

	// Start the TTL timer
	managedInformer.ttlTimer = time.AfterFunc(ttl, func() {
		p.executeTTL(managedInformer, key)
	})
}

// executeTTL runs the TTL: it stops and removes the informer. It acts only on
// expected: after InvalidateCluster replaced the entry under key, a late timer
// of the removed informer must not stop the fresh one.
func (p *InformerPool) executeTTL(expected *ManagedInformer, key string) {
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Info("TTL expired, removing informer")

	// Increment the TTL execution counter
	p.metrics.TTLExecutions.Inc()

	value, exists := p.informers.Load(key)
	if !exists {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Warn("Informer not found during TTL execution")
		return
	}

	managedInformer := value.(*ManagedInformer)
	if managedInformer != expected {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).
			Debug("TTL of a replaced informer: the entry under the key is a newer one, left alone")
		return
	}

	managedInformer.reviveMu.Lock()
	defer managedInformer.reviveMu.Unlock()
	managedInformer.mutex.Lock()
	defer managedInformer.mutex.Unlock()

	// Check that refCount is still 0 (a new subscription may have appeared)
	currentRefCount := atomic.LoadInt32(&managedInformer.refCount)
	if currentRefCount > 0 {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"key":      key,
			"refCount": currentRefCount,
		}).Info("TTL execution cancelled - informer has active references")

		// Cancel the TTL and switch to ACTIVE
		managedInformer.ttlTimer = nil
		managedInformer.status = ACTIVE
		return
	}

	// Stop the informer
	select {
	case <-managedInformer.stopCh:
		// The channel is already closed
	default:
		close(managedInformer.stopCh)
	}
	if managedInformer.closeIdle != nil {
		managedInformer.closeIdle()
	}

	// Record the informer's lifetime in the metrics
	lifetime := time.Since(managedInformer.createdAt).Seconds()
	p.metrics.InformerLifetime.Observe(lifetime)

	// Remove from the pool
	p.informers.Delete(key)

	// Clear the TTL timer
	managedInformer.ttlTimer = nil

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Info("Informer successfully removed by TTL")
}

// GetInformerInfo returns information about an informer for debugging
func (p *InformerPool) GetInformerInfo(key string) (*InformerInfo, bool) {
	value, exists := p.informers.Load(key)
	if !exists {
		return nil, false
	}

	managedInformer := value.(*ManagedInformer)
	managedInformer.mutex.RLock()
	defer managedInformer.mutex.RUnlock()

	info := &InformerInfo{
		Key:          managedInformer.key,
		RefCount:     atomic.LoadInt32(&managedInformer.refCount),
		Status:       managedInformer.status,
		CacheSize:    atomic.LoadInt32(&managedInformer.cacheSize),
		CreatedAt:    managedInformer.createdAt,
		ResourceType: managedInformer.resourceType,
		Namespace:    managedInformer.namespace,
		ClusterName:  managedInformer.clusterName,
		TTLRemaining: managedInformer.GetTTLRemaining(),
	}

	return info, true
}

// ListAllInformers returns information about all informers
func (p *InformerPool) ListAllInformers() []InformerInfo {
	var infos []InformerInfo

	p.informers.Range(func(key, value interface{}) bool {
		if info, exists := p.GetInformerInfo(key.(string)); exists {
			infos = append(infos, *info)
		}
		return true
	})

	return infos
}

// GetStats returns the statistics of the informer pool
func (p *InformerPool) GetStats() PoolStats {
	var activeCount, staleCount int32
	var totalCacheSize int32

	p.informers.Range(func(key, value interface{}) bool {
		managedInformer := value.(*ManagedInformer)
		refCount := managedInformer.GetRefCount()
		cacheSize := managedInformer.GetCacheSize()

		if managedInformer.GetStatus() == ACTIVE {
			activeCount++
		} else {
			staleCount++
		}
		totalCacheSize += cacheSize

		// Update the histogram metrics
		p.metrics.RefCountDistribution.Observe(float64(refCount))
		p.metrics.InformerCacheSize.Observe(float64(cacheSize))

		return true
	})

	stats := PoolStats{
		ActiveInformers: activeCount,
		StaleInformers:  staleCount,
		TotalCacheSize:  totalCacheSize,
		TTLDuration:     p.ttlDuration,
	}

	// Update the metrics
	p.metrics.UpdateStats(stats)

	return stats
}
