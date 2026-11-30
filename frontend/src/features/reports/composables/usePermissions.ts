/**
 * usePermissions - Composable for loading and processing user permissions
 *
 * Loads permissions via adapter and provides computed properties
 * for UI rendering (grouped by verb set, etc.)
 */

import { ref, computed, watch } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { AllPermissionsResponse, PermissionSet } from '@/services/adapters/types'
import { useContextStore } from '@/stores/contextStore'
import { storeToRefs } from 'pinia'

export type VerbGroup =
  | 'full'      // * or all 7 verbs
  | 'readWrite' // get/list/watch + create/update/patch
  | 'readDelete'// get/list/watch + delete
  | 'readOnly'  // get/list/watch only
  | 'writeOnly' // create/update/patch without read
  | 'custom'    // any other combination
  | 'none'      // no access

export interface GroupedResource {
  apiGroup: string      // "" or "apps"
  resource: string      // "pods", "deployments"
  verbs: string[]       // actual verbs
  resourceNames?: string[] // restrictions
}

export interface VerbSetGroup {
  verbGroup: VerbGroup        // classification → for color and sorting
  label: string               // "Full Access", "Read Only", ...
  verbs: string[]             // exact sorted verb set
  resources: GroupedResource[] // all resources with this exact verb set
}

export interface NamespacePermGroup {
  fingerprint: string           // canonical representation of permission set
  namespaces: string[]          // sorted namespace names
  verbSets: VerbSetGroup[]      // permission cards for this group
}

const ALL_VERBS = ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete']
const READ_VERBS = ['get', 'list', 'watch']

const VERB_GROUP_LABELS: Record<VerbGroup, string> = {
  full: 'Full Access',
  readWrite: 'Read + Modify',
  readDelete: 'Read + Delete',
  readOnly: 'Read Only',
  writeOnly: 'Write Only',
  custom: 'Custom',
  none: 'No Access',
}

const VERB_GROUP_ORDER: VerbGroup[] = ['full', 'readWrite', 'readDelete', 'readOnly', 'writeOnly', 'custom']

// ============================================================
// Pure functions (exported for unit testing)
// ============================================================

/**
 * Classify verb set into a display group.
 *
 * Classification rules (in order of priority):
 * - empty array → 'none'
 * - '*' or all 7 verbs → 'full'
 * - read + (create|update|patch) without delete → 'readWrite'
 * - read + delete without create/update → 'readDelete'
 * - read only → 'readOnly'
 * - create/update without read → 'writeOnly'
 * - anything else (e.g., read+create+delete) → 'custom'
 *
 * Exported for unit testing (see usePermissions.spec.ts).
 */
export function classifyVerbs(verbs: string[]): VerbGroup {
  if (verbs.length === 0) return 'none'
  if (verbs.includes('*')) return 'full'

  const hasAll = ALL_VERBS.every(v => verbs.includes(v))
  if (hasAll) return 'full'

  const hasRead = READ_VERBS.every(v => verbs.includes(v))
  const hasCreate = verbs.includes('create')
  const hasUpdate = verbs.includes('update') || verbs.includes('patch')
  const hasDelete = verbs.includes('delete')

  if (hasRead && (hasCreate || hasUpdate) && !hasDelete) return 'readWrite'
  if (hasRead && hasDelete && !hasCreate && !hasUpdate) return 'readDelete'
  if (hasRead && !hasCreate && !hasUpdate && !hasDelete) return 'readOnly'
  if (!hasRead && (hasCreate || hasUpdate)) return 'writeOnly'

  return 'custom'
}

/**
 * Group resources by exact verb set for display.
 *
 * Each unique verb combination gets its own VerbSetGroup.
 * Groups are sorted by VerbGroup priority, then by resource count desc.
 * Wildcards ('*') are displayed as-is, not expanded.
 */
export function groupByVerbSet(permSet: PermissionSet): VerbSetGroup[] {
  const map = new Map<string, GroupedResource[]>()

  for (const rule of permSet.resourceRules) {
    if (rule.verbs.length === 0) continue

    const key = [...rule.verbs].sort().join(',')

    for (const resource of rule.resources) {
      for (const apiGroup of rule.apiGroups) {
        const grouped: GroupedResource = {
          apiGroup,
          resource,
          verbs: rule.verbs,
          resourceNames: rule.resourceNames?.length ? rule.resourceNames : undefined,
        }

        const existing = map.get(key) || []
        existing.push(grouped)
        map.set(key, existing)
      }
    }
  }

  const result: VerbSetGroup[] = []

  for (const [key, resources] of map) {
    const verbs = key.split(',')
    const verbGroup = classifyVerbs(verbs)
    if (verbGroup === 'none') continue

    result.push({
      verbGroup,
      label: VERB_GROUP_LABELS[verbGroup],
      verbs,
      resources,
    })
  }

  result.sort((a, b) => {
    const orderDiff = VERB_GROUP_ORDER.indexOf(a.verbGroup) - VERB_GROUP_ORDER.indexOf(b.verbGroup)
    if (orderDiff !== 0) return orderDiff
    return b.resources.length - a.resources.length
  })

  return result
}

