/**
 * namespaceScopeStore.ts — the user's namespace scope per cluster.
 *
 * A user with permissions in only some namespaces cannot list them, and Kubernetes
 * has no "where may I read" API. Scout serves "All namespaces" tables and the
 * namespaces stream from the namespaces the user may read, and reports them
 * through AuthService GetNamespaceScope.
 *
 * - Desktop: the user names the namespaces they work in (hints); Scout
 *   evaluates them together with the kubeconfig context's namespace
 *   (SetNamespaceScope).
 * - Server (direct and remote clusters): Scout finds them
 *   itself, from the RoleBindings of the user's groups — no hints. A cluster
 *   without a scope (Server CE, no impersonation) answers FAILED_PRECONDITION:
 *   remembered per cluster for UNAVAILABLE_RETRY_MS, and dropped on an
 *   identity change, so a scope that became available or new groups are picked up without a
 *   reload.
 *
 * Hints (Desktop):
 * - Browser data that names clusters: `useUserScopedKey`
 *   ('vorp:namespace-scope', a map cluster → names); on Desktop the shared base key.
 * - Scout keeps hints in memory per cluster, shared by every window, so the
 *   full set is re-read from storage right before each SetNamespaceScope, and
 *   another window's write (`storage` event) is pushed too — otherwise a window
 *   holding an old copy would overwrite the set.
 * - Registration runs on every (re)subscription of the namespaces stream
 *   (contextStore) and on every hint change (R11). A cluster without hints is
 *   not registered: the call would make Scout evaluate the scope at once — for a
 *   user who may list namespaces, every namespace of the cluster.
 *
 * The evaluated scope is read lazily: when the selector opens, after a hint
 * change, and (debounced by the selector) when the namespace list changes (R18).
 * A cluster leaving the catalog drops its hints and scope (useCatalogMembership).
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { Code, ConnectError } from '@connectrpc/connect'
import { useUserScopedKey } from '@/composables/useUserScopedKey'
import { isDesktopMode } from '@/composables/usePlatform'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { createScoutClient } from '@/services/scoutClient'
import type { NamespaceScope } from '@/services/adapters/types'

/** How long a cluster's FAILED_PRECONDITION keeps GetNamespaceScope from being asked again. */
export const UNAVAILABLE_RETRY_MS = 5 * 60_000

const STORAGE_KEY = 'vorp:namespace-scope'

/** Scout's limit of hints per cluster (SetNamespaceScope → RESOURCE_EXHAUSTED). */
export const MAX_NAMESPACE_HINTS = 50

const DNS1123_LABEL = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/

/** A Kubernetes namespace name: a DNS-1123 label of at most 63 characters. */
export function isValidNamespaceName(name: string): boolean {
  return name.length > 0 && name.length <= 63 && DNS1123_LABEL.test(name)
}

type HintMap = Record<string, string[]>

function without<T>(record: Record<string, T>, key: string): Record<string, T> {
  const copy = { ...record }
  delete copy[key]
  return copy
}

function parseHints(raw: string | null): HintMap {
  if (!raw) return {}
  try {
    const parsed = JSON.parse(raw) as unknown
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) return {}
    const out: HintMap = {}
    for (const [cluster, names] of Object.entries(parsed as Record<string, unknown>)) {
      if (!Array.isArray(names)) continue
      const valid = names.filter((n): n is string => typeof n === 'string' && isValidNamespaceName(n))
      if (valid.length > 0) out[cluster] = [...new Set(valid)].sort().slice(0, MAX_NAMESPACE_HINTS)
    }
    return out
  } catch {
    return {}
  }
}

