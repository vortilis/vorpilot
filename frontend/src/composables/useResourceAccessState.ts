/**
 * useResourceAccessState.ts — what a resource view says about the user's
 * access (every deployment).
 *
 * - "No access": a subscription Scout refused with a non-retryable
 *   PERMISSION_DENIED (RBAC) is not a broken connection. The view says which
 *   kind is not readable and where, instead of "Subscription error: …".
 * - "No access" too for an "All namespaces" table Scout serves from the
 *   namespaces the user may read when there is none for this kind: the
 *   subscription stays open and fills in when a namespace becomes readable.
 * - Scope: an "All namespaces" table Scout serves from the namespaces the user
 *   may read (permissions in only some namespaces) shows how many namespaces it
 *   covers, and "first N" when more are readable than served.
 *
 * The pure helpers are shared with the reports, which hold their own slots.
 * Kept out of useResourceData.ts (900 lines).
 */
import { computed, type Ref } from 'vue'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { hasTerminalError, type ResourceSlot, type SlotScope } from '@/stores/clusterCache-types'
import type { ErrorInfo } from '@/services/adapters/types'

/** A refusal by RBAC: non-retryable PERMISSION_DENIED. */
export function isAccessDenied(error: ErrorInfo | null | undefined): boolean {
  return !!error && error.code === 'PERMISSION_DENIED' && !error.isRetryable
}

/** The slot's subscription was refused by RBAC (terminal). */
export function slotAccessDenied(slot: ResourceSlot | null | undefined): boolean {
  return hasTerminalError(slot) && isAccessDenied(slot!.lastError)
}

export function noAccessMessage(kind: string, namespace?: string | null): string {
  return namespace ? `No access to ${kind} in namespace ${namespace}` : `No access to ${kind} in this cluster`
}

/** An "All namespaces" source with no namespace where the kind is readable. */
export function scopeIsEmpty(scope: SlotScope | null | undefined): boolean {
  return !!scope && scope.kind === 'NAMESPACES' && scope.namespaces.length === 0
}

export interface ScopeChip {
  label: string
  value: string
  /** The namespaces, for a tooltip */
  title: string
  /** More namespaces are readable than served: the list stops at a hub limit. */
  truncated: boolean
  /** Namespaces served; when truncated, the limit itself (SCOUT_ACCESS_SCOPE_MAX_NAMESPACES). */
  count: number
}

/**
 * The footer chip of an "All namespaces" table served from readable
 * namespaces; null for a selected namespace or a cluster-wide source.
 */
export function scopeChip(scope: SlotScope | null | undefined, namespace: string | null | undefined): ScopeChip | null {
  if (namespace || !scope || scope.kind !== 'NAMESPACES') return null
  const count = scope.namespaces.length
  return {
    label: 'namespaces',
    value: scope.truncated ? `first ${count} accessible` : `${count} accessible`,
    title: count > 0 ? scope.namespaces.join(', ') : 'No namespace you can read',
    truncated: scope.truncated,
    count,
  }
}

/** The hub limit an "All namespaces" list stopped at, and who is told. */
export interface ScopeLimit {
  limit: number
  /** An admin is told the variable; everybody else what they can do. */
  admin: boolean
}

/**
 * The hint next to a cut "All namespaces" list: everybody gets one,
 * the role only picks its text; none for a selected namespace or a list that
 * is not cut.
 */
export function scopeLimitHint(
  isHubAdmin: boolean,
  namespace: string | null | undefined,
  chip: ScopeChip | null,
): ScopeLimit | undefined {
  return !namespace && chip?.truncated ? { limit: chip.count, admin: isHubAdmin } : undefined
}

export function useResourceAccessState(options: {
  clusterId: Ref<string | null | undefined>
  slotKey: Ref<string | null | undefined>
  namespace: Ref<string | null | undefined>
  kindLabel: Ref<string>
}) {
  const cache = useClusterCacheStore()

  const slot = computed<ResourceSlot | undefined>(() => {
    cache.cacheVersion
    const clusterId = options.clusterId.value
    const key = options.slotKey.value
    return clusterId && key ? cache.getSlotIfExists(clusterId, key) : undefined
  })

  // The slot is mutated in place (scope, lastError) and the cache bumps its
  // version: `slot` then yields the same object, which does not wake its
  // dependents — so each derived value reads the version itself.
  const emptyScope = computed(() => {
    cache.cacheVersion
    return scopeIsEmpty(slot.value?.scope)
  })
  const noAccess = computed(() => {
    cache.cacheVersion
    return slotAccessDenied(slot.value) || emptyScope.value
  })
  const noAccessTitle = computed(() =>
    emptyScope.value && !options.namespace.value
      ? `No access to ${options.kindLabel.value} in your namespaces`
      : noAccessMessage(options.kindLabel.value, options.namespace.value),
  )
  const noAccessDetail = computed(() => {
    cache.cacheVersion
    return noAccess.value ? slot.value?.lastError?.message ?? null : null
  })
  const chip = computed(() => {
    cache.cacheVersion
    return scopeChip(slot.value?.scope, options.namespace.value)
  })

  return { noAccess, emptyScope, noAccessTitle, noAccessDetail, scopeChip: chip }
}
