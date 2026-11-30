/**
 * useNamespaceScope.ts — the namespace selector's view of the user's access
 * scope in the current cluster (Desktop and Server direct clusters).
 *
 * - `limited`: the namespace list itself comes from the scope (the user may not
 *   list namespaces) — the selector says "accessible", and on Desktop offers
 *   "Add namespace" (`hintsEnabled`; Server finds the namespaces itself).
 * - `scoped`: the user's permissions are limited somewhere in the cluster — `limited`,
 *   or some table is served from the readable namespaces (the user may list
 *   namespaces but not read a kind everywhere: the full list, with
 *   the unreadable namespaces marked). Known from the streams, no RPC.
 * - `accessOf(name)`: the evaluated access of a namespace. Read only when
 *   `scoped` (for anyone else it costs a review of every namespace of
 *   the cluster and marks nothing): when the selector opens, after a hint
 *   change, on "Refresh access", and — while the selector is open or the scope
 *   was read — once the namespace list settles for SCOPE_RELOAD_DELAY_MS after a
 *   change of its names.
 * - `unavailableHints`: added namespaces the user cannot work in (no access,
 *   absent, unknown); they are not in the list, so the selector shows them apart.
 * - `noAccess(name)`: a listed namespace the user cannot work in — marked so by
 *   the scope, or missing from it when Scout says unlisted ones are unreadable
 *   (`unlistedNoAccess`, Server).
 * - `problem`: why Scout could not build the scope (a cluster configuration).
 *
 * A cluster without a scope (Server CE, no impersonation) answers
 * FAILED_PRECONDITION; the store remembers that and nothing is shown.
 */
import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import { storeToRefs } from 'pinia'
import { useContextStore } from '@/stores/contextStore'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { useNamespaceScopeStore } from '@/stores/namespaceScopeStore'
import type { NamespaceAccess } from '@/services/adapters/types'

export const SCOPE_RELOAD_DELAY_MS = 1_000

export function useNamespaceScope(open: Ref<boolean>) {
  const context = useContextStore()
  const cache = useClusterCacheStore()
  const store = useNamespaceScopeStore()
  const { cluster, namespaces, namespacesLimited } = storeToRefs(context)

  const enabled = computed(() => store.enabled() && !!cluster.value)
  const scope = computed(() => (cluster.value ? store.scopes[cluster.value] : undefined))
  const tablesLimited = computed(() => {
    cache.cacheVersion
    return !!cluster.value && cache.hasNamespaceScopedSlot(cluster.value)
  })
  const limited = computed(() => enabled.value && (namespacesLimited.value || scope.value?.limited === true))
  const scoped = computed(() => limited.value || (enabled.value && tablesLimited.value))
  const loading = computed(() => (cluster.value ? store.loading[cluster.value] === true : false))
  const error = computed(() => (cluster.value ? store.errors[cluster.value] ?? null : null))
  const hints = computed(() => (cluster.value ? store.hintsFor(cluster.value) : []))

  const accessByName = computed(() => {
    const map = new Map<string, NamespaceAccess>()
    for (const ns of scope.value?.namespaces ?? []) map.set(ns.name, ns)
    return map
  })

  function accessOf(name: string): NamespaceAccess | undefined {
    return accessByName.value.get(name)
  }

  const hintsEnabled = computed(() => store.hintsEnabled())
  const problem = computed(() => scope.value?.problem || null)

  /** A listed namespace the user cannot work in — only while the scope applies. */
  function noAccess(name: string): boolean {
    if (!scoped.value) return false
    const access = accessOf(name)
    if (access) return access.state === 'NO_ACCESS' || access.state === 'NOT_FOUND'
    return scope.value?.unlistedNoAccess === true
  }

  /** Added namespaces that are not in the list: nothing readable there, absent, or unknown. */
  const unavailableHints = computed(() => {
    const listed = new Set(namespaces.value)
    return hints.value
      .filter(name => !listed.has(name))
      .map(name => accessOf(name) ?? { name, state: 'UNKNOWN' as const, fromContext: false, hinted: true })
  })

  function onOpen(): void {
    if (scoped.value && cluster.value) void store.load(cluster.value)
  }

  async function addHint(name: string): Promise<string | null> {
    if (!enabled.value || !cluster.value) return null
    return store.addHint(cluster.value, name)
  }

  async function removeHint(name: string): Promise<void> {
    if (!enabled.value || !cluster.value) return
    await store.removeHint(cluster.value, name)
  }

  /** "Refresh access": Scout re-evaluates now and drops refusals it pinned. */
  async function refresh(): Promise<void> {
    if (!enabled.value || !cluster.value) return
    await store.load(cluster.value, true)
  }

  // Re-read the scope once the namespace list settles after a change of
  // its names. The list is recomputed on every cache change (a new array each
  // time), so the watch keys on the names, not on the array.
  const reloadTimer = ref<ReturnType<typeof setTimeout> | null>(null)
  watch(() => namespaces.value.join('\n'), () => {
    if (!scoped.value || !(open.value || scope.value)) return
    if (reloadTimer.value) clearTimeout(reloadTimer.value)
    reloadTimer.value = setTimeout(() => {
      reloadTimer.value = null
      if (cluster.value) void store.load(cluster.value)
    }, SCOPE_RELOAD_DELAY_MS)
  })
  onScopeDispose(() => {
    if (reloadTimer.value) clearTimeout(reloadTimer.value)
  })

  return {
    enabled, hintsEnabled, limited, scoped, scope, loading, error, problem, hints,
    accessOf, noAccess, unavailableHints, onOpen, addHint, removeHint, refresh,
  }
}
