/**
 * Quick Access Keyboard Layer
 *
 * Handles number keys for quick navigation (Priority 5):
 * - 0 → Reset namespace to All
 * - 1-9 → Navigate to favorite resource
 *
 * Disabled when input is focused (uses keyboard layer system).
 *
 * Usage:
 *   // In AppLayout.vue
 *   useQuickAccessKeyboard()
 */

import { useRouter } from 'vue-router'
import { useKeyboardLayer } from './useKeyboardLayer'
import { useQuickAccessStore } from '@/stores/quickAccessStore'
import { useContextStore } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'

export interface UseQuickAccessKeyboardOptions {
  /** Whether layer is enabled (default: true) */
  enabled?: boolean
}

/**
 * Register Quick Access keyboard layer.
 * Call in AppLayout to enable number shortcuts.
 */
export function useQuickAccessKeyboard(options: UseQuickAccessKeyboardOptions = {}) {
  const { enabled = true } = options

  const router = useRouter()
  const quickAccessStore = useQuickAccessStore()
  const contextStore = useContextStore()
  const discoveryStore = useDiscoveryStore()

  /**
   * Navigate to resource type
   * Uses current cluster and namespace from context
   *
   * @param name - resource name (e.g., "pods", "statefulsets")
   */
  function navigateToResource(name: string): boolean {
    const cluster = contextStore.cluster
    if (!cluster) return false

    // Check if resource exists in current cluster
    if (!discoveryStore.isReady) return false

    const resource = discoveryStore.getResource(name)
    if (!resource) {
      console.warn(`[QuickAccess] Resource "${name}" not found in cluster`)
      return false
    }

    // Build URL with namespace (if resource is namespaced)
    const ns = contextStore.namespace
    const isNamespaced = discoveryStore.isNamespaced(name)

    // Use name for routing (same as sidebar navigation)
    let path = `/c/${encodeURIComponent(cluster)}/${name}`
    if (isNamespaced && ns) {
      path += `?ns=${ns}`
    }

    router.push(path)
    return true
  }

  /**
   * Reset namespace to All. A list, an object's page and its tabs open the
   * kind's list without ?ns=. Any other page (a report, Deploy, the create
   * page) does what "All namespaces" in the sidebar does: the same address
   * without ?ns=, where ?ns= is that page's filter. The route's own
   * parameters say which: the first path segment is not always a resource
   * type (/c/x/create/…, /c/x/reports/…).
   */
  function resetNamespace(): boolean {
    const cluster = contextStore.cluster
    if (!cluster) return false

    const route = router.currentRoute.value
    const resourceType = route.params.resourceType
    if (typeof resourceType === 'string' && route.name !== 'cluster-create') {
      router.push(`/c/${encodeURIComponent(cluster)}/${encodeURIComponent(resourceType)}`)
    } else {
      contextStore.setNamespace(null)
      router.push({ path: route.path, query: { ...route.query, ns: undefined } })
    }

    return true
  }

  /** Handle slot navigation (1-9). */
  function handleSlot(slot: number): boolean {
    const item = quickAccessStore.getBySlot(slot)
    if (!item) return false

    return navigateToResource(item.name)
  }

  useKeyboardLayer({
    id: 'quickAccess',
    enabled,
    handlers: {
      'quickAccess.resetNamespace': () => resetNamespace(),
      'quickAccess.slot1': () => handleSlot(1),
      'quickAccess.slot2': () => handleSlot(2),
      'quickAccess.slot3': () => handleSlot(3),
      'quickAccess.slot4': () => handleSlot(4),
      'quickAccess.slot5': () => handleSlot(5),
      'quickAccess.slot6': () => handleSlot(6),
      'quickAccess.slot7': () => handleSlot(7),
      'quickAccess.slot8': () => handleSlot(8),
      'quickAccess.slot9': () => handleSlot(9),
    },
  })
}
