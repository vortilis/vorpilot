<script setup lang="ts">
/**
 * TopologyExport - The "Export manifest" button of a topology graph and its
 * dialog. With nothing ticked the button is off, not `disabled`: such a one gets
 * no pointer and no focus, and could not say what it waits for.
 */
import { computed, ref } from 'vue'
import { FileJson } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'
import type { TopologyGraph } from '@/services/adapters/types'
import type { TopologySelection } from '../composables/useTopologySelection'
import ManifestExportDialog from './ManifestExportDialog.vue'

const props = defineProps<{
  clusterId: string
  graph: TopologyGraph
  selection: TopologySelection
}>()

const open = ref(false)
const count = computed(() => props.selection.selectedCount.value)
const nodes = computed(() => props.graph.nodes.filter((node) => props.selection.isSelected(node.id)))
</script>

<template>
  <TooltipProvider>
    <Tooltip :delay-duration="200">
      <TooltipTrigger as-child>
        <Button
          variant="ghost"
          size="sm"
          :aria-disabled="count === 0"
          :class="{ 'cursor-default opacity-50 hover:bg-transparent': count === 0 }"
          data-testid="topology-export"
          @click="open = count > 0"
        >
          <FileJson class="size-4" />
          Export manifest{{ count > 0 ? ` (${count})` : '' }}
        </Button>
      </TooltipTrigger>
      <TooltipContent side="bottom">
        {{ count > 0
          ? `Export the manifests of ${count} selected resource${count === 1 ? '' : 's'}`
          : 'Select resources first: point at one on the graph and tick its box' }}
      </TooltipContent>
    </Tooltip>
  </TooltipProvider>
  <ManifestExportDialog v-model:open="open" :cluster-id="clusterId" :nodes="nodes" />
</template>
