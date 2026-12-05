/**
 * useClusterNamespaces — a cluster's namespaces for the kubeconfig page's
 * namespace pick. Read once, with the unary ListResources (Scout reads the
 * API directly: no informer, no subscription), through the first of the given
 * contexts the catalog shows healthy — a cluster that is not on line is not
 * asked. names stays null when nothing could be read (no healthy context, the
 * user may not list namespaces, an error): the form then asks for a name. An
 * answer to an older request is dropped.
 */
import { ref, shallowRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useClustersStore } from '@/stores/clustersStore'
import { isHealthyStatus } from '@/lib/clusterDisplay'

export function useClusterNamespaces() {
  const client = useScoutClient()
  const clustersStore = useClustersStore()
  const names = shallowRef<string[] | null>(null)
  const loading = ref(false)
  let request = 0

  /** Reads the namespaces through the first healthy of contexts. */
  async function load(contexts: readonly string[]): Promise<void> {
    const id = ++request
    names.value = null
    const healthy = new Set(clustersStore.clusters.filter(c => isHealthyStatus(c.status)).map(c => c.context))
    const context = contexts.find(name => healthy.has(name))
    if (!context || !client.listResources) return
    loading.value = true
    try {
      const response = await client.listResources({ clusterId: context, namespace: '', resourceType: 'namespaces' })
      if (id !== request) return
      names.value = response.items
        .map(item => (item.metadata as { name?: unknown } | undefined)?.name)
        .filter((name): name is string => typeof name === 'string')
        .sort((a, b) => a.localeCompare(b))
    } catch (error) {
      console.warn('[useClusterNamespaces] Namespaces could not be read:', error)
    } finally {
      if (id === request) loading.value = false
    }
  }

  function reset(): void {
    request++
    names.value = null
    loading.value = false
  }

  return { names, loading, load, reset }
}
