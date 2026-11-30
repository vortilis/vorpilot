/**
 * useNavigation - Dynamic navigation from Discovery API
 *
 * Builds navigation structure from discoveryStore resources,
 * grouping by categories and filtering by watchable resources.
 *
 * Key format for routes:
 * - Core API: just resource name (e.g., 'pods')
 * - Non-core: group.resource (e.g., 'apps.deployments')
 *
 * Label shows group when there's a collision:
 * - Normal: 'Pods'
 * - Collision: 'Pods (metrics.k8s.io)'
 *
 * Usage:
 *   const { categories, isReady, isLoading } = useNavigation()
 *
 * Returns empty array when:
 * - Discovery status !== 'ready'
 * - No resources available
 */
import { computed } from 'vue'
import { storeToRefs } from 'pinia'
import { useDiscoveryStore, buildResourceKey } from '@/stores/discoveryStore'
import {
  CATEGORIES,
  getCategory,
  getSortedCategories,
  type CategoryInfo,
} from '@/config/resourceCategories'
import type { ApiResource } from '@/services/adapters/types'

/**
 * Navigation item representing a single resource type
 */
export interface NavItem {
  /** Unique key for routing (group.resource or just resource for core) */
  key: string
  /** Resource name (plural, e.g., 'pods') */
  name: string
  /** Display label (e.g., 'Pods') */
  label: string
  /** API group shown as badge when name collides across groups (e.g., 'events.k8s.io') */
  apiGroup?: string
  /** Route path (e.g., '/c/:cluster/pods') */
  path: string
  /** Whether resource is namespaced */
  namespaced: boolean
  /** API group (empty for core) */
  group: string
  /** API version */
  version: string
}

/**
 * Sub-group within a navigation category (e.g., CRDs grouped by API group)
 */
export interface NavSubGroup {
  /** API group name used as sub-group key (e.g., 'events.k8s.io') */
  groupName: string
  /** Resources belonging to this API group */
  items: NavItem[]
}

/**
 * Navigation category with items
 */
export interface NavCategory {
  /** Category key (e.g., 'workloads') */
  key: string
  /** Category title for display */
  title: string
  /** Category icon name */
  icon: string
  /** Sort order */
  order: number
  /** Resources in this category */
  items: NavItem[]
  /** Optional sub-groups for categories that group items (e.g., custom CRDs by API group) */
  subGroups?: NavSubGroup[]
}

/**
 * Group navigation items by API group.
 * Returns sub-groups sorted alphabetically by group name.
 * Items within each sub-group sorted alphabetically by label.
 *
 * Note: input items may already be sorted at category level, but grouping
 * scatters them across sub-groups, so we re-sort within each sub-group.
 *
 * @param items - NavItems to group (all should have .group field)
 * @returns Array of NavSubGroup, one per unique API group
 */
export function groupByApiGroup(items: NavItem[]): NavSubGroup[] {
  const grouped = new Map<string, NavItem[]>()

  for (const item of items) {
    const groupKey = item.group || 'core'
    if (!grouped.has(groupKey)) {
      grouped.set(groupKey, [])
    }
    grouped.get(groupKey)!.push(item)
  }

  // Sort items within each group alphabetically by label
  for (const groupItems of grouped.values()) {
    groupItems.sort((a, b) => a.label.localeCompare(b.label))
  }

  // Build sub-groups sorted by group name
  return Array.from(grouped.entries())
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([groupName, groupItems]) => ({
      groupName,
      items: groupItems,
    }))
}

/**
 * Capitalize first letter of each word
 */
function toTitleCase(str: string): string {
  return str
    .replace(/([A-Z])/g, ' $1') // Add space before capitals
    .replace(/^./, (s) => s.toUpperCase()) // Capitalize first
    .trim()
}

/**
 * Convert resource name to display label
 * e.g., 'configmaps' -> 'Config Maps', 'pods' -> 'Pods'
 */
