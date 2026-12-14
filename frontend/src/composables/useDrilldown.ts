/**
 * useDrilldown - Drilldown navigation composable
 *
 * Implements matrix-based navigation from a parent resource to
 * its related child resources using URL query params as state.
 *
 * Supported transitions:
 *   Node        -> Pods  (field selector: spec.nodeName)
 *   Namespace   -> Pods  (namespace filter)
 *   Deployment  -> Pods  (field selector: its active ReplicaSets, listed before
 *                         navigating; <DeploymentRsTracker> keeps it live)
 *   ReplicaSet  -> Pods  (field selector: ownerReferences name+kind)
 *   StatefulSet -> Pods  (field selector: ownerReferences name+kind)
 *   DaemonSet   -> Pods  (field selector: ownerReferences name+kind)
 *   Job         -> Pods  (field selector: ownerReferences name+kind)
 *   Service     -> Pods  (label selector from getResource, spec.selector)
 *   CronJob     -> Jobs  (field selector: ownerReferences name+kind)
 *
 * URL format: ?drilldownFrom=<sourceType>/<sourceName>
 * Single source of truth: URL query (no Pinia store).
 *
 * Every filtered drilldown opens with its selector already in the URL, and
 * drops the target list's cached rows first: the cache slot of a list is
 * shared by all its filters, so rows from an earlier unfiltered visit would
 * show until the filtered stream synced.
 */

import { ref, computed } from 'vue'
import { useRouter, useRoute, type Router, type RouteLocationNormalizedLoaded } from 'vue-router'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useRouteContext } from '@/composables/useRouteContext'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { extractSimpleName } from '@/lib/resourceUtils'
import { useFilterStore } from '@/stores/filterStore'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { buildSlotKeyFromGVR } from '@/lib/resourceKey'
import { isActiveReplicaSet } from '@/lib/replicaSets'
import type { ResourceRow } from '@/services/adapters/types'

// Re-export for convenience
export { extractSimpleName } from '@/lib/resourceUtils'

// ---------------------------------------------------------------------------
// Matrix Config (exported for tests)
// ---------------------------------------------------------------------------

/**
 * 'ownedReplicaSets': a field selector over the source Deployment's active
 * ReplicaSets (pods are owned by them, not by the Deployment).
 */
type DrilldownFilterType = 'labelSelector' | 'fieldSelector' | 'namespace' | 'ownedReplicaSets'

export interface DrilldownTarget {
  /** Target resource type (simple name format, e.g. 'pods', 'jobs') */
  targetResourceType: string
  /** How the filter is built */
  filterType: DrilldownFilterType
  /**
   * If 'direct': use row.name (or field value) immediately.
   * If 'getResource': call getResource() to fetch labels from spec.selector
   * (for 'ownedReplicaSets', then list the ReplicaSets those labels match).
   */
  dataSource: 'direct' | 'getResource'
  /**
   * For 'direct' field selectors with a single key/value pair: the K8s field path
   * to filter on (e.g. 'spec.nodeName', 'metadata.ownerReferences[].name').
   * Omit for labelSelector, namespace, or two-key ownerRef selectors (use ownerKind).
   */
  fieldPath?: string
  /**
   * Where to find labels in getResource() response.
   * 'matchLabels' (default): spec.selector.matchLabels (Deployments, RS, STS, DS, Jobs)
   * 'direct': spec.selector (Services — flat label map, no matchLabels nesting)
   */
  selectorPath?: 'matchLabels' | 'direct'
  /**
   * For 'direct' field selectors: when set, emits a two-key ownerRef selector
   * metadata.ownerReferences[].name=<row.name>,metadata.ownerReferences[].kind=<ownerKind>.
   * Mutually exclusive with fieldPath (either one must be set for fieldSelector+direct,
   * enforced by invariant test). Used for STS/DS/Job/RS → Pods.
   */
  ownerKind?: string
  /**
   * When true, this source is cluster-scoped and drilldowns from it must
   * NOT inherit the sidebar `?ns=…` value into the target view. `buildCommonQuery`
   * gates its `query.ns` stamping branch on this flag. Today only `nodes` qualifies;
   * future cluster-scoped sources (PV, ClusterRole, StorageClass, CRDs) flip this and
   * inherit the correct semantics for free.
   */
  clusterScoped?: boolean
}

