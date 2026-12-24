/**
 * usePermissions - Composable for loading and processing user permissions
 *
 * Loads the report via the adapter and shapes it for the page: the cluster-wide
 * permissions, then the namespaces that have more, grouped by equal
 * permissions; what could not be checked, and a way to check only that.
 */

import { ref, shallowRef, computed, watch, onScopeDispose } from 'vue'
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
 * Exported for unit testing.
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

/** The report as the page shows it. */
export interface PermissionsReport {
  /** Granted by cluster-wide bindings: hold in every namespace. */
  clusterWide: VerbSetGroup[]
  /** Namespaces where nothing holds beyond the cluster-wide permissions. */
  withoutOwn: string[]
  /** The other namespaces, those with the same permissions together. */
  groups: NamespacePermGroup[]
  namespaceCount: number
  /** Namespaces that did not answer: nothing is known about them. */
  unchecked: string[]
  /** Kubernetes could not name every rule, cluster-wide or somewhere. */
  incomplete: boolean
  /** What to know about the list of namespaces itself: sentences for the user. */
  notices: string[]
}

const LIMITED_NOTICE = 'You may not list the namespaces of this cluster, so only the ones VorPilot knows you work in are shown.'
const TRUNCATED_NOTICE = 'There are more namespaces than VorPilot checks for you, so some are missing.'

/**
 * Tells whether a permission of a namespace holds cluster-wide already: its
 * verbs come from the cluster-wide rules for the resource, by name or by a
 * wildcard, or for the same named objects. A role in a namespace may repeat what
 * a cluster-wide "*" grants, so comparing the rules themselves is not enough.
 */
function holdsClusterWide(clusterScope: PermissionSet): (permission: GroupedResource) => boolean {
  const key = (apiGroup: string, resource: string, names: string[] = []) => JSON.stringify([apiGroup, resource, [...names].sort()])
  const verbs = new Map<string, string[]>()
  for (const rule of clusterScope.resourceRules) {
    for (const apiGroup of rule.apiGroups) {
      for (const resource of rule.resources) {
        const id = key(apiGroup, resource, rule.resourceNames)
        verbs.set(id, [...(verbs.get(id) ?? []), ...rule.verbs])
      }
    }
  }
  return ({ apiGroup, resource, verbs: wanted, resourceNames }) => {
    const matching = [key(apiGroup, resource), key('*', '*'), key(apiGroup, '*'), key('*', resource), key(apiGroup, resource, resourceNames)]
    const granted = new Set(matching.flatMap(id => verbs.get(id) ?? []))
    return granted.has('*') || wanted.every(verb => granted.has(verb))
  }
}

/** Exported for unit testing. */
export function buildReport(data: AllPermissionsResponse): PermissionsReport {
  const known = holdsClusterWide(data.clusterScope)
  const hasOwn = (group: NamespacePermGroup) => group.verbSets.some(set => set.resources.some(resource => !known(resource)))
  const all = groupNamespacesByFingerprint(data.namespaces)
  const notices: string[] = []
  if (data.namespacesProblem) notices.push(data.namespacesProblem)
  else if (data.namespacesLimited) notices.push(LIMITED_NOTICE)
  if (data.namespacesTruncated) notices.push(TRUNCATED_NOTICE)
  return {
    clusterWide: groupByVerbSet(data.clusterScope),
    withoutOwn: all.filter(group => !hasOwn(group)).flatMap(group => group.namespaces).sort(),
    groups: all.filter(hasOwn),
    namespaceCount: data.namespaceCount,
    unchecked: data.uncheckedNamespaces,
    incomplete: data.clusterScope.incomplete || Object.values(data.namespaces).some(ns => ns.incomplete),
    notices,
  }
}

export function usePermissions() {
  const adapter = useScoutClient()
  const { cluster } = storeToRefs(useContextStore())

  const loading = ref(false)
  const error = ref<string | null>(null)
  // The rest: the namespaces the report has no answer about.
  const checkingRest = ref(false)
  const restError = ref<string | null>(null)
  // Shallow: hundreds of namespaces with their rules, replaced as a whole.
  const data = shallowRef<AllPermissionsResponse | null>(null)

  /** One per report: an answer that belongs to an earlier one is dropped, also after a → b → a. */
  let epoch = 0

  function startOver(): number {
    checkingRest.value = false
    restError.value = null
    error.value = null
    return ++epoch
  }

  /** Reads the whole report; the one on the page stays until the new one is here. */
  async function refresh(): Promise<void> {
    const mine = startOver()
    const target = cluster.value
    if (!target || !adapter.getAllPermissions) {
      error.value = target ? 'The Permissions report is not available here' : 'No cluster selected'
      loading.value = false
      return
    }
    loading.value = true
    try {
      const result = await adapter.getAllPermissions(target)
      if (mine === epoch) data.value = result
    } catch (e) {
      if (mine === epoch) error.value = e instanceof Error ? e.message : 'Failed to load permissions'
    } finally {
      if (mine === epoch) loading.value = false
    }
  }

  /** Asks again about the unchecked namespaces only, and adds them to the report. */
  async function checkRest(): Promise<void> {
    const mine = epoch
    const current = data.value
    const target = cluster.value
    // An empty list would ask about every namespace.
    if (!target || !current?.uncheckedNamespaces.length || checkingRest.value || loading.value || !adapter.getAllPermissions) return
    checkingRest.value = true
    restError.value = null
    try {
      const rest = await adapter.getAllPermissions(target, current.uncheckedNamespaces)
      if (mine !== epoch) return
      // Cluster-wide permissions changed meanwhile: the namespaces already read
      // are out of date too.
      if (computePermissionFingerprint(rest.clusterScope) !== computePermissionFingerprint(current.clusterScope)) {
        await refresh()
        return
      }
      data.value = {
        ...current,
        namespaces: { ...current.namespaces, ...rest.namespaces },
        uncheckedNamespaces: rest.uncheckedNamespaces,
      }
    } catch (e) {
      if (mine === epoch) restError.value = e instanceof Error ? e.message : 'Failed to check the namespaces'
    } finally {
      if (mine === epoch) checkingRest.value = false
    }
  }

  const report = computed(() => data.value && buildReport(data.value))

  // Loads on mount and whenever the cluster changes; never shows one cluster's
  // permissions under another.
  watch(cluster, (target) => {
    data.value = null
    if (target) {
      void refresh()
    } else {
      startOver()
      loading.value = false
    }
  }, { immediate: true })

  // An answer after the page is gone changes nothing.
  onScopeDispose(() => { epoch++ })

  return { loading, error, report, refresh, checkingRest, restError, checkRest }
}
