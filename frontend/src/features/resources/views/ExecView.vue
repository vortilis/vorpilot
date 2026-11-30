<template>
  <div class="exec-view">
    <header class="detail-header">
      <button class="back-btn" @click="goBack">
        <ArrowLeft class="size-4" />
        Back
        <kbd class="kbd">Esc Esc</kbd>
      </button>

      <div class="breadcrumb">
        <span class="resource-type">{{ resource.kind }}</span>
        <span class="separator">/</span>
        <span v-if="resource.namespace" class="namespace">{{ resource.namespace }}</span>
        <span v-if="resource.namespace" class="separator">/</span>
        <span class="name">{{ resource.name }}</span>
        <span v-if="resource.container" class="separator">/</span>
        <span v-if="resource.container" class="container">{{ resource.container }}</span>
      </div>

      <span class="view-label">Exec</span>
    </header>

    <!-- ExecPanel in routed view mode -->
    <ExecPanel
      ref="execPanelRef"
      :tab-id="execTabId"
      :resource="resource"
      class="flex-1"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * ExecView - Full-screen routed view for container exec.
 *
 * Thin wrapper around ExecPanel with navigation header.
 * Route: /c/:cluster/:resourceType/:name/exec?ns=X&container=Y
 *
 * Note: Escape key handling is done at router level (goBack on escape)
 * since ExecPanel doesn't have keyboard layer like LogsPanel.
 */
import { computed, ref, onMounted, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft } from 'lucide-vue-next'
import ExecPanel from '../components/ExecPanel.vue'
import { useExecSessionStore } from '@/stores/execSessionStore'
import { useXtermStore } from '@/stores/xtermStore'
import { useKeyboardManager } from '@/composables/keyboard'
import type { HandlerContext } from '@/composables/keyboard/types'
import type { ResourceRef } from '@/stores/bottomPanelStore'

const route = useRoute()
const router = useRouter()
const execStore = useExecSessionStore()
const xtermStore = useXtermStore()
const manager = useKeyboardManager()

const execPanelRef = ref<InstanceType<typeof ExecPanel>>()

// Generate stable tabId for routed view (based on route params)
const execTabId = computed(() => {
  const { cluster, resourceType, name } = route.params
  const ns = route.query.ns || ''
  const container = route.query.container || ''
  return `exec-view-${cluster}-${ns}-${resourceType}-${name}-${container}`
})

// Build ResourceRef from route params
// Route: /c/:cluster/:resourceType/:name/exec?ns=X&container=Y
const resource = computed<ResourceRef>(() => ({
  clusterId: route.params.cluster as string,
  namespace: (route.query.ns as string) || '',
  name: route.params.name as string,
  kind: route.params.resourceType as string,
  container: (route.query.container as string) || undefined,
}))

function goBack() {
  router.back()
}

// === Keyboard Layer (for Escape to go back) ===
const layerId = `exec-view-${Date.now()}`
const DOUBLE_TAP_THRESHOLD = 300 // ms, matches codebase pattern
let lastEscTime = 0

function handleExecKey(event: KeyboardEvent, _context: HandlerContext): boolean | 'pass' {
  if (event.code === 'Escape') {
    // Ignore held Escape key (repeated events)
    if (event.repeat) return 'pass'

    const now = Date.now()
    if (now - lastEscTime < DOUBLE_TAP_THRESHOLD && lastEscTime > 0) {
      // Double-tap Escape: navigate back
      lastEscTime = 0
      goBack()
      return true // Handled - preventDefault + stopPropagation
    }

    // Single Escape: record time, pass to xterm for vim/terminal apps
    // 'pass' = Block lower layers (prevent global.escape) but allow DOM propagation
    lastEscTime = now
    return 'pass'
  }
  return false
}

// Capture tabId at mount time — route.params updates to new route BEFORE
// onUnmounted fires in Vue Router 4, so computed execTabId would give wrong value.
let mountedTabId = ''

onMounted(() => {
  mountedTabId = execTabId.value

  manager.registerLayer({
    id: layerId,
    priority: 20, // Same as LogsView
    handlers: new Map([['*', handleExecKey]]),
    enabled: true,
  })
})

onUnmounted(() => {
  manager.unregisterLayer(layerId)

  // Cleanup session and terminal when leaving routed view
  // (unlike panel mode where they survive for tab switching)
  execStore.destroySession(mountedTabId)
  xtermStore.destroy(mountedTabId)
  // ExecPanel's shell/container picks stay under this key in tabFilters on
  // purpose: a later visit to the same target restores them (by design —
  // ~100 bytes per distinct target per app session).
})
</script>

<style scoped>
.exec-view {
  display: flex;
  flex-direction: column;
  height: 100%;
}

.detail-header {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--border);
}

.back-btn {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 12px;
  font-size: 0.875rem;
  color: var(--muted-foreground);
  background: transparent;
  border: 1px solid var(--border);
  border-radius: 6px;
  cursor: pointer;
  transition: color 0.15s, border-color 0.15s;
}

.back-btn:hover {
  color: var(--foreground);
  border-color: var(--ring);
}

.kbd {
  margin-left: 4px;
  padding: 2px 6px;
  font-size: 0.65rem;
  font-family: monospace;
  background: var(--muted);
  border-radius: 4px;
  opacity: 0.7;
}

.breadcrumb {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.875rem;
  flex: 1;
}

.resource-type {
  color: var(--muted-foreground);
  text-transform: capitalize;
}

.separator {
  color: var(--muted-foreground);
}

.namespace {
  color: var(--muted-foreground);
}

.name {
  color: var(--foreground);
  font-weight: 500;
}

.container {
  color: var(--primary);
  font-family: monospace;
  font-size: 0.8em;
}

.view-label {
  padding: 4px 8px;
  font-size: 0.75rem;
  font-weight: 500;
  color: var(--primary);
  background: var(--primary)/10;
  border-radius: 4px;
}
</style>
