// pool_credential_swap.go — a routine renewal of a remote cluster's credential
// without a relist. The renewal changes only the access token. Every request
// through the old client is refused from then on (the extension's transport
// checks the credential version on each request, so even a reused
// HTTP/2 connection cannot carry one), while streams already open may finish; the API
// server checks a token when a request opens, so an open watch outlives the renewal.
// Rebuilding every reflector (RefreshClusterCredential) relisted the whole cluster on
// each renewal — per resource, namespace and group set, on every replica. Here a running
// entry gets a new client; its reflector keeps its store, handlers and watch, and
// resolves the new client on its next List or Watch, resuming from its resourceVersion.
// A stopped entry is left to the ordinary revive; an entry whose client cannot be built
// is rebuilt on its own, like RefreshClusterCredential would.
package informer

import (
	"context"
	"errors"
	"fmt"

	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// SwapClusterCredential gives every running informer of clusterName a client built
// from the current credential. The caller uses it only for a routine renewal; any
// other credential change goes through RefreshClusterCredential. An entry whose swap
// fails is fenced and rebuilt (revived only while held), so no entry stays on the old
// client and the caller needs no swap retry.
func (p *InformerPool) SwapClusterCredential(ctx context.Context, clusterName string) error {
	p.credentialMu.Lock()
	defer p.credentialMu.Unlock()
	var swapErr error
	p.informers.Range(func(key, value interface{}) bool {
		mi := value.(*ManagedInformer)
		if mi.clusterName != clusterName {
			return true
		}
		if err := p.swapManagedInformerClient(ctx, key, mi); err != nil {
			p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
				"key": key, "error": err.Error(),
			}).Warn("Credential swap failed, rebuilding the informer")
			swapErr = errors.Join(swapErr, p.refreshManagedInformer(ctx, key, mi, true, true))
		}
		return true
	})
	return errors.Join(swapErr, ctx.Err())
}

func (p *InformerPool) swapManagedInformerClient(ctx context.Context, key interface{}, mi *ManagedInformer) error {
	mi.reviveMu.Lock()
	defer mi.reviveMu.Unlock()
	if !p.runningEntry(key, mi) {
		return nil
	}
	ictx := mi.identityContext(ctx)
	client, closeIdle, requestInfo, err := p.informerDynamicClient(ictx, mi.clusterName)
	if err != nil {
		return fmt.Errorf("swap client of %v: %w", key, err)
	}
	// A client that does not read as the entry's identity is not swapped in; the
	// caller then rebuilds the entry, whose build refuses it too.
	if err := checkIdentityActed(client, mi, mi.clusterName, requestInfo); err != nil {
		if closeIdle != nil {
			closeIdle()
		}
		return fmt.Errorf("swap client of %v: %w", key, err)
	}
	resource, err := p.informerResourceInterface(ictx, client, mi, mi.clusterName, mi.resourceType, mi.namespace)
	if err != nil {
		if closeIdle != nil {
			closeIdle()
		}
		return fmt.Errorf("swap client of %v: %w", key, err)
	}
	// Stop paths (InvalidateCluster, SuspendCluster, TTL, Stop) do not take reviveMu:
	// check again under mi.mutex, which they hold, and publish only to a running entry.
	mi.mutex.Lock()
	current, inPool := p.informers.Load(key)
	if !inPool || current != mi || stopChannelClosed(mi.stopCh) {
		mi.mutex.Unlock()
		if closeIdle != nil {
			closeIdle()
		}
		return nil
	}
	old := mi.resource.Load()
	mi.resource.Store(&resourceBinding{generation: old.generation, client: resource})
	if mi.closeIdle != nil {
		mi.retiredMu.Lock()
		mi.retiredCloseIdle = append(mi.retiredCloseIdle, mi.closeIdle)
		mi.retiredMu.Unlock()
	}
	mi.closeIdle = mi.closeIdleAndRetired(closeIdle)
	mi.mutex.Unlock()
	mi.countRebuild(perf.RebuildSwap)
	return nil
}

// runningEntry: key still names mi, its reflector runs and has a client to replace.
func (p *InformerPool) runningEntry(key interface{}, mi *ManagedInformer) bool {
	if current, ok := p.informers.Load(key); !ok || current != mi {
		return false
	}
	mi.mutex.RLock()
	defer mi.mutex.RUnlock()
	return mi.informer != nil && !stopChannelClosed(mi.stopCh) && mi.resource.Load() != nil
}

func stopChannelClosed(stopCh chan struct{}) bool {
	select {
	case <-stopCh:
		return true
	default:
		return false
	}
}

// closeIdleAndRetired returns the closeIdle of a swapped-in client: it closes that
// client's transport and the retired ones. It wraps only the new closer, so repeated
// swaps do not chain closures; the retired list is drained on every call.
func (mi *ManagedInformer) closeIdleAndRetired(current func()) func() {
	return func() {
		if current != nil {
			current()
		}
		mi.closeRetiredTransports()
	}
}

// closeRetiredTransports closes the idle connections of swapped-out clients and forgets
// them. The reflector calls it before each List and Watch: the previous watch has ended
// by then, so its connection is idle too.
func (mi *ManagedInformer) closeRetiredTransports() {
	mi.retiredMu.Lock()
	retired := mi.retiredCloseIdle
	mi.retiredCloseIdle = nil
	mi.retiredMu.Unlock()
	for _, closeIdle := range retired {
		closeIdle()
	}
}