/**
 * Compute a canonical fingerprint for a permission set.
 *
 * Each rule is normalized to `sorted(verbs)|sorted(apiGroups)|sorted(resources)|sorted(resourceNames)`.
 * Rules are sorted and joined with `\n`. Deterministic — identical rule sets
 * in any order produce the same fingerprint. The `incomplete` flag is excluded
 * intentionally (same displayed cards → same group).
 */
export function computePermissionFingerprint(permSet: PermissionSet): string {
  if (permSet.resourceRules.length === 0) return ''

  const parts = permSet.resourceRules.map(rule => {
    const verbs = [...rule.verbs].sort().join(',')
    const apiGroups = [...rule.apiGroups].sort().join(',')
    const resources = [...rule.resources].sort().join(',')
    const names = rule.resourceNames?.length
      ? [...rule.resourceNames].sort().join(',')
      : ''
    return `${verbs}|${apiGroups}|${resources}|${names}`
  })

  return parts.sort().join('\n')
}

/**
 * Group namespaces by permission fingerprint.
 *
 * Namespaces with identical permission sets are collapsed into one group.
 * Result is sorted by namespace count desc (most common first).
 */
export function groupNamespacesByFingerprint(
  namespaces: Record<string, PermissionSet>
): NamespacePermGroup[] {
  const map = new Map<string, { ns: string[]; permSet: PermissionSet }>()

  for (const [ns, permSet] of Object.entries(namespaces)) {
    const fp = computePermissionFingerprint(permSet)
    const existing = map.get(fp)
    if (existing) {
      existing.ns.push(ns)
    } else {
      map.set(fp, { ns: [ns], permSet })
    }
  }

  const result: NamespacePermGroup[] = []

  for (const [fingerprint, { ns, permSet }] of map) {
    result.push({
      fingerprint,
      namespaces: ns.sort(),
      verbSets: groupByVerbSet(permSet),
    })
  }

  // Sort: by namespace count desc (most common first)
  result.sort((a, b) => b.namespaces.length - a.namespaces.length)

  return result
}

// ============================================================
// Composable
// ============================================================

export function usePermissions() {
  const adapter = useScoutClient()
  const contextStore = useContextStore()
  const { cluster } = storeToRefs(contextStore)

  const loading = ref(false)
  const error = ref<string | null>(null)
  const data = ref<AllPermissionsResponse | null>(null)

  // View mode: 'aggregated' or 'byNamespace'
  const viewMode = ref<'aggregated' | 'byNamespace'>('aggregated')

  // Guard against race condition when cluster changes during load
  let currentLoadCluster: string | null = null

  async function load() {
    if (!cluster.value) {
      error.value = 'No cluster selected'
      return
    }

    if (!adapter.getAllPermissions) {
      error.value = 'Permissions report is not available in web mode'
      return
    }

    const targetCluster = cluster.value
    currentLoadCluster = targetCluster

    loading.value = true
    error.value = null

    try {
      const result = await adapter.getAllPermissions(targetCluster)

      // Ignore stale response if cluster changed during request
      if (currentLoadCluster !== targetCluster) {
        return
      }

      data.value = result
    } catch (e) {
      // Ignore error if cluster changed during request
      if (currentLoadCluster !== targetCluster) {
        return
      }
      error.value = e instanceof Error ? e.message : 'Failed to load permissions'
    } finally {
      // Only clear loading if this is still the current request
      if (currentLoadCluster === targetCluster) {
        loading.value = false
      }
    }
  }

  async function refresh() {
    await load()
  }

  // Computed: aggregated view (grouped by exact verb set)
  const aggregatedVerbSets = computed(() => {
    if (!data.value) return []
    return groupByVerbSet(data.value.aggregated)
  })

  // Computed: namespace fingerprint groups (namespaces with identical permissions collapsed)
  const namespaceFingerprintGroups = computed(() => {
    if (!data.value) return []
    return groupNamespacesByFingerprint(data.value.namespaces)
  })

  // Get cluster-scoped verb-set groups
  const clusterScopedVerbSets = computed(() => {
    if (!data.value) return []
    return groupByVerbSet(data.value.clusterScope)
  })

  // Statistics from response
  const stats = computed(() => {
    if (!data.value) return null

    // Check incomplete flag across all scopes
    const hasIncomplete =
      data.value.aggregated.incomplete ||
      data.value.clusterScope.incomplete ||
      Object.values(data.value.namespaces).some(ns => ns.incomplete)

    return {
      namespaceCount: data.value.namespaceCount,
      failedNamespaces: data.value.failedNamespaces,
      hasFailures: data.value.failedNamespaces > 0,
      // Incomplete flag (K8s couldn't compute all rules in any scope)
      isIncomplete: hasIncomplete,
    }
  })

  // Auto-load when cluster changes (including initial mount)
  watch(
    () => cluster.value,
    (newCluster) => {
      if (newCluster) {
        load()
      } else {
        // Reset state when no cluster selected
        data.value = null
        error.value = null
      }
    },
    { immediate: true }
  )

  return {
    // State
    loading,
    error,
    data,
    viewMode,

    // Actions
    load,
    refresh,

    // Computed
    aggregatedVerbSets,
    namespaceFingerprintGroups,
    clusterScopedVerbSets,
    stats,
  }
}
