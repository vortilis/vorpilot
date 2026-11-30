/**
 * useRelatedResource — one-shot getResource composable for detail sections.
 *
 * Fetches a specific resource by (clusterId, namespace, resourceType, name) on mount.
 * Returns reactive resource object, loading flag, and error string.
 * Cleans up on unmount.
 */
import { ref, onMounted, onUnmounted } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { GetResourceRequest } from '@/services/adapters/types-actions'

export interface UseRelatedResourceOptions {
  clusterId: string
  namespace: string
  resourceType: string
  name: string
}

export function useRelatedResource(options: UseRelatedResourceOptions) {
  const client = useScoutClient()
  const resource = ref<Record<string, unknown> | null>(null)
  const loading = ref(false)
  const error = ref<string | null>(null)

  // Track if component is still mounted to prevent state updates after unmount
  let mounted = true

  async function fetch(): Promise<void> {
    loading.value = true
    error.value = null
    try {
      const req: GetResourceRequest = {
        clusterId: options.clusterId,
        namespace: options.namespace,
        resourceType: options.resourceType,
        name: options.name,
      }
      if (!client.getResource) {
        if (mounted) error.value = 'getResource not available on current adapter'
        return
      }
      const response = await client.getResource(req)
      if (mounted) {
        resource.value = response.object as Record<string, unknown>
      }
    } catch (e) {
      if (mounted) {
        error.value = e instanceof Error ? e.message : 'Failed to fetch'
      }
    } finally {
      if (mounted) loading.value = false
    }
  }

  onMounted(() => fetch())

  onUnmounted(() => {
    mounted = false
    resource.value = null
    error.value = null
  })

  return { resource, loading, error }
}