/**
 * Drilldown matrix. Keys are source resource types (simple name format).
 * Core resources (pods, nodes, namespaces) have no group prefix.
 * Workloads use simple names matching discoveryStore keys.
 */
export const DRILLDOWN_MATRIX: Record<string, DrilldownTarget> = {
  nodes: {
    targetResourceType: 'pods',
    filterType: 'fieldSelector',
    dataSource: 'direct',
    fieldPath: 'spec.nodeName',
    clusterScoped: true, // pods on a node may live in any namespace
  },
  namespaces: {
    targetResourceType: 'pods',
    filterType: 'namespace',
    dataSource: 'direct',
  },
  deployments: {
    // Transitive ownership via ReplicaSets: the active ones are listed
    // before navigating (fetchDeploymentPodSelector); <DeploymentRsTracker>
    // then keeps ?fieldSelector=...name in (...) live.
    targetResourceType: 'pods',
    filterType: 'ownedReplicaSets',
    dataSource: 'getResource',
  },
  replicasets: {
    // CHANGED: ownership-based, synchronous
    targetResourceType: 'pods',
    filterType: 'fieldSelector',
    dataSource: 'direct',
    ownerKind: 'ReplicaSet',
  },
  statefulsets: {
    targetResourceType: 'pods',
    filterType: 'fieldSelector',
    dataSource: 'direct',
    ownerKind: 'StatefulSet',
  },
  daemonsets: {
    targetResourceType: 'pods',
    filterType: 'fieldSelector',
    dataSource: 'direct',
    ownerKind: 'DaemonSet',
  },
  jobs: {
    targetResourceType: 'pods',
    filterType: 'fieldSelector',
    dataSource: 'direct',
    ownerKind: 'Job',
  },
  services: {
    targetResourceType: 'pods',
    filterType: 'labelSelector',
    dataSource: 'getResource',
    selectorPath: 'direct',  // spec.selector (flat map, no matchLabels)
  },
  cronjobs: {
    targetResourceType: 'jobs',
    filterType: 'fieldSelector',
    dataSource: 'direct',
    // Two-key ownerRef selector (name + kind) — guards against hypothetical
    // future resource kinds that could also own Jobs. Mirrors the embedded
    // path in useEmbeddedPods.
    ownerKind: 'CronJob',
  },
}

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

export interface DrilldownInfo {
  /** Source resource type (e.g. 'deployments') */
  sourceType: string
  /** Source resource name */
  sourceName: string
}

// ---------------------------------------------------------------------------
// Pure helpers (exported for reuse in FilterBar, useGlobalKeyboard)
// ---------------------------------------------------------------------------

/**
 * Parse drilldownFrom query param into structured info.
 * Format: "<sourceType>/<sourceName>" (split on first slash only)
 * Returns null if invalid or empty.
 */
export function parseDrilldownFrom(raw: unknown): DrilldownInfo | null {
  if (typeof raw !== 'string' || !raw) return null

  const slashIdx = raw.indexOf('/')
  if (slashIdx === -1) return null

  return {
    sourceType: raw.slice(0, slashIdx),
    sourceName: raw.slice(slashIdx + 1),
  }
}

/**
 * Convert matchLabels map to K8s label selector string.
 * Example: { app: 'nginx', env: 'prod' } -> 'app=nginx,env=prod'
 */
export function buildLabelSelector(matchLabels: Record<string, string>): string {
  return Object.entries(matchLabels)
    .map(([k, v]) => `${k}=${v}`)
    .join(',')
}

/**
 * Build a two-key ownerReferences field selector (name + kind).
 * Used by workload -> Pods drilldown for STS/DS/Job/RS and by embedded pods
 * subscription on those detail pages. The `.kind` predicate is required to
 * prevent cross-kind name collisions (e.g. StatefulSet redis vs Job redis).
 *
 * Server-side evaluation (Scout):
 *   Each `metadata.ownerReferences[].<field>=<value>` rule matches a resource
 *   existentially — TRUE if ANY element of the ownerReferences array satisfies
 *   the comparison. The two rules are ANDed at the rule-list level.
 *   Controlled Pods (STS/DS/Job/RS children) have exactly one controller
 *   ownerReference, so both rules hit the same element in practice.
 *
 * Example (single-value — existing callers):
 *   buildOwnerRefFieldSelector('redis', 'StatefulSet')
 *   -> 'metadata.ownerReferences[].name=redis,metadata.ownerReferences[].kind=StatefulSet'
 *
 * Array form (consumed by <DeploymentRsTracker>):
 *   buildOwnerRefFieldSelector(['rs-b','rs-a'], 'ReplicaSet')
 *   -> 'metadata.ownerReferences[].name in (rs-a,rs-b),metadata.ownerReferences[].kind=ReplicaSet'
 *   Names are alpha-sorted for deterministic output. A single-element array
 *   still uses the `in (...)` form (does NOT collapse to `name=v`) — the
 *   caller-chosen shape is respected. An empty array emits a kind-only
 *   selector (`metadata.ownerReferences[].kind=<kind>`) — intentionally
 *   permissive, kept for API completeness; callers needing
 *   different semantics must guard `names.length === 0` themselves.
 *
 * Note: caller is responsible for passing safe identifiers (no commas, no `=`).
 * K8s resource names forbid commas and `=`, so values coming from row.name /
 * matrix kind strings are safe by construction.
 */
