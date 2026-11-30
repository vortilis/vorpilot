/**
 * useIdentityChange.ts — reacting to a changed session identity.
 *
 * An extension whose deployment tells people apart dispatches
 * `vorp:connection-recover` with reason 'identity' when the user's groups
 * change (the core alone never does). This is a consumer of that one event,
 * never a second recovery event: onIdentityChange
 * runs a callback for exactly that reason and removes its listener with the
 * calling scope (component or store effect scope).
 *
 * `dataViewEpoch` keys the routed data views (AppLayout, routes with
 * meta.reopenOnIdentity): useCatalogMembership bumps it once the catalog is
 * live again after an identity change and the routed cluster is still
 * visible, so those views remount and reopen their streams under the new
 * groups. Views that hold a shell or unsaved edits are never keyed on it —
 * they are keyed on their target instead (lib/routeViewKey.ts).
 */
import { getCurrentScope, onScopeDispose, shallowRef } from 'vue'
import type { ConnectionRecoverDetail } from '@/composables/useNetworkState'

export const dataViewEpoch = shallowRef(0)

/**
 * The epoch key of a data view (meta.reopenOnIdentity). routeViewKey applies
 * it to data views only; other views are never remounted by an identity change.
 */
export function dataViewKey(epoch: number): string {
  return `data-${epoch}`
}

/** Run `fn` on every identity change; returns the stop function. */
export function onIdentityChange(fn: () => void): () => void {
  const handler = (event: Event) => {
    if ((event as CustomEvent<Partial<ConnectionRecoverDetail> | null>).detail?.reason === 'identity') fn()
  }
  window.addEventListener('vorp:connection-recover', handler)
  const stop = () => window.removeEventListener('vorp:connection-recover', handler)
  if (getCurrentScope()) onScopeDispose(stop)
  return stop
}
