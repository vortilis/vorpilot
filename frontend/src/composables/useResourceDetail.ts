/**
 * useResourceDetail - Composable for loading single resource details via GetManifest API
 *
 * Features:
 * - Loads resource via GetManifest (JSON format, no yaml parser needed)
 * - MaybeRefOrGetter for reactive options (supports prev/next navigation)
 * - Auto-refetch on options change
 * - Loading/error/success states
 * - Manual refresh capability
 */
import { ref, watch, toValue, type MaybeRefOrGetter, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'

// ============================================================
// Types
// ============================================================

/**
 * Options with support for reactive values via MaybeRefOrGetter.
 * Allows passing getters like `() => cluster.value` for reactivity.
 */
export interface UseResourceDetailOptions {
  clusterId: MaybeRefOrGetter<string>
  namespace: MaybeRefOrGetter<string | undefined>
  resourceType: MaybeRefOrGetter<string>
  name: MaybeRefOrGetter<string>
}

/**
 * Owner reference from K8s resource metadata.
 */
export interface OwnerReference {
  apiVersion: string
  kind: string
  name: string
  uid: string
  controller?: boolean
  blockOwnerDeletion?: boolean
}

/**
 * K8s resource metadata.
 */
export interface ResourceMetadata {
  name: string
  namespace?: string
  uid: string
  creationTimestamp: string
  resourceVersion: string
  labels?: Record<string, string>
  annotations?: Record<string, string>
  ownerReferences?: OwnerReference[]
  generation?: number
  finalizers?: string[]
}

/**
 * Parsed K8s resource structure.
 */
export interface ParsedResource {
  apiVersion: string
  kind: string
  metadata: ResourceMetadata
  spec?: Record<string, unknown>
  status?: Record<string, unknown>
  // Top-level data field present in ConfigMap and Secret resources
  data?: Record<string, unknown>
}

export type ResourceDetailStatus = 'idle' | 'loading' | 'success' | 'error'

export interface UseResourceDetailReturn {
  resource: Ref<ParsedResource | null>
  status: Ref<ResourceDetailStatus>
  error: Ref<string | null>
  resourceVersion: Ref<string | null>
  refresh: () => Promise<void>
}

// ============================================================
// Composable
// ============================================================

export function useResourceDetail(options: UseResourceDetailOptions): UseResourceDetailReturn {
  const client = useScoutClient()

  const resource = ref<ParsedResource | null>(null)
  const status = ref<ResourceDetailStatus>('idle')
  const error = ref<string | null>(null)
  const resourceVersion = ref<string | null>(null)

  async function refresh() {
    // Check if getManifest is available
    if (!client.getManifest) {
      error.value = 'GetManifest API not available'
      status.value = 'error'
      return
    }

    // Guard: don't fetch if name is empty (prevents API errors)
    const name = toValue(options.name)
    if (!name) {
      status.value = 'idle'
      return
    }

    status.value = 'loading'
    error.value = null

    try {
      const result = await client.getManifest({
        clusterId: toValue(options.clusterId),
        namespace: toValue(options.namespace) ?? '',
        resourceType: toValue(options.resourceType), // API uses resourceType
        name,
        format: 'json', // JSON - no yaml parser needed
      })

      // Parse JSON manifest
      resource.value = JSON.parse(result.manifest) as ParsedResource
      resourceVersion.value = result.resourceVersion
      status.value = 'success'
    } catch (e) {
      error.value = e instanceof Error ? e.message : 'Failed to load resource'
      status.value = 'error'
      console.error('[useResourceDetail] Failed to load resource:', e)
    }
  }

  // Initial fetch
  refresh()

  // Refetch on options change (reactive via toValue)
  watch(
    () => [
      toValue(options.clusterId),
      toValue(options.namespace),
      toValue(options.resourceType),
      toValue(options.name),
    ],
    () => refresh(),
    { flush: 'sync' } // Immediate reaction to navigation
  )

  return {
    resource,
    status,
    error,
    resourceVersion,
    refresh,
  }
}
