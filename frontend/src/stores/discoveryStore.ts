/**
 * DiscoveryStore - Pinia store for Kubernetes API Discovery data
 *
 * Provides:
 * - Real-time API resource information from Scout Discovery API
 * - Cluster switching with automatic data invalidation
 * - Auto-retry with exponential backoff on errors
 * - Auto-reconnect when stream ends or network restores
 * - Getters for GVR, namespaced flag, and resource lookup
 *
 * Key Format:
 * - Core API (group=''): just resource name (e.g., 'pods', 'services')
 * - Non-core API: 'group.resource' (e.g., 'apps.deployments', 'cert-manager.io.certificates')
 *
 * Usage:
 *   const discovery = useDiscoveryStore()
 *   discovery.subscribeToCluster(clusterId)
 *   const gvr = discovery.getGVR('pods')
 *   const gvr = discovery.getGVR('apps.deployments')
 *
 * A cluster the live catalog does not hold (hidden by the visibility
 * policy or gone) is parked instead of reconnected every second; the stream
 * resumes when the cluster returns to the catalog. The catalog check is wired
 * in by useCatalogMembership (setCatalogCheck) rather than imported, so this
 * store does not create clustersStore — and its listeners — on its own.
 */
import { defineStore } from 'pinia'
import { ref, computed, shallowRef, watch } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { ApiResource, ApiDiscoverySnapshot } from '@/services/adapters/types'
import { useSubscriptionDebugStore } from '@/stores/subscriptionDebugStore'

// Retry configuration - exponential backoff
const RETRY_DELAYS = [1000, 2000, 5000, 10000, 30000] // ms

export type DiscoveryStatus = 'idle' | 'loading' | 'ready' | 'error'

/** The catalog as useCatalogMembership sees it (clustersStore). */
export interface CatalogCheck {
  isLive: () => boolean
  holds: (clusterId: string) => boolean
}

// ResourceIdentifier for GVR lookup
export interface ResourceIdentifier {
  group: string      // '' for core, 'apps', 'batch', etc
  version: string    // 'v1', 'v1beta1'
  resource: string   // 'pods', 'deployments' (plural)
}

/**
 * Build unique resource key from group and name
 * Core API: just name (e.g., 'pods')
 * Non-core: group.name (e.g., 'apps.deployments')
 */
export function buildResourceKey(group: string, name: string): string {
  return group ? `${group}.${name}` : name
}

/**
 * Parse resource key back to group and name
 */
export function parseResourceKey(key: string): { group: string; name: string } {
  // Core API resources don't have dots in their names
  // Non-core format: group.resource (e.g., 'apps.deployments', 'cert-manager.io.certificates')
  const lastDotIndex = key.lastIndexOf('.')
  if (lastDotIndex === -1) {
    return { group: '', name: key }
  }
  return {
    group: key.substring(0, lastDotIndex),
    name: key.substring(lastDotIndex + 1),
  }
}

