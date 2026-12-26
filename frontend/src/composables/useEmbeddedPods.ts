/**
 * useEmbeddedPods.ts — Subscribes to pods (or jobs for CronJob) for embedded table
 * in detail pages (workload, node, namespace).
 *
 * Uses synthetic slot key in clusterCache to reuse existing event handling pipeline:
 *   '_embedded/core/v1/pods/{namespace}.{name}'  — for Deployment/STS/DS/RS/Job/Service
 *   '_embedded/batch/v1/jobs/{namespace}.{name}' — for CronJob
 *   '_embedded/core/v1/pods/_node.{nodeName}'    — for Node
 *   '_embedded/core/v1/pods/_ns.{namespaceName}' — for Namespace
 *
 * Subscribes with labelSelector (pods) or fieldSelector (jobs/node).
 * Auto-reconnects on stream end with 2s delay (same pattern as useResourceDetailLive).
 * Calls forceRefreshSlot on unmount to clear slot state (does NOT re-subscribe).
 *
 * IMPORTANT: slot key uses '.' separator for namespace.name to keep the key at 5
 * segments (not 6). parseSlotKey() returns null for 5-segment keys — this is
 * intentional. The '_embedded' prefix makes isPodSlotKey()
 * branch correctly.
 */
import { computed, ref, watch, onUnmounted, toValue, type MaybeRefOrGetter, type Ref, type ComputedRef } from 'vue'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'
import { useScoutClient } from '@/services/scoutClient'
import { useClusterCacheStore, type SubscriptionStatus, type ConnectionHealth } from '@/stores/clusterCache'
import { handleGenericCellsEvent } from '@/config/resourceEventHandlers'
import { useTableColumns } from '@/composables/useTableColumns'
import { buildOwnerRefFieldSelector } from '@/composables/useDrilldown'
import type { ResourceRow } from '@/services/adapters/types'
import type { ParsedResource } from '@/composables/useResourceDetail'

// =============================================================================
// Constants
// =============================================================================

/** Actions available in embedded pods table */
/** NOTE: 'action.portForward' may require port selection dialog —
 * verify it works correctly in embedded context during testing. */
export const EMBEDDED_PODS_ACTIONS = [
  'action.logsPanel',
  'action.execPanel',
  'action.debug',
  'action.yamlPanel',
  'action.editPanel',
  'action.delete',
  'action.portForward',
  'action.label',
] as const

/** Actions available in embedded jobs table (CronJob detail).
 * NOTE: 'action.retrigger' may require navigation/dialog context —
 * verify it works correctly in embedded context during testing. */
export const EMBEDDED_JOBS_ACTIONS = [
  'action.yamlPanel',
  'action.editPanel',
  'action.delete',
  'action.label',
  'action.retrigger',
] as const

/** Delay before hiding section when rows drop to zero (ms).
 * Prevents flicker during initial load or brief reconnections. */
export const EMPTY_HIDE_DELAY_MS = 10_000

/**
 * Workload kinds whose Pods are selected via a two-key ownerRef fieldSelector
 * (metadata.ownerReferences[].name + kind). Paired with DRILLDOWN_MATRIX entries
 * in useDrilldown.ts. Deployment is intentionally NOT in this set — its Pods are
 * owned by an intermediate ReplicaSet (needs a chain-walk).
 */
export const OWNER_REF_WORKLOAD_KINDS = new Set(['StatefulSet', 'DaemonSet', 'Job', 'ReplicaSet'])

// =============================================================================
// Types
// =============================================================================

/** Mode discriminated union — drives selector construction, subscription, and column visibility */
export type EmbeddedMode =
  | { kind: 'workload'; resource: ParsedResource; selectorPath?: 'direct' | 'matchLabels' }
  | { kind: 'node';     nodeName: string }
  | { kind: 'namespace'; namespaceName: string }

