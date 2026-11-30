// pool_revive.go implements revive-in-place for a soft-held
// ManagedInformer whose reflector was stopped at suspend (stopCh closed) and whose
// entry was retained in p.informers. Revive rebuilds the inner SharedIndexInformer
// and stopCh ON THE SAME *ManagedInformer object — preserving identity, refCount,
// the map entry, and every co-holder pointer — then re-registers BOTH tracked
// handler sets and restarts the reflector. Serialized by mi.reviveMu (single-rebuild);
// the field rebind itself is done under mi.mutex (the field lock all cache
// readers hold).
package informer

import (
	"context"

	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/identity"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// identityContext is ctx carrying exactly this informer's identity — the one
// it was built for — never the caller's: no identity for Scout's
// own (hash-less) informer, the stored user and groups, an empty set included,
// for an impersonated one. Every rebuild (revive, credential refresh) goes
// through it; ctx contributes only its deadline and cancellation. An informer
// identity is not judged by the visibility gate: GetOrCreate gates the caller
// first, and a cluster that stops being visible closes the holders' streams.
// That holds while every holder of a user informer is a stream; a holder the
// visibility dispatcher does not close would need the gate here again.
func (mi *ManagedInformer) identityContext(ctx context.Context) context.Context {
	ctx = identity.ContextWithoutIdentity(ctx)
	if mi.identityUser == "" {
		return ctx
	}
	return identity.ContextWithInformerIdentity(ctx, mi.identityUser, mi.identityGroups)
}

// reviveLocked rebuilds a dead (stopCh-closed) ManagedInformer in place. Caller
// (GetOrCreate) MUST hold mi.reviveMu and MUST have confirmed mi.stopCh is closed.
// On return, mi.stopCh is open, mi.informer is a fresh running reflector, errorState
// is cleared, and both handler sets are re-registered (WithRegistration entries have
// their holder's inner registration swapped; the holder unchanged). Identity (refCount/key/
// clusterName/map entry) is preserved.
//
// reviveMu (held by caller) is single-rebuild SERIALIZATION. The actual
// rebind of mi.informer/mi.stopCh is done under mi.mutex (step 3) — the field lock
// every cache reader holds. Handler registration and the rebind share
// handlersMutex, in the order reviveMu → handlersMutex → mi.mutex.
func (p *InformerPool) reviveLocked(ctx context.Context, mi *ManagedInformer, clusterName, resourceType, namespace, identityKey, key string) error {
	p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
		"key": key, "cluster": clusterName,
	}).Info("Reviving soft-held informer in place (dead stopCh detected)")
	mi.mutex.RLock()
	priorDispatch := mi.dispatch
	mi.mutex.RUnlock()
	select {
	case <-priorDispatch.retire():
	case <-ctx.Done():
		return ctx.Err()
	}

	// 1. Build the fresh inner informer + fresh open stopCh via the shared helper
	//    extracted from createNewInformer (reflector + SetTransform + immutable auth
	//    classification/projection callbacks). buildSharedInformer attaches the new reflector's closures
	//    to mi and returns the new informer + the new (open) stopCh WITHOUT publishing
	//    them — the rebind happens under mi.mutex in step 3.
	//
	//    Stale-cache flash (accepted): this path swaps mi.informer in step
	//    3 BEFORE WaitForCacheSync completes (step 5), so a bounded sub-second window may
	//    serve the freshly-empty new store. That is strictly better than never-recovering
	//    and aligns with the stale-display intent. The retained OLD indexer was readable until this swap; the new one fills on
	//    sync shortly after.
	newInformer, newStopCh, newCloseIdle, err := p.buildSharedInformer(ctx, mi, clusterName, resourceType, namespace, identityKey, key)
	if err != nil {
		return err
	}

	// 2. Clear errorState + reset watchTerminated BEFORE re-registration so the
	//    registration catch-up branch is a no-op on the revived (healthy) handlers.
	//    mi.errorState is *errorState and nilable by the codebase contract
	//    (IsInError and the registration catch-up reader both nil-guard it);
	//    createNewInformer allocates it on the production path, but a hand-built
	//    ManagedInformer (the unit-test harness pattern, pool_suspend_test.go) leaves it
	//    nil. Match the codebase's nil-safe access — never dereference unguarded.
	mi.errorStateMu.Lock()
	if mi.errorState == nil {
		mi.errorState = &errorState{}
	}
	mi.errorState.isInError = false
	mi.errorState.lastError = nil
	mi.errorState.errorCount = 0
	mi.errorStateMu.Unlock()
	mi.watchTerminated.Store(false)
	mi.watchTerminatedErr.Store(nil)

	// 3. Rebind the inner state UNDER mi.mutex (the field lock all cache readers
	//    hold: ListCachedObjects, GetIndexer, GetCachedFieldByKey, ListCachedKeys,
	//    HasSynced; updateCacheSize/RemoveEventHandler/monitorErrors/AddEventHandlerWithRegistration
	//    now take it too — the COMPLETE swept reader set; SuspendCluster closes stopCh
	//    under it). reviveMu (caller) serializes the whole revive;
	//    it does NOT exclude readers — mi.mutex does.
	// Handler registration takes handlersMutex before mi.mutex. Hold the same
	// order across publication and re-registration so no caller can attach to
	// the new inner between those two steps.
	mi.handlersMutex.Lock()
	mi.mutex.Lock()
	oldCloseIdle := mi.closeIdle
	mi.informer = newInformer
	mi.dispatch = newDispatchGeneration()
	mi.stopCh = newStopCh
	mi.closeIdle = newCloseIdle
	mi.status = ACTIVE
	mi.mutex.Unlock()

	// 4. Re-register the tracked handlers onto the new informer (no re-append; the
	//    stable-key set swaps each holder's inner registration, holder kept →
	//    0 stale handlers). handlersMutex remains held across both
	//    publication and re-registration; mi.mutex was released above.
	mi.reregisterHandlersUnderLock()
	mi.handlersMutex.Unlock()
	if oldCloseIdle != nil {
		oldCloseIdle()
	}

	// 5. Restart the reflector + sync (bounded by the new, open stopCh — same shape
	//    as createNewInformer; the old reflector + its monitorErrors already exited at
	//    suspend). The new reflector starts its own monitorErrors with the new
	//    generation + new stopCh.
	go func() {
		// Use the newInformer LOCAL, not mi.informer — the field is rebindable under
		// mi.mutex and an unlocked read here would race a subsequent revive.
		newInformer.Run(newStopCh)
	}()
	go func() {
		if cache.WaitForCacheSync(newStopCh, newInformer.HasSynced) {
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Info("Revived informer cache synced")
			mi.updateCacheSize() // takes mi.mutex.RLock — outside any held lock here
		} else {
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"key": key}).Error("Revived informer cache sync failed")
		}
	}()
	return nil
}