export const useDiscoveryStore = defineStore('discovery', () => {
  const client = useScoutClient()

  // State
  const status = ref<DiscoveryStatus>('idle')
  const resources = ref<Map<string, ApiResource>>(new Map())
  const error = ref<string | null>(null)
  const currentClusterId = ref<string | null>(null)
  const updatedAt = ref<string | null>(null)

  // Track resource names that have collisions (same name, different groups)
  // Used for UI to show group disambiguation
  const nameCollisions = ref<Set<string>>(new Set())

  // GVR cache - memoize to avoid creating new objects on every getGVR call
  // Invalidated when resources map changes
  let gvrCache = new Map<string, ResourceIdentifier>()

  // Retry state
  const retryCount = ref(0)
  const retryCountdown = ref(0) // seconds until next retry

  // Subscription management
  // Generation counter survives HMR (ref), used to ignore stale callbacks
  const subscriptionGeneration = ref(0)
  let unsubscribe: (() => void) | null = null
  let retryTimeout: ReturnType<typeof setTimeout> | null = null
  let countdownInterval: ReturnType<typeof setInterval> | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null

  // Reconnects held back while the live catalog lacks the cluster.
  // Unset (tests, early boot): discovery behaves as before.
  const catalog = shallowRef<CatalogCheck | null>(null)
  // A ref, so the resume watch also fires when parking happens after the
  // cluster is already back (both within one tick).
  const parked = ref(false)

  /** Wired by useCatalogMembership with the clustersStore view of the catalog. */
  function setCatalogCheck(check: CatalogCheck): void {
    catalog.value = check
  }

  /** The catalog is live and does not hold the cluster: hidden by visibility or gone. */
  function absentFromCatalog(clusterId: string): boolean {
    const check = catalog.value
    return !!check && check.isLive() && !check.holds(clusterId)
  }

  /**
   * Resume only once the catalog holds the cluster again — not merely when it
   * stops being live (a reconnecting or failed catalog says nothing new).
   */
  function backInCatalog(clusterId: string): boolean {
    return catalog.value?.holds(clusterId) ?? true
  }

  // Heartbeat for zombie stream detection
  let lastEventTime = Date.now()
  let heartbeatInterval: ReturnType<typeof setInterval> | null = null
  const HEARTBEAT_CHECK_INTERVAL = 30_000  // Check every 30s
  const HEARTBEAT_TIMEOUT = 60_000         // Reconnect if no events for 60s

  // Freshness window for the recover no-op guard. Matched to
  // HEARTBEAT_TIMEOUT, and 2× the observed heartbeat cadence (one every ~31s
  // on the discovery stream), so a healthy stream never falls out of it.
  const RECOVER_GUARD_MS = 60_000

  // Computed
  const isReady = computed(() => status.value === 'ready')
  const isLoading = computed(() => status.value === 'loading')
  const resourceCount = computed(() => resources.value.size)
  const resourceList = computed(() => Array.from(resources.value.values()))

  /**
   * Start heartbeat to detect zombie streams
   */
  function startHeartbeat(): void {
    stopHeartbeat()
    lastEventTime = Date.now()
    heartbeatInterval = setInterval(() => {
      const silentDuration = Date.now() - lastEventTime
      // FIX #3: removed `&& status.value === 'ready'` guard.
      // Heartbeat must trigger reconnect even when status is 'loading' --
      // otherwise a hang during initial subscription is never detected.
      // Safe: lastEventTime is reset to Date.now() in startHeartbeat(),
      // which is called from doSubscribe(), so the HEARTBEAT_TIMEOUT
      // always counts from subscription start -- no false reconnects on healthy clusters.
      if (silentDuration > HEARTBEAT_TIMEOUT) {
        console.warn(`[DiscoveryStore] No events for ${silentDuration}ms, reconnecting...`)
        stopHeartbeat()
        scheduleReconnect()
      }
    }, HEARTBEAT_CHECK_INTERVAL)
  }

  /**
   * Stop heartbeat interval
   */
  function stopHeartbeat(): void {
    if (heartbeatInterval) {
      clearInterval(heartbeatInterval)
      heartbeatInterval = null
    }
  }

  /**
   * The single chokepoint for releasing the discovery stream.
   *
   * Synchronous on purpose. It used to be `await Promise.resolve(unsubscribe())`
   * with a comment claiming the await ensured the backend stopped first. It did
   * not: the handle is typed `() => void` in the adapter contract and both
   * implementations swallow the Stop promise internally, so the await resolved
   * `undefined` — it bought one microtask and no ordering whatsoever. What that
   * microtask did buy was a scheduler yield between reading and writing
   * `unsubscribe`, which let two concurrent callers each blind-write the field
   * and strand a live stream with no reference to it (2 orphans in 1169 cycles
   * over 26h in production).
   *
   * Nor is the ordering needed. Stop targets one subscription by UUID
   * (backend/discovery.go), so overlapping Stop(old)/Watch(new) is safe by
   * construction — pinned by TestRapidStopWatchCyclesNoEventDrop.
   *
   * Do not reintroduce the await.
   */
  function stopCurrentStream(): void {
    if (!unsubscribe) return
    try {
      unsubscribe()
    } catch (e) {
      console.warn('[DiscoveryStore] Error during unsubscribe:', e)
    }
    unsubscribe = null
  }

  /**
   * Reset retry state and cancel reconnect timer
   */
  function resetRetry(): void {
    retryCount.value = 0
    retryCountdown.value = 0
    if (retryTimeout) {
      clearTimeout(retryTimeout)
      retryTimeout = null
    }
    if (countdownInterval) {
      clearInterval(countdownInterval)
      countdownInterval = null
    }
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
  }

  /**
   * Park instead of (re)connecting when the live catalog lacks the cluster:
   * every attempt would end in NotFound (or, in embedded Scout, open a
   * discovery cache for a context that is gone); the watch below resumes on
   * ADDED. Checked both when a reconnect or retry is scheduled and when it
   * fires — Scout ends the stream a moment before it sends REMOVED, so the
   * first check alone still sees the cluster. The heartbeat path arrives with
   * its stream open: close it.
   */
  function parkIfAbsent(clusterId: string): boolean {
    if (!absentFromCatalog(clusterId)) return false
    console.log(`[DiscoveryStore] Cluster ${clusterId} is not in the catalog, not reconnecting`)
    stopHeartbeat()
    stopCurrentStream()
    parked.value = true
    return true
  }

  /**
   * Schedule quick reconnection after stream ends
   */
  function scheduleReconnect(): void {
    if (reconnectTimer || !currentClusterId.value) return // Already scheduled or no cluster
    if (parkIfAbsent(currentClusterId.value)) return
    console.log('[DiscoveryStore] Scheduling reconnect in 1s...')
    const clusterId = currentClusterId.value
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null
      if (currentClusterId.value === clusterId && !parkIfAbsent(clusterId)) {
        doSubscribe(clusterId)
      }
    }, 1000)
  }

  /**
   * Handle stream end — trigger reconnection.
   *
   * Takes the generation of the subscription it belongs to. Two
   * things went wrong without it:
   *
   *   1. The callback used to be passed bare, so a late end-notification from
   *      an already-replaced stream nulled the CURRENT handle. Nothing else
   *      holds that reference, so the live stream ran to process exit.
   *   2. `unsubscribe = null` without calling it. 'closed' can come from the
   *      adapter's 70s client-side activity timeout, which is a local silence
   *      verdict, not proof the backend stream ended — dropping the handle
   *      there orphans a stream that is still very much alive.
   *
   * Same shape as useDetailEvents' stale-stream guard.
   */
  function handleStreamEnd(gen: number, reason: 'error' | 'closed'): void {
    if (gen !== subscriptionGeneration.value) {
      console.log(`[DiscoveryStore] Ignoring stream end from stale gen=${gen}, current=${subscriptionGeneration.value}`)
      return
    }
    console.log(`[DiscoveryStore] Stream ended: ${reason}`)
    stopHeartbeat()
    stopCurrentStream()
    scheduleReconnect()
  }

  /**
   * Set up listener for network restoration events
   */
  function setupNetworkListener(): void {
    window.addEventListener('vorp:network-restored', () => {
      if (currentClusterId.value) {
        console.log('[DiscoveryStore] Network restored, reconnecting...')
        scheduleReconnect()
      }
    })
  }

  /**
   * Set up listener for connection-recovery events — OS wake (reason 'wake',
   * desktop only), window restored after a long background spell
   * (reason 'visible', both transports) and changed user groups
   * (reason 'identity', from an extension only; never guarded — a live
   * stream was opened under the old groups). Resets retry state and
   * immediately re-subscribes to the current cluster.
   *
   * This used to be two listeners with byte-identical bodies, one
   * per event. They are one recovery, so they are now one listener. No
   * isWailsMode gate: the producer emits 'wake' only under Wails, and gating
   * here would have swallowed 'visible' in gRPC-Web.
   */
  function setupRecoverListener(): void {
    window.addEventListener('vorp:connection-recover', (e) => {
      const reason = (e as CustomEvent).detail?.reason ?? 'unknown'
      if (currentClusterId.value) {
        // No-op guard, 'visible' only; see the clustersStore
        // handler for why 'wake' is never guarded. Same invariant here: a
        // pending retry implies either `unsubscribe === null` or a watchdog
        // trip, and the watchdog trips precisely when the freshness check below
        // would fail.
        const silentFor = Date.now() - lastEventTime
        if (reason === 'visible' && unsubscribe && silentFor < RECOVER_GUARD_MS) {
          console.log(
            `[DiscoveryStore] Connection recover (${reason}) — stream alive ${silentFor}ms ago, no-op`
          )
          return
        }

        console.log(`[DiscoveryStore] Connection recover (${reason}), reconnecting...`)
        stopHeartbeat()
        resetRetry()
        doSubscribe(currentClusterId.value)
      }
    })
  }

  // Set up listeners on store creation
  setupNetworkListener()
  setupRecoverListener()

  // A parked cluster that is back in the catalog reconnects at once.
  watch(
    () => parked.value && currentClusterId.value !== null && backInCatalog(currentClusterId.value),
    (resume) => {
      if (!resume || !currentClusterId.value) return
      console.log(`[DiscoveryStore] Cluster ${currentClusterId.value} is back in the catalog, reconnecting`)
      doSubscribe(currentClusterId.value)
    },
  )

  /**
   * Schedule retry with exponential backoff
   */
  function scheduleRetry(clusterId: string): void {
    // Cancel any existing retry
    if (retryTimeout) clearTimeout(retryTimeout)
    if (countdownInterval) clearInterval(countdownInterval)
    retryTimeout = null
    countdownInterval = null
    if (parkIfAbsent(clusterId)) return

    const delay = RETRY_DELAYS[Math.min(retryCount.value, RETRY_DELAYS.length - 1)]
    retryCount.value++

    console.log(`[DiscoveryStore] Scheduling retry ${retryCount.value} in ${delay}ms for cluster ${clusterId}`)

    // Start countdown for UI
    retryCountdown.value = Math.ceil(delay / 1000)
    countdownInterval = setInterval(() => {
      retryCountdown.value = Math.max(0, retryCountdown.value - 1)
    }, 1000)

    retryTimeout = setTimeout(() => {
      // Clear countdown
      if (countdownInterval) {
        clearInterval(countdownInterval)
        countdownInterval = null
      }
      retryCountdown.value = 0

      // Only retry if still subscribed to same cluster, and it is still in the catalog
      if (currentClusterId.value === clusterId && !parkIfAbsent(clusterId)) {
        console.log(`[DiscoveryStore] Retrying subscription for cluster ${clusterId}`)
        doSubscribe(clusterId)
      }
    }, delay)
  }

  /**
   * Handle snapshot from Discovery API
   */
  function handleSnapshot(snapshot: ApiDiscoverySnapshot): void {
    // Reset heartbeat timer on ANY snapshot (including heartbeat)
    lastEventTime = Date.now()

    // Report event to debug store
    if (import.meta.env.DEV) {
      const eventType = snapshot.isHeartbeat ? 'HEARTBEAT' : 'SNAPSHOT'
      const details = snapshot.isHeartbeat
        ? 'heartbeat'
        : `${snapshot.resourceCount} resources`
      useSubscriptionDebugStore().reportEvent(
        `discovery:${snapshot.clusterId}`,
        eventType,
        details,
        subscriptionGeneration.value,
        snapshot.clusterId
      )
    }

    // CRITICAL: Heartbeat snapshot has empty resources - DO NOT process as data!
    // Processing it would wipe all discovery data every 30s
    if (snapshot.isHeartbeat) {
      console.log(`[DiscoveryStore] Heartbeat received for cluster ${snapshot.clusterId}`)
      return
    }

    // Check for error in snapshot
    if (snapshot.errorInfo) {
      console.error('[DiscoveryStore] Error in snapshot:', snapshot.errorInfo.message)
      error.value = snapshot.errorInfo.message
      status.value = 'error'
      scheduleRetry(snapshot.clusterId)
      return
    }

    // Success - update state
    // Key format: group.resource (or just resource for core API)
    // All resources are stored, no collisions lost
    const map = new Map<string, ApiResource>()
    const nameCount = new Map<string, number>() // Track name occurrences for collision detection

    for (const resource of snapshot.resources) {
      const key = buildResourceKey(resource.group, resource.name)
      map.set(key, resource)

      // Track name occurrences
      const count = nameCount.get(resource.name) ?? 0
      nameCount.set(resource.name, count + 1)
    }

    // Build collision set (names that appear more than once)
    const collisions = new Set<string>()
    for (const [name, count] of nameCount) {
      if (count > 1) {
        collisions.add(name)
      }
    }

    resources.value = map
    nameCollisions.value = collisions
    updatedAt.value = snapshot.updatedAt ?? null
    status.value = 'ready'
    error.value = null

    // Invalidate GVR cache when resources change
    gvrCache = new Map<string, ResourceIdentifier>()

    // Reset retry on success (heartbeat started in doSubscribe, just reset timestamp here)
    resetRetry()

    console.log(`[DiscoveryStore] Received snapshot: ${snapshot.resourceCount} resources, ${collisions.size} name collisions for cluster ${snapshot.clusterId}`)
  }

  /**
   * Internal subscribe implementation
   * Uses generation counter to ignore stale callbacks after HMR
   *
   * Synchronous from teardown to handle assignment. Five callers
   * invoke this fire-and-forget (scheduleReconnect, scheduleRetry, the recover
   * listener, retryNow, subscribeToCluster); with no yield point between them
   * they cannot interleave, so the field can no longer be blind-written by a
   * caller that resumed late. See stopCurrentStream for why the previous await
   * was both useless and harmful.
   */
  function doSubscribe(clusterId: string): void {
    // No-op when reached from subscribeToCluster, which already released the
    // stream; load-bearing for the timer and recover entry points.
    stopCurrentStream()
    parked.value = false

    const gen = ++subscriptionGeneration.value
    console.log(`[DiscoveryStore] Starting subscription gen=${gen} for cluster ${clusterId}`)
    // Do NOT flip to 'loading' on revalidate when we already have
    // a ready snapshot for the same cluster. A transient ready→loading→ready
    // cycle causes <ResourceTable v-else> in ResourceView to unmount/remount,
    // destroying local state (sort column, focused row, selection) in
    // useResourceTableData and useTableSelection composables.
    // Symmetric with the same-cluster no-op guard in subscribeToCluster (below).
    // NOTE: on a cluster switch, subscribeToCluster's reset block (Part B) sets
    // status='loading' BEFORE assigning currentClusterId, so the guard below
    // correctly evaluates to false for a switch even though currentClusterId
    // has just been updated to the new clusterId.
    const isSameClusterRevalidate =
      status.value === 'ready' && currentClusterId.value === clusterId
    if (!isSameClusterRevalidate) {
      status.value = 'loading'
    }
    error.value = null

    // Report to debug store
    if (import.meta.env.DEV) {
      useSubscriptionDebugStore().reportSubscribe(`discovery:${clusterId}`, gen, 'discovery', clusterId)
    }

    unsubscribe = client.watchKubernetesApiDiscovery(
      { clusterId },
      (snapshot) => {
        // Ignore stale callbacks from previous subscriptions (e.g., after HMR)
        if (subscriptionGeneration.value !== gen) {
          console.log(`[DiscoveryStore] Ignoring stale snapshot gen=${gen}, current=${subscriptionGeneration.value}`)
          return
        }
        handleSnapshot(snapshot)
      },
      // Bind the generation. A bare reference let a late
      // end-notification from a superseded stream null the current handle.
      (reason) => handleStreamEnd(gen, reason)
    )

    // Start heartbeat after subscription (reset on each doSubscribe)
    startHeartbeat()
  }

  /**
   * Subscribe to Discovery API for a cluster
   *
   * Handles cluster switching:
   * - If same cluster and ready/loading: no-op (prevents HMR duplication)
   * - If different cluster: unsubscribe old, invalidate data, subscribe new
   */
  async function subscribeToCluster(clusterId: string): Promise<void> {
    // If same cluster and already ready or loading, do nothing
    // This prevents duplicate subscriptions on HMR when closure variables are lost
    if (currentClusterId.value === clusterId &&
        (status.value === 'ready' || status.value === 'loading')) {
      console.log(`[DiscoveryStore] Already subscribed/subscribing to cluster ${clusterId}`)
      return
    }

    // Synchronous, same reasoning as stopCurrentStream. This was
    // the second window of the same shape; both are gone.
    if (unsubscribe) {
      console.log(`[DiscoveryStore] Unsubscribing from previous cluster ${currentClusterId.value}`)
      stopCurrentStream()
    }

    // Reset state
    resetRetry()
    resources.value = new Map()
    error.value = null
    // Reset status to 'loading' on cluster switch BEFORE updating
    // currentClusterId. Without this, the same-cluster-revalidate guard in
    // doSubscribe would falsely trigger for a real cluster switch, because
    // currentClusterId is assigned the new clusterId on the next line. The
    // same-cluster early-return in doSubscribe means this block is never
    // reached for the no-op revalidate path, so the unconditional assignment
    // here is safe.
    status.value = 'loading'
    currentClusterId.value = clusterId

    // Subscribe to new cluster. doSubscribe is synchronous; the
    // signature stays async because callers await it (App.vue, tests).
    doSubscribe(clusterId)
  }

  /**
   * Unsubscribe from current cluster
   */
  function unsubscribeFromCluster(): void {
    console.log(`[DiscoveryStore] Unsubscribing from cluster ${currentClusterId.value}`)

    // Confirm unsubscribe to debug store
    if (import.meta.env.DEV && currentClusterId.value) {
      useSubscriptionDebugStore().confirmUnsubscribe(`discovery:${currentClusterId.value}`)
    }

    stopHeartbeat()  // Stop heartbeat on unsubscribe
    stopCurrentStream()
    parked.value = false

    resetRetry()
    status.value = 'idle'
    resources.value = new Map()
    nameCollisions.value = new Set()
    gvrCache = new Map<string, ResourceIdentifier>()
    currentClusterId.value = null
    error.value = null
    updatedAt.value = null
  }

  /**
   * Manual retry (skip countdown)
   */
  function retryNow(): void {
    if (!currentClusterId.value) return

    console.log('[DiscoveryStore] Manual retry requested')
    resetRetry()
    doSubscribe(currentClusterId.value)
  }

  // Getters

  /**
   * Resolve resource type to actual key in resources map
   * Supports both:
   * - Full key format: 'apps.deployments', 'cert-manager.io.certificates'
   * - Simple name format: 'deployments', 'pods' (backward compatibility with routes)
   *
   * For simple names, returns first matching resource (arbitrary for collisions).
   * Returns null if not found.
   */
  function resolveResourceKey(resourceType: string): string | null {
    // Try direct key lookup first
    if (resources.value.has(resourceType)) {
      return resourceType
    }

    // Fallback: search by simple name (for backward compatibility)
    // This handles routes that use 'deployments' instead of 'apps.deployments'
    for (const [key, resource] of resources.value) {
      if (resource.name === resourceType) {
        return key
      }
    }

    return null
  }

  /**
   * The kind an address names for the create page, which must not guess:
   * a full key is that kind; a bare plural is the one group serving it, or
   * every candidate when several do (CRDs: Istio's and Gateway API's
   * gateways) — resolveResourceKey would take the first. Read from the
   * current resources, so it never holds another cluster's names.
   */
  function resolveCreateKey(resourceType: string): ApiResource | { ambiguous: ApiResource[] } | null {
    const direct = resources.value.get(resourceType)
    if (direct) return direct
    const candidates = [...resources.value.values()].filter(resource => resource.name === resourceType)
    if (candidates.length === 0) return null
    return candidates.length === 1 ? candidates[0] : { ambiguous: candidates }
  }

  /**
   * Get GVR (Group, Version, Resource) for a resource type
   * Returns memoized object to avoid creating new references on every call
   *
   * Accepts both full key ('apps.deployments') and simple name ('deployments')
   */
  function getGVR(resourceType: string): ResourceIdentifier | null {
    // Read the map before the memo: a computed over getGVR must depend on it
    // even on a cache hit, or it misses the snapshot that removes the type
    // (a list page re-entered through KeepAlive kept a removed CRD's slot)
    const current = resources.value
    const cached = gvrCache.get(resourceType)
    if (cached) return cached

    // Resolve to actual key
    const key = resolveResourceKey(resourceType)
    if (!key) return null

    const resource = current.get(key)
    if (!resource) return null

    // Create and cache GVR (cache by input, not resolved key)
    const gvr: ResourceIdentifier = {
      group: resource.group,
      version: resource.version,
      resource: resource.name,
    }
    gvrCache.set(resourceType, gvr)
    return gvr
  }

  /**
   * Get full resource info by type name
   * Accepts both full key ('apps.deployments') and simple name ('deployments')
   */
  function getResource(resourceType: string): ApiResource | null {
    const key = resolveResourceKey(resourceType)
    if (!key) return null
    return resources.value.get(key) ?? null
  }

  /**
   * Check if resource type is namespaced
   * Returns true by default if resource not found (safer assumption)
   * Accepts both full key ('apps.deployments') and simple name ('deployments')
   */
  function isNamespaced(resourceType: string): boolean {
    const key = resolveResourceKey(resourceType)
    if (!key) {
      console.warn(`[DiscoveryStore] isNamespaced: resource "${resourceType}" not found, defaulting to true`)
      return true // Default to namespaced if not found
    }
    const resource = resources.value.get(key)
    const result = resource?.namespaced ?? true
    // Debug: log cluster-scoped resources
    if (!result) {
      console.log(`[DiscoveryStore] isNamespaced: "${resourceType}" -> ${result} (cluster-scoped)`)
    }
    return result
  }

  /**
   * Check if resource supports a specific verb
   * Accepts both full key ('apps.deployments') and simple name ('deployments')
   */
  function hasVerb(resourceType: string, verb: string): boolean {
    const key = resolveResourceKey(resourceType)
    if (!key) return false
    return resources.value.get(key)?.verbs.includes(verb) ?? false
  }

  /**
   * Check if a resource name has collisions (same name in different groups)
   * Used for UI disambiguation
   */
  function hasCollision(resourceName: string): boolean {
    return nameCollisions.value.has(resourceName)
  }

  // HMR cleanup - properly unsubscribe when module is hot-replaced
  // This prevents subscription storms during development
  if (import.meta.hot) {
    import.meta.hot.dispose(() => {
      console.log('[DiscoveryStore] HMR dispose - cleaning up subscription')
      stopHeartbeat()
      if (unsubscribe) {
        unsubscribe()
        unsubscribe = null
      }
      resetRetry()
    })
  }

  return {
    // State
    status,
    resources,
    error,
    currentClusterId,
    updatedAt,
    nameCollisions,

    // Retry state
    retryCount,
    retryCountdown,

    // Computed
    isReady,
    isLoading,
    resourceCount,
    resourceList,

    // Actions
    subscribeToCluster,
    unsubscribeFromCluster,
    retryNow,
    setCatalogCheck,

    // Getters
    getGVR,
    getResource,
    isNamespaced,
    hasVerb,
    hasCollision,
    resolveResourceKey,
    resolveCreateKey,
  }
})