export interface UseEmbeddedPodsOptions {
  clusterId: MaybeRefOrGetter<string>
  resource: MaybeRefOrGetter<ParsedResource | null>  // used by resourceType/allowedActions computeds + workload mode selector extraction
  mode: MaybeRefOrGetter<EmbeddedMode>
  /**
   * Active ReplicaSet names owned by the Deployment (tracker input).
   * When present alongside `sawFirstEvent` and `resource.kind === 'Deployment'`,
   * the composable builds the pods fieldSelector from the owner-ref chain
   * (sentinel while warming, `in (...)` when active, sentinel again post-GC).
   * Absent / undefined → defensive sentinel-default path (no label selector).
   * Non-Deployment callers MUST omit this option to preserve legacy behaviour.
   */
  activeRsNames?: MaybeRefOrGetter<Set<string> | undefined>
  /**
   * Warmup gate (tracker input). Flips true on BULK_SYNC_END in
   * `useOwnedByDeployment`. Paired with `activeRsNames`; see above.
   */
  sawFirstEvent?: MaybeRefOrGetter<boolean | undefined>
}

export interface UseEmbeddedPodsReturn {
  rows: ComputedRef<ResourceRow[]>
  columns: ReturnType<typeof useTableColumns>['columns']
  subscriptionStatus: ComputedRef<SubscriptionStatus>
  connectionHealth: ComputedRef<ConnectionHealth>
  lastUpdate: ComputedRef<Date | null>
  /** Resource type being watched: 'pods' or 'jobs' */
  resourceType: ComputedRef<string>
  /** Allowed action IDs for ResourceTable */
  allowedActions: ComputedRef<readonly string[]>
  /** Whether useTableColumns has resolved column definitions */
  isReady: ComputedRef<boolean>
  /** Error message from stream failure (null when healthy) */
  error: Ref<string | null>
  /** Whether the section should be visible (hides after EMPTY_HIDE_DELAY_MS with zero rows) */
  shouldShowSection: Ref<boolean>
}

// =============================================================================
// Helpers
// =============================================================================

/**
 * Build synthetic slot key for embedded pods/jobs subscription.
 * Suffix is pre-built by the caller per mode:
 *   Workload: '{namespace}.{name}'
 *   Node:     '_node.{nodeName}'
 *   Namespace: '_ns.{namespaceName}'
 *
 * Format: '_embedded/{group}/v1/{resourceType}/{suffix}'
 */
/** Exported for testing. */
export function buildEmbeddedSlotKey(resourceType: 'pods' | 'jobs', suffix: string): string {
  const group = resourceType === 'pods' ? 'core' : 'batch'
  return `_embedded/${group}/v1/${resourceType}/${suffix}`
}

/**
 * Extract label selector from resource spec.
 * - 'direct': reads spec.selector as a flat map (Service uses this)
 * - 'matchLabels' (default): reads spec.selector.matchLabels (Deployment/STS/DS/RS/Job)
 * Returns label selector string "key=value,key2=value2" or null if absent.
 */
/** Exported for testing. */
export function extractLabelSelector(
  resource: ParsedResource,
  selectorPath: 'direct' | 'matchLabels' = 'matchLabels',
): string | null {
  const spec = resource.spec as Record<string, unknown> | undefined
  if (selectorPath === 'direct') {
    // Service: spec.selector is a flat map { app: 'nginx', ... }
    const direct = spec?.selector as Record<string, string> | undefined
    if (!direct || Object.keys(direct).length === 0) return null
    return Object.entries(direct).map(([k, v]) => `${k}=${v}`).join(',')
  }
  // Default (nested): spec.selector.matchLabels
  const selector = spec?.selector as Record<string, unknown> | undefined
  const matchLabels = selector?.matchLabels as Record<string, string> | undefined
  if (!matchLabels || Object.keys(matchLabels).length === 0) return null
  return Object.entries(matchLabels).map(([k, v]) => `${k}=${v}`).join(',')
}

/**
 * Determine resource type to watch: 'jobs' for CronJob, 'pods' for all others.
 */
/** Exported for testing. */
export function getWatchResourceType(resource: ParsedResource): 'pods' | 'jobs' {
  return resource.kind === 'CronJob' ? 'jobs' : 'pods'
}

/**
 * Node -> Pods: filter by spec.nodeName.
 * Confirmed pattern: matches DRILLDOWN_MATRIX['nodes'].fieldPath in useDrilldown.ts.
 */
