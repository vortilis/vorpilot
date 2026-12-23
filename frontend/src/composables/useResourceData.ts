/**
 * useResourceData - Universal factory for resource subscriptions
 *
 * Combines:
 * - Route context (clusterId, resourceType)
 * - Discovery store (GVR, isNamespaced)
 * - Resource key utilities (buildSlotKeyFromGVR)
 * - View configuration (eventHandler)
 *
 * Provides automatic subscription management with proper cache keys.
 *
 * IMPORTANT: Subscriptions are always for ALL namespaces (ns:*).
 * Namespace filtering is done in the UI, not at the subscription level.
 * This prevents re-subscriptions when user changes namespace filter.
 *
 * Usage:
 * ```typescript
 * // In ResourceView.vue
 * const { data, status, isLoading, refresh, slotKey, viewConfig } = useResourceData()
 *
 * // Access raw data (unknown[]) - for generic views
 * const items = data.value
 *
 * // Or type it for typed views
 * const pods = data.value as Pod[]
 * ```
 */
import { computed, ref, watch, onUnmounted, toValue, type ComputedRef, type MaybeRefOrGetter } from 'vue'
import { useRouteContext } from './useRouteContext'
import { useDiscoveryStore, type ResourceIdentifier } from '@/stores/discoveryStore'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { hasTerminalError } from '@/stores/clusterCache-types'
import { useScoutClient } from '@/services/scoutClient'
import { buildSlotKeyFromGVR } from '@/lib/resourceKey'
import { createConnectionResilience } from './useConnectionResilience'
import { useStalenessDetection } from './useStalenessDetection'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'
import {
  getViewConfig as getViewConfigFromRegistry,
  getEventHandlerByType,
  type ResourceViewConfig,
} from '@/config/resourceViewConfig'
import type { ResourceEvent, ErrorInfo } from '@/services/adapters/types'

/** Status for UI indicators */
export type ResourceStatus = 'streaming' | 'updating' | 'cached' | 'loading'

export type ConnectionHealthStatus = 'live' | 'reconnecting' | 'error' | 'stale' | 'needs-auth' | 'unreachable' | 'degraded'

// DEV-only: Debug store for subscription tracking
// Store returns no-op stub in production, so static import is safe
import { useSubscriptionDebugStore } from '@/stores/subscriptionDebugStore'

// Label filter store for server-side filtering
import { useLabelFilterStore } from '@/stores/labelFilterStore'

// Field filter store for server-side field selector filtering
import { useFieldFilterStore } from '@/stores/fieldFilterStore'

// Lazy singleton for debug store - created on first call
let _debugStore: ReturnType<typeof useSubscriptionDebugStore> | null = null

function getDebugStore() {
  if (!import.meta.env.DEV) return null
  if (!_debugStore) {
    _debugStore = useSubscriptionDebugStore()
  }
  return _debugStore
}

// HMR cleanup for debug store singleton
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    _debugStore = null
  })
}

// Debounce delay for subscription scheduling
// Gives backend time to cleanup previous watcher before new one starts
const SUBSCRIBE_DEBOUNCE = 200 // ms

// Staleness detection: visual warning threshold (used only in connectionHealth computed)
// Note: Scout sends HEARTBEAT every 60s, so threshold must be > 60s to avoid false positives
const HEARTBEAT_STALE_THRESHOLD = 70_000      // 70s = visual warning (red dot)

/**
 * Return type for useResourceData
 */
export interface UseResourceDataReturn {
  /** Raw data from cache slot */
  data: ComputedRef<unknown[]>

  /** Current status (streaming, updating, cached, loading) */
  status: ComputedRef<ResourceStatus>

  /** Last update timestamp */
  lastUpdate: ComputedRef<Date | null>

  /** Loading indicator (status === 'loading') */
  isLoading: ComputedRef<boolean>

  /** Updating indicator (status === 'updating') */
  isUpdating: ComputedRef<boolean>

  /** Streaming indicator (status === 'streaming') */
  isStreaming: ComputedRef<boolean>

  /** Whether subscription is stale (no heartbeat for > 70s) */
  isStale: ComputedRef<boolean>

  /** Connection health state (live/reconnecting/error/stale) */
  connectionHealth: ComputedRef<ConnectionHealthStatus>

  /** "Degraded · <reason>" while the remote cluster is DEGRADED, else undefined */
  degradedSummary: ComputedRef<string | undefined>

