/**
 * clustersStore-openCluster.ts — wake-time revalidation of the cluster the user
 * has open, split out of clustersStore to keep that file in size.
 *
 * On wake clustersStore asks Scout to revalidate every cluster, but that request
 * folds into the pass that spanned the sleep whenever the pass still holds
 * Scout's validation gate — up to ~44s of dead UI, because namespaces and pods
 * cannot resubscribe while the open cluster is not healthy. The
 * single-cluster ForceRevalidate route does not wait for the gate (~0.2s). Scout
 * routes that cluster as a pass would: an interactive-auth cluster gets a
 * reachability check, never a plugin launch, so opening the lid cannot pop a
 * browser.
 *
 * The open cluster belongs to contextStore; App.vue injects it. clustersStore
 * cannot import contextStore without closing a module cycle (contextStore →
 * useClusterSubscriptionGate → clustersStore), and contextStore creating
 * clustersStore would register its listeners from inside another store. Same
 * shape as discoveryStore.setCatalogCheck.
 */

import type { ScoutClientAdapter } from '@/services/adapters/types'

export interface OpenClusterRevalidator {
  /** App.vue registers the getter of contextStore's open cluster (context key). */
  setSource(source: () => string | null): void
  /** Fire-and-forget; no-op without an open cluster or off Wails. */
  revalidate(): void
}

export function createOpenClusterRevalidator(
  client: Pick<ScoutClientAdapter, 'forceRevalidateClusters'>,
  isWailsMode: boolean,
): OpenClusterRevalidator {
  let source: () => string | null = () => null

  return {
    setSource(next) {
      source = next
    },
    revalidate() {
      const clusterId = source()
      if (!clusterId || !(isWailsMode && client.forceRevalidateClusters)) return
      client.forceRevalidateClusters(clusterId).catch((err: unknown) => {
        console.warn(`[ClustersStore] ForceRevalidate(${clusterId}) failed (non-fatal):`, err)
      })
    },
  }
}
