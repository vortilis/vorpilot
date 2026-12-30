<script lang="ts" setup>
/**
 * ResourceView - Route-based wrapper for ResourceTable
 *
 * Responsibilities:
 * - Route context (clusterId, namespace, resourceType)
 * - Data subscription (useResourceData)
 * - Error/loading boundaries
 * - Table state persistence on route transitions
 * - On Desktop, a cluster that does not serve (UNVERIFIED / UNHEALTHY) and a
 *   slot that never synced: the cluster page's body (what is wrong, how to fix
 *   it) in place of the table and its action bar — lib/unavailableBody.ts. A
 *   slot with data keeps it frozen under the layout's banner.
 * - A cluster outside the catalog, or a type its discovery does not list:
 *   says so in place of a spinner that would never end —
 *   utils/resourceViewNotAvailable.ts.
 *
 * All action handling, selection, keyboard shortcuts now handled by ResourceTable.
 */

// Define component name for KeepAlive :include
defineOptions({ name: 'ResourceView' })

import { computed, ref, watch, onActivated, onDeactivated } from 'vue'
import { useRouter, onBeforeRouteUpdate, onBeforeRouteLeave, type RouteLocationNormalized } from 'vue-router'
import ResourceTable from './ResourceTable.vue'
import DeploymentRsTracker from './components/DeploymentRsTracker.vue'
import { useResourceData } from '@/composables/useResourceData'
import { useRouteContext } from '@/composables/useRouteContext'
import { useTableColumns } from '@/composables/useTableColumns'
import { useConnectionStatusReporter } from '@/composables/useConnectionStatusReporter'
import { scopeLimitHint, useResourceAccessState } from '@/composables/useResourceAccessState'
import { useHubAdmin } from '@/composables/useHubAdmin'
import { useTableStateStore, buildTableStateKey, FOCUS_RESET_SENTINEL, type TableState } from '@/stores/tableStateStore'
import { useFilterStore } from '@/stores/filterStore'
import { useDrilldown } from '@/composables/useDrilldown'
import type { DeploymentLike } from '@/composables/useOwnedByDeployment'
import type { ResourceRow } from '@/services/adapters/types'
import { buildDetailUrl } from '@/utils/buildDetailUrl'
import { degradedConnectionText } from '@/lib/remoteClusterStatus'
import { isDesktopMode } from '@/composables/usePlatform'
import { useClustersStore } from '@/stores/clustersStore'
import { showsUnavailableBody } from '@/features/clusters/lib/unavailableBody'
import { resourceViewNotAvailable } from '@/features/resources/utils/resourceViewNotAvailable'
import { clusterDisplayName } from '@/lib/clusterDisplay'
import ClusterUnavailableBody from '@/features/clusters/ClusterUnavailableBody.vue'

const router = useRouter()
const filterStore = useFilterStore()
const drilldown = useDrilldown()
const { isDeploymentToPodsDrilldown } = drilldown
const drilldownAvailable = computed(() => drilldown.isDrilldownAvailable())

// Capture filter text and stamp URL BEFORE route change (fires before afterEach).
// onBeforeRouteUpdate: sidebar/namespace/cluster switches, drilldown (same component reused).
// onBeforeRouteLeave: detail, logs, exec, files, deploy, yaml, settings (different component).
let preNavigationFilterText = filterStore.text
let preNavigationState: TableState | null = null

const captureFilter = () => {
  preNavigationFilterText = filterStore.text
  // Capture full table state BEFORE afterEach pollutes filterStore/sortedFilteredItems
  if (tableRef.value) {
    const state = tableRef.value.getTableState()
    if (state) {
      state.filterText = filterStore.text
      preNavigationState = state
    }
  }
}

/**
 * Stamp current filterStore.text into the leaving URL via history.replaceState.
 * Ensures browser Back restores the correct ?filter (or absence thereof).
 * Called from both onBeforeRouteUpdate and onBeforeRouteLeave.
 *
 * Uses history.replaceState directly (router.replace unavailable inside guard).
 * Also patches history.state.current so Vue Router's push() preserves our stamp
 * (push() does replaceState(currentState.current) before pushState — without the
 * patch, it would overwrite our URL with its internal tracking value).
 */
