<script lang="ts" setup>
/**
 * SubscriptionDebugModal - Dev-only debug panel
 *
 * DEV ONLY: Tree-shaken in production build via conditional import in App.vue.
 *
 * Open with: Ctrl+Shift+D / Cmd+Shift+D
 *
 * Features:
 * - Subscription tracking (active, status, generation)
 * - Event log with ring buffer
 * - Health monitoring
 *
 * Usage:
 *   Hotkey Ctrl+Shift+D opens/closes this modal
 */
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useSubscriptionDebugStore } from '@/stores/subscriptionDebugStore'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { useClustersStore } from '@/stores/clustersStore'
import { useScoutClient } from '@/services/scoutClient'
import type { InformerStats, SubscriptionStats } from '@/services/adapters/types'
import { Activity, X } from 'lucide-vue-next'

const debug = useSubscriptionDebugStore()
const cacheStore = useClusterCacheStore()
const clustersStore = useClustersStore()
const client = useScoutClient()

// Informer stats state
const informerStats = ref<InformerStats | null>(null)
const informerRefreshInterval = ref<ReturnType<typeof setInterval> | null>(null)

// Backend subscription registry stats
const backendSubsStats = ref<SubscriptionStats | null>(null)
const backendSubsRefreshInterval = ref<ReturnType<typeof setInterval> | null>(null)

// State for collapsed/expanded clusters in Cache tab
const expandedClusters = ref<Set<string>>(new Set())

const handleKeyDown = (e: KeyboardEvent) => {
  if (e.key === 'Escape' && debug.isOpen) {
    debug.close()
  }
}

onMounted(() => {
  window.addEventListener('keydown', handleKeyDown)
})

onUnmounted(() => {
  window.removeEventListener('keydown', handleKeyDown)
  stopInformerPolling()
  stopBackendSubsPolling()
})

const handleBackdropClick = (e: MouseEvent) => {
  if (e.target === e.currentTarget) {
    debug.close()
  }
}

function healthIcon(level: string): string {
  switch (level) {
    case 'error': return '🔴'
    case 'warning': return '🟡'
    default: return '🟢'
  }
}