function buildNodeFieldSelector(nodeName: string): string {
  return `spec.nodeName=${nodeName}`
}

// =============================================================================
// Composable
// =============================================================================

export function useEmbeddedPods(options: UseEmbeddedPodsOptions): UseEmbeddedPodsReturn {
  const adapter = useScoutClient()
  const cache = useClusterCacheStore()

  let stopStream: (() => void) | null = null
  const currentSlotKey = ref<string | null>(null)
  let subscriptionGen = 0
  const error = ref<string | null>(null)
  const shouldShowSection = ref(false)
  let hideTimer: ReturnType<typeof setTimeout> | null = null

  function clearHideTimer() {
    if (hideTimer !== null) {
      clearTimeout(hideTimer)
      hideTimer = null
    }
  }

  const clusterId = computed(() => toValue(options.clusterId))
  const resource = computed(() => toValue(options.resource))

  // Gate the embedded-pods watch on cluster readiness (mid-session re-auth).
  const { canSubscribe } = useClusterSubscriptionGate(clusterId)

  // Tracker inputs (Deployment owner-ref chain). Getter form
  // with explicit `options.xxx !== undefined` guards so legacy callers that
  // omit these options never invoke a missing getter via toValue.
  const activeRsNamesRef = computed<Set<string> | undefined>(() =>
    options.activeRsNames !== undefined ? toValue(options.activeRsNames) : undefined,
  )
  const sawFirstEventRef = computed<boolean | undefined>(() =>
    options.sawFirstEvent !== undefined ? toValue(options.sawFirstEvent) : undefined,
  )
  function hasTrackerInputs(): boolean {
    return activeRsNamesRef.value !== undefined && sawFirstEventRef.value !== undefined
  }

  function start() {
    stopStream?.()
    stopStream = null

    const cid = clusterId.value
    const res = resource.value
    const currentMode = toValue(options.mode)
    if (!cid) return
    // Don't open against a not-ready cluster; the canSubscribe watch re-runs start() on HEALTHY.
    if (!canSubscribe.value) return

    error.value = null

    let watchResourceType: 'pods' | 'jobs' = 'pods'
    let namespace = ''  // required string, '' = all namespaces
    let labelSelector: string | undefined
    let fieldSelector: string | undefined
    let slotSuffix: string  // used to build unique slot key per mode

    if (currentMode.kind === 'workload') {
      if (!res) return
      const resNamespace = res.metadata.namespace
      if (!resNamespace) return
      namespace = resNamespace

      if (res.kind === 'CronJob') {
        // CronJob -> Jobs via two-key ownerRef selector (name + kind).
        // kind predicate guards against hypothetical future resource kinds
        // that could also own Jobs (custom controllers, Job-extending CRDs);
        // same two-key shape used for STS/DS/Job/RS below.
        watchResourceType = 'jobs'
        fieldSelector = buildOwnerRefFieldSelector(res.metadata.name, 'CronJob')
      } else if (OWNER_REF_WORKLOAD_KINDS.has(res.kind)) {
        // STS/DS/Job/RS -> Pods via two-key ownerRef selector.
        // No getResource required — synchronous, ownership-correct, cross-kind safe.
        // watchResourceType stays 'pods' (default from the outer `let`).
        fieldSelector = buildOwnerRefFieldSelector(res.metadata.name, res.kind)
      } else if (res.kind === 'Deployment') {
        // Deployment -> Pods via owner-ref chain. Label path removed:
        // cross-kind safety requires the full ownerRef chain through ReplicaSets.
        // Production path wraps <EmbeddedPodsSection> in <EmbeddedDeploymentRsTracker>
        // which supplies activeRsNames + sawFirstEvent. Defensive path (tracker props
        // absent) uses sentinel `kind=Deployment` — pods never own-ref directly to
        // a Deployment, so this matches zero rows: a safe, well-defined default.
        const depName = res.metadata.name
        if (!depName) return
        if (hasTrackerInputs()) {
          const saw = sawFirstEventRef.value === true
          const names = activeRsNamesRef.value ?? new Set<string>()
          if (!saw || names.size === 0) {
            // Warmup sentinel OR post-warmup empty (scaled-to-0 + GC).
            fieldSelector = buildOwnerRefFieldSelector(depName, 'Deployment')
          } else {
            // Active: filter by owned ReplicaSet names (sticky-wasActive union).
            fieldSelector = buildOwnerRefFieldSelector([...names], 'ReplicaSet')
          }
        } else {
          // Defensive — unreachable in production (GenericDetail.vue always wraps
          // Deployment with <EmbeddedDeploymentRsTracker>). Zero-row sentinel.
          fieldSelector = buildOwnerRefFieldSelector(depName, 'Deployment')
        }
      } else {
        // Service -> Pods via labelSelector (direct spec.selector map).
        labelSelector = extractLabelSelector(res, currentMode.selectorPath ?? 'matchLabels') ?? undefined
        if (!labelSelector) {
          console.warn(`[useEmbeddedPods] No labelSelector for ${res.kind}/${res.metadata.name} — skipping`)
          return
        }
      }
      slotSuffix = `${resNamespace}.${res.metadata.name}`
    } else if (currentMode.kind === 'node') {
      // --- Node mode: all namespaces, fieldSelector on spec.nodeName ---
      if (!currentMode.nodeName) return
      fieldSelector = buildNodeFieldSelector(currentMode.nodeName)
      namespace = ''  // empty string = all namespaces (WatchResourcesRequest.namespace is required string)
      slotSuffix = `_node.${currentMode.nodeName}`
    } else {
      // --- Namespace mode: scoped namespace, no extra selector ---
      if (!currentMode.namespaceName) return
      namespace = currentMode.namespaceName
      slotSuffix = `_ns.${currentMode.namespaceName}`
    }

    const gen = ++subscriptionGen
    const key = buildEmbeddedSlotKey(watchResourceType, slotSuffix)
    currentSlotKey.value = key
    cache.getResourceSlot(cid, key)  // ensure slot exists before subscription

    // Register subscription in cache slot BEFORE starting stream so subscriptionStatus
    // is 'active' by the time first events arrive (avoids brief 'none' -> 'active' flash).
    cache.setSlotSubscription(cid, key, () => {
      stopStream?.()
      stopStream = null
    })

    stopStream = adapter.watchResources(
      {
        clusterId: cid,
        namespace,
        resourceType: watchResourceType,
        labelSelector,
        fieldSelector,
        includeTableCells: true,
        includeObject: false,
      },
      (event) => {
        if (gen !== subscriptionGen) return
        handleGenericCellsEvent(cid, key, event)
      },
      (reason) => {
        // reason is 'error' | 'closed' (always defined, never null)
        if (gen !== subscriptionGen) return
        console.warn(`[useEmbeddedPods] Stream ended: ${reason}, reconnecting...`)
        error.value = reason === 'error' ? 'Stream failed' : 'Stream closed by server'
        stopStream = null
        setTimeout(() => {
          if (gen === subscriptionGen) start()
        }, 2000)
      }
    )
  }

  function stop() {
    clearHideTimer()
    subscriptionGen++
    stopStream?.()
    stopStream = null
    if (currentSlotKey.value && clusterId.value) {
      cache.forceRefreshSlot(clusterId.value, currentSlotKey.value)
    }
    currentSlotKey.value = null
  }

  // Restart when clusterId or mode identity changes.
  // Mode is compared by semantic key (not reference) to avoid false restarts:
  // Vue watch uses reference equality for objects — even if nodeName is the same,
  // a new computed object triggers stop()+start(). Serializing to a string key
  // ensures restart only when the subscription parameters actually change.
  function modeKey(m: EmbeddedMode): string {
    if (m.kind === 'workload') {
      if (!m.resource) return 'workload:null'
      const { kind } = m.resource
      const namespace = m.resource.metadata.namespace
      const name = m.resource.metadata.name
      // OwnerRef-based kinds + CronJob: subscription key is independent of labels.
      // Stable key on kind+ns+name prevents false restarts on manifest label edits.
      if (kind === 'CronJob' || OWNER_REF_WORKLOAD_KINDS.has(kind)) {
        return `workload:${kind}:${namespace}:${name}`
      }
      // Deployment: dedicated stable-key branch, sibling to the
      // CronJob/OWNER_REF branch above — labels no longer part of subscription
      // identity (cross-kind-unsafe label path removed). Tracker-state signature
      // suffix flips the key across warmup/active/empty transitions so the
      // watch re-runs at each boundary (incl. sawFirstEvent flipping
      // after activeRsNames has already settled). When tracker inputs are
      // absent the sig is `sentinel:false`, matching the warmup-sentinel key
      // so a defensive → tracker-warmup transition does not force a restart.
      if (kind === 'Deployment') {
        const saw = sawFirstEventRef.value === true
        const names = activeRsNamesRef.value
        let sig: string
        if (!saw) {
          sig = 'sentinel:false'
        } else if (!names || names.size === 0) {
          sig = 'sentinel:true'
        } else {
          sig = `in:${[...names].sort().join(',')}`
        }
        return `workload:Deployment:${namespace}:${name}:${sig}`
      }
      // Service: label-selector (direct spec.selector). Include sorted selector
      // so subscription restarts when the selector itself changes.
      const sel = extractLabelSelector(m.resource, m.selectorPath ?? 'matchLabels') ?? ''
      const sortedSel = sel.split(',').sort().join(',')
      return `workload:${kind}:${namespace}:${name}:${sortedSel}`
    }
    if (m.kind === 'node') return `node:${m.nodeName}`
    return `namespace:${m.namespaceName}`
  }

  watch(
    [clusterId, () => modeKey(toValue(options.mode)), canSubscribe],
    () => {
      stop()
      start()
    },
    { immediate: true }
  )

  onUnmounted(() => {
    stop()
  })

  // Reactive rows from cache — currentSlotKey is a ref, triggers recompute on change
  const rows = computed<ResourceRow[]>(() => {
    cache.cacheVersion  // trigger reactivity
    const cid = clusterId.value
    const key = currentSlotKey.value
    if (!cid || !key) return []
    const slot = cache.getSlotIfExists(cid, key)
    // Shallow copy — Vue compares by reference, slot.data is mutated in place
    return slot?.data ? [...slot.data] as ResourceRow[] : []
  })

  // Auto-hide section after EMPTY_HIDE_DELAY_MS with zero rows
  watch(() => rows.value.length, (len) => {
    if (len > 0) {
      clearHideTimer()
      shouldShowSection.value = true
    } else {
      // Only start timer if currently visible (avoid scheduling timer on initial empty state)
      if (shouldShowSection.value) {
        clearHideTimer()
        hideTimer = setTimeout(() => {
          shouldShowSection.value = false
          hideTimer = null
        }, EMPTY_HIDE_DELAY_MS)
      }
    }
  }, { immediate: true })

  const { columns, isReady } = useTableColumns(clusterId, currentSlotKey, computed(() => {
    const res = resource.value
    return res ? getWatchResourceType(res) : 'pods'
  }))

  // Subscription metadata from cache slot
  const subscriptionStatus = computed<SubscriptionStatus>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, currentSlotKey.value ?? '')
    return slot?.subscriptionStatus ?? 'none'
  })

  const connectionHealth = computed<ConnectionHealth>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, currentSlotKey.value ?? '')
    return slot?.connectionHealth ?? null
  })

  const lastUpdate = computed<Date | null>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, currentSlotKey.value ?? '')
    return slot?.lastUpdate ?? null
  })

  const resourceType = computed<string>(() => {
    const res = resource.value
    return res ? getWatchResourceType(res) : 'pods'
  })

  const allowedActions = computed<readonly string[]>(() => {
    return resourceType.value === 'jobs' ? EMBEDDED_JOBS_ACTIONS : EMBEDDED_PODS_ACTIONS
  })

  return {
    rows,
    columns,
    isReady,
    subscriptionStatus,
    connectionHealth,
    lastUpdate,
    resourceType,
    allowedActions,
    error,
    shouldShowSection,
  }
}
