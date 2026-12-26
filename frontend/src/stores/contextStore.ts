/**
 * ContextStore - Global cluster/namespace context
 *
 * Manages current cluster and namespace selection across the app.
 * Integrates with clusterCache for two-phase cleanup on cluster switch.
 *
 * Key features:
 * - setCluster() triggers cache.setActiveCluster() for proper cleanup
 * - Namespace list read from clusterCache, from a slot of its own
 * - namespace resets to null (All) on cluster change
 * - Sync with URL via router hooks (external)
 * - URL is single source of truth for namespace (no localStorage)
 *
 * The namespace slot is this store's alone. It used to be the
 * Namespaces list's slot too, but the list opens its own stream anyway, and
 * when it left the shared slot it handed it back under this store's live
 * stream — the slot was dropped and the selector went empty. A gate close or
 * a reconnect only pauses the subscription (the slot and its data stay);
 * the slot is handed back on a cluster change.
 */

import { defineStore } from 'pinia'
import { ref, computed, watch } from 'vue'
import { useClusterCacheStore } from './clusterCache'
import { hasTerminalError, isTerminalState } from './clusterCache-types'
import { useNamespaceScopeStore } from './namespaceScopeStore'
import { createScoutClient } from '@/services/scoutClient'
import { handleGenericCellsEvent } from '@/config/resourceEventHandlers'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'
import type { ResourceEvent, ResourceRow } from '@/services/adapters/types'

// Slot key of the namespace selector: internal, so the Namespaces list
// ('core/v1/namespaces/cluster') never shares it — one holder per slot.
// Format: _internal/v1/{type}/cluster (resource type still reads "namespaces").
// Exported for the identity reset (useCatalogMembership): this store reopens
// the slot itself on a changed identity, so the reset must leave it alone.
export const NAMESPACES_SLOT_KEY = '_internal/v1/namespaces/cluster'