function stampFilterInUrl(from: RouteLocationNormalized): void {
  const urlFilter = (from.query.filter as string) || ''
  if (filterStore.text !== urlFilter) {
    const newQuery = { ...from.query }
    if (filterStore.text) {
      newQuery.filter = filterStore.text
    } else {
      delete newQuery.filter
    }
    const resolved = router.resolve({ path: from.path, query: newQuery })
    const newFullPath = resolved.fullPath
    history.replaceState(
      { ...history.state, current: newFullPath },
      '',
      '#' + newFullPath,
    )
  }
}

onBeforeRouteUpdate((_to, from) => {
  captureFilter()
  stampFilterInUrl(from)
})
onBeforeRouteLeave((_to, from) => {
  captureFilter()
  stampFilterInUrl(from)

  // Save table state before DOM detach — covers all cross-component navigations
  // (detail, logs, exec, files, deploy, yaml, settings).
  // Defensive guard: skip if state already saved by another path.
  if (tableRef.value && stateKey.value && !tableStateStore.has(stateKey.value)) {
    saveTableState()
  }
})

// =============================================================================
// Route Context
// =============================================================================

const { clusterId, namespace, resourceType, label } = useRouteContext()

// =============================================================================
// Deployment → Pods drilldown wiring
// =============================================================================

/**
 * Deployment props for <DeploymentRsTracker>. Null when the drilldown is
 * not active, when sourceName is missing, or when namespace is missing
 * (deep-link /pods?drilldownFrom=deployments/web without ?ns= — predicate
 * true but the composable needs a namespace to subscribe). Passing null
 * satisfies the tracker's null-prop contract: the composable bails out
 * and watchResources is never called.
 */
const drilldownDeployment = computed<DeploymentLike | null>(() => {
  if (!isDeploymentToPodsDrilldown.value) return null
  const name = drilldown.drilldownInfo.value?.sourceName
  const ns = namespace.value
  if (!name || !ns) return null
  return { namespace: ns, name }
})

// =============================================================================
// KeepAlive Lifecycle - Active State
// =============================================================================

/**
 * isActive controls whether background side effects should run when component is cached.
 * - true: component is visible, all watchers/subscriptions active
 * - false: component is deactivated (cached), guard side effects to prevent background work
 */
const isActive = ref(true)

onActivated(() => {
  if (import.meta.env.DEV) console.log('[ResourceView] Activated')
  isActive.value = true

  // Restore table state from store (saved by handleOpenDetail before navigation)
  // This is necessary because on quiet clusters, the restore watch may not re-fire
  // if items haven't changed (watch source unchanged on KeepAlive reactivation)
  // Reset stateRestored flag so watch can fire again if needed
  stateRestored.value = false

  if (tableRef.value && stateKey.value) {
    const savedState = tableStateStore.get(stateKey.value)
    if (savedState) {
      if (import.meta.env.DEV) {
        console.log('[ResourceView] Restoring state on activate:', stateKey.value, savedState)
      }
      tableRef.value?.suppressFocusRecalc(true)
      requestAnimationFrame(() => {
        smartRestore(savedState)
        tableRef.value?.suppressFocusRecalc(false)
        tableStateStore.clear(stateKey.value)
        stateRestored.value = true
      })
    }
  }
})

onDeactivated(() => {
  if (import.meta.env.DEV) console.log('[ResourceView] Deactivated')
  isActive.value = false

  // Fallback: save table state if not already saved by onBeforeRouteLeave or handleDrilldown.
  // Those save state BEFORE DOM detach (scrollTop valid). onDeactivated fires AFTER detach
  // (Chromium resets scrollTop=0), so this is last resort only.
  if (tableRef.value && stateKey.value && !tableStateStore.has(stateKey.value)) {
    saveTableState()
  }
})

// =============================================================================
// Data Subscription
// =============================================================================

const {
  data,
  status,
  lastUpdate,
  isLoading,
  refresh,
  slotKey,
  isDiscoveryReady,
  isNamespaced,
  discoveryHasTypes,
  typeNotServed,
  error,
  connectionHealth,
  degradedSummary,
  lastError: connectionError, // rename to avoid conflict with discovery error
} = useResourceData({
  active: isActive, // KeepAlive: pass reactive ref for guard logic
})

// The cluster page's body in place of the table (Desktop): the cluster does not
// serve and this slot never synced, so there is no frozen data to show.
const clustersStore = useClustersStore()
const desktop = isDesktopMode()
const showUnavailable = computed(() => showsUnavailableBody({
  desktop,
  catalogLive: clustersStore.isLive,
  cluster: clusterId.value ? clustersStore.getCluster(clusterId.value) : undefined,
  synced: lastUpdate.value !== null,
}))