  /** Last error info from backend (null when healthy) */
  lastError: ComputedRef<ErrorInfo | null>

  /** Force refresh data */
  refresh: () => void

  /** Current slot key (null if not subscribed) */
  slotKey: ComputedRef<string | null>

  /** View configuration for current resource type */
  viewConfig: ComputedRef<ResourceViewConfig>

  /** View mode (always 'generic' - cells-based) */
  viewMode: ComputedRef<'generic'>

  /** GVR from discovery (null if not found) */
  gvr: ComputedRef<ResourceIdentifier | null>

  /** Whether resource is namespaced */
  isNamespaced: ComputedRef<boolean>

  /** Whether discovery is ready */
  isDiscoveryReady: ComputedRef<boolean>

  /**
   * Discovery is ready and lists types. An empty snapshot (a cluster Scout
   * has not reached or does not know) is ready without saying anything.
   */
  discoveryHasTypes: ComputedRef<boolean>

  /**
   * The routed cluster's discovery is in and does not list the routed type (a
   * CRD removed while its page was open, a stale bookmark). The view says so
   * instead of loading; the type coming back opens the list by itself.
   */
  typeNotServed: ComputedRef<boolean>

  /** Error message if any */
  error: ComputedRef<string | null>
}

/**
 * Universal resource data composable
 *
 * Automatically:
 * - Extracts context from route
 * - Looks up GVR from discovery
 * - Builds canonical slot key
 * - Creates subscription with appropriate event handler
 * - Manages subscription lifecycle
 */
/**
 * Options for useResourceData
 */
export interface UseResourceDataOptions {
  /**
   * Whether component is active (KeepAlive lifecycle).
   * When false, watches are guarded to prevent background work.
   * Default: true (always active for non-KeepAlive components)
   */
  active?: MaybeRefOrGetter<boolean>
}