export const useContextStore = defineStore('context', () => {
  // Current cluster ID (matches route param :cluster)
  const cluster = ref<string | null>(null)

  // Current namespace filter (null = All namespaces)
  const namespace = ref<string | null>(null)

  // Namespace subscription management
  // Generation counter survives HMR (ref), used to ignore stale callbacks
  const namespaceSubscriptionGeneration = ref(0)
  let namespaceUnsubscribe: (() => void) | null = null
  // Handle and cluster registered with the namespaces slot; outlive
  // namespaceUnsubscribe (nulled when the stream ends or pauses) so a cluster
  // change can still hand the slot back (releaseNamespaceSlot)
  let namespaceRegistration: { clusterId: string; handle: () => void } | null = null
  let namespaceReconnectTimer: ReturnType<typeof setTimeout> | null = null

  // Liveness marker for the recover no-op guard. This store has no
  // zombie-stream watchdog of its own, so the timestamp exists solely to answer
  // "did this stream produce anything recently".
  //
  // The window is 150s, not the 60s used by clustersStore and discoveryStore,
  // because the namespace stream is the quietest of the three: namespaces
  // rarely change, so its only guaranteed traffic is Scout's HEARTBEAT (every
  // 30s, Scout's subscription default), delivered to the same callback; there
  // is no periodic bulk sync. 150s leaves several missed
  // heartbeats of margin — a guard near the cadence would arm or disarm
  // depending on where in the cycle the event fell.
  let lastNamespaceEventTime = Date.now()
  const RECOVER_GUARD_MS = 150_000

  // Gate the namespace watch on cluster readiness. Namespaces use the same
  // watchResources path as resource views, so an eager subscribe against an UNVERIFIED
  // (signing-in) cluster hits FailedPrecondition and only recovers after the 70s timer.
  // Allow-by-default (blocks only UNVERIFIED/UNHEALTHY) — see useClusterSubscriptionGate.
  const { canSubscribe } = useClusterSubscriptionGate(() => cluster.value)

  // Computed: is "All namespaces" mode active
  const isAllNamespaces = computed(() => namespace.value === null)

  // Computed: display label for namespace
  const namespaceLabel = computed(() => namespace.value || 'All namespaces')

  // ==========================================================================
  // Namespace list from clusterCache
  // ==========================================================================

  const cache = useClusterCacheStore()

  /**
   * Namespaces list - read from clusterCache slot
   * Extracts names from ResourceRow[] and sorts alphabetically
   */
  const namespaces = computed<string[]>(() => {
    // Trigger reactivity on cache changes
    cache.cacheVersion

    if (!cluster.value) return []

    const slot = cache.getSlotIfExists(cluster.value, NAMESPACES_SLOT_KEY)
    if (!slot || !slot.data) return []

    // Extract names from ResourceRow[] and sort
    const rows = slot.data as ResourceRow[]
    const names = rows.map(row => row.name).filter(Boolean)
    return names.sort((a, b) => a.localeCompare(b, undefined, { sensitivity: 'base' }))
  })

  /**
   * True after first sync of namespaces completes
   * Read from clusterCache slot.syncCompleted
   */
  const namespacesLoaded = computed<boolean>(() => {
    cache.cacheVersion

    if (!cluster.value) return false

    const slot = cache.getSlotIfExists(cluster.value, NAMESPACES_SLOT_KEY)
    // Treat non-retryable errors as "loaded" to stop the spinner.
    // NamespaceSelector checks namespacesError separately to show error state.
    if (isTerminalState(slot)) return true
    return slot?.syncCompleted ?? false
  })

  /**
   * True when Scout serves the namespace list from the user's access
   * scope (Desktop, the user may not list namespaces) — the list is then the
   * namespaces they may read, not the cluster's.
   */
  const namespacesLimited = computed<boolean>(() => {
    cache.cacheVersion

    if (!cluster.value) return false
    return cache.getSlotIfExists(cluster.value, NAMESPACES_SLOT_KEY)?.scope?.kind === 'NAMESPACES'
  })

  /** Non-retryable error on namespace subscription (e.g., PERMISSION_DENIED) */
  const namespacesError = computed<string | null>(() => {
    cache.cacheVersion

    if (!cluster.value) return null

    const slot = cache.getSlotIfExists(cluster.value, NAMESPACES_SLOT_KEY)
    if (hasTerminalError(slot)) {
      return slot!.lastError!.message
    }
    return null
  })

  // ==========================================================================
  // Namespace subscription (writes to clusterCache)
  // ==========================================================================

  /**
   * Schedule reconnection for namespace subscription
   */
  function scheduleNamespaceReconnect(clusterId: string): void {
    if (namespaceReconnectTimer) return // Already scheduled
    console.log('[ContextStore] Scheduling namespace reconnect in 1s...')
    namespaceReconnectTimer = setTimeout(() => {
      namespaceReconnectTimer = null
      // Only reconnect if still on the same cluster
      if (cluster.value === clusterId) {
        subscribeToNamespaces(clusterId)
      }
    }, 1000)
  }

  /**
   * Handle namespace stream end - trigger reconnection. Only for the current
   * generation: a late end of a replaced stream would drop the live one's handle.
   */
  function handleNamespaceStreamEnd(gen: number, clusterId: string, reason: 'error' | 'closed'): void {
    if (gen !== namespaceSubscriptionGeneration.value) return
    console.log(`[ContextStore] Namespace stream ended: ${reason}`)
    namespaceUnsubscribe = null // Stream is already gone

    // Cancel any in-progress bulk sync — stream is dead, BULK_SYNC_END won't arrive
    cache.cancelBulkSync(clusterId, NAMESPACES_SLOT_KEY)

    // Don't reconnect if slot has non-retryable error (PERMISSION_DENIED).
    // User must click Reconnect to retry.
    const slot = cache.getSlotIfExists(clusterId, NAMESPACES_SLOT_KEY)
    if (hasTerminalError(slot)) {
      console.log(`[ContextStore] Non-retryable namespace error (${slot!.lastError!.code}), not reconnecting`)
      return
    }

    scheduleNamespaceReconnect(clusterId)
  }

  /**
   * Subscribe to namespaces for a cluster
   *
   * Uses handleGenericCellsEvent to write data to this store's own
   * clusterCache slot (NAMESPACES_SLOT_KEY).
   */
  function subscribeToNamespaces(clusterId: string): void {
    // Chokepoint gate. All callers (setCluster, scheduleNamespaceReconnect,
    // reconnectNamespaces, wake listener) funnel through here, so guarding here covers them
    // all — opening the watch against a not-ready cluster would hit FailedPrecondition and
    // wait the 70s timer. The canSubscribe watch below resubscribes on the HEALTHY transition.
    if (!canSubscribe.value) {
      console.log(`[ContextStore] Skipping namespace subscribe for ${clusterId} — cluster not subscribable yet`)
      holdNamespaceSlotWhilePaused(clusterId)
      return
    }

    // The network-restored path comes here with its stream possibly alive:
    // overwriting the handle would leave that stream open until the page closes.
    unsubscribeFromNamespaces()

    const client = createScoutClient()
    const gen = ++namespaceSubscriptionGeneration.value

    console.log(`[ContextStore] Subscribing to namespaces gen=${gen} for cluster: ${clusterId}`)

    // Desktop: hand Scout the namespaces the user works in on every
    // (re)subscription; the stream follows the scope, so the order is free.
    void useNamespaceScopeStore().register(clusterId)

    // Ensure slot exists in cache
    cache.getResourceSlot(clusterId, NAMESPACES_SLOT_KEY)

    namespaceUnsubscribe = client.watchResources(
      {
        clusterId,
        namespace: '',
        resourceType: 'namespaces',
        includeTableCells: true,
        includeObject: false,
        // bulkSyncIntervalMin unset: Scout repairs the stream itself
      },
      (event: ResourceEvent) => {
        // Ignore stale callbacks from previous subscriptions (e.g., after HMR)
        if (namespaceSubscriptionGeneration.value !== gen) {
          console.log(`[ContextStore] Ignoring stale namespace event gen=${gen}, current=${namespaceSubscriptionGeneration.value}`)
          return
        }

        // After the stale-generation check, so a superseded stream
        // cannot keep the guard armed on behalf of the live one.
        lastNamespaceEventTime = Date.now()

        // Write to clusterCache using standard handler
        handleGenericCellsEvent(clusterId, NAMESPACES_SLOT_KEY, event)
      },
      // Auto-reconnect when stream ends
      (reason) => handleNamespaceStreamEnd(gen, clusterId, reason)
    )

    // Arm the freshness marker at subscribe time, mirroring what
    // startHeartbeat() does for the other two stores. Without this the marker
    // keeps its pre-teardown value until the first event lands, so a wake
    // immediately followed by a window restore resubscribed twice: the second
    // event saw a "stale" stream that had in fact just been rebuilt.
    lastNamespaceEventTime = Date.now()

    // Register subscription with cache; a slot still held on another cluster
    // is handed back (setCluster normally did that already)
    cache.setSlotSubscription(clusterId, NAMESPACES_SLOT_KEY, namespaceUnsubscribe)
    if (namespaceRegistration && namespaceRegistration.clusterId !== clusterId) releaseNamespaceSlot()
    namespaceRegistration = { clusterId, handle: namespaceUnsubscribe }
  }

  /**
   * Close the namespace stream and cancel a pending reconnect. The slot stays
   * held (gate closed — the selector keeps its list — or a reconnect);
   * a cluster change hands it back with releaseNamespaceSlot().
   */
  function unsubscribeFromNamespaces(): void {
    // Cancel any pending reconnect
    if (namespaceReconnectTimer) {
      clearTimeout(namespaceReconnectTimer)
      namespaceReconnectTimer = null
    }

    if (namespaceUnsubscribe) {
      console.log(`[ContextStore] Unsubscribing from namespaces`)
      namespaceUnsubscribe()
      namespaceUnsubscribe = null
    }
  }

  /** Hand the namespace slot back to the cache: the store left that cluster. */
  function releaseNamespaceSlot(): void {
    if (!namespaceRegistration) return
    cache.releaseSlotSubscription(namespaceRegistration.clusterId, NAMESPACES_SLOT_KEY, namespaceRegistration.handle)
    namespaceRegistration = null
  }

  /**
   * The gate is closed for this cluster: keep its cached namespace list (a
   * slot released earlier would otherwise drop within 2 min) by holding the
   * slot with a placeholder handle until the real subscription replaces it
   * No cached slot: nothing to keep.
   */
  function holdNamespaceSlotWhilePaused(clusterId: string): void {
    if (namespaceRegistration?.clusterId === clusterId) return
    if (!cache.getSlotIfExists(clusterId, NAMESPACES_SLOT_KEY)) return
    if (namespaceRegistration) releaseNamespaceSlot()
    const placeholder = () => {}
    cache.setSlotSubscription(clusterId, NAMESPACES_SLOT_KEY, placeholder)
    namespaceRegistration = { clusterId, handle: placeholder }
  }

  /** Manual reconnect: tear down namespace subscription and re-subscribe. */
  function reconnectNamespaces(): void {
    if (!cluster.value) return
    unsubscribeFromNamespaces()
    subscribeToNamespaces(cluster.value)
  }

  /**
   * Set up listener for network restoration events
   */
  function setupNetworkListener(): void {
    window.addEventListener('vorp:network-restored', () => {
      if (cluster.value) {
        console.log('[ContextStore] Network restored, reconnecting namespaces...')
        scheduleNamespaceReconnect(cluster.value)
      }
    })
  }

  /**
   * Set up listener for connection-recovery events — OS wake (reason 'wake'),
   * window restored after a long background spell
   * (reason 'visible') and changed user groups
   * (reason 'identity', from an extension only; never guarded — a live
   * stream was opened under the old groups). Immediately resubscribes to
   * namespaces for the current cluster.
   *
   * No isWailsMode gate: both transports recover.
   */
  function setupRecoverListener(): void {
    window.addEventListener('vorp:connection-recover', (e) => {
      const reason = (e as CustomEvent).detail?.reason ?? 'unknown'
      if (cluster.value) {
        // No-op guard, 'visible' only; see the clustersStore
        // handler for why 'wake' is never guarded. Unlike the other two stores
        // there is no watchdog behind this guard: a namespace stream that hangs
        // without ending is only noticed on the next recover event past the
        // window. A known limitation.
        const silentFor = Date.now() - lastNamespaceEventTime
        if (reason === 'visible' && namespaceUnsubscribe && silentFor < RECOVER_GUARD_MS) {
          console.log(
            `[ContextStore] Connection recover (${reason}) — namespace stream alive ${silentFor}ms ago, no-op`
          )
          return
        }

        console.log(`[ContextStore] Connection recover (${reason}), reconnecting namespaces...`)
        // Clean up existing subscription + cancel pending reconnect timer
        unsubscribeFromNamespaces()
        // Direct reconnect without the 1s delay of scheduleNamespaceReconnect
        subscribeToNamespaces(cluster.value)
      }
    })
  }

  // Set up listeners on store creation
  setupNetworkListener()
  setupRecoverListener()

  // React to the cluster's subscribable-state transition. setCluster subscribes
  // synchronously (guarded → no-op while UNVERIFIED), so this watch only handles the async
  // edges: enter-subscribable (UNVERIFIED→HEALTHY after sign-in) → subscribe if not already;
  // leave-subscribable (HEALTHY→UNVERIFIED/UNHEALTHY re-auth) → tear down the idle stream.
  // Not immediate — the initial subscribe is owned by setCluster. The !namespaceUnsubscribe
  // guard prevents a double-subscribe when setCluster already opened the stream.
  watch(canSubscribe, (open, wasOpen) => {
    if (open === wasOpen || !cluster.value) return
    if (open) {
      if (!namespaceUnsubscribe) subscribeToNamespaces(cluster.value)
    } else {
      unsubscribeFromNamespaces()
    }
  })

  // ==========================================================================
  // Cluster management
  // ==========================================================================

  /**
   * Set active cluster
   *
   * IMPORTANT: This integrates with clusterCache to trigger two-phase cleanup
   * for the previous cluster (60s subs → 300s data).
   * Also manages namespace subscription lifecycle.
   */
  function setCluster(value: string | null): void {
    if (cluster.value === value) return

    const previousCluster = cluster.value

    // 1. Unsubscribe from previous cluster's namespaces and hand its slot back
    unsubscribeFromNamespaces()
    releaseNamespaceSlot()

    // 2. Reset namespace selection
    namespace.value = null

    // 3. Update cluster
    cluster.value = value

    // 4. Integrate with clusterCache for proper cleanup
    if (value) {
      cache.setActiveCluster(value)
    }

    // 5. Subscribe to new cluster's namespaces
    if (value) {
      subscribeToNamespaces(value)
    }

    console.log(
      `[ContextStore] Cluster changed: ${previousCluster} → ${value}, namespace reset to All`
    )
  }

  /**
   * Set namespace filter
   *
   * @param value - namespace name or null for "All namespaces"
   */
  function setNamespace(value: string | null): void {
    if (namespace.value === value) return
    namespace.value = value
    console.log(`[ContextStore] Namespace changed to: ${value ?? 'All'}`)
  }

  /**
   * Initialize from cache (restore on app start)
   *
   * Call this in App.vue or router setup to restore context from cache
   * if user refreshes page while on a cluster view.
   */
  function init(): void {
    const activeFromCache = cache.activeClusterId
    if (activeFromCache && !cluster.value) {
      // Use setCluster to properly setup namespace subscription
      setCluster(activeFromCache)
      console.log(`[ContextStore] Restored cluster from cache: ${activeFromCache}`)
    }
  }

  // HMR cleanup - properly unsubscribe when module is hot-replaced
  // This prevents subscription storms during development
  if (import.meta.hot) {
    import.meta.hot.dispose(() => {
      console.log('[ContextStore] HMR dispose - cleaning up namespace subscription')
      if (namespaceUnsubscribe) {
        namespaceUnsubscribe()
        namespaceUnsubscribe = null
      }
    })
  }

  return {
    // State
    cluster,
    namespace,
    namespaces,
    namespacesLoaded,
    namespacesError,
    namespacesLimited,

    // Computed
    isAllNamespaces,
    namespaceLabel,

    // Actions
    setCluster,
    setNamespace,
    init,
    reconnectNamespaces,
  }
})