// Publish stream-connection state to the global StatusBar. `needs-auth` is
// intentionally excluded — ClusterStateBanner already owns that surface; `live` → no signal.
// "Data is frozen" only while there is data: the body says the rest.
const connectionStatusMessage = computed<string | null>(() => {
  switch (connectionHealth.value) {
    case 'unreachable': return showUnavailable.value ? null : 'Cluster unreachable — data is frozen'
    case 'degraded': return degradedConnectionText(degradedSummary.value)
    case 'reconnecting': return 'Connection lost — reconnecting…'
    case 'stale': return 'No heartbeat — data may be stale'
    case 'error': return 'Connection error — data may be stale'
    default: return null
  }
})
useConnectionStatusReporter('resource-list', () => clusterId.value ?? '', connectionStatusMessage)

// Fallback: tableStateStore save/restore kept for resourceType switches and cache eviction
// With KeepAlive, this is rarely used (DOM state persists), but necessary for edge cases

const items = computed<ResourceRow[]>(() => data.value as ResourceRow[])
const isClusterScoped = computed(() => !isNamespaced.value)

// Server-side columns
const { columns } = useTableColumns(clusterId, slotKey, resourceType)

// =============================================================================
// Table State Persistence
// =============================================================================

const tableRef = ref<InstanceType<typeof ResourceTable> | null>(null)
const tableStateStore = useTableStateStore()
const stateKey = computed(() =>
  buildTableStateKey(clusterId.value ?? '', resourceType.value ?? '', namespace.value)
)

const stateRestored = ref(false)

// Save table state when switching between resources/clusters (before route change)
watch(stateKey, (newKey, oldKey) => {
  // Suppress items watcher focus recalculation during state transition.
  // MUST be in pre-flush: afterEach changes filterStore.text which triggers
  // sortedFilteredItems recomputation and schedules useTableSelection's items watcher
  // BEFORE the post-flush restore watcher. Without pre-flush suppress, the items
  // watcher fires first with stale focusedUid → clears focus before restore runs.
  if (tableRef.value) {
    tableRef.value.suppressFocusRecalc(true)
  }

  // Guard: don't overwrite explicit saves from saveTableState (drilldown/detail)
  if (oldKey && tableRef.value && !tableStateStore.has(oldKey)) {
    // Prefer pre-captured state (captured before afterEach polluted filters)
    const state = preNavigationState ?? tableRef.value.getTableState()
    preNavigationState = null // consume one-shot
    if (state) {
      state.filterText = preNavigationFilterText
      if (import.meta.env.DEV) {
        console.log('[ResourceView] Saving state on route switch:', oldKey, '->', newKey)
      }
      tableStateStore.save(oldKey, state)
    }
  } else {
    preNavigationState = null // consume even if not used
  }
}, { flush: 'pre' })

/**
 * Save table state with filterText for smart restore comparison.
 * Must be called BEFORE DOM detach so scrollTop is captured correctly.
 */
function saveTableState(): void {
  if (tableRef.value && stateKey.value) {
    const state = tableRef.value.getTableState()
    if (state) {
      state.filterText = filterStore.text
      if (import.meta.env.DEV) {
        console.log('[ResourceView] Saving state:', stateKey.value, state)
      }
      tableStateStore.save(stateKey.value, state)
    }
  }
}

// Navigate to resource detail page (uses shared buildDetailUrl utility)
function handleOpenDetail(id: string) {
  const item = items.value.find(i => i.uid === id)
  if (!item || !clusterId.value || !resourceType.value) return

  // State save + URL filter stamp handled by onBeforeRouteLeave guard

  router.push(buildDetailUrl({
    clusterId: clusterId.value,
    resourceType: resourceType.value,
    name: item.name,
    namespace: item.namespace,
  }))
}

/**
 * Handle drilldown navigation from focused row.
 * Saves table state before navigating to child resource view.
 */
function handleDrilldown(row: ResourceRow): void {
  drilldown.executeDrilldown(row, saveTableState)
}

/**
 * Smart restore: full restore if filter matches, sort-only if filter changed.
 * When filter differs, focus/scroll/selection are invalid (different filtered items).
 */