function getResourceLabel(resource: ApiResource): string {
  // Use Kind if available (already properly cased)
  if (resource.kind) {
    // Pluralize: Pod -> Pods, Deployment -> Deployments
    const kind = resource.kind
    if (kind.endsWith('s') || kind.endsWith('x') || kind.endsWith('ch') || kind.endsWith('sh')) {
      return kind + 'es'
    }
    if (kind.endsWith('y') && !['a', 'e', 'i', 'o', 'u'].includes(kind[kind.length - 2])) {
      return kind.slice(0, -1) + 'ies'
    }
    return kind + 's'
  }
  // Fallback to name
  return toTitleCase(resource.name)
}

/**
 * Get API group string for badge display when name collides across groups.
 * Returns undefined if no collision or resource is core (no group).
 */
function getCollisionGroup(resource: ApiResource, hasCollision: boolean): string | undefined {
  if (hasCollision && resource.group) {
    return resource.group
  }
  return undefined
}

/**
 * Build navigation from Discovery resources
 */
export function useNavigation() {
  const discoveryStore = useDiscoveryStore()
  const { status, resourceList } = storeToRefs(discoveryStore)

  const isReady = computed(() => status.value === 'ready')
  const isLoading = computed(() => status.value === 'loading')

  /**
   * Navigation categories with items
   */
  const categories = computed<NavCategory[]>(() => {
    // Return empty if not ready
    if (status.value !== 'ready') {
      return []
    }

    // Group resources by category
    const grouped = new Map<string, NavItem[]>()

    for (const resource of resourceList.value) {
      // Skip null/invalid resources
      if (!resource || !resource.verbs) {
        continue
      }

      // Filter: only resources that support 'watch' verb
      if (!resource.verbs.includes('watch')) {
        continue
      }

      // Skip subresources (contain '/')
      if (resource.name.includes('/')) {
        continue
      }

      const categoryKey = getCategory(resource.name)

      if (!grouped.has(categoryKey)) {
        grouped.set(categoryKey, [])
      }

      // Build unique key for routing
      const resourceKey = buildResourceKey(resource.group, resource.name)
      // Check if this resource name has collisions
      const collision = discoveryStore.hasCollision(resource.name)

      grouped.get(categoryKey)!.push({
        key: resourceKey,
        name: resource.name,
        label: getResourceLabel(resource),
        apiGroup: getCollisionGroup(resource, collision),
        path: `/${resourceKey}`,
        namespaced: resource.namespaced,
        group: resource.group,
        version: resource.version,
      })
    }

    // Build categories in sorted order
    const result: NavCategory[] = []
    for (const categoryKey of getSortedCategories()) {
      const items = grouped.get(categoryKey)
      if (!items || items.length === 0) {
        continue
      }

      const categoryInfo: CategoryInfo = CATEGORIES[categoryKey]

      // Sort items alphabetically within category
      items.sort((a, b) => a.label.localeCompare(b.label))

      const category: NavCategory = {
        key: categoryKey,
        title: categoryInfo.title,
        icon: categoryInfo.icon,
        order: categoryInfo.order,
        items,
      }

      // For 'custom' category, compute sub-groups by API group
      if (categoryKey === 'custom') {
        category.subGroups = groupByApiGroup(items)
      }

      result.push(category)
    }

    return result
  })

  /**
   * Flat list of all navigation items
   */
  const allItems = computed<NavItem[]>(() => {
    return categories.value.flatMap((cat) => cat.items)
  })

  /**
   * Find navigation item by resource key (group.resource or just resource for core)
   */
  function findItem(resourceKey: string): NavItem | undefined {
    return allItems.value.find((item) => item.key === resourceKey)
  }

  /**
   * Find navigation item by resource name (may return first match if collisions)
   */
  function findItemByName(resourceName: string): NavItem | undefined {
    return allItems.value.find((item) => item.name === resourceName)
  }

  return {
    // State
    categories,
    allItems,
    isReady,
    isLoading,

    // Methods
    findItem,
    findItemByName,
  }
}