/**
 * Build navigation path for cluster switching.
 * Preserves current resource type if available, otherwise falls back to the cluster dashboard.
 */
export function buildClusterPath(contextName: string, currentResourceType?: string): string {
  return `/c/${encodeURIComponent(contextName)}/${currentResourceType || 'reports/cluster-dashboard'}`
}

/**
 * Reports narrowed to the namespace the user works in: they open at it (?ns=)
 * rather than at every namespace, which for a large cluster is the slow view.
 */
const NAMESPACED_REPORTS = new Set(['helm-releases'])

/**
 * Build navigation path for a report page.
 * Uses provided clusterId or falls back to contextStore.cluster; a namespaced
 * report carries the current namespace.
 * Returns null if no cluster is available.
 */
export function buildReportPath(reportPath: string, clusterId?: string | null): string | null {
  const context = useContextStore()
  const id = clusterId || context.cluster
  if (!id) return null
  const path = `/c/${encodeURIComponent(id)}/reports/${reportPath}`
  return NAMESPACED_REPORTS.has(reportPath) && context.namespace
    ? `${path}?ns=${encodeURIComponent(context.namespace)}`
    : path
}

/**
 * Build navigation path for a resource action (logs, yaml, exec, describe, etc).
 * Encodes clusterId to handle special characters (e.g., AWS ARN with /).
 *
 * Pattern: /c/{clusterId}/{resourceType}/{name}[/{suffix}][?ns={namespace}][&{extra}]
 */
export function buildResourcePath(params: {
  clusterId: string
  resourceType: string
  name: string
  namespace?: string | null
  suffix?: string
  extraQuery?: string
}): string {
  const { clusterId, resourceType, name, namespace, suffix, extraQuery } = params
  let path = `/c/${encodeURIComponent(clusterId)}/${resourceType}/${encodeURIComponent(name)}`
  if (suffix) {
    path += `/${suffix}`
  }
  const queryParts: string[] = []
  if (namespace) {
    queryParts.push(`ns=${encodeURIComponent(namespace)}`)
  }
  if (extraQuery) {
    queryParts.push(extraQuery)
  }
  if (queryParts.length > 0) {
    path += `?${queryParts.join('&')}`
  }
  return path
}