function smartRestore(savedState: TableState): void {
  const filterMatch = (savedState.filterText ?? '') === filterStore.text
  if (import.meta.env.DEV) {
    console.log('[ResourceView] Smart restore:', filterMatch ? 'FULL' : 'SORT-ONLY',
      'saved:', savedState.filterText, 'current:', filterStore.text)
  }
  if (filterMatch) {
    tableRef.value?.restoreTableState(savedState)
  } else {
    // Sort-only restore: reset focus/scroll/selection.
    // focusedKey uses a sentinel value — restoreTableState sets focusedUid to the
    // first item when the key is not found in the list (see
    // useTableSelection.restoreFocus). Passing null would skip focus restoration
    // entirely, leaving stale focusedUid.
    tableRef.value?.restoreTableState({
      ...savedState,
      focusedKey: FOCUS_RESET_SENTINEL,
      selectedKeys: [],
      scrollTop: 0,
    })
  }
}

// Restore state on mount
watch(
  [items, stateKey, tableRef],
  ([newItems, newKey, ref], [_, oldKey]) => {
    if (newKey !== oldKey) {
      stateRestored.value = false
    }

    if (stateRestored.value || newItems.length === 0 || !ref) {
      // Clear suppress if set by stateKey watcher but no restore needed yet
      // (e.g., items empty during loading, or already restored)
      if (newKey !== oldKey) {
        tableRef.value?.suppressFocusRecalc(false)
      }
      return
    }

    const savedState = tableStateStore.get(newKey)
    if (import.meta.env.DEV) {
      console.log('[ResourceView] Checking restore:', newKey, 'found:', !!savedState, 'items:', newItems.length)
    }
    if (savedState) {
      if (import.meta.env.DEV) {
        console.log('[ResourceView] Restoring state:', savedState)
      }
      // Set suppress on current instance (needed for retry after remount,
      // where stateKey watcher's pre-flush suppress was on the OLD instance)
      tableRef.value?.suppressFocusRecalc(true)
      requestAnimationFrame(() => {
        // Guard: ResourceTable may be unmounted during cluster switch
        // (discovery re-subscription briefly shows loading state, v-else hides table).
        // If tableRef is null, don't clear savedState — reset stateRestored so
        // the watcher retries when new ResourceTable mounts.
        if (!tableRef.value) {
          stateRestored.value = false
          return
        }
        smartRestore(savedState)
        tableRef.value?.suppressFocusRecalc(false)
        tableStateStore.clear(newKey)
      })
    } else {
      // No saved state — clear suppress so items watcher can work normally
      tableRef.value?.suppressFocusRecalc(false)
    }
    stateRestored.value = true
  },
  { immediate: true }
)

// =============================================================================
// Display
// =============================================================================

const displayLabel = computed(() => label.value ?? resourceType.value ?? 'Resources')
const showLoading = computed(() => !isDiscoveryReady.value || (isLoading.value && items.value.length === 0))
const hasError = computed(() => !!error.value)

// A cluster outside the catalog, or a type its discovery does not list: say
// so instead of loading forever
const notAvailable = computed(() => clusterId.value ? resourceViewNotAvailable({
  catalogLive: clustersStore.isLive,
  clusterInCatalog: !!clustersStore.getCluster(clusterId.value),
  discoveryHasTypes: discoveryHasTypes.value,
  typeNotServed: typeNotServed.value,
  clusterName: clusterDisplayName(clusterId.value, clustersStore.clusters),
  typeName: displayLabel.value,
}) : null)
const isPermissionError = computed(() => {
  const code = connectionError.value?.code
  return code === 'PERMISSION_DENIED' || code === 'AUTHENTICATION_FAILED'
})

// "No access to <kind>" instead of a subscription error, and the
// readable namespaces an "All namespaces" table covers (limited permissions). An
// empty set of readable namespaces says "No access" too, while the live
// subscription waits for one.
const { noAccess, emptyScope, noAccessTitle, noAccessDetail, scopeChip } = useResourceAccessState({
  clusterId, slotKey, namespace, kindLabel: displayLabel,
})

// A cut list says why — to an admin, which hub limit (the count of a
// cut list is that limit); to everybody else, what they can do.
const isHubAdmin = useHubAdmin()
const footerNamespaceLimit = computed(() => scopeLimitHint(isHubAdmin.value, namespace.value, scopeChip.value))

// Footer context values for chips
const footerCluster = computed(() => clusterId.value ? clusterDisplayName(clusterId.value, clustersStore.clusters) : '')
const footerNamespace = computed(() => namespace.value ?? scopeChip.value?.value ?? '')
const footerResource = computed(() => displayLabel.value ?? '')
</script>

