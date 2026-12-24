/**
 * useClusterPageFacts — the live facts of one cluster for its page: nodes,
 * age and UID (kube-system), API groups and add-ons, visible namespaces and
 * the access summary. Unary reads only, no subscription.
 *
 * Read when the page opens with the cluster HEALTHY, when the cluster turns
 * HEALTHY while the page is open (at most once per RELOAD_THROTTLE_MS: a
 * flapping VPN must not reload on every flip) and on Refresh. A cluster that is
 * not HEALTHY is never read: its exec plugin must not start without a click.
 * Every read belongs to one epoch; leaving the page or a newer read drops what
 * an older one returns.
 */
import { onUnmounted, shallowRef, watch, type ShallowRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { PermissionSet } from '@/services/adapters/types'
import { apiGroupFacts, type ApiGroupFacts } from './lib/addonGroups'
import { factFailure, fetchNodeFacts, type FactState } from './lib/factFetch'
import type { NodeFacts } from './lib/nodeFacts'

/** Automatic reloads (a cluster turning HEALTHY) are at most this frequent. */
export const RELOAD_THROTTLE_MS = 30_000

export interface KubeSystemFacts { createdAt?: string; uid?: string }
export interface GroupFacts extends ApiGroupFacts { groupCount: number }
export interface NamespaceFacts { limited: boolean; count: number; truncated: boolean }
export interface AccessFacts { full: boolean }

export interface ClusterPageFacts {
  nodes: ShallowRef<FactState<NodeFacts> | undefined>
  kubeSystem: ShallowRef<FactState<KubeSystemFacts> | undefined>
  apiGroups: ShallowRef<FactState<GroupFacts> | undefined>
  namespaces: ShallowRef<FactState<NamespaceFacts> | undefined>
  access: ShallowRef<FactState<AccessFacts> | undefined>
  refresh: () => Promise<void>
}

/** A rule that grants every verb on every resource of every group (cluster-admin), not only on objects by name. */
function grantsEverything(set: PermissionSet | undefined): boolean {
  return !!set?.resourceRules.some(r =>
    !r.resourceNames?.length && r.verbs.includes('*') && r.apiGroups.includes('*') && r.resources.includes('*'))
}

export function useClusterPageFacts(context: () => string, healthy: () => boolean): ClusterPageFacts {
  const client = useScoutClient()
  const nodes = shallowRef<FactState<NodeFacts>>()
  const kubeSystem = shallowRef<FactState<KubeSystemFacts>>()
  const apiGroups = shallowRef<FactState<GroupFacts>>()
  const namespaces = shallowRef<FactState<NamespaceFacts>>()
  const access = shallowRef<FactState<AccessFacts>>()
  const all = [nodes, kubeSystem, apiGroups, namespaces, access]
  let epoch = 0
  let lastLoad = 0

  function clear(): void {
    epoch++
    for (const fact of all) fact.value = undefined
  }

  /** Drops reads in flight; what was read stays for a quick return to HEALTHY. */
  function stop(): void {
    epoch++
    for (const fact of all) if (fact.value?.state === 'loading') fact.value = undefined
  }

  async function load(): Promise<void> {
    const my = ++epoch
    const clusterId = context()
    if (!clusterId || !healthy()) {
      for (const fact of all) fact.value = undefined
      return
    }
    lastLoad = Date.now()
    for (const fact of all) fact.value = { state: 'loading' }
    const current = () => my === epoch
    const settle = <T>(target: ShallowRef<FactState<T> | undefined>, read: () => Promise<FactState<T>>) =>
      read().catch(err => factFailure(err)).then(value => { if (current()) target.value = value })
    const missing = { state: 'unavailable' as const, message: 'Not supported by this client' }

    await Promise.all([
      fetchNodeFacts(client, clusterId, current).then(value => { if (current() && value) nodes.value = value }),
      settle(kubeSystem, async () => {
        if (!client.getResource) return missing
        const { object } = await client.getResource({ clusterId, namespace: '', resourceType: 'namespaces', name: 'kube-system' })
        const metadata = (object.metadata ?? {}) as { creationTimestamp?: string; uid?: string }
        return { state: 'ready', value: { createdAt: metadata.creationTimestamp, uid: metadata.uid } }
      }),
      settle(apiGroups, async () => {
        if (!client.getApiGroups) return missing
        const { groups } = await client.getApiGroups(clusterId)
        return { state: 'ready', value: { ...apiGroupFacts(groups), groupCount: groups.length } }
      }),
      settle(namespaces, async () => {
        if (!client.getNamespaceScope) return missing
        const scope = await client.getNamespaceScope(clusterId, false)
        if (scope.problem) return { state: 'unavailable', message: scope.problem }
        return { state: 'ready', value: { limited: scope.limited, count: scope.namespaces.length, truncated: scope.truncated } }
      }),
      settle(access, async () => {
        if (!client.getPermissionsSummary) return missing
        const summary = await client.getPermissionsSummary(clusterId)
        return { state: 'ready', value: { full: grantsEverything(summary.clusterScope) } }
      }),
    ])
  }

  watch([context, healthy], ([id, on], previous) => {
    const [oldId, wasOn] = previous ?? []
    if (id !== oldId || !previous) {
      clear()
      if (on) void load()
      return
    }
    if (!on) {
      stop()
      return
    }
    // Turned HEALTHY again on the same page: reload, but not on every flip —
    // within the throttle what was read stays.
    const nothingRead = all.every(fact => fact.value === undefined)
    if (!wasOn && (nothingRead || Date.now() - lastLoad >= RELOAD_THROTTLE_MS)) void load()
  }, { immediate: true })

  onUnmounted(clear)

  return { nodes, kubeSystem, apiGroups, namespaces, access, refresh: load }
}