export const useNamespaceScopeStore = defineStore('namespaceScope', () => {
  const storageKey = useUserScopedKey(STORAGE_KEY)

  /** Hints as last read from storage (reactive copy for the selector). */
  const hints = ref<HintMap>({})
  /** Evaluated scope per cluster; absent until read once. */
  const scopes = ref<Record<string, NamespaceScope>>({})
  const loading = ref<Record<string, boolean>>({})
  const errors = ref<Record<string, string | null>>({})

  /** Clusters this page sent non-empty hints for: an emptied set must still reach Scout. */
  const sentHints = new Set<string>()
  /** Clusters whose GetNamespaceScope answered FAILED_PRECONDITION, with when. */
  const unavailable = new Map<string, number>()

  /** The scope is read on every deployment; whether a cluster has one is Scout's answer. */
  function enabled(): boolean {
    return true
  }

  /** Hints exist on Desktop only: on Server Scout finds the namespaces itself. */
  function hintsEnabled(): boolean {
    return isDesktopMode()
  }

  function isUnavailable(clusterId: string): boolean {
    const since = unavailable.get(clusterId)
    if (since === undefined) return false
    if (Date.now() - since < UNAVAILABLE_RETRY_MS) return true
    unavailable.delete(clusterId)
    return false
  }

  function isFailedPrecondition(e: unknown): boolean {
    return e instanceof ConnectError && e.code === Code.FailedPrecondition
  }

  function readHints(): HintMap {
    const key = storageKey.value
    if (!key) return {}
    try {
      return parseHints(localStorage.getItem(key))
    } catch {
      return {}
    }
  }

  function writeHints(map: HintMap): void {
    const key = storageKey.value
    if (!key) return
    try {
      localStorage.setItem(key, JSON.stringify(map))
    } catch (e) {
      console.error('[namespaceScopeStore] Failed to save hints:', e)
    }
  }

  function hintsFor(clusterId: string): string[] {
    return hints.value[clusterId] ?? []
  }

  function errorText(e: unknown): string {
    return e instanceof Error ? e.message : String(e)
  }

  async function call(clusterId: string, request: () => Promise<NamespaceScope> | undefined): Promise<NamespaceScope | null> {
    loading.value = { ...loading.value, [clusterId]: true }
    try {
      const scope = await request()
      if (!scope) return null
      scopes.value = { ...scopes.value, [clusterId]: scope }
      errors.value = { ...errors.value, [clusterId]: null }
      return scope
    } catch (e) {
      if (isFailedPrecondition(e)) {
        // No scope for this cluster here (Server CE, a server that refuses it now): not an
        // error to show, not worth asking again for a while — and what an
        // earlier answer said no longer holds.
        unavailable.set(clusterId, Date.now())
        errors.value = { ...errors.value, [clusterId]: null }
        scopes.value = without(scopes.value, clusterId)
        return null
      }
      errors.value = { ...errors.value, [clusterId]: errorText(e) }
      return null
    } finally {
      loading.value = { ...loading.value, [clusterId]: false }
    }
  }

  /**
   * Send the cluster's hints to Scout, re-read from storage first.
   * No-op off Desktop, and for a cluster without hints that this page never
   * sent hints for — unless `emptied`: the user just removed the last one.
   */
  async function register(clusterId: string, emptied = false): Promise<void> {
    if (!hintsEnabled()) return
    hints.value = readHints()
    const names = hintsFor(clusterId)
    if (names.length === 0 && !emptied && !sentHints.has(clusterId)) return
    const client = createScoutClient()
    if (!client.setNamespaceScope) return
    const sent = await call(clusterId, () => client.setNamespaceScope?.(clusterId, names))
    if (sent && names.length > 0) sentHints.add(clusterId)
    if (sent && names.length === 0) sentHints.delete(clusterId)
  }

  /**
   * Read the evaluated scope; refresh asks Scout to re-evaluate at once (on
   * Server Scout bounds that to once per 30 s per groups set). Skipped for a
   * cluster that recently had no scope.
   */
  async function load(clusterId: string, refresh = false): Promise<void> {
    if (!enabled() || isUnavailable(clusterId)) return
    const client = createScoutClient()
    if (!client.getNamespaceScope) return
    await call(clusterId, () => client.getNamespaceScope?.(clusterId, refresh))
  }

  /** Change the cluster's hints (storage re-read first) and register them. */
  async function updateHints(clusterId: string, change: (current: string[]) => string[]): Promise<void> {
    const map = readHints()
    const had = (map[clusterId] ?? []).length > 0
    const next = [...new Set(change(map[clusterId] ?? []))].sort()
    if (next.length > 0) map[clusterId] = next
    else delete map[clusterId]
    writeHints(map)
    hints.value = map
    await register(clusterId, had && next.length === 0)
  }

  /**
   * Add a namespace the user works in. Returns an error text for the input
   * (invalid name, limit reached), or null once registered.
   */
  async function addHint(clusterId: string, name: string): Promise<string | null> {
    if (!hintsEnabled()) return null
    const value = name.trim()
    if (!isValidNamespaceName(value)) {
      return 'Use lowercase letters, digits and "-" (at most 63 characters)'
    }
    const current = readHints()[clusterId] ?? []
    if (current.includes(value)) return null
    if (current.length >= MAX_NAMESPACE_HINTS) {
      return `At most ${MAX_NAMESPACE_HINTS} namespaces can be added per cluster`
    }
    await updateHints(clusterId, names => [...names, value])
    return null
  }

  async function removeHint(clusterId: string, name: string): Promise<void> {
    if (!hintsEnabled()) return
    await updateHints(clusterId, names => names.filter(n => n !== name))
  }

  /** The cluster left the catalog: its hints and scope go. */
  function forgetCluster(clusterId: string): void {
    sentHints.delete(clusterId)
    unavailable.delete(clusterId)
    const map = readHints()
    if (clusterId in map) {
      delete map[clusterId]
      writeHints(map)
    }
    hints.value = map
    scopes.value = without(scopes.value, clusterId)
    errors.value = without(errors.value, clusterId)
    loading.value = without(loading.value, clusterId)
  }

  // Another window changed the hints: push the clusters whose set changed and
  // that this page works with, so Scout holds the newest full set.
  function onStorage(event: StorageEvent): void {
    if (!hintsEnabled() || event.key === null || event.key !== storageKey.value) return
    const before = hints.value
    const after = parseHints(event.newValue)
    hints.value = after
    for (const clusterId of new Set([...Object.keys(before), ...Object.keys(after)])) {
      const changed = (before[clusterId] ?? []).join(',') !== (after[clusterId] ?? []).join(',')
      if (changed && (clusterId in scopes.value || sentHints.has(clusterId))) void register(clusterId)
    }
  }

  // New groups (or anything else noticed with them): what Scout answered for
  // the old identity no longer holds (review 2, N14).
  function resetForIdentity(): void {
    unavailable.clear()
    scopes.value = {}
    errors.value = {}
  }

  if (typeof window !== 'undefined') {
    window.addEventListener('storage', onStorage)
    onIdentityChange(resetForIdentity)
  }
  hints.value = readHints()

  return {
    hints,
    scopes,
    loading,
    errors,
    enabled,
    hintsEnabled,
    isUnavailable,
    hintsFor,
    register,
    load,
    addHint,
    removeHint,
    forgetCluster,
  }
})