<template>
  <div class="resource-view">
    <!-- Deployment → Pods drilldown lifecycle.
         Sibling element — explicitly NOT part of the error/loading/table
         v-if chain below — so transient hasError/showLoading flips do
         not unmount it. Mounted when on /pods with drilldownFrom=deployments/*.
         drilldownDeployment is null-safe for the missing-ns deep-link case
         (predicate true but composable bails). -->
    <DeploymentRsTracker
      v-if="isDeploymentToPodsDrilldown"
      :cluster-id="clusterId ?? null"
      :deployment="drilldownDeployment"
    />

    <!-- The cluster does not serve and nothing synced: what is wrong and how to fix it -->
    <ClusterUnavailableBody v-if="showUnavailable && clusterId" :context="clusterId" />

    <!-- Not available (cluster outside the catalog, type not served), error,
         or no namespace where this kind is readable -->
    <div v-else-if="notAvailable || hasError || emptyScope" class="error-state">
      <div class="error-icon" :class="!notAvailable && (isPermissionError || emptyScope) ? 'text-status-error' : ''">
        <svg v-if="!notAvailable && (isPermissionError || emptyScope)" width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
          <rect x="3" y="11" width="18" height="11" rx="2" ry="2" />
          <path d="M7 11V7a5 5 0 0 1 10 0v4" />
        </svg>
        <svg v-else width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
          <circle cx="12" cy="12" r="10" />
          <line x1="12" y1="8" x2="12" y2="12" />
          <line x1="12" y1="16" x2="12.01" y2="16" />
        </svg>
      </div>
      <template v-if="notAvailable">
        <p class="error-message">{{ notAvailable.title }}</p>
        <p class="error-detail">{{ notAvailable.detail }}</p>
      </template>
      <template v-else-if="noAccess">
        <p class="error-message">{{ noAccessTitle }}</p>
        <p v-if="noAccessDetail" class="error-detail">{{ noAccessDetail }}</p>
      </template>
      <p v-else class="error-message">{{ error }}</p>
      <button v-if="notAvailable ? notAvailable.retry : !emptyScope" class="retry-btn" @click="refresh">Retry</button>
    </div>

    <!-- Loading -->
    <div v-else-if="showLoading" class="loading-state">
      <div class="loading-spinner" />
      <span v-if="!isDiscoveryReady">Loading API discovery...</span>
      <span v-else>Loading {{ displayLabel }}...</span>
    </div>

    <!-- Table -->
    <ResourceTable
      v-else
      ref="tableRef"
      :items="items"
      :columns="columns"
      :cluster-id="clusterId ?? ''"
      :resource-type="resourceType ?? 'resources'"
      :footer-cluster="footerCluster"
      :footer-namespace="footerNamespace"
      :footer-namespace-label="scopeChip && !namespace ? scopeChip.label : undefined"
      :footer-namespace-title="scopeChip && !namespace ? scopeChip.title : undefined"
      :footer-namespace-limit="footerNamespaceLimit"
      :footer-resource="footerResource"
      :is-cluster-scoped="isClusterScoped"
      :is-active="isActive"
      :status="status"
      :connection-health="connectionHealth"
      :degraded-summary="degradedSummary"
      :connection-error="connectionError"
      :last-update="lastUpdate"
      :loading="isLoading"
      :drilldown-available="drilldownAvailable"
      @open-detail="handleOpenDetail"
      @refresh="refresh"
      @drilldown="handleDrilldown"
    />
  </div>
</template>

<style scoped>
.resource-view {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.loading-state,
.error-state {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 16px;
  color: var(--muted-foreground);
}

.loading-spinner {
  width: 32px;
  height: 32px;
  border: 3px solid var(--border);
  border-top-color: var(--primary);
  border-radius: 50%;
  animation: spin 1s linear infinite;
}

@keyframes spin {
  to { transform: rotate(360deg); }
}

.error-icon {
  color: var(--destructive);
  opacity: 0.7;
}

.error-message {
  margin: 0;
  font-size: 0.875rem;
  color: var(--muted-foreground);
  text-align: center;
  max-width: 400px;
}

.error-detail {
  margin: -8px 0 0;
  font-size: 0.75rem;
  color: var(--muted-foreground);
  opacity: 0.8;
  text-align: center;
  max-width: 480px;
  overflow-wrap: anywhere;
}

.retry-btn {
  padding: 8px 16px;
  font-size: 0.875rem;
  font-weight: 500;
  color: var(--primary-foreground);
  background: var(--primary);
  border: none;
  border-radius: 6px;
  cursor: pointer;
}

.retry-btn:hover {
  opacity: 0.9;
}
</style>
