/**
 * GroupNode - Container node for grouped resources
 *
 * Displays multiple nodes of same Kind in a grid layout.
 * Used when there are 6+ nodes of the same type to reduce horizontal spread.
 */
<script setup lang="ts">
import { computed, toRaw } from 'vue'
import { Handle, Position } from '@vue-flow/core'
import type { TopologyNode } from '@/services/adapters/types'
import { Checkbox } from '@/components/ui/checkbox'
import { isVirtualNode } from '../../utils/kindMapping'
import type { TopologySelection } from '../../composables/useTopologySelection'

const props = defineProps<{
  id: string
  data: {
    kind: string
    nodes: TopologyNode[]
    gridCols: number
    _selection?: TopologySelection
  }
}>()

const emit = defineEmits<{
  (e: 'child-click', nodeId: string): void
}>()

// Vue Flow wraps node data in reactive(), which auto-unwraps refs inside nested objects.
// Use toRaw to preserve the original ref-based reactivity of the selection object.
const selection = toRaw(props.data._selection) as TopologySelection | undefined

// Virtual nodes (External) have no K8s manifest — no checkboxes for entire group
const showCheckboxes = computed(() => !isVirtualNode(props.data.kind))

// Show checkboxes always when any node is selected (not just on hover)
const alwaysShowCheckboxes = computed(() => selection?.hasSelection.value ?? false)

// Grid layout
const gridStyle = computed(() => ({
  gridTemplateColumns: `repeat(${props.data.gridCols}, 1fr)`,
}))

// Get status color for a node (semantic tokens)
function getStatusColor(status: string): string {
  switch (status) {
    case 'HEALTHY': return 'border-status-success'
    case 'WARNING': return 'border-status-warning'
    case 'ERROR': return 'border-status-error'
    default: return 'border-muted'
  }
}

// Format summary Record to string (summary can be null from API)
function formatSummary(summary: Record<string, string> | null | undefined): string {
  if (!summary) return ''
  return Object.entries(summary)
    .map(([k, v]) => `${k}: ${v}`)
    .join(', ')
}

// Handle child node click
function onChildClick(nodeId: string): void {
  emit('child-click', nodeId)
}

// Handle checkbox click on a child node
function onCheckboxClick(event: MouseEvent, nodeId: string): void {
  event.stopPropagation()
  selection?.toggle(nodeId)
}
</script>

<template>
  <div class="group-node rounded-lg border border-border bg-card/50 p-2">
    <!-- Group header -->
    <div class="text-xs font-medium text-muted-foreground mb-2 px-1">
      {{ data.kind }} ({{ data.nodes.length }})
    </div>

    <!-- Grid of child nodes -->
    <div class="grid gap-1" :style="gridStyle">
      <div
        v-for="node in data.nodes"
        :key="node.id"
        class="child-node group/child rounded border-l-2 bg-background px-2 py-1 cursor-pointer hover:bg-muted/50 transition-colors flex items-start gap-1"
        :class="getStatusColor(node.status)"
        @click="onChildClick(node.id)"
      >
        <!-- Checkbox per child node -->
        <div
          v-if="showCheckboxes"
          class="shrink-0 mt-0.5"
          :class="alwaysShowCheckboxes || selection?.isSelected(node.id) ? 'visible' : 'invisible group-hover/child:visible'"
          @click="onCheckboxClick($event, node.id)"
        >
          <Checkbox
            :model-value="selection?.isSelected(node.id) ?? false"
            tabindex="-1"
            class="pointer-events-none size-3"
          />
        </div>
        <div class="min-w-0 flex-1">
          <div class="text-xs font-medium truncate" :title="node.name">
            {{ node.name }}
          </div>
          <div v-if="node.summary && Object.keys(node.summary).length > 0" class="text-[10px] text-muted-foreground truncate" :title="formatSummary(node.summary)">
            {{ formatSummary(node.summary) }}
          </div>
        </div>
      </div>
    </div>

    <!-- Connection handles -->
    <Handle type="target" :position="Position.Top" class="!bg-primary" />
    <Handle type="source" :position="Position.Bottom" class="!bg-primary" />
  </div>
</template>

<style scoped>
.group-node {
  min-width: 200px;
  max-width: 600px;
}

.child-node {
  min-width: 90px;
  max-width: 140px;
}
</style>
