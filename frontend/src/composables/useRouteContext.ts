/**
 * useRouteContext - Extract resource context from current route
 *
 * Provides reactive access to route parameters for resource views:
 * - clusterId from route.params.cluster
 * - namespace from route.query.ns (null = All namespaces)
 * - resourceType from route.meta.resourceType
 *
 * URL Structure (from router):
 * - /c/:cluster/:resource → list view (all namespaces)
 * - /c/:cluster/:resource?ns=X → list view (specific namespace)
 * - /c/:cluster/:resource/:name?ns=X → detail view
 *
 * Usage:
 * ```typescript
 * const { clusterId, namespace, resourceType, isDetailView } = useRouteContext()
 *
 * // Build slot key for cache
 * if (clusterId.value && resourceType.value) {
 *   const gvr = discoveryStore.getGVR(resourceType.value)
 *   const isNamespaced = discoveryStore.isNamespaced(resourceType.value)
 *   const slotKey = buildSlotKeyFromGVR(gvr, namespace.value, isNamespaced)
 * }
 * ```
 */
import { computed, type ComputedRef } from 'vue'
import { useRoute } from 'vue-router'

export interface UseRouteContextReturn {
  /**
   * Current cluster ID from route.params.cluster
   * undefined if not on a cluster-scoped route
   */
  clusterId: ComputedRef<string | undefined>

  /**
   * Current namespace from route.query.ns
   * null means "All namespaces" mode
   */
  namespace: ComputedRef<string | null>

  /**
   * Resource type from route.meta.resourceType
   * e.g., 'pods', 'deployments', 'services'
   * undefined if route doesn't define resourceType
   */
  resourceType: ComputedRef<string | undefined>

  /**
   * Whether this is a detail view (has :name param)
   * From route.meta.isDetail
   */
  isDetailView: ComputedRef<boolean>

  /**
   * Resource name from route.params.name (for detail views)
   */
  resourceName: ComputedRef<string | undefined>

  /**
   * Display label from route.meta.label
   */
  label: ComputedRef<string | undefined>

  /**
   * Icon name from route.meta.icon
   */
  icon: ComputedRef<string | undefined>
}

/**
 * Extract resource context from current route
 */
export function useRouteContext(): UseRouteContextReturn {
  const route = useRoute()

  const clusterId = computed<string | undefined>(() => {
    const cluster = route.params.cluster
    if (typeof cluster === 'string' && cluster) {
      // Decode URI-encoded cluster ID (e.g., ARN with %2F for /)
      return decodeURIComponent(cluster)
    }
    return undefined
  })

  const namespace = computed<string | null>(() => {
    const ns = route.query.ns
    return typeof ns === 'string' && ns ? ns : null
  })

  const resourceType = computed<string | undefined>(() => {
    // First try meta (explicit routes), then params (catch-all route)
    const rtMeta = route.meta.resourceType
    if (typeof rtMeta === 'string') return rtMeta

    const rtParam = route.params.resourceType
    return typeof rtParam === 'string' && rtParam ? rtParam : undefined
  })

  const isDetailView = computed<boolean>(() => {
    return route.meta.isDetail === true
  })

  const resourceName = computed<string | undefined>(() => {
    const name = route.params.name
    return typeof name === 'string' && name ? name : undefined
  })

  const label = computed<string | undefined>(() => {
    const l = route.meta.label
    return typeof l === 'string' ? l : undefined
  })

  const icon = computed<string | undefined>(() => {
    const i = route.meta.icon
    return typeof i === 'string' ? i : undefined
  })

  return {
    clusterId,
    namespace,
    resourceType,
    isDetailView,
    resourceName,
    label,
    icon,
  }
}
