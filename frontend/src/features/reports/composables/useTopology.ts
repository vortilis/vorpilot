/**
 * useTopology - Composable for topology API calls and state management
 *
 * Manages:
 * - API calls to getTopology
 * - Graph state (nodes, edges)
 * - Loading and error states
 * - Options persistence (localStorage)
 *
 * A change of the options asks for the graph again by itself; the old one stays
 * until the new one is there. A request nobody waits for any more is stopped, in
 * the hub too: building a graph takes many reads of the cluster.
 */
import { ref, computed, onScopeDispose } from 'vue'
import { useDebounceFn, useStorage } from '@vueuse/core'
import { useScoutClient } from '@/services/scoutClient'
import { parseResourceKey } from '@/stores/discoveryStore'
import { GATEWAY_API_GROUP } from '@/utils/kindMapping'
import type {
  TopologyGraph,
  TopologyPolicyCheck,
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

/** The options the user chooses, all of them set */
export type TopologyChoices = Required<Omit<TopologyOptions, 'timeoutSeconds' | 'maxNodes'>>

export const MAX_TOPOLOGY_DEPTH = 5

export const DEFAULT_TOPOLOGY_OPTIONS: Readonly<TopologyChoices> = {
  maxDepth: 2,
  includePods: false,
  includeRbac: true,
  includeNetwork: true,
  includeStorage: true,
  includeConfig: true,
  includeScaling: true,
  checkNetworkPolicies: true,
}

/** localStorage key for topology options */
const STORAGE_KEY = 'vorp-topology-choices'

/**
 * The key of the versions that had the check of network policies off by default.
 * They stored every option as soon as a graph was opened, so the "off" in there
 * is nobody's choice; the others are kept.
 */
const OLD_STORAGE_KEY = 'vorp-topology-options'

function takeOldOptions(): TopologyChoices {
  let old: Partial<TopologyChoices> | null = null
  try {
    old = JSON.parse(localStorage.getItem(OLD_STORAGE_KEY) ?? 'null') as Partial<TopologyChoices> | null
    localStorage.removeItem(OLD_STORAGE_KEY)
  } catch {
    // Not readable: the defaults
  }
  const choices = { ...DEFAULT_TOPOLOGY_OPTIONS, ...old, checkNetworkPolicies: true }
  const depth = Math.round(Number(choices.maxDepth))
  choices.maxDepth = depth >= 1 && depth <= MAX_TOPOLOGY_DEPTH ? depth : DEFAULT_TOPOLOGY_OPTIONS.maxDepth
  return choices
}

/**
 * Singleton: Options persisted to localStorage.
 * Must be outside useTopology() so all callers share the same ref.
 * Another browser tab's changes are not taken over: the options would no longer
 * be those of the graph on the screen.
 */
const storedOptions = useStorage<TopologyChoices>(STORAGE_KEY, takeOldOptions(), undefined,
  { mergeDefaults: true, listenToStorageChanges: false })

/** The options panel is unfolded: the panel shows it, the canvas leaves it room */
export const topologyPanelOpen = useStorage('vorp-topology-panel-open', true)

/** How long to wait for more changes of the options before asking */
const SETTLE_MS = 300

export function useTopology() {
  const adapter = useScoutClient()

  // State (per-instance)
  const graph = ref<TopologyGraph | null>(null)
  const errors = ref<TopologyError[]>([])
  const policyCheck = ref<TopologyPolicyCheck>()
  const isLoading = ref(false)

  // Merge stored user options with fixed API settings
  const options = computed(() => ({
    ...storedOptions.value,
    timeoutSeconds: 30,
    maxNodes: 100,
  }))

  let shown: { clusterId: string; resource: TopologyResource } | undefined
  let running = new AbortController() // of the request whose answer is waited for
  let disposed = false
  onScopeDispose(() => {
    disposed = true
    running.abort()
  })

  /**
   * Fetch topology for a resource. The graph of another resource goes at once.
   */
  async function fetchTopology(clusterId: string, resource: TopologyResource): Promise<void> {
    shown = { clusterId, resource }
    graph.value = null
    await load()
  }

  async function load(): Promise<void> {
    if (!shown || disposed) return
    const { clusterId, resource } = shown
    if (!adapter.getTopology) {
      errors.value = [{
        resourceId: '',
        message: 'Topology API not available',
        code: 'API_ERROR',
      }]
      isLoading.value = false
      return
    }

    running.abort()
    const { signal } = running = new AbortController()
    isLoading.value = true

    // Extract simple resource name from full key (e.g., 'apps.deployments' → 'deployments')
    // Scout API expects simple plural name, not full key with group; the Gateway
    // API's types go by the full key, as Istio has a "gateways" too
    const { group, name: simpleResourceType } = parseResourceKey(resource.resourceType)

    let answer: { graph: TopologyGraph | null; errors: TopologyError[]; policyCheck?: TopologyPolicyCheck }
    try {
      answer = await adapter.getTopology({
        clusterId,
        namespace: resource.namespace,
        resourceType: group === GATEWAY_API_GROUP ? resource.resourceType : simpleResourceType,
        name: resource.name,
        options: options.value,
      }, signal)
    } catch (error) {
      answer = {
        graph: null,
        errors: [{
          resourceId: `${resource.resourceType}/${resource.namespace}/${resource.name}`,
          message: error instanceof Error ? error.message : String(error),
          code: 'API_ERROR',
        }],
      }
    }
    if (signal.aborted) return // a later one is under way, or has answered
    graph.value = answer.graph
    errors.value = answer.errors
    policyCheck.value = answer.policyCheck
    isLoading.value = false
  }

  const loadSettled = useDebounceFn(load, SETTLE_MS)

  /**
   * Update options (persisted to localStorage) and ask for the graph with them
   */
  function updateOptions(newOptions: Partial<TopologyChoices>): void {
    storedOptions.value = { ...storedOptions.value, ...newOptions }
    if (!shown) return
    running.abort() // the answer to the old options is of no use
    isLoading.value = true
    void loadSettled()
  }

  return {
    // State
    graph,
    errors,
    policyCheck,
    isLoading,
    options,

    // Actions
    fetchTopology,
    updateOptions,
  }
}

export type Topology = ReturnType<typeof useTopology>

// Re-export types for convenience
export type { TopologyGraph, TopologyNode, TopologyEdge, TopologyError, TopologyOptions }
