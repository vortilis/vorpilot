/**
 * useEnvFromFetch — Lazy fetch composable for envFrom ConfigMap/Secret keys.
 *
 * Fetches ConfigMap/Secret data via getManifest on demand (popover open).
 * Caches results per type:name key — subsequent opens are instant.
 * ConfigMap: shows keys + values. Secret: shows keys only (values hidden).
 *
 * Used by ContainerCard (live pod containers) and TemplateContainerCard (template spec).
 * Same pattern as SetEnvDialog but extracted for reuse.
 */
import { ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'

export interface EnvFromCacheEntry {
  entries: { key: string; value?: string }[]
  loading: boolean
  error?: string
}

export function useEnvFromFetch(
  getClusterId: () => string,
  getNamespace: () => string | undefined,
) {
  const client = useScoutClient()
  const envFromCache = ref<Map<string, EnvFromCacheEntry>>(new Map())

  function cacheKey(type: string, name: string): string {
    return `${type}:${name}`
  }

  async function fetchEnvFromKeys(
    type: 'ConfigMap' | 'Secret',
    name: string,
    prefix?: string,
  ): Promise<void> {
    const key = cacheKey(type, name)
    const cached = envFromCache.value.get(key)
    if (cached && !cached.loading && !cached.error) return
    if (!client.getManifest) return

    envFromCache.value.set(key, { entries: [], loading: true })

    try {
      const response = await client.getManifest({
        clusterId: getClusterId(),
        namespace: getNamespace() ?? '',
        resourceType: type === 'ConfigMap' ? 'configmaps' : 'secrets',
        name,
        format: 'json',
      })

      const manifest = JSON.parse(response.manifest) as Record<string, unknown>
      const data = manifest.data as Record<string, string> | undefined
      const isSecret = type === 'Secret'

      const entries = data
        ? Object.entries(data)
            .sort(([a], [b]) => a.localeCompare(b))
            .map(([k, v]) => ({
              key: prefix ? `${prefix}${k}` : k,
              value: isSecret ? undefined : v,
            }))
        : []

      envFromCache.value.set(key, { entries, loading: false })
    } catch (e) {
      envFromCache.value.set(key, {
        entries: [],
        loading: false,
        error: e instanceof Error ? e.message : 'Failed to fetch',
      })
    }
  }

  function handleEnvFromOpen(
    type: 'ConfigMap' | 'Secret',
    name: string,
    prefix: string | undefined,
    open: boolean,
  ): void {
    if (open) fetchEnvFromKeys(type, name, prefix)
  }

  return { envFromCache, cacheKey, fetchEnvFromKeys, handleEnvFromOpen }
}