function formatRelativeTime(date: Date | null): string {
  if (!date) return 'never'
  const seconds = Math.floor((Date.now() - date.getTime()) / 1000)
  if (seconds < 5) return 'just now'
  if (seconds < 60) return `${seconds}s ago`
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`
  return `${Math.floor(seconds / 3600)}h ago`
}

// Status styling for subscription history
function statusClass(status: string): string {
  switch (status) {
    case 'streaming': return 'text-status-success'
    case 'connecting':
    case 'syncing': return 'text-status-warning'
    case 'error': return 'text-status-error'
    case 'closed': return 'text-muted-foreground'
    default: return ''
  }
}

// Toggle cluster expansion in Cache tab
function toggleCluster(clusterId: string): void {
  if (expandedClusters.value.has(clusterId)) {
    expandedClusters.value.delete(clusterId)
  } else {
    expandedClusters.value.add(clusterId)
  }
}

// Slot status styling
function slotStatusClass(subscriptionStatus: string): string {
  return subscriptionStatus === 'active'
    ? 'text-status-success'
    : 'text-muted-foreground'
}

// Get cluster name by ID (or short ID if not found)
function getClusterName(clusterId: string): string {
  if (clusterId === '*') return 'all'
  const cluster = clustersStore.getCluster(clusterId)
  if (cluster?.name) return cluster.name
  // Fallback: return short version of context/id
  return clusterId.length > 20 ? clusterId.slice(0, 17) + '...' : clusterId
}

// Informer stats polling
async function fetchInformerStats(): Promise<void> {
  try {
    if (client.getInformerStats) {
      informerStats.value = await client.getInformerStats()
    }
  } catch (err) {
    console.error('[Debug] Failed to fetch informer stats:', err)
  }
}

function startInformerPolling(): void {
  fetchInformerStats()
  informerRefreshInterval.value = setInterval(fetchInformerStats, 2000)
}

function stopInformerPolling(): void {
  if (informerRefreshInterval.value) {
    clearInterval(informerRefreshInterval.value)
    informerRefreshInterval.value = null
  }
}

// Backend subscription registry polling
async function fetchBackendSubsStats(): Promise<void> {
  try {
    if (client.getSubscriptionStats) {
      backendSubsStats.value = await client.getSubscriptionStats()
    }
  } catch (err) {
    console.error('[Debug] Failed to fetch subscription stats:', err)
  }
}

function startBackendSubsPolling(): void {
  fetchBackendSubsStats()
  backendSubsRefreshInterval.value = setInterval(fetchBackendSubsStats, 5000)
}

function stopBackendSubsPolling(): void {
  if (backendSubsRefreshInterval.value) {
    clearInterval(backendSubsRefreshInterval.value)
    backendSubsRefreshInterval.value = null
  }
}

// Polling only when corresponding tab is active.
// { immediate: true } so polling starts on mount if tab is already informers/backend-subs.
watch(() => debug.activeTab, (newTab) => {
  if (newTab === 'informers') {
    startInformerPolling()
  } else {
    stopInformerPolling()
  }
  if (newTab === 'backend-subs') {
    startBackendSubsPolling()
  } else {
    stopBackendSubsPolling()
  }
}, { immediate: true })

// Helper for formatting TTL (nanoseconds to human-readable)
function formatTTL(nanos: number): string {
  const seconds = Math.floor(nanos / 1_000_000_000)
  if (seconds < 60) return `${seconds}s`
  return `${Math.floor(seconds / 60)}m ${seconds % 60}s`
}
</script>

<template>
  <Teleport to="body">
    <div v-if="debug.isOpen" class="modal-backdrop" @click="handleBackdropClick">
      <div class="modal">
        <div class="modal-header">
          <div class="header-title">
            <Activity class="size-5 text-primary" />
            <span>Subscription Debug</span>
            <span class="health-badge">{{ healthIcon(debug.overallHealth) }}</span>
          </div>
          <button class="close-btn" @click="debug.close()">
            <X class="size-5" />
          </button>
        </div>

        <!-- Health Panel -->
        <div class="health-panel">
          <div class="health-item">
            {{ healthIcon(debug.health.subscriptions.status) }}
            Subs: {{ debug.health.subscriptions.active }}
          </div>
          <div class="health-item">
            {{ healthIcon(debug.health.eventRate.status) }}
            Events: {{ debug.health.eventRate.perSecond }}/s
          </div>
        </div>

        <!-- Tabs -->
        <div class="tabs">
          <button
            :class="['tab', { active: debug.activeTab === 'subscriptions' }]"
            @click="debug.activeTab = 'subscriptions'"
          >
            Subscriptions
          </button>
          <button
            :class="['tab', { active: debug.activeTab === 'cache' }]"
            @click="debug.activeTab = 'cache'"
          >
            Cache
          </button>
          <button
            :class="['tab', { active: debug.activeTab === 'events' }]"
            @click="debug.activeTab = 'events'"
          >
            Events
          </button>
          <button
            :class="['tab', { active: debug.activeTab === 'handlers' }]"
            @click="debug.activeTab = 'handlers'"
          >
            Handlers
          </button>
          <button
            :class="['tab', { active: debug.activeTab === 'informers' }]"
            @click="debug.activeTab = 'informers'"
          >
            Informers
          </button>
          <button
            :class="['tab', { active: debug.activeTab === 'backend-subs' }]"
            @click="debug.activeTab = 'backend-subs'"
          >
            Backend Subs
          </button>
        </div>

        <!-- Subscriptions Tab -->
        <div v-if="debug.activeTab === 'subscriptions'" class="tab-content">
          <table v-if="debug.subscriptionsList.length > 0" class="data-table">
            <thead>
              <tr>
                <th>Key</th>
                <th>Cluster</th>
                <th>Status</th>
                <th>Gen</th>
                <th>Events</th>
                <th>Last</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="sub in debug.subscriptionsList" :key="sub.key">
                <td class="font-mono text-xs">{{ sub.key }}</td>
                <td class="text-xs">{{ getClusterName(sub.clusterId) }}</td>
                <td :class="statusClass(sub.status)">
                  {{ sub.status }}
                  <span v-if="sub.closedAt" class="text-xs opacity-60">
                    ({{ formatRelativeTime(sub.closedAt) }})
                  </span>
                </td>
                <td>{{ sub.generation }}</td>
                <td>{{ sub.eventCount }}</td>
                <td>{{ formatRelativeTime(sub.lastEventAt) }}</td>
              </tr>
            </tbody>
          </table>
          <p v-else class="empty-state">No active subscriptions</p>
        </div>

        <!-- Cache Tab: Grouped by Cluster -->
        <div v-if="debug.activeTab === 'cache'" class="tab-content">
          <!-- Summary stats -->
          <div class="cache-summary">
            <span>{{ cacheStore.getStats().totalClusters }} clusters</span>
            <span>{{ cacheStore.getStats().totalSlots }} slots</span>
            <span>{{ cacheStore.getStats().totalItems }} items</span>
            <span>{{ cacheStore.getStats().totalMemoryFormatted }}</span>
          </div>

          <!-- Cluster groups -->
          <div
            v-for="cluster in cacheStore.getStats().clusters"
            :key="cluster.clusterId"
            class="cluster-group"
          >
            <div
              class="cluster-header"
              @click="toggleCluster(cluster.clusterId)"
            >
              <span class="cluster-toggle">
                {{ expandedClusters.has(cluster.clusterId) ? '▼' : '▶' }}
              </span>
              <span class="cluster-name">{{ cluster.clusterName || cluster.clusterId }}</span>
              <span class="cluster-stats">
                {{ cluster.slotCount }} slots · {{ cluster.totalMemoryFormatted }}
              </span>
            </div>

            <!-- Slots table (collapsible) -->
            <table
              v-if="expandedClusters.has(cluster.clusterId)"
              class="slots-table"
            >
              <thead>
                <tr>
                  <th>Resource</th>
                  <th>Items</th>
                  <th>Memory</th>
                  <th>Status</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="slot in cluster.slots" :key="slot.resourceType">
                  <td class="font-mono text-xs">{{ slot.resourceType }}</td>
                  <td>{{ slot.itemCount }}</td>
                  <td>{{ slot.memoryFormatted }}</td>
                  <td :class="slotStatusClass(slot.subscriptionStatus)">
                    {{ slot.subscriptionStatus }}
                    <span v-if="slot.subscriptionClosedAt" class="text-xs opacity-60">
                      ({{ formatRelativeTime(slot.subscriptionClosedAt) }})
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <p v-if="cacheStore.getStats().clusters.length === 0" class="empty-state">
            No cached data
          </p>
        </div>

        <!-- Events Tab -->
        <div v-if="debug.activeTab === 'events'" class="tab-content">
          <div class="events-toolbar">
            <select v-model="debug.eventTypeFilter" class="event-filter-select">
              <option v-for="t in debug.eventTypes" :key="t" :value="t">{{ t }}</option>
            </select>
            <button @click="debug.isPaused = !debug.isPaused">
              {{ debug.isPaused ? 'Resume' : 'Pause' }}
            </button>
            <button @click="debug.clearEventLog()">Clear</button>
            <span class="text-muted-foreground text-xs">{{ debug.filteredEventLog.length }} / {{ debug.eventLog.length }}</span>
          </div>
          <div v-if="debug.filteredEventLog.length > 0" class="event-log">
            <table class="data-table">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Type</th>
                  <th>Source</th>
                  <th>Details</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="event in debug.filteredEventLog.slice().reverse()" :key="event.id">
                  <td class="text-muted-foreground">{{ formatRelativeTime(event.timestamp) }}</td>
                  <td class="font-medium">{{ event.eventType }}</td>
                  <td class="text-muted-foreground font-mono text-xs">{{ event.source }}</td>
                  <td>{{ event.details }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p v-else class="empty-state">No events recorded</p>
        </div>

        <!-- Handlers Tab -->
        <div v-if="debug.activeTab === 'handlers'" class="tab-content">
          <table v-if="debug.handlerCounts.size > 0" class="data-table">
            <thead>
              <tr>
                <th>Event Name</th>
                <th>Callback Count</th>
                <th>Status</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="[name, count] in debug.handlerCounts" :key="name">
                <td class="font-mono text-xs">{{ name }}</td>
                <td>{{ count }}</td>
                <td>
                  <span :class="count > 1 ? 'text-status-error' : 'text-status-success'">
                    {{ count > 1 ? '⚠️ Possible leak' : '✓ OK' }}
                  </span>
                </td>
              </tr>
            </tbody>
          </table>
          <p v-else class="empty-state">No handlers registered</p>
        </div>

        <!-- Informers Tab -->
        <div v-if="debug.activeTab === 'informers'" class="tab-content">
          <!-- Summary -->
          <div v-if="informerStats" class="informer-summary">
            <span class="text-status-success">{{ informerStats.activeInformers }} active</span>
            <span class="text-status-warning">{{ informerStats.staleInformers }} stale</span>
            <span>{{ informerStats.totalCacheSize }} cached objects</span>
            <span class="text-muted-foreground">TTL: {{ formatTTL(informerStats.ttlDuration) }}</span>
          </div>

          <!-- Table -->
          <table v-if="informerStats?.informers.length" class="data-table">
            <thead>
              <tr>
                <th>Resource</th>
                <th>Cluster</th>
                <th>Namespace</th>
                <th>Status</th>
                <th>Refs</th>
                <th>Cache</th>
                <th>TTL Left</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="info in informerStats.informers" :key="info.key">
                <td class="font-mono text-xs">{{ info.resourceType }}</td>
                <td class="text-xs">{{ info.clusterName }}</td>
                <td class="text-xs">{{ info.namespace || '*' }}</td>
                <td :class="info.status === 'ACTIVE' ? 'text-status-success' : 'text-status-warning'">
                  {{ info.status }}
                </td>
                <td>{{ info.refCount }}</td>
                <td>{{ info.cacheSize }}</td>
                <td class="text-muted-foreground">
                  {{ info.status === 'STALE' ? formatTTL(info.ttlRemaining) : '-' }}
                </td>
              </tr>
            </tbody>
          </table>

          <p v-else class="empty-state">No informers</p>
        </div>

        <!-- Backend Subscription Registry Tab -->
        <div v-if="debug.activeTab === 'backend-subs'" class="tab-content">
          <p v-if="!client.getSubscriptionStats" class="empty-state">
            GetSubscriptionStats binding not available — gRPC-Web deployment uses HTTP/2 keepalive for transport lifecycle.
          </p>
          <template v-else-if="backendSubsStats">
            <div class="informer-summary">
              <span class="text-status-success">{{ backendSubsStats.total }} active subscriptions</span>
              <span class="text-muted-foreground">Reaper: {{ backendSubsStats.reaperCancels }}</span>
              <span class="text-muted-foreground">Supersession: {{ backendSubsStats.supersessionCancels }}</span>
              <span class="text-muted-foreground">Heartbeats: {{ backendSubsStats.heartbeatsReceived }}</span>
              <span class="text-muted-foreground">Registered (lifetime): {{ backendSubsStats.registerCount }}</span>
              <span class="text-muted-foreground">Explicit cancels: {{ backendSubsStats.explicitCancels }}</span>
            </div>

            <table v-if="Object.keys(backendSubsStats.byFamily).length" class="data-table">
              <thead>
                <tr>
                  <th>Family</th>
                  <th>Active</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(count, family) in backendSubsStats.byFamily" :key="family">
                  <td class="font-mono text-xs">{{ family }}</td>
                  <td>{{ count }}</td>
                </tr>
              </tbody>
            </table>
            <p v-else class="empty-state">No active subscriptions</p>
          </template>
          <p v-else class="empty-state">Loading…</p>
        </div>

        <div class="modal-footer">
          <span class="footer-hint">Press Escape to close</span>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
/* Styles from SubscriptionStats.vue as reference */
.modal-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.6);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
}

.modal {
  background: var(--card);
  border-radius: 12px;
  box-shadow: 0 25px 50px -12px rgba(0, 0, 0, 0.4);
  width: fit-content;
  min-width: 600px;
  max-width: calc(100vw - 32px);
  max-height: calc(100vh - 64px);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 16px 20px;
  border-bottom: 1px solid var(--border);
}

.header-title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 1rem;
  font-weight: 600;
}

.close-btn {
  padding: 6px;
  border: none;
  background: transparent;
  border-radius: 6px;
  cursor: pointer;
  color: var(--muted-foreground);
}

.close-btn:hover {
  background: var(--accent);
  color: var(--foreground);
}

.health-panel {
  display: flex;
  gap: 16px;
  padding: 12px 20px;
  background: var(--secondary);
  border-bottom: 1px solid var(--border);
  font-size: 0.8125rem;
}

.health-item {
  display: flex;
  align-items: center;
  gap: 6px;
}

/* Tabs */
.tabs {
  display: flex;
  gap: 4px;
  padding: 8px 20px;
  border-bottom: 1px solid var(--border);
}

.tab {
  padding: 6px 12px;
  border: none;
  background: transparent;
  border-radius: 6px;
  cursor: pointer;
  color: var(--muted-foreground);
  font-size: 0.8125rem;
}

.tab:hover {
  background: var(--accent);
  color: var(--foreground);
}

.tab.active {
  background: var(--primary);
  color: var(--primary-foreground);
}

.tab-content {
  flex: 1;
  padding: 16px 20px;
  overflow: auto;
}

/* Data Table */
.data-table {
  width: max-content;
  border-collapse: collapse;
  font-size: 0.8125rem;
}

.data-table th,
.data-table td {
  padding: 8px 12px;
  text-align: left;
  border-bottom: 1px solid var(--border);
  white-space: nowrap;
}

.data-table th {
  color: var(--muted-foreground);
  font-weight: 500;
}

.data-table tbody tr:hover {
  background: var(--accent);
}

/* Cache Tab: Grouped by Cluster */
.cache-summary {
  display: flex;
  gap: 16px;
  padding: 8px 0;
  margin-bottom: 12px;
  border-bottom: 1px solid var(--border);
  font-size: 0.8125rem;
  color: var(--muted-foreground);
}

.cluster-group {
  margin-bottom: 8px;
}

.cluster-header {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  background: var(--secondary);
  border-radius: 6px;
  cursor: pointer;
}

.cluster-header:hover {
  background: var(--accent);
}

.cluster-toggle {
  font-size: 0.75rem;
  width: 12px;
}

.cluster-name {
  font-weight: 500;
  flex: 1;
}

.cluster-stats {
  font-size: 0.75rem;
  color: var(--muted-foreground);
}

.slots-table {
  width: max-content;
  margin-top: 4px;
  margin-left: 20px;
  border-collapse: collapse;
  font-size: 0.75rem;
}

.slots-table th,
.slots-table td {
  padding: 4px 8px;
  text-align: left;
  border-bottom: 1px solid var(--border);
  white-space: nowrap;
}

.slots-table th {
  color: var(--muted-foreground);
  font-weight: 500;
}

/* Events Tab */
.events-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}

.event-filter-select {
  padding: 4px 8px;
  border: 1px solid var(--border);
  background: var(--secondary);
  color: var(--foreground);
  border-radius: 4px;
  font-size: 0.75rem;
  min-width: 140px;
}

.events-toolbar button {
  padding: 4px 12px;
  border: 1px solid var(--border);
  background: var(--secondary);
  border-radius: 4px;
  cursor: pointer;
  font-size: 0.75rem;
}

.events-toolbar button:hover {
  background: var(--accent);
}

.event-log {
  max-height: 400px;
  overflow: auto;
}

/* Informer Tab */
.informer-summary {
  display: flex;
  gap: 16px;
  padding: 8px 0;
  margin-bottom: 12px;
  border-bottom: 1px solid var(--border);
  font-size: 0.8125rem;
}

/* Empty state */
.empty-state {
  color: var(--muted-foreground);
  text-align: center;
  padding: 24px;
  font-size: 0.875rem;
}

.modal-footer {
  padding: 12px 20px;
  border-top: 1px solid var(--border);
  background: var(--secondary);
}

.footer-hint {
  font-size: 0.75rem;
  color: var(--muted-foreground);
}
</style>