export function useResourceData(options: UseResourceDataOptions = {}): UseResourceDataReturn {
  const { active = true } = options

  const routeContext = useRouteContext()
  const discoveryStore = useDiscoveryStore()
  const cache = useClusterCacheStore()
  const client = useScoutClient()

  // Track subscription
  let currentUnsubscribe: (() => void) | null = null
  // The cache slot this view holds and the handle it registered there.
  // Outlives the stream: a pause (gate closed, filter change, stream end)
  // closes the stream but the view still shows the slot's data; the slot is
  // handed back only when the view leaves it (releaseHeldSlot).
  let heldSlot: { clusterId: string; key: string; handle: () => void } | null = null
  let currentSlotKey: string | null = null
  let currentClusterId: string | null = null
  let subscribeDebounceTimer: ReturnType<typeof setTimeout> | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null

  // Generation counter for ignoring stale events from old subscriptions
  // Incremented on each subscribe/unsubscribe to invalidate previous callbacks
  let subscriptionGeneration = 0
  let subscriptionStartedAt: number = 0  // timestamp of last subscribe() call

  // Label filter store for server-side filtering
  const labelFilterStore = useLabelFilterStore()

  // Field filter store for server-side field selector filtering
  const fieldFilterStore = useFieldFilterStore()

  // Track the labelSelector used in current subscription
  // Needed to avoid unnecessary re-subscribes after resourceType change
  let currentLabelSelector: string = ''

  // Track the fieldSelector used in current subscription
  // Needed to avoid unnecessary re-subscribes after resourceType change
  let currentFieldSelector: string = ''

  // Connection resilience: circuit breaker + exponential backoff
  const resilience = createConnectionResilience()

  // Staleness detection: heartbeat monitoring + auto-reconnect
  const staleness = useStalenessDetection({
    getContext: () => ({ clusterId: routeContext.clusterId.value ?? null, slotKey: slotKey.value }),
    getSlot: (cid, key) => cache.getSlotIfExists(cid, key),
    getSubscriptionStartedAt: () => subscriptionStartedAt,
    onReconnect: () => reconnect(),
  })

  // Computed: GVR from discovery
  const gvr = computed<ResourceIdentifier | null>(() => {
    const rt = routeContext.resourceType.value
    if (!rt) return null
    return discoveryStore.getGVR(rt)
  })

  // Computed: Is namespaced
  const isNamespaced = computed<boolean>(() => {
    const rt = routeContext.resourceType.value
    if (!rt) return true // Default to namespaced
    return discoveryStore.isNamespaced(rt)
  })

  // Computed: View config
  const viewConfig = computed<ResourceViewConfig>(() => {
    const rt = routeContext.resourceType.value
    if (!rt) return getViewConfigFromRegistry('unknown')
    return getViewConfigFromRegistry(rt)
  })

  // Computed: View mode (always 'generic' - cells-based)
  const viewMode = computed<'generic'>(() => 'generic')

  // Computed: Slot key
  // IMPORTANT: Always use null for namespace - subscriptions are always for all namespaces
  // Namespace filtering is done in UI, not at subscription level
  const slotKey = computed<string | null>(() => {
    const gvrValue = gvr.value
    if (!gvrValue) return null

    return buildSlotKeyFromGVR(
      gvrValue,
      null, // Always all namespaces (ns:*)
      isNamespaced.value
    )
  })

  // Computed: Is discovery ready
  const isDiscoveryReady = computed(() => discoveryStore.isReady)

  // Discovery with types in it. Scout answers with an empty snapshot for a
  // cluster it has not reached yet or does not know, and an extension may for
  // a cluster that is not connected: that says nothing about any type.
  const discoveryHasTypes = computed(() => isDiscoveryReady.value && discoveryStore.resourceCount > 0)

  // Discovery of this very cluster (not the one being left) lacks the type
  const typeNotServed = computed(() =>
    discoveryHasTypes.value &&
    discoveryStore.currentClusterId === routeContext.clusterId.value &&
    !!routeContext.resourceType.value &&
    gvr.value === null
  )

  // Gate the watch on cluster readiness. Opening a watchResources stream
  // against an UNVERIFIED/UNHEALTHY cluster is rejected by scout (FailedPrecondition) and
  // — for this global-`scout:error` family — only recovers after the 70s no-activity timer.
  // canSubscribe re-evaluates on the status flip, so the main watch below resubscribes on
  // the transition into HEALTHY and tears down on the transition out.
  const { canSubscribe, needsAuth, unreachable, degraded, degradedSummary } = useClusterSubscriptionGate(
    () => routeContext.clusterId.value,
  )

  // The gate is closed and the view holds its slot without a stream: the
  // cached data stays on screen, reported as cached / stale, never as live.
  const paused = ref(false)

  // Computed: Data from cache
  // IMPORTANT: Return a shallow copy to trigger Vue reactivity
  // when cacheVersion changes (slot.data is mutated in place)
  const data = computed<unknown[]>(() => {
    cache.cacheVersion // Trigger reactivity on version change

    const clusterId = routeContext.clusterId.value
    const key = slotKey.value
    if (!clusterId || !key) return []

    const slot = cache.getSlotIfExists(clusterId, key)
    // Return shallow copy - Vue compares by reference, so we need new array
    return slot?.data ? [...slot.data] : []
  })

  // Computed: Status from cache
  const status = computed<ResourceStatus>(() => {
    cache.cacheVersion

    const clusterId = routeContext.clusterId.value
    const key = slotKey.value
    if (!clusterId || !key) return 'loading'

    const slot = cache.getSlotIfExists(clusterId, key)
    if (!slot) return 'loading'

    // Paused: the slot is held (still 'active') but nothing streams
    if (paused.value && slot.data.length > 0) return 'cached'

    // Active subscription + sync completed = streaming
    if (slot.subscriptionStatus === 'active' && slot.syncCompleted) {
      return 'streaming'
    }

    // Active subscription but not synced yet = loading (or updating if has data)
    if (slot.subscriptionStatus === 'active' && !slot.syncCompleted) {
      return slot.data.length > 0 ? 'updating' : 'loading'
    }

    // Has data but no subscription = cached
    if (slot.data.length > 0) {
      return 'cached'
    }

    return 'loading'
  })

  // Computed: Last update
  const lastUpdate = computed<Date | null>(() => {
    cache.cacheVersion

    const clusterId = routeContext.clusterId.value
    const key = slotKey.value
    if (!clusterId || !key) return null

    const slot = cache.getSlotIfExists(clusterId, key)
    return slot?.lastUpdate ?? null
  })

  // Computed: Loading indicator
  const isLoading = computed(() => status.value === 'loading')

  // Computed: Updating indicator
  const isUpdating = computed(() => status.value === 'updating')

  // Computed: Streaming indicator
  const isStreaming = computed(() => status.value === 'streaming')

  // Computed: connectionHealth - event-driven state machine with heartbeat fallback
  const connectionHealth = computed<ConnectionHealthStatus>(() => {
    staleness.stalenessCheckTimestamp.value  // polling trigger (10s interval)
    cache.cacheVersion             // explicit bump trigger

    const clusterId = routeContext.clusterId.value

    // Priority 0: typed sign-in-expired. MUST precede the slot-inactive /
    // no-key early-returns below — otherwise the dot goes silently green after the
    // subscription tears down (the persistent-green-dot regression).
    if (needsAuth.value) return 'needs-auth'

    // Priority 0.5: control-plane unreachable. Authoritative cluster-status signal —
    // MUST also precede the slot checks, for the same reason as needs-auth: on a silent VPN
    // cut the per-slot stream stays 'live' and, after the gate tears the subscription down,
    // the slot resets to green. Cluster-status UNHEALTHY is the only truthful signal here.
    if (unreachable.value) return 'unreachable'

    // Priority 0.75: remote connection DEGRADED. Also cluster-status, so also above the
    // slot checks; it explains whatever the stream is doing (a reconnect, a stale
    // heartbeat) and nothing is torn down — the subscription stays.
    if (degraded.value) return 'degraded'

    // Paused for another gate reason (not yet verified, absent from the live
    // catalog): the data on screen is what was cached, not a live stream
    if (paused.value) return 'stale'

    const key = slotKey.value
    if (!clusterId || !key) return 'live'

    const slot = cache.getSlotIfExists(clusterId, key)
    if (!slot || slot.subscriptionStatus !== 'active') return 'live'

    // Priority 1: explicit error signal from API (instant, via cacheVersion bump)
    if (slot.connectionHealth === 'error') return 'error'
    if (slot.connectionHealth === 'reconnecting') return 'reconnecting'

    // Priority 2: heartbeat staleness — secondary liveness proxy, ranks BELOW
    // the typed 'needs-auth' branch (Priority 0) added above the slot-check.
    if (slot.lastHeartbeatAt &&
        Date.now() - slot.lastHeartbeatAt.getTime() > HEARTBEAT_STALE_THRESHOLD) {
      return 'stale'
    }

    return 'live'
  })

  // Backward compat: isStale derived from connectionHealth
  const isStale = computed(() => connectionHealth.value !== 'live')

  // Computed: lastError from slot (for UI tooltip)
  const lastError = computed<ErrorInfo | null>(() => {
    cache.cacheVersion
    const clusterId = routeContext.clusterId.value
    const key = slotKey.value
    if (!clusterId || !key) return null
    const slot = cache.getSlotIfExists(clusterId, key)
    return slot?.lastError ?? null
  })

  // Computed: Error
  const error = computed<string | null>(() => {
    if (discoveryStore.error) {
      return `Discovery error: ${discoveryStore.error}`
    }

    // Surface non-retryable subscription errors (e.g., PERMISSION_DENIED)
    // so ResourceView shows error UI with Retry button instead of infinite loading.
    // Retryable errors are NOT surfaced here -- they show as 'reconnecting' status dot.
    cache.cacheVersion // reactivity trigger
    const clusterId = routeContext.clusterId.value
    const key = slotKey.value
    if (clusterId && key) {
      const slot = cache.getSlotIfExists(clusterId, key)
      if (hasTerminalError(slot)) {
        return `Subscription error: ${slot!.lastError!.message}`
      }
    }

    return null
  })

  /**
   * Schedule subscription with unified timer management
   * Replaces both scheduleSubscribe() and scheduleReconnect() to prevent race conditions
   *
   * @param delay - Delay in milliseconds before subscribing
   * @param reason - Reason for subscription (for logging)
   */
  function scheduleSingleSubscribe(delay: number, reason: string): void {
    // Cancel any pending subscribe
    if (subscribeDebounceTimer) {
      clearTimeout(subscribeDebounceTimer)
      subscribeDebounceTimer = null
    }

    // Cancel any pending reconnect
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }

    console.log(`[useResourceData] Scheduling subscribe in ${delay}ms (reason: ${reason})`)

    subscribeDebounceTimer = setTimeout(() => {
      subscribeDebounceTimer = null
      if (routeContext.clusterId.value && slotKey.value) {
        subscribe()
      }
    }, delay)
  }

  /**
   * Handle stream end - trigger reconnection with exponential backoff
   */
  function handleStreamEnd(reason: 'error' | 'closed'): void {
    console.log(`[useResourceData] Stream ended: ${reason}`)
    currentUnsubscribe = null // Stream is already gone

    // Cancel any in-progress bulk sync — stream is dead, BULK_SYNC_END won't arrive
    if (currentClusterId && currentSlotKey) {
      cache.cancelBulkSync(currentClusterId, currentSlotKey)
    }

    // Guard: do NOT reconnect if slot has non-retryable error.
    // The ERROR event handler (resourceEventHandlers.ts) already set connectionHealth='error'
    // and preserved lastError. Reconnecting would be futile (same error will repeat).
    // User must click Retry (refresh()) to clear error state and resubscribe.
    if (currentClusterId && currentSlotKey) {
      const slot = cache.getSlotIfExists(currentClusterId, currentSlotKey)
      if (hasTerminalError(slot)) {
        console.log(`[useResourceData] Non-retryable error (${slot!.lastError!.code}), not reconnecting`)
        return
      }
    }

    // Record failure for circuit breaker (only on error, not clean close)
    if (reason === 'error') {
      resilience.recordFailure()
    }

    // Check circuit breaker before scheduling reconnect
    if (resilience.isCircuitOpen()) {
      console.log(`[useResourceData] Circuit breaker open, not scheduling reconnect`)
      return
    }

    // Use exponential backoff for reconnection
    const delay = resilience.getReconnectDelay()
    console.log(`[useResourceData] Reconnecting in ${delay}ms (attempt ${resilience.getReconnectAttempts()})`)
    scheduleSingleSubscribe(delay, `reconnect-${reason}`)
  }

  /**
   * Create subscription for current context
   *
   * API flags based on viewMode:
   * - typed: includeObject=true, includeTableCells=false (full K8s objects)
   * - generic: includeTableCells=true, includeObject=false (server-side cells)
   */
  function subscribe(): void {
    // Chokepoint gate. The main watch gates the eager path, but other entry
    // points reach subscribe() via scheduleSingleSubscribe (KeepAlive reactivate,
    // label/field-filter change, reconnect) — guard here so NONE can open a stream against
    // an UNVERIFIED/UNHEALTHY cluster. The main watch resubscribes when the gate reopens.
    if (!canSubscribe.value) {
      console.log('[useResourceData] Skipping subscribe - cluster not subscribable yet')
      return
    }

    // Check circuit breaker first
    if (resilience.isCircuitOpen()) {
      console.log(`[useResourceData] Circuit breaker open, skipping subscribe (resets in ${Math.ceil(resilience.getTimeToCircuitReset() / 1000)}s)`)
      return
    }

    const clusterId = routeContext.clusterId.value
    const key = slotKey.value
    const rt = routeContext.resourceType.value

    // Need all context
    if (!clusterId || !key || !rt) {
      console.log('[useResourceData] Cannot subscribe - missing context', { clusterId, key, rt })
      return
    }

    // Already subscribed to this exact slot
    if (currentClusterId === clusterId && currentSlotKey === key && currentUnsubscribe) {
      const slot = cache.getSlotIfExists(clusterId, key)
      if (slot?.subscriptionStatus === 'active') {
        console.log(`[useResourceData] Already subscribed to ${clusterId}/${key}`)
        return
      }
    }

    // Increment generation for this new subscription
    const gen = ++subscriptionGeneration

    // Report to debug store
    if (import.meta.env.DEV) {
      getDebugStore()?.reportSubscribe(key, gen, 'resourceData', clusterId)
    }

    // Reset reconnect attempts and failure counter on new subscription
    // This happens when we successfully establish a new subscription
    resilience.resetReconnectAttempts()
    resilience.recordSuccess()

    // Get view config - all resources use cells-based views
    const config = viewConfig.value
    const includeTableCells = true
    const includeObject = false

    console.log(`[useResourceData] Subscribing gen=${gen} to ${clusterId}/${key}`)

    // Get event handler from config (always genericCells for cells-based views)
    const eventHandler = getEventHandlerByType(config.eventHandler)

    // Get current label selector for server-side filtering
    // IMPORTANT: Use immediate labelSelector, NOT debouncedLabelSelector
    // Reason: SUBSCRIBE_DEBOUNCE (200ms) < refDebounced (300ms) - race condition
    const labelSelector = labelFilterStore.labelSelector

    // Get current field selector for server-side field filtering
    // IMPORTANT: Use immediate fieldSelector, NOT debouncedFieldSelector (same race reason)
    const fieldSelector = fieldFilterStore.fieldSelector

    // Create subscription with appropriate flags
    // IMPORTANT: Always subscribe to all namespaces (empty string)
    // Namespace filtering is done in UI, not at subscription level
    subscriptionStartedAt = Date.now()
    currentUnsubscribe = client.watchResources(
      {
        clusterId,
        namespace: '', // Always all namespaces
        resourceType: rt,
        labelSelector,
        fieldSelector,
        includeTableCells,
        includeObject,
        // bulkSyncIntervalMin unset: Scout repairs the stream itself
      },
      (event: ResourceEvent) => {
        // Ignore stale events from old subscriptions
        if (gen !== subscriptionGeneration) {
          // Report stale event to debug store
          if (import.meta.env.DEV) {
            getDebugStore()?.reportStaleEvent(key, gen, subscriptionGeneration)
          }
          return
        }
        eventHandler(clusterId, key, event)
      },
      // Auto-reconnect when stream ends
      handleStreamEnd
    )

    // Reset heartbeat and connection health for new subscription
    const slot = cache.getSlotIfExists(clusterId, key)
    if (slot) {
      slot.lastHeartbeatAt = null
      slot.connectionHealth = 'live'
      slot.lastError = null
      slot.reconnectingSince = null
    }

    // Register with cache. A slot of another cluster/key still held is handed
    // back; the same slot just gets the new handle.
    cache.setSlotSubscription(clusterId, key, currentUnsubscribe)
    if (heldSlot && (heldSlot.clusterId !== clusterId || heldSlot.key !== key)) releaseHeldSlot()
    heldSlot = { clusterId, key, handle: currentUnsubscribe }
    paused.value = false

    // Start staleness check interval
    staleness.startStalenessCheck()

    // Track which label selector is active in this subscription
    currentLabelSelector = labelSelector

    // Track which field selector is active in this subscription
    currentFieldSelector = fieldSelector

    currentClusterId = clusterId
    currentSlotKey = key
  }

  /**
   * Force refresh (Retry) - clear data and resubscribe. Without a slot — the
   * type is not in discovery, or discovery failed — read discovery again: a
   * type it lists now gets its slot, and the main watch subscribes.
   */
  function refresh(): void {
    const clusterId = routeContext.clusterId.value
    const key = slotKey.value

    if (!clusterId) return
    if (!key) {
      discoveryStore.retryNow()
      return
    }

    // Gate closed: nothing could resubscribe, and clearing would wipe the data
    // the paused view keeps showing (Retry while paused)
    if (!canSubscribe.value) return

    console.log(`[useResourceData] Force refresh ${clusterId}/${key}`)

    // Clear current subscription
    unsubscribe()

    // Clear slot data
    cache.forceRefreshSlot(clusterId, key)

    // Resubscribe
    subscribe()
  }

  /**
   * Reopen the stream keeping the slot's data — the heartbeat watchdog's path,
   * e.g. after the laptop slept. The new stream's bulk sync fills a
   * shadow buffer and swaps it in at BULK_SYNC_END, so the rows stay on screen
   * and objects deleted meanwhile drop out then; refresh() would blank the
   * list until the sync ends. Gate closed: nothing could resubscribe.
   */
  function reconnect(): void {
    const clusterId = routeContext.clusterId.value
    const key = slotKey.value

    if (!clusterId || !key || !canSubscribe.value) return

    console.log(`[useResourceData] Reconnecting ${clusterId}/${key}, data kept`)
    unsubscribe()
    subscribe()
  }

  /**
   * Close the current stream, cancel pending timers and stop the heartbeat
   * watchdog. The slot stays held: a view paused by a closed gate ("data may be
   * stale") or between a filter change and its resubscribe keeps showing
   * its data. Leaving the slot is releaseHeldSlot(); refresh() clears it.
   */
  function unsubscribe(): void {
    // Mark for zombie detection before cleanup
    if (import.meta.env.DEV && currentSlotKey) {
      getDebugStore()?.markForUnsubscribe(currentSlotKey)
    }

    // Invalidate current subscription BEFORE cleanup
    // This ensures any in-flight events are ignored
    subscriptionGeneration++

    // Cancel any pending subscription
    if (subscribeDebounceTimer) {
      clearTimeout(subscribeDebounceTimer)
      subscribeDebounceTimer = null
    }

    // Cancel any pending reconnect
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }

    // Stop the heartbeat watchdog also when the stream had already ended: on a
    // held slot ('active' without a stream) it would reopen the stream behind
    // the pause's back. subscribe() restarts it.
    staleness.stopStalenessCheck()

    if (currentUnsubscribe) {
      console.log(`[useResourceData] Unsubscribing from ${currentClusterId}/${currentSlotKey}`)
      currentUnsubscribe()
      currentUnsubscribe = null

      // Cancel any in-progress bulk sync to prevent "zombie" state
      // (isBulkSyncing=true with no BULK_SYNC_END coming)
      if (currentClusterId && currentSlotKey) {
        cache.cancelBulkSync(currentClusterId, currentSlotKey)
      }

      // Confirm successful unsubscribe
      if (import.meta.env.DEV && currentSlotKey) {
        getDebugStore()?.confirmUnsubscribe(currentSlotKey)
      }
    }
    currentClusterId = null
    currentSlotKey = null
    currentLabelSelector = ''
    currentFieldSelector = ''
  }

  /**
   * Hand the held slot back to the cache — the view left it: unmounted,
   * or moved to another resource type or cluster. Works after the stream had
   * already ended too: otherwise the slot stayed 'active' with a dead handle
   * and LRU never evicted it.
   */
  function releaseHeldSlot(): void {
    if (!heldSlot) return
    cache.releaseSlotSubscription(heldSlot.clusterId, heldSlot.key, heldSlot.handle)
    heldSlot = null
    paused.value = false
  }

  /**
   * Gate closed (sign-in needed, unreachable): hold the slot this view shows
   * even without a stream, so its cached data stays until the gate opens or
   * the view leaves — also a slot the view enters only
   * now, e.g. one Cluster Dashboard just released. A placeholder handle claims it
   * in the cache (cancelling a pending drop); the next real subscription
   * replaces it. No slot yet: nothing to keep.
   */
  function holdSlotWhilePaused(clusterId: string, key: string): void {
    if (heldSlot?.clusterId === clusterId && heldSlot.key === key) return
    if (!cache.getSlotIfExists(clusterId, key)) return
    const placeholder = () => {}
    cache.setSlotSubscription(clusterId, key, placeholder)
    heldSlot = { clusterId, key, handle: placeholder }
  }

  // Resubscribe when label filter changes (debounced)
  // NOTE: Use getter function to access .value from the ref
  watch(
    () => labelFilterStore.debouncedLabelSelector,
    (newSelector) => {
      // GUARD: Don't resubscribe in background when component is deactivated
      if (!toValue(active)) return

      // CRITICAL: Compare with currentLabelSelector, NOT oldSelector!
      // Reason: after resourceType change, subscribe() already uses '', debounced catches up later
      if (newSelector === currentLabelSelector) return
      if (!currentUnsubscribe) return  // Not subscribed yet

      console.log(`[useResourceData] Label filter changed: "${currentLabelSelector}" -> "${newSelector}"`)
      // IMPORTANT: Need unsubscribe() before scheduleSingleSubscribe()!
      // Reason: subscribe() has early return for "Already subscribed to this exact slot"
      // Without unsubscribe(), new labelSelector won't be applied
      unsubscribe()
      scheduleSingleSubscribe(0, 'label-filter-change')
    }
  )

  // Resubscribe when field filter changes (debounced)
  watch(
    () => fieldFilterStore.debouncedFieldSelector,
    (newSelector) => {
      // GUARD: Don't resubscribe in background when component is deactivated
      if (!toValue(active)) return

      // CRITICAL: Compare with currentFieldSelector, NOT oldSelector!
      if (newSelector === currentFieldSelector) return
      if (!currentUnsubscribe) return  // Not subscribed yet

      console.log(`[useResourceData] Field filter changed: "${currentFieldSelector}" -> "${newSelector}"`)
      unsubscribe()
      scheduleSingleSubscribe(0, 'field-filter-change')
    }
  )

  // Watch for context changes and manage subscription
  // Watch slotKey, clusterId, AND isDiscoveryReady:
  // - slotKey alone doesn't change when switching between clusters with same resource type
  // - isDiscoveryReady changes async after cluster switch, need to trigger subscription
  watch(
    [slotKey, () => routeContext.clusterId.value, isDiscoveryReady, canSubscribe],
    ([key, clusterId, discoveryReady, gateOpen], [oldKey, oldClusterId, , oldGateOpen]) => {
      const resourceType = routeContext.resourceType.value

      // IMPORTANT: Always cleanup when key OR cluster changes
      // This prevents goroutine leaks when switching views or clusters.
      // Also tear down when the cluster leaves the subscribable state
      // (canSubscribe true→false) with the same key/cluster — keyChanged/clusterChanged
      // wouldn't fire on a pure status flip, leaving an idle stream open to wait the 70s timer.
      const keyChanged = key !== oldKey
      const clusterChanged = clusterId !== oldClusterId
      const gateClosed = oldGateOpen && !gateOpen

      if (keyChanged || clusterChanged || key !== currentSlotKey || gateClosed) {
        unsubscribe()
      }
      // Leaving the slot (another key or cluster, or no list at all) hands it
      // back; a gate close only pauses — the dimmed view keeps its data
      if (heldSlot && (heldSlot.key !== key || heldSlot.clusterId !== clusterId)) {
        releaseHeldSlot()
      }
      if (!gateOpen && clusterId && key) holdSlotWhilePaused(clusterId, key)
      paused.value = !gateOpen && heldSlot !== null

      // Only subscribe when we have full context AND the cluster is subscribable
      if (!clusterId || !resourceType || !discoveryReady || !key || !gateOpen) {
        return
      }

      // Use debounced subscribe to give backend time to cleanup
      scheduleSingleSubscribe(SUBSCRIBE_DEBOUNCE, 'watch-trigger')
    },
    { immediate: true }
  )

  // NOTE: The main watch above is intentionally NOT guarded by `active`.
  // In the primary scenario (table → detail → back), route params don't change → watch doesn't fire.
  // If route changes while deactivated, unsubscribe() fires, the active watcher clears pending timers,
  // and reactivation path handles re-subscription via !currentUnsubscribe check.

  // Watch active state for KeepAlive lifecycle management
  watch(() => toValue(active), (isActive) => {
    if (!isActive) {
      // Component deactivated - pause background work
      if (import.meta.env.DEV) console.log('[useResourceData] Component deactivated - pausing background work')

      // Clear pending timers to prevent orphaned subscriptions
      if (subscribeDebounceTimer) {
        clearTimeout(subscribeDebounceTimer)
        subscribeDebounceTimer = null
      }
      if (reconnectTimer) {
        clearTimeout(reconnectTimer)
        reconnectTimer = null
      }

      // Stop staleness check interval (no need to monitor while hidden)
      staleness.stopStalenessCheck()
    } else {
      // Component reactivated - resume work
      if (import.meta.env.DEV) console.log('[useResourceData] Component reactivated - resuming work')

      // Restart staleness check — not while the gate is closed: the slot is
      // held without a stream and the watchdog would wipe it
      if (canSubscribe.value) staleness.startStalenessCheck()

      // Check if we need to resubscribe (e.g., after cache eviction)
      if (!currentUnsubscribe) {
        const clusterId = routeContext.clusterId.value
        const key = slotKey.value
        const resourceType = routeContext.resourceType.value
        if (clusterId && resourceType && key) {
          scheduleSingleSubscribe(0, 'reactivate')
        }
      }
    }
  })

  // Cleanup on unmount - critical for proper subscription lifecycle
  onUnmounted(() => {
    console.log(`[useResourceData] Unmounting component`)
    staleness.stopStalenessCheck() // Defensive: ensures cleanup even if currentUnsubscribe was null
    unsubscribe()
    releaseHeldSlot()
  })

  return {
    data,
    status,
    lastUpdate,
    isLoading,
    isUpdating,
    isStreaming,
    isStale,
    connectionHealth,
    degradedSummary,
    lastError,
    refresh,
    slotKey,
    viewConfig,
    viewMode,
    gvr,
    isNamespaced,
    isDiscoveryReady,
    discoveryHasTypes,
    typeNotServed,
    error,
  }
}
