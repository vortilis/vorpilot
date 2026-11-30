<template>
  <div class="relative h-full w-full">
    <div class="topology-route-view">
    <header class="detail-header">
      <BackButton @click="goBack" />

      <div class="breadcrumb">
        <span class="resource-type">{{ resourceType }}</span>
        <span class="separator">/</span>
        <span v-if="namespace" class="namespace">{{ namespace }}</span>
        <span v-if="namespace" class="separator">/</span>
        <span class="name">{{ name }}</span>
      </div>

      <div class="flex items-center gap-1 ml-auto">
        <!-- Pin button -->
        <Button
          v-if="isPinnable"
          variant="ghost"
          size="icon"
          class="size-8"
          :class="[
            isCurrentViewPinned ? 'text-primary' : 'text-muted-foreground',
            isPinDisabled && 'opacity-50 cursor-not-allowed',
          ]"
          :aria-disabled="isPinDisabled"
          :title="pinTooltip"
          @click="togglePin"
        >
          <Pin class="size-4" :fill="isCurrentViewPinned ? 'currentColor' : 'none'" />
        </Button>

        <Button
          variant="ghost"
          size="icon"
          class="size-8"
          title="Details"
          @click="goToDetail"
        >
          <FileText class="size-4" />
        </Button>
        <Button
          variant="ghost"
          size="icon"
          class="size-8"
          title="Refresh"
          @click="refreshTopology"
        >
          <RefreshCw class="size-4" />
        </Button>
      </div>
    </header>

    <TopologyTab
      :key="refreshKey"
      :cluster-id="cluster"
      :resource-type="resourceType"
      :resource-name="name"
      :namespace="namespace"
      class="flex-1"
    />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * TopologyRouteView - Full-screen routed view for topology visualization.
 *
 * Thin wrapper around TopologyTab with navigation header.
 * Route: /c/:cluster/:resourceType/:name/topology?ns=X
 *
 * Keyboard shortcuts:
 * - Escape → Navigate back
 */
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { FileText, RefreshCw, Pin } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { BackButton } from '@/components/ui/back-button'
import TopologyTab from '@/features/reports/components/TopologyTab.vue'
import { isTopologyAvailable } from '@/features/reports/utils/kindMapping'
import { useKeyboardManager } from '@/composables/keyboard'
import { usePinAction } from '@/composables/usePinAction'
import type { HandlerContext } from '@/composables/keyboard/types'

const route = useRoute()
const router = useRouter()
const manager = useKeyboardManager()

// Pin action
const {
  isPinnable,
  isCurrentViewPinned,
  isPinDisabled,
  pinTooltip,
  togglePin,
} = usePinAction()

// Route params
const cluster = computed(() => route.params.cluster as string)
const resourceType = computed(() => route.params.resourceType as string)
const namespace = computed(() => (route.query.ns as string) || '')
const name = computed(() => route.params.name as string)

function goBack() {
  router.back()
}

// Refresh: remount TopologyTab to re-fetch data
const refreshKey = ref(0)
function refreshTopology() {
  refreshKey.value++
}

// Direct link to resource detail page
function goToDetail() {
  router.push({
    name: 'resource-detail',
    params: { cluster: cluster.value, resourceType: resourceType.value, name: name.value },
    query: namespace.value ? { ns: namespace.value } : undefined,
  })
}

// Keyboard handler (pattern: FileBrowserView)
function handleEscape(_event: KeyboardEvent, context: HandlerContext): boolean {
  if (context.isInputFocused) return false
  goBack()
  return true
}

// Layer ID — pre-defined const, registerLayer returns void
const layerId = `topology-route-view-${Date.now()}`

onMounted(() => {
  // Guard: redirect if topology not available for this resource type
  if (!isTopologyAvailable(resourceType.value)) {
    router.replace({
      name: 'resource-detail',
      params: { cluster: cluster.value, resourceType: resourceType.value, name: name.value },
      query: route.query,
    })
    return
  }

  // Register keyboard layer (pattern: FileBrowserView)
  manager.registerLayer({
    id: layerId,
    priority: 20,
    handlers: new Map([
      ['Escape', handleEscape],
    ]),
    enabled: true,
  })
})

onUnmounted(() => {
  manager.unregisterLayer(layerId)
})
</script>

<style scoped>
.topology-route-view {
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

.breadcrumb {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.875rem;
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
</style>
