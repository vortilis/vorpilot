/**
 * TopologyNode - Custom node component for Vue Flow
 *
 * Displays resource info with icon, status indicator, and summary.
 * Color-coded by group type.
 */
<script setup lang="ts">
import { computed, toRaw } from 'vue'
import { Handle, Position } from '@vue-flow/core'
import {
  Box,
  Network,
  Settings,
  HardDrive,
  Shield,
  TrendingUp,
  Cloud,
} from 'lucide-vue-next'
import type { TopologyNode, TopologyNodeGroup, TopologyNodeStatus } from '@/services/adapters/types'
import { Checkbox } from '@/components/ui/checkbox'
import { isVirtualNode } from '../../utils/kindMapping'
import type { TopologySelection } from '../../composables/useTopologySelection'

const props = defineProps<{
  id: string
  data: TopologyNode & { _selection?: TopologySelection }
}>()

// Group to icon mapping
const groupIcons: Record<TopologyNodeGroup, typeof Box> = {
  UNSPECIFIED: Box,
  WORKLOAD: Box,
  NETWORK: Network,
  CONFIG: Settings,
  STORAGE: HardDrive,
  IDENTITY: Shield,
  SCALING: TrendingUp,
  EXTERNAL: Cloud,
  EXTERNAL_MANUAL: Cloud,
}

// Group to border color mapping
const groupColors: Record<TopologyNodeGroup, string> = {
  UNSPECIFIED: 'border-muted-foreground',
  WORKLOAD: 'border-blue-500',
  NETWORK: 'border-green-500',
  CONFIG: 'border-orange-500',
  STORAGE: 'border-purple-500',
  IDENTITY: 'border-yellow-500',
  SCALING: 'border-cyan-500',
  EXTERNAL: 'border-primary',
  EXTERNAL_MANUAL: 'border-muted-foreground',
}

// Status to indicator color mapping (semantic tokens)
const statusColors: Record<TopologyNodeStatus, string> = {
  UNSPECIFIED: 'bg-muted-foreground',
  HEALTHY: 'bg-status-success',
  WARNING: 'bg-status-warning',
  ERROR: 'bg-status-error',
  UNKNOWN: 'bg-muted-foreground',
}

const iconComponent = computed(() => groupIcons[props.data.group] || Box)
const borderColor = computed(() => groupColors[props.data.group] || 'border-muted-foreground')
const statusColor = computed(() => statusColors[props.data.status] || 'bg-muted-foreground')

// Check if this is an External node
const isExternal = computed(() => props.data.kind === 'External')

// Parse endpoints for External nodes (comma-separated IPs)
const externalEndpoints = computed(() => {
  if (!isExternal.value || !props.data.summary?.endpoints) return []
  return props.data.summary.endpoints.split(',').map((ip: string) => ip.trim())
})

// External node type (LoadBalancer, Manual, Headless)
const externalType = computed(() => props.data.summary?.type ?? '')

// Format summary for display (summary can be null from API)
const summaryText = computed(() => {
  if (!props.data.summary || isExternal.value) return ''
  const { problem, ...rest } = props.data.summary
  if (problem) return problem
  // Show first 2 summary items; a map comes in no order
  return Object.entries(rest).sort(([a], [b]) => a.localeCompare(b)).slice(0, 2).map(([k, v]) => `${k}: ${v}`).join(' | ')
})

// Vue Flow wraps node data in reactive(), which auto-unwraps refs inside nested objects.
// Use toRaw to preserve the original ref-based reactivity of the selection object.
const selection = toRaw(props.data._selection) as TopologySelection | undefined

// Guard: virtual nodes (External) have no K8s manifest — no checkbox
const showCheckbox = computed(() => !isVirtualNode(props.data.kind))

// Checkbox is checked if this node's id is in the selection set
const isChecked = computed(() => selection?.isSelected(props.id) ?? false)

// Checkbox is visible when: node is hovered OR any node is already selected
// Visibility controlled via CSS group-hover + conditional class
const alwaysShowCheckbox = computed(() => selection?.hasSelection.value ?? false)

function onCheckboxClick(event: MouseEvent): void {
  event.stopPropagation()          // prevent Vue Flow node-click navigation
  selection?.toggle(props.id)
}
</script>

<template>
  <div
    class="topology-node group px-3 py-2 rounded-lg border-2 bg-card shadow-xs min-w-[180px] w-min"
    :class="borderColor"
  >
    <!-- Header with icon and kind (determines card width) -->
    <div class="flex items-center gap-2 whitespace-nowrap">
      <!-- Checkbox: hidden until hover (group-hover) or hasSelection -->
      <div
        v-if="showCheckbox"
        class="shrink-0"
        :class="alwaysShowCheckbox ? 'visible' : 'invisible group-hover:visible'"
        @click="onCheckboxClick"
      >
        <Checkbox
          :model-value="isChecked"
          tabindex="-1"
          class="pointer-events-none"
        />
      </div>
      <component :is="iconComponent" class="size-4 text-muted-foreground shrink-0" />
      <span class="text-xs text-muted-foreground font-mono">{{ data.kind }}</span>
      <!-- Status indicator -->
      <div
        class="size-2 rounded-full ml-auto shrink-0"
        :class="statusColor"
        :title="data.status"
      />
    </div>

    <!-- Content (constrained to header width via contain) -->
    <div class="overflow-hidden" style="contain: inline-size">
      <!-- Name -->
      <div class="font-medium text-sm mt-1 truncate" :title="data.name">
        {{ data.name }}
      </div>

      <!-- Namespace (if any) -->
      <div v-if="data.namespace" class="text-xs text-muted-foreground truncate">
        {{ data.namespace }}
      </div>

      <!-- External node: type + endpoints -->
      <template v-if="isExternal">
        <div v-if="externalType" class="text-xs text-muted-foreground mt-1">
          {{ externalType }}
        </div>
        <div
          v-for="ip in externalEndpoints"
          :key="ip"
          class="text-xs text-muted-foreground truncate font-mono"
          :title="ip"
        >
          {{ ip }}
        </div>
      </template>

      <!-- Regular summary -->
      <div v-else-if="summaryText" class="text-xs text-muted-foreground mt-1 truncate" :title="summaryText">
        {{ summaryText }}
      </div>
    </div>

    <!-- Handles for edges -->
    <Handle type="target" :position="Position.Top" class="bg-primary!" />
    <Handle type="source" :position="Position.Bottom" class="bg-primary!" />
  </div>
</template>

<style>
.topology-node .vue-flow__handle {
  width: 8px;
  height: 8px;
  border: 2px solid var(--background);
}
</style>
