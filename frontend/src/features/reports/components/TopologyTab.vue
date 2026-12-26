<script setup lang="ts">
/**
 * TopologyTab - Wrapper component for Topology tab in ResourceDetailPage
 *
 * Asks for the graph of the resource, shows it (TopologyPane) and opens the
 * topology of a clicked node.
 *
 * Usage:
 * ```vue
 * <TopologyTab
 *   v-if="activeTab === 'topology'"
 *   :cluster-id="clusterId"
 *   :resource-type="resourceType"
 *   :resource-name="resourceName"
 *   :namespace="namespace"
 * />
 * ```
 */
import { computed, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useTopology, type TopologyResource } from '../composables/useTopology'
import { kindToResourceType, isVirtualNode, isTopologyAvailable } from '../utils/kindMapping'
import TopologyExport from './TopologyExport.vue'
import TopologyPane from './TopologyPane.vue'
import { useTopologySelection } from '../composables/useTopologySelection'

const props = defineProps<{
  clusterId: string
  resourceType: string
  resourceName: string
  namespace: string
}>()

const router = useRouter()
const topology = useTopology()
const { graph, fetchTopology } = topology

// Selection state for multi-select manifest export
const selection = useTopologySelection(graph)  // graph is already a ref from useTopology()

// Resource for API
const resource = computed<TopologyResource>(() => ({
  resourceType: props.resourceType,
  name: props.resourceName,
  namespace: props.namespace,
}))

// Fetch on mount and when resource changes
watch(resource, async (res) => {
  if (props.clusterId && res.name) {
    await fetchTopology(props.clusterId, res)
  }
}, { immediate: true })

// Handle node click - navigate to that resource's topology (or detail as fallback)
function onNodeClick(nodeId: string) {
  const parts = nodeId.split('/')
  const kind = parts[0]

  // Skip navigation for virtual nodes (External, etc.)
  if (isVirtualNode(kind)) {
    return
  }

  const namespace = parts[1] || ''
  const name = parts[2] || ''
  const resourceType = kindToResourceType(kind)
  const routeName = isTopologyAvailable(resourceType) ? 'resource-topology' : 'resource-detail'

  router.push({
    name: routeName,
    params: {
      cluster: props.clusterId,
      resourceType,
      name,
    },
    query: namespace ? { ns: namespace } : undefined,
  })
}
</script>

<template>
  <div class="h-full flex flex-col">
    <!-- Header -->
    <div class="flex items-center justify-between px-4 py-2 border-b border-border">
      <div class="text-sm text-muted-foreground">
        Dependency graph for {{ resourceType }}/{{ resourceName }}
      </div>
      <TopologyExport v-if="graph" :cluster-id="clusterId" :graph="graph" :selection="selection" />
    </div>

    <TopologyPane class="min-h-0 flex-1" :topology="topology" :selection="selection" @node-click="onNodeClick" />
  </div>
</template>
