/**
 * TopologyView - Topology visualization route
 *
 * Displays K8s resource dependency graph using Vue Flow.
 * Resource is parsed from URL query params for direct URL access (bookmarks).
 * Primary access is through ResourceDetailPage Topology tab.
 *
 * URL: /c/:cluster/reports/topology?resource=deployments&name=my-app&ns=default
 */
<script setup lang="ts">
import { computed, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useTopology, type TopologyResource } from './composables/useTopology'
import { kindToResourceType, isVirtualNode } from './utils/kindMapping'
import TopologyExport from './components/TopologyExport.vue'
import TopologyPane from './components/TopologyPane.vue'
import { useTopologySelection } from './composables/useTopologySelection'
import ReportPageHeader from './components/ReportPageHeader.vue'

const route = useRoute()
// PRESERVE — `router` is still consumed by `onNodeClick` below
// (router.push({ name: 'resource-detail', ... }) to open the clicked
// resource). Easy to over-trim during refactor since the new header owns
// its own back navigation; this comment is the safety net. The immediate
// watch on `resource` calls `fetchTopology` only and does NOT consume
// `router` — do not be misled by inspecting only the watch body.
const router = useRouter()

// Get cluster from route params. Raw (un-encoded) — fetchTopology() below
// passes this to the gRPC adapter which expects the raw cluster ID.
const clusterId = computed(() => route.params.cluster as string)

// Percent-encoded form for the URL fallback (per project convention — see
// useGlobalKeyboard.ts, router/index.ts). Cluster IDs may contain
// URI-reserved characters (e.g. arn:aws:eks:.../foo).
const clusterIdEncoded = computed(() => encodeURIComponent(clusterId.value))

// Parse resource from query params
const resource = computed((): TopologyResource | null => {
  const { resource, name, ns } = route.query
  if (!resource || !name) return null
  return {
    resourceType: resource as string,
    name: name as string,
    namespace: (ns as string) || '',
  }
})

// Check if required params are present
const hasResource = computed(() => resource.value !== null)

const topology = useTopology()
const { graph, fetchTopology } = topology

// Selection state for multi-select manifest export
const selection = useTopologySelection(graph)

// Dynamic title for the header, mirroring the previous subtitle copy.
const headerTitle = computed(() => {
  if (!resource.value) return 'Topology'
  const ns = resource.value.namespace ? ` (${resource.value.namespace})` : ''
  return `Topology: ${resource.value.resourceType}/${resource.value.name}${ns}`
})

// Fetch topology when resource changes
watch(resource, async (res) => {
  if (res && clusterId.value) {
    await fetchTopology(clusterId.value, res)
  }
}, { immediate: true })

// Handle node click - navigate to resource detail page
function onNodeClick(nodeId: string): void {
  const parts = nodeId.split('/')
  const kind = parts[0]

  // Skip navigation for virtual nodes (External, etc.)
  if (isVirtualNode(kind)) {
    return
  }

  const namespace = parts[1] || ''
  const name = parts[2] || ''
  const resourceType = kindToResourceType(kind)

  router.push({
    name: 'resource-detail',
    params: {
      cluster: clusterId.value,
      resourceType,
      name,
    },
    query: namespace ? { ns: namespace } : undefined,
  })
}

</script>

<template>
  <div class="relative h-full w-full">
    <div class="flex flex-col h-full">
    <!-- Header -->
    <ReportPageHeader
      :title="headerTitle"
      :fallback-route="() => `/c/${clusterIdEncoded}`"
    >
      <template #actions>
        <TopologyExport v-if="graph" :cluster-id="clusterId" :graph="graph" :selection="selection" />
      </template>
    </ReportPageHeader>

    <!-- Main content -->
    <div class="flex-1 relative overflow-hidden">
      <TopologyPane v-if="hasResource" :topology="topology" :selection="selection" @node-click="onNodeClick" />

      <!-- Missing params state -->
      <div v-else class="absolute inset-0 flex items-center justify-center p-4">
        <div class="max-w-md p-4 rounded-lg border border-muted bg-muted/50 text-center">
          <p class="font-medium mb-1">Missing resource parameters</p>
          <p class="text-sm text-muted-foreground">
            URL must include resource, name, and ns query params.
            Example: ?resource=deployments&amp;name=my-app&amp;ns=default
          </p>
        </div>
      </div>
    </div>
    </div>
  </div>
</template>
