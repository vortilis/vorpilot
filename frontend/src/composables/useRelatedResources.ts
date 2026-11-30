/**
 * useRelatedResources — one-shot listResources composable for detail sections.
 *
 * Fetches all resources of a given type in a namespace on mount.
 * Returns reactive items[], loading flag, and error string.
 * No pagination (detail sections show all items for a single resource context).
 * Cleans up on unmount by clearing reactive state.
 */
import { ref, onMounted, onUnmounted } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { ListResourcesRequest } from '@/services/adapters/types-actions'

export interface UseRelatedResourcesOptions {
  clusterId: string
  namespace: string
  resourceType: string
  fieldSelector?: string
}

export function useRelatedResources(options: UseRelatedResourcesOptions) {
  const client = useScoutClient()
  const items = ref<Record<string, unknown>[]>([])
  const loading = ref(false)
  const error = ref<string | null>(null)

  // Track if component is still mounted to prevent state updates after unmount
  let mounted = true

  async function fetch(): Promise<void> {
    loading.value = true
    error.value = null
    try {
      const req: ListResourcesRequest = {
        clusterId: options.clusterId,
        namespace: options.namespace,
        resourceType: options.resourceType,
        ...(options.fieldSelector ? { fieldSelector: options.fieldSelector } : {}),
      }
      if (!client.listResources) {
        if (mounted) error.value = 'listResources not available on current adapter'
        return
      }
      const response = await client.listResources(req)
      if (mounted) {
        items.value = response.items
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
    // Prevent stale state updates after unmount
    mounted = false
    items.value = []
    error.value = null
  })

  return { items, loading, error }
}