export function buildOwnerRefFieldSelector(name: string, kind: string): string
export function buildOwnerRefFieldSelector(names: string[], kind: string): string
export function buildOwnerRefFieldSelector(
  nameOrNames: string | string[],
  kind: string,
): string {
  if (Array.isArray(nameOrNames)) {
    if (nameOrNames.length === 0) {
      return `metadata.ownerReferences[].kind=${kind}`
    }
    const sorted = [...nameOrNames].sort()
    return `metadata.ownerReferences[].name in (${sorted.join(',')}),metadata.ownerReferences[].kind=${kind}`
  }
  return `metadata.ownerReferences[].name=${nameOrNames},metadata.ownerReferences[].kind=${kind}`
}

/**
 * Build the common `ns` + filters query object for a drilldown target.
 * Pure function — parameterised explicitly on the sidebar namespace value
 * (vs closing over the reactive ref) so it is unit-testable without Vue context.
 *
 * Rules:
 * - `config.clusterScoped === true` → ns is NEVER set; target view
 *   shows resources across all namespaces (e.g. Node → Pods).
 * - Otherwise, ns inherits from sidebar (`sidebarNs`) if set, else from
 *   `row.namespace`. The Deployment → Pods invariant relies on
 *   this branch carrying `ns` so that <DeploymentRsTracker> can start its RS
 *   subscription.
 *
 * @param filters       label/field selectors already computed for the target
 * @param row           focused source row (provides row.namespace fallback)
 * @param config        matrix entry for the source type
 * @param sidebarNs     current sidebar namespace value (null = All Namespaces)
 */
export function buildDrilldownCommonQuery(
  filters: { labelSelector?: string; fieldSelector?: string },
  row: ResourceRow,
  config: DrilldownTarget,
  sidebarNs: string | null,
): Record<string, string | undefined> {
  const query: Record<string, string | undefined> = {}

  if (!config.clusterScoped) {
    if (sidebarNs) {
      query.ns = sidebarNs
    } else if (row.namespace) {
      query.ns = row.namespace
    }
  }

  if (filters.labelSelector) query.labelSelector = filters.labelSelector
  if (filters.fieldSelector) query.fieldSelector = filters.fieldSelector

  return query
}

/**
 * Clear drilldown by navigating back, with fallback to replace.
 * Shared by FilterBar chip x, useGlobalKeyboard Shift+Backspace, and useDrilldown.clearDrilldown.
 *
 * Uses router.back() for correct chain support (CronJob -> Jobs -> Pods -> back).
 * Falls back to replace() if no history exists within the app (direct URL access).
 *
 * Note: `window.history.state.back` is set by vue-router internally to track
 * the previous route path. This is an implementation detail of vue-router 4.x
 * (see: createWebHistory). If vue-router changes this contract, the fallback
 * path (replace) is safe — it just won't use back() navigation.
 */
export function clearDrilldownNavigation(
  router: Router,
  route: RouteLocationNormalizedLoaded
): void {
  if (!route.query.drilldownFrom) return

  // vue-router 4.x sets history.state.back to previous route path (or null if none)
  const historyState = window.history.state
  if (historyState?.back) {
    router.back()
  } else {
    // Direct URL access: remove drilldown params via replace
    const { drilldownFrom: _drilldownFrom, labelSelector: _labelSelector, fieldSelector: _fieldSelector, ...restQuery } = route.query
    router.replace({ path: route.path, query: restQuery })
  }
}

/**
 * Dismiss drilldown chip without navigating back.
 * Removes only drilldownFrom from URL, keeping labelSelector/fieldSelector active.
 * User stays on current page with active filters.
 */
