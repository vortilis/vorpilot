/**
 * useManifest - Composable for fetching resource manifests via GetManifest API
 *
 * Provides:
 * - fetch() - load manifest for a resource (JSON parsed)
 * - reset() - clear state on dialog close
 * - Reactive isLoading, error, manifest, resource state
 *
 * Used by action dialogs (Scale, SetImage, SetEnv, Label) to fetch
 * current resource state before showing form.
 */
import { ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'

export function useManifest() {
  const client = useScoutClient()
  const manifest = ref<string | null>(null)
  const resource = ref<Record<string, unknown> | null>(null)
  const isLoading = ref(false)
  const error = ref<string | null>(null)

  /**
   * Fetch manifest for a resource.
   * Parses JSON response into resource ref for easy access.
   */
  async function fetch(params: {
    clusterId: string
    namespace: string
    resourceType: string
    name: string
  }) {
    if (!client.getManifest) {
      throw new Error('GetManifest not supported by current adapter')
    }

    isLoading.value = true
    error.value = null

    try {
      const response = await client.getManifest({
        ...params,
        format: 'json',
      })
      manifest.value = response.manifest
      resource.value = JSON.parse(response.manifest)
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e)
      manifest.value = null
      resource.value = null
    } finally {
      isLoading.value = false
    }
  }

  /**
   * Reset state. Call when dialog closes.
   */
  function reset() {
    manifest.value = null
    resource.value = null
    error.value = null
  }

  return { manifest, resource, isLoading, error, fetch, reset }
}
