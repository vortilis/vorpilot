<script lang="ts" setup>
/**
 * ResourceDetailPage - Resource detail view
 *
 * URL pattern: /c/:cluster/:resourceType/:name?ns=X
 *
 * Shows GenericDetail overview with navigation buttons
 * for Topology (when available) and Refresh.
 *
 * Keyboard shortcuts (global):
 * - Escape / Backspace → Back to list
 *
 * Data source: useResourceDetailLive — single watchResources subscription
 * that delivers live updates (ADDED/MODIFIED/METRICS_UPDATE/DELETED).
 * Container statuses are computed locally from resource + containerMetrics.
 *
 * A Secret or ConfigMap without ?ns= opens nothing: a list's cache
 * keeps their keys without values, and for a user who can read only some
 * namespaces Scout answers a request without the namespace from list caches.
 * The page asks for ?ns= so it always reads the object whole; no stream,
 * actions, hotkeys or pin act on a resource it cannot name.
 */
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Button } from '@/components/ui/button'
import { BackButton } from '@/components/ui/back-button'
import { Share2, Layers, RefreshCw, Loader2, AlertCircle, ChevronDown, Pin } from 'lucide-vue-next'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import GenericDetail from './components/details/GenericDetail.vue'
import { useResourceDetailLive } from '@/composables/useResourceDetailLive'
import { parseAllContainerStatuses } from '@/utils/parseContainerStatus'
import { isTopologyAvailable } from '@/features/reports/utils/kindMapping'
import { getDetailDescriptor } from '@/config/detailDescriptorConfig'
import type { DetailDescriptor } from '@/config/detailDescriptorConfig'
import { useDetailSubscriptions } from '@/composables/useDetailSubscriptions'
import { useDetailActions } from './composables/useDetailActions'
import { useDetailActionKeyboard } from './composables/useDetailActionKeyboard'
import { resolveActionIcon } from './composables/actionIconMap'
import { formatHotkey } from '@/composables/keyboard/hotkeyRegistry'
import { usePinAction } from '@/composables/usePinAction'

const route = useRoute()
const router = useRouter()

// Route params and query
const cluster = computed(() => route.params.cluster as string)
const resourceType = computed(() => (route.meta.resourceType as string) || (route.params.resourceType as string))
const namespace = computed(() => route.query.ns as string | undefined)
const name = computed(() => route.params.name as string)

// Kinds whose values a list's cache does not keep: with the
// namespace the page reads the object whole for every user.
const NAMESPACE_REQUIRED_KINDS = new Set(['secrets', 'configmaps'])
const namespaceMissing = computed(() => NAMESPACE_REQUIRED_KINDS.has(resourceType.value) && !namespace.value)

// Check if topology is available for this resource type
const showTopologyTab = computed(() => isTopologyAvailable(resourceType.value))

// Back navigation
function goBack() {
  router.back()
}

// Navigate to topology sub-route
function goToTopology() {
  router.push({
    name: 'resource-topology',
    params: { cluster: cluster.value, resourceType: resourceType.value, name: name.value },
    query: namespace.value ? { ns: namespace.value } : undefined,
  })
}

// Show "All Resources" entry point only on Namespace detail pages
const showAllResources = computed(() => resourceType.value === 'namespaces')

// Navigate to all-resources sub-route.
function goToAllResources() {
  router.push({
    name: 'resource-all-resources',
    params: { cluster: cluster.value, resourceType: resourceType.value, name: name.value },
    query: namespace.value ? { ns: namespace.value } : undefined,
  })
}

// Live resource data — single watchResources subscription
const { resource, containerMetrics, status, error, reconnect } = useResourceDetailLive({
  clusterId: () => cluster.value,
  namespace: () => namespace.value,
  resourceType: () => resourceType.value,
  resourceName: () => name.value,
  enabled: () => !namespaceMissing.value,
})

// Descriptor lookup — computed, reacts to resource kind changes
const descriptor = computed<DetailDescriptor>(() => {
  if (!resource.value) {
    // Empty descriptor while resource not yet loaded
    return { sections: [], subscriptions: [] }
  }
  return getDetailDescriptor(resource.value.kind)
})

// Container statuses — computed from live resource + metrics merge
// parseAllContainerStatuses extracts containers from object (pure, single arg)
// Metrics merged separately in .map() — keeps parser pure and testable
const containerStatuses = computed(() => {
  if (!resource.value) return []
  const entries = parseAllContainerStatuses(resource.value as unknown as Record<string, unknown>)
  if (containerMetrics.value.size === 0) return entries
  return entries.map(e => {
    const usage = containerMetrics.value.get(e.name)
    return usage ? { ...e, cpuUsage: usage.cpu, memoryUsage: usage.memory } : e
  })
})

