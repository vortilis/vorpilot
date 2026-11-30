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
import { ref, computed, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Settings2, AlertCircle, Loader2, FileJson } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useTopology, type TopologyResource } from './composables/useTopology'
import type { TopologyOptions } from '@/services/adapters/types'
import { kindToResourceType, isVirtualNode } from './utils/kindMapping'
import TopologyCanvas from './components/TopologyCanvas.vue'
import TopologyOptionsDialog from './components/TopologyOptionsDialog.vue'
import { useTopologySelection } from './composables/useTopologySelection'
import ManifestExportDialog from './components/ManifestExportDialog.vue'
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

// Options dialog visibility
const showOptionsDialog = ref(false)

// Use topology composable
const { graph, errors, isLoading, options, fetchTopology, updateOptions } = useTopology()

// Selection state for multi-select manifest export
const selection = useTopologySelection(graph)

const selectedNodes = computed(() =>
  graph.value
    ? graph.value.nodes.filter(n => selection.isSelected(n.id))
    : []
)

const showManifestDialog = ref(false)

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

// Handle options change from dialog
function onOptionsConfirm(newOptions: Omit<TopologyOptions, 'timeoutSeconds' | 'maxNodes'>) {
  showOptionsDialog.value = false
  updateOptions(newOptions)
  if (resource.value && clusterId.value) {
    fetchTopology(clusterId.value, resource.value)
  }
}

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
        <Button
          v-if="graph"
          variant="ghost"
          size="icon"
          :disabled="!selection.hasSelection.value"
          :title="selection.hasSelection.value
            ? `Export manifests (${selection.selectedCount.value} selected)`
            : 'Select nodes to export manifests'"
          @click="showManifestDialog = true"
        >
          <FileJson class="size-4" />
        </Button>
        <Button variant="ghost" size="icon" @click="showOptionsDialog = true">
          <Settings2 class="size-4" />
        </Button>
      </template>
    </ReportPageHeader>

    <!-- Main content -->
    <div class="flex-1 relative overflow-hidden">
      <!-- Loading state -->
      <div v-if="isLoading" class="absolute inset-0 flex items-center justify-center bg-background/80">
        <div class="flex items-center gap-2 text-muted-foreground">
          <Loader2 class="size-5 animate-spin" />
          <span>Loading topology...</span>
        </div>
      </div>

      <!-- Error state -->
      <div v-else-if="errors.length > 0 && !graph" class="absolute inset-0 flex items-center justify-center p-4">
        <div class="max-w-md p-4 rounded-lg border border-destructive/50 bg-destructive/10">
          <div class="flex items-center gap-2 text-destructive font-medium mb-1">
            <AlertCircle class="size-4" />
            <span>Failed to load topology</span>
          </div>
          <p class="text-sm text-muted-foreground">
            {{ errors[0]?.message || 'Unknown error' }}
          </p>
        </div>
      </div>

      <!-- Missing params state -->
      <div v-else-if="!hasResource" class="absolute inset-0 flex items-center justify-center p-4">
        <div class="max-w-md p-4 rounded-lg border border-muted bg-muted/50 text-center">
          <p class="font-medium mb-1">Missing resource parameters</p>
          <p class="text-sm text-muted-foreground">
            URL must include resource, name, and ns query params.
            Example: ?resource=deployments&amp;name=my-app&amp;ns=default
          </p>
        </div>
      </div>

      <!-- Topology canvas -->
      <TopologyCanvas
        v-else-if="graph"
        :graph="graph"
        :selection="selection"
        @node-click="onNodeClick"
      />

      <!-- Partial errors banner -->
      <div
        v-if="errors.length > 0 && graph"
        class="absolute bottom-4 left-4 max-w-md p-3 rounded-lg border border-yellow-500/50 bg-yellow-500/10"
      >
        <div class="flex items-center gap-2 text-yellow-600 dark:text-yellow-400 text-sm">
          <AlertCircle class="size-4" />
          <span>{{ errors.length }} resource(s) could not be loaded</span>
        </div>
      </div>
    </div>

    <!-- Options Dialog -->
    <TopologyOptionsDialog
      v-model:open="showOptionsDialog"
      :initial-options="options"
      @confirm="onOptionsConfirm"
    />

    <!-- Manifest dialog -->
    <ManifestExportDialog
      v-model:open="showManifestDialog"
      :cluster-id="clusterId"
      :nodes="selectedNodes"
    />
    </div>
  </div>
</template>
