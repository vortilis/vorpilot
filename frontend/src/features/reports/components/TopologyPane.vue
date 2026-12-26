<script setup lang="ts">
/**
 * TopologyPane - The graph of one resource with its options and notices over it.
 * Shared by the Topology tab of a resource and the topology report; the request
 * and the selection are theirs (useTopology, useTopologySelection).
 *
 * While a graph with other options is on its way, the old one stays, dimmed.
 */
import { computed, ref, watch } from 'vue'
import { AlertCircle, Loader2 } from 'lucide-vue-next'
import type { Topology } from '../composables/useTopology'
import type { TopologySelection } from '../composables/useTopologySelection'
import TopologyCanvas from './TopologyCanvas.vue'
import TopologyNotices from './TopologyNotices.vue'
import TopologyOptionsPanel from './TopologyOptionsPanel.vue'

const props = defineProps<{
  topology: Topology
  selection: TopologySelection
}>()

const emit = defineEmits<{ 'node-click': [nodeId: string] }>()

const graph = computed(() => props.topology.graph.value)
const errors = computed(() => props.topology.errors.value)
const loading = computed(() => props.topology.isLoading.value)

// The canvas fits the view to its first graph: another graph is another canvas
const version = ref(0)
watch(graph, () => { version.value++ })
</script>

<template>
  <div class="relative h-full w-full overflow-hidden" :aria-busy="loading">
    <TopologyCanvas
      v-if="graph"
      :key="version"
      class="transition-opacity"
      :class="{ 'opacity-50': loading }"
      :graph="graph"
      :selection="selection"
      @node-click="emit('node-click', $event)"
    />

    <div v-else-if="loading" class="absolute inset-0 flex items-center justify-center gap-2 text-muted-foreground">
      <Loader2 class="size-5 animate-spin" />
      <span>Loading topology...</span>
    </div>

    <div v-else-if="errors.length > 0" class="absolute inset-0 flex items-center justify-center p-4">
      <div class="max-w-md rounded-lg border border-destructive/50 bg-destructive/10 p-4">
        <div class="mb-1 flex items-center gap-2 font-medium text-destructive">
          <AlertCircle class="size-4" />
          <span>Failed to load topology</span>
        </div>
        <p class="text-sm text-muted-foreground">{{ errors[0]?.message || 'Unknown error' }}</p>
      </div>
    </div>

    <TopologyNotices v-if="graph && !loading" :graph="graph" :errors="errors" />

    <TopologyOptionsPanel
      :options="topology.options.value"
      :loading="loading"
      :has-graph="!!graph"
      :policy-check="topology.policyCheck.value"
      @change="topology.updateOptions"
    />
  </div>
</template>