// Live subscriptions — events only (container data flows from useResourceDetailLive)
// useDetailSubscriptions and inner composables accept MaybeRefOrGetter<string | undefined>
// and apply ?? '' internally
const { events } = useDetailSubscriptions({
  clusterId: () => cluster.value,
  namespace: () => namespace.value,
  resourceType: () => resourceType.value,
  resourceName: () => name.value,
  resourceKind: () => resource.value?.kind ?? '',
  descriptor: () => descriptor.value,
})

// Pin action
const {
  isPinnable,
  isCurrentViewPinned,
  isPinDisabled,
  pinTooltip,
  togglePin,
} = usePinAction()

// Detail page actions: the Actions menu and its hotkeys act on the same resource
const detailTarget = {
  clusterId: () => cluster.value,
  resourceType: () => resourceType.value,
  name: () => name.value,
  namespace: () => namespace.value,
}
const {
  actions: flatActions,
  executeAction,
  hasActions,
} = useDetailActions(detailTarget)
useDetailActionKeyboard(detailTarget, () => !namespaceMissing.value)
</script>

<template>
  <div class="resource-detail-page">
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
        <!-- Actions dropdown -->
        <DropdownMenu v-if="hasActions && !namespaceMissing">
          <DropdownMenuTrigger as-child>
            <Button variant="outline" size="sm" class="h-8 gap-1">
              Actions
              <ChevronDown class="size-3.5" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" class="w-56">
            <DropdownMenuItem
              v-for="action in flatActions"
              :key="action.id"
              :class="{ 'text-destructive': action.id === 'action.delete' }"
              @select="executeAction(action)"
            >
              <component
                :is="resolveActionIcon(action.icon)"
                v-if="action.icon"
                class="mr-2 size-4"
              />
              <span>{{ action.label }}</span>
              <DropdownMenuShortcut v-if="action.keys.length > 0">
                {{ formatHotkey(action) }}
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>

        <!-- Pin button -->
        <Button
          v-if="isPinnable && !namespaceMissing"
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

        <!-- All Resources button (Namespace only) -->
        <Button
          v-if="showAllResources"
          variant="ghost"
          size="icon"
          class="size-8"
          title="All resources"
          @click="goToAllResources"
        >
          <Layers class="size-4" />
        </Button>

        <!-- Topology button -->
        <Button
          v-if="showTopologyTab && !namespaceMissing"
          variant="ghost"
          size="icon"
          class="size-8"
          title="Topology"
          @click="goToTopology"
        >
          <Share2 class="size-4" />
        </Button>
        <Button
          v-if="!namespaceMissing"
          variant="ghost"
          size="icon"
          class="size-8"
          :disabled="status === 'loading'"
          title="Refresh"
          @click="reconnect"
        >
          <RefreshCw :class="['size-4', status === 'loading' && 'animate-spin']" />
        </Button>
      </div>
    </header>

    <!-- Detail content -->
    <div class="detail-content">
      <!-- A Secret or ConfigMap whose namespace the link does not name -->
      <div v-if="namespaceMissing" class="status-state" data-testid="detail-namespace-missing">
        <AlertCircle class="size-6" />
        <span>This link does not name the namespace of {{ name }}.</span>
        <span>Open it from the list to see its data.</span>
      </div>

      <!-- Loading state -->
      <div v-else-if="status === 'loading'" class="status-state">
        <Loader2 class="size-6 animate-spin" />
        <span>Loading resource...</span>
      </div>

      <!-- Error state -->
      <div v-else-if="status === 'error'" class="status-state error">
        <AlertCircle class="size-6" />
        <span>{{ error }}</span>
        <Button variant="outline" size="sm" @click="reconnect">Retry</Button>
      </div>

      <!-- Detail content -->
      <GenericDetail
        v-else-if="resource"
        :resource="resource"
        :cluster-id="cluster"
        :descriptor="descriptor"
        :events="events"
        :container-statuses="containerStatuses"
      />
    </div>
  </div>
</template>

<style scoped>
.resource-detail-page {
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

.detail-content {
  flex: 1;
  overflow: auto;
  padding: 16px;
  margin: 0;
}

/* Loading/Error states */
.status-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  height: 200px;
  color: var(--muted-foreground);
}

.status-state.error {
  color: var(--destructive);
}
</style>