export function dismissDrilldown(
  router: Router,
  route: RouteLocationNormalizedLoaded
): void {
  if (!route.query.drilldownFrom) return

  const { drilldownFrom: _drilldownFrom, ...restQuery } = route.query
  router.replace({ path: route.path, query: restQuery })
}

// ---------------------------------------------------------------------------
// Composable
// ---------------------------------------------------------------------------

export function useDrilldown() {
  const router = useRouter()
  const route = useRoute()
  const client = useScoutClient()
  const { error: notifyError } = useNotifications()
  const { clusterId, resourceType, namespace } = useRouteContext()
  const discoveryStore = useDiscoveryStore()
  const filterStore = useFilterStore()
  const cache = useClusterCacheStore()

  /** Guard: prevent double Shift+Enter while getResource() is in flight */
  const isExecuting = ref(false)

  // --- Drilldown info from URL ------------------------------------------

  const drilldownInfo = computed<DrilldownInfo | null>(() => {
    return parseDrilldownFrom(route.query.drilldownFrom)
  })

  /** Whether current URL has an active drilldown filter */
  const hasDrilldown = computed(() => drilldownInfo.value !== null)

  /**
   * Predicate: URL currently represents a Deployment → Pods drilldown.
   * True iff `drilldownInfo.sourceType === 'deployments'` AND the target
   * resource view is `pods`. Used by <ResourceView> to
   * v-if-mount <DeploymentRsTracker>.
   *
   * False on `/pods` (no drilldownFrom), `/services?drilldownFrom=deployments/x`,
   * `/pods?drilldownFrom=statefulsets/x`, etc.
   */
  const isDeploymentToPodsDrilldown = computed(
    () => drilldownInfo.value?.sourceType === 'deployments'
      && extractSimpleName(resourceType.value ?? '') === 'pods',
  )

  // --- Availability check -----------------------------------------------

  /**
   * Whether Shift+Enter drilldown is available for the current resource type.
   * Returns true only if sourceType is in the matrix.
   */
  function isDrilldownAvailable(): boolean {
    if (!resourceType.value) return false
    const simpleType = extractSimpleName(resourceType.value)
    return simpleType in DRILLDOWN_MATRIX
  }

  // --- Private helpers --------------------------------------------------

  /**
   * Build router query params for the drilldown transition.
   * Returns null if the operation fails (notification already shown).
   */
  async function buildDrilldownQuery(
    row: ResourceRow,
    config: DrilldownTarget,
    cluster: string,
  ): Promise<Record<string, string | undefined> | null> {
    if (config.filterType === 'fieldSelector' && config.dataSource === 'direct') {
      let fieldValue: string
      if (config.ownerKind) {
        // Two-key ownerRef selector: name + kind (prevents cross-kind collisions)
        fieldValue = buildOwnerRefFieldSelector(row.name, config.ownerKind)
      } else if (config.fieldPath) {
        // Single-key selector (nodes — uses spec.nodeName)
        fieldValue = `${config.fieldPath}=${row.name}`
      } else {
        // Unreachable: invariant test (fieldSelector has fieldPath OR ownerKind) guards this.
        // Defensive return to keep TS type narrowing clean.
        return null
      }
      return buildCommonQuery({ fieldSelector: fieldValue }, row, config)
    }

    if (config.filterType === 'ownedReplicaSets') {
      const fieldSelector = await fetchDeploymentPodSelector(row, cluster)
      if (fieldSelector === null) return null
      return buildCommonQuery({ fieldSelector }, row, config)
    }

    if (config.filterType === 'namespace' && config.dataSource === 'direct') {
      // Namespace drilldown: set ns, clear existing selectors.
      // Note: any active label/field filters in filterStore are NOT cleared here --
      // they become irrelevant on the target view (different resource type).
      // The filterStore.text is saved/restored via URL (?filter param) on back() navigation.
      return {
        ns: row.name,
        // labelSelector and fieldSelector intentionally omitted (cleared)
      }
    }

    if (config.filterType === 'labelSelector' && config.dataSource === 'getResource') {
      const matchLabels = await fetchMatchLabels(row, config)
      if (matchLabels === null) return null

      const labelSelectorStr = buildLabelSelector(matchLabels)
      return buildCommonQuery({ labelSelector: labelSelectorStr }, row, config)
    }

    return null
  }

  /**
   * Fetch selector labels via getResource() API.
   * Path depends on config.selectorPath:
   *   'matchLabels' (default): spec.selector.matchLabels (workloads)
   *   'direct': spec.selector (Services — flat label map)
   * Returns null and shows notification on error.
   */
  async function fetchMatchLabels(
    row: ResourceRow,
    config: DrilldownTarget
  ): Promise<Record<string, string> | null> {
    if (!client.getResource) {
      notifyError('Drilldown unavailable', 'getResource API not supported')
      return null
    }

    // Guard: resourceType must be resolved (should never be empty at this point
    // since executeDrilldown already checks resourceType.value, but defend in depth)
    const simpleType = extractSimpleName(resourceType.value ?? '')
    if (!simpleType) {
      notifyError('Drilldown unavailable', 'Cannot determine source resource type')
      return null
    }

    try {
      const result = await client.getResource({
        clusterId: clusterId.value ?? '',
        namespace: row.namespace ?? namespace.value ?? '',
        resourceType: simpleType,
        name: row.name,
      })

      const obj = result.object as Record<string, unknown>
      const spec = obj.spec as Record<string, unknown> | undefined
      const selector = spec?.selector as Record<string, unknown> | undefined

      // Extract labels based on selectorPath
      let labels: Record<string, string> | undefined
      if (config.selectorPath === 'direct') {
        // Services: spec.selector IS the label map (no matchLabels nesting)
        labels = selector as Record<string, string> | undefined
      } else {
        // Workloads (default): spec.selector.matchLabels
        labels = selector?.matchLabels as Record<string, string> | undefined
      }

      if (!labels || Object.keys(labels).length === 0) {
        const path = config.selectorPath === 'direct' ? 'spec.selector' : 'spec.selector.matchLabels'
        notifyError('No selector', `${row.name} has no ${path}`)
        return null
      }

      return labels
    } catch {
      notifyError('Failed to fetch resource', `Could not get selector for ${row.name}`)
      return null
    }
  }

  /**
   * The pods field selector of a Deployment: its active ReplicaSets, read now
   * so the pods list opens filtered instead of subscribing to every pod until
   * <DeploymentRsTracker> has synced. The tracker keeps the selector live
   * afterwards; finding the same set it changes nothing (the field filter
   * store compares content, not order).
   *
   * The ReplicaSets are listed by the Deployment's matchLabels when it has
   * any (a selector of matchExpressions only lists all of the namespace's),
   * and kept when an ownerReference names the Deployment (by uid; by name if
   * the object has none) and they are active by the tracker's predicate — the
   * ownership check makes the list exact either way. None active: the
   * tracker's zero-pod sentinel (pods never reference a Deployment directly).
   *
   * Returns null after a notification when the Deployment or its ReplicaSets
   * cannot be read: a list of every pod is not this drilldown.
   */
  async function fetchDeploymentPodSelector(row: ResourceRow, cluster: string): Promise<string | null> {
    if (!client.getResource || !client.listResources) {
      notifyError('Drilldown unavailable', 'Reading resources is not supported')
      return null
    }
    const ns = row.namespace ?? namespace.value ?? ''

    let reading = `deployment ${row.name}`
    try {
      const deployment = (await client.getResource({
        clusterId: cluster, namespace: ns, resourceType: 'deployments', name: row.name,
      })).object as Record<string, unknown>
      const uid = (deployment.metadata as Record<string, unknown> | undefined)?.uid as string | undefined
      const selector = (deployment.spec as Record<string, unknown> | undefined)?.selector as Record<string, unknown> | undefined
      const matchLabels = selector?.matchLabels as Record<string, string> | undefined
      const labelSelector = matchLabels && Object.keys(matchLabels).length > 0
        ? buildLabelSelector(matchLabels)
        : undefined

      reading = `the ReplicaSets of ${row.name}`
      const owns = (rs: Record<string, unknown>): boolean => {
        const refs = (rs.metadata as Record<string, unknown> | undefined)?.ownerReferences
        return Array.isArray(refs) && refs.some((ref: Record<string, unknown>) =>
          ref.kind === 'Deployment' && (uid ? ref.uid === uid : ref.name === row.name))
      }
      const names: string[] = []
      let continueToken: string | undefined
      do {
        const page = await client.listResources({
          clusterId: cluster,
          namespace: ns,
          resourceType: 'replicasets',
          labelSelector,
          continueToken,
        })
        for (const rs of page.items) {
          const name = (rs.metadata as Record<string, unknown> | undefined)?.name
          if (typeof name === 'string' && owns(rs) && isActiveReplicaSet(rs)) names.push(name)
        }
        continueToken = page.continueToken || undefined
      } while (continueToken)

      return names.length > 0
        ? buildOwnerRefFieldSelector(names, 'ReplicaSet')
        : buildOwnerRefFieldSelector(row.name, 'Deployment')
    } catch (err: unknown) {
      const reason = err instanceof Error && err.message ? `: ${err.message}` : ''
      notifyError('Drilldown unavailable', `Could not read ${reading}${reason}`)
      return null
    }
  }

  /**
   * Drop the target list's cached rows before a filtered drilldown. The list's
   * cache slot has no selector in its key, so rows of an earlier unfiltered
   * visit would show until the filtered stream synced ("all pods for a
   * second"); emptied, the view loads only the filtered rows. A namespace
   * drilldown filters on the client and keeps the cache.
   */
  function dropTargetRows(cluster: string, targetKey: string): void {
    const gvr = discoveryStore.getGVR(targetKey)
    if (!gvr) return
    cache.forceRefreshSlot(cluster, buildSlotKeyFromGVR(gvr, null, discoveryStore.isNamespaced(targetKey)))
  }

  /**
   * Thin reactive wrapper around the pure `buildDrilldownCommonQuery` helper —
   * supplies the current sidebar namespace value from `useRouteContext()`.
   * Behaviour (cluster-scoped guard, the ns a Deployment drilldown needs) lives in the pure
   * helper at module level; this closure exists only to bridge the reactive ref.
   */
  function buildCommonQuery(
    filters: { labelSelector?: string; fieldSelector?: string },
    row: ResourceRow,
    config: DrilldownTarget,
  ): Record<string, string | undefined> {
    return buildDrilldownCommonQuery(filters, row, config, namespace.value)
  }

  // --- Execute drilldown ------------------------------------------------

  /**
   * Execute drilldown navigation from focused row.
   * Builds URL query params based on matrix config, then router.push().
   *
   * @param row - Focused ResourceRow from the table
   * @param onSaveState - Callback to save table state BEFORE navigation
   */
  async function executeDrilldown(
    row: ResourceRow,
    onSaveState: () => void
  ): Promise<void> {
    if (isExecuting.value) return
    if (!resourceType.value || !clusterId.value) return

    const simpleType = extractSimpleName(resourceType.value)
    const config = DRILLDOWN_MATRIX[simpleType]
    if (!config) return // Source type not in matrix -- silently ignore

    // The page the person pressed on: reads below may take a while, and a
    // drilldown must not pull them back from wherever they went meanwhile
    const cluster = clusterId.value
    const startedOn = route.fullPath

    isExecuting.value = true
    try {
      // Resolve target resource type to full key via discoveryStore
      const targetFullKey = discoveryStore.resolveResourceKey(config.targetResourceType)
      if (!targetFullKey) {
        notifyError('Drilldown unavailable', `Target resource "${config.targetResourceType}" not found in API discovery`)
        return
      }

      const targetPath = `/c/${encodeURIComponent(cluster)}/${targetFullKey}`

      // Build query params based on filter type
      const query = await buildDrilldownQuery(row, config, cluster)
      if (query === null) {
        // Error already shown via notification
        return
      }
      if (route.fullPath !== startedOn) return

      // Add drilldown origin marker
      query.drilldownFrom = `${simpleType}/${row.name}`

      // Save table state before navigating
      onSaveState()

      // Stamp current filter in URL for back() restoration
      if (filterStore.text) {
        await router.replace({ query: { ...route.query, filter: filterStore.text } })
      }

      if (query.labelSelector || query.fieldSelector) dropTargetRows(cluster, targetFullKey)

      await router.push({ path: targetPath, query })
    } finally {
      isExecuting.value = false
    }
  }

  // --- Clear drilldown --------------------------------------------------

  /**
   * Clear drilldown by navigating back.
   * Delegates to shared clearDrilldownNavigation helper.
   */
  function clearDrilldown(): void {
    clearDrilldownNavigation(router, route)
  }

  return {
    drilldownInfo,
    hasDrilldown,
    isDeploymentToPodsDrilldown,
    isDrilldownAvailable,
    executeDrilldown,
    clearDrilldown,
    isExecuting,
  }
}
