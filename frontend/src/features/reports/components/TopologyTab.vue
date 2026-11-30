<script setup lang="ts">
/**
 * TopologyTab - Wrapper component for Topology tab in ResourceDetailPage
 *
 * Fetches topology data and displays canvas with options dialog.
 * Handles loading/error states and node click navigation.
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
import { ref, computed, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Settings2, AlertCircle, Loader2, FileJson } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useTopology, type TopologyResource } from '../composables/useTopology'
import type { TopologyOptions } from '@/services/adapters/types'
import { kindToResourceType, isVirtualNode, isTopologyAvailable } from '../utils/kindMapping'
import TopologyCanvas from './TopologyCanvas.vue'
import TopologyOptionsDialog from './TopologyOptionsDialog.vue'
import { useTopologySelection } from '../composables/useTopologySelection'
import ManifestExportDialog from './ManifestExportDialog.vue'

const props = defineProps<{
  clusterId: string
  resourceType: string
  resourceName: string
  namespace: string
}>()

const router = useRouter()
const { graph, errors, isLoading, options, fetchTopology, updateOptions } = useTopology()

const showOptionsDialog = ref(false)

// Selection state for multi-select manifest export
const selection = useTopologySelection(graph)  // graph is already a ref from useTopology()

// Computed: selected TopologyNode data objects (for the dialog)
const selectedNodes = computed(() =>
  graph.value
    ? graph.value.nodes.filter(n => selection.isSelected(n.id))
    : []
)

const showManifestDialog = ref(false)

function onGetManifests(): void {
  if (!selection.hasSelection.value) return
  showManifestDialog.value = true
}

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

// Handle options change from dialog
function onOptionsConfirm(newOptions: Omit<TopologyOptions, 'timeoutSeconds' | 'maxNodes'>) {
  showOptionsDialog.value = false
  updateOptions(newOptions)
  fetchTopology(props.clusterId, resource.value)
}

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
    <!-- Header with Settings -->
    <div class="flex items-center justify-between px-4 py-2 border-b border-border">
      <div class="text-sm text-muted-foreground">
        Dependency graph for {{ resourceType }}/{{ resourceName }}
      </div>
      <div class="flex items-center gap-1">
        <!-- Get manifests button — shown when graph is loaded -->
        <Button
          v-if="graph"
          variant="ghost"
          size="icon"
          :disabled="!selection.hasSelection.value"
          :title="selection.hasSelection.value
            ? `Export manifests (${selection.selectedCount.value} selected)`
            : 'Select nodes to export manifests'"
          @click="onGetManifests"
        >
          <FileJson class="size-4" />
        </Button>
        <Button variant="ghost" size="icon" @click="showOptionsDialog = true">
          <Settings2 class="size-4" />
        </Button>
      </div>
    </div>

    <!-- Canvas area -->
    <div class="flex-1 relative">
      <!-- Loading -->
      <div v-if="isLoading" class="absolute inset-0 flex items-center justify-center">
        <Loader2 class="size-6 animate-spin text-muted-foreground" />
      </div>

      <!-- Error -->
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

      <!-- Canvas -->
      <TopologyCanvas
        v-else-if="graph"
        :graph="graph"
        :selection="selection"
        @node-click="onNodeClick"
      />
    </div>

    <!-- Options Dialog -->
    <TopologyOptionsDialog
      v-model:open="showOptionsDialog"
      :initial-options="options"
      @confirm="onOptionsConfirm"
    />

    <!-- Manifest export dialog -->
    <ManifestExportDialog
      v-model:open="showManifestDialog"
      :cluster-id="clusterId"
      :nodes="selectedNodes"
    />
  </div>
</template>
