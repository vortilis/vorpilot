/**
 * useTopology - Composable for topology API calls and state management
 *
 * Manages:
 * - API calls to getTopology
 * - Graph state (nodes, edges)
 * - Loading and error states
 * - Options persistence (localStorage)
 */
import { ref, computed } from 'vue'
import { useStorage } from '@vueuse/core'
import { useScoutClient } from '@/services/scoutClient'
import { parseResourceKey } from '@/stores/discoveryStore'
import type {
  TopologyGraph,
  TopologyError,
  TopologyOptions,
  TopologyNode,
  TopologyEdge,
} from '@/services/adapters/types'

/** Resource identifier for topology query */
export interface TopologyResource {
  resourceType: string  // Plural: "deployments", "services"
  name: string
  namespace: string     // Empty for cluster-scoped
}

/**
 * Default topology options (user-configurable subset)
 * Exported for TopologyOptionsDialog default values
 */
export const DEFAULT_TOPOLOGY_OPTIONS: Omit<TopologyOptions, 'timeoutSeconds' | 'maxNodes'> = {
  maxDepth: 2,
  includePods: false,
  includeRbac: true,
  includeNetwork: true,
  includeStorage: true,
  includeConfig: true,
  includeScaling: true,
  checkNetworkPolicies: false,
}

/** localStorage key for topology options */
const STORAGE_KEY = 'vorp-topology-options'

/**
 * Singleton: Options persisted to localStorage.
 * Must be outside useTopology() so all callers share the same ref.
 */
const storedOptions = useStorage<Omit<TopologyOptions, 'timeoutSeconds' | 'maxNodes'>>(
  STORAGE_KEY,
  DEFAULT_TOPOLOGY_OPTIONS
)

export function useTopology() {
  const adapter = useScoutClient()

  // State (per-instance)
  const graph = ref<TopologyGraph | null>(null)
  const errors = ref<TopologyError[]>([])
  const isLoading = ref(false)

  // Merge stored user options with fixed API settings
  const options = computed<TopologyOptions>(() => ({
    ...storedOptions.value,
    timeoutSeconds: 30,
    maxNodes: 100,
  }))

  /**
   * Fetch topology for a resource
   */
  async function fetchTopology(clusterId: string, resource: TopologyResource): Promise<void> {
    if (!adapter.getTopology) {
      errors.value = [{
        resourceId: '',
        message: 'Topology API not available',
        code: 'API_ERROR',
      }]
      return
    }

    isLoading.value = true
    errors.value = []
    graph.value = null

    // Extract simple resource name from full key (e.g., 'apps.deployments' → 'deployments')
    // Scout API expects simple plural name, not full key with group
    const { name: simpleResourceType } = parseResourceKey(resource.resourceType)

    const request = {
      clusterId,
      namespace: resource.namespace,
      resourceType: simpleResourceType,
      name: resource.name,
      options: options.value,
    }

    try {
      const response = await adapter.getTopology(request)
      graph.value = response.graph
      errors.value = response.errors
    } catch (error) {
      errors.value = [{
        resourceId: `${resource.resourceType}/${resource.namespace}/${resource.name}`,
        message: error instanceof Error ? error.message : String(error),
        code: 'API_ERROR',
      }]
    } finally {
      isLoading.value = false
    }
  }

  /**
   * Reset state
   */
  function reset(): void {
    graph.value = null
    errors.value = []
    isLoading.value = false
  }

  /**
   * Update options (persisted to localStorage)
   */
  function updateOptions(newOptions: Omit<TopologyOptions, 'timeoutSeconds' | 'maxNodes'>): void {
    storedOptions.value = { ...storedOptions.value, ...newOptions }
  }

  return {
    // State
    graph,
    errors,
    isLoading,
    options,

    // Actions
    fetchTopology,
    reset,
    updateOptions,
  }
}

// Re-export types for convenience
export type { TopologyGraph, TopologyNode, TopologyEdge, TopologyError, TopologyOptions }
