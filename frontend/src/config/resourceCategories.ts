/**
 * Resource Categories - Configuration for navigation grouping
 *
 * Maps Kubernetes resource types to navigation categories.
 * Unknown resources (CRDs) automatically go to 'custom' category.
 *
 * Usage:
 *   import { RESOURCE_CATEGORIES, CATEGORIES, getCategory } from '@/config/resourceCategories'
 *
 *   const category = getCategory('pods')     // 'workloads'
 *   const category = getCategory('mycrd')    // 'custom' (fallback)
 */

/**
 * Category metadata for UI
 */
export interface CategoryInfo {
  /** Display title */
  title: string
  /** Icon name (for lucide-vue-next or custom) */
  icon: string
  /** Sort order in navigation */
  order: number
}

/**
 * Navigation categories with metadata
 */
export const CATEGORIES: Record<string, CategoryInfo> = {
  workloads: {
    title: 'Workloads',
    icon: 'box',
    order: 1,
  },
  config: {
    title: 'Config',
    icon: 'settings',
    order: 2,
  },
  network: {
    title: 'Network',
    icon: 'network',
    order: 3,
  },
  storage: {
    title: 'Storage',
    icon: 'hard-drive',
    order: 4,
  },
  cluster: {
    title: 'Cluster',
    icon: 'server',
    order: 5,
  },
  custom: {
    title: 'Custom Resources',
    icon: 'puzzle',
    order: 6,
  },
}

/**
 * Mapping of resource types (plural names) to categories
 *
 * Resources not listed here will be placed in 'custom' category.
 */
export const RESOURCE_CATEGORIES: Record<string, string> = {
  // === Workloads ===
  pods: 'workloads',
  deployments: 'workloads',
  replicasets: 'workloads',
  statefulsets: 'workloads',
  daemonsets: 'workloads',
  jobs: 'workloads',
  cronjobs: 'workloads',
  replicationcontrollers: 'workloads',

  // === Config ===
  configmaps: 'config',
  secrets: 'config',
  serviceaccounts: 'config',
  resourcequotas: 'config',
  limitranges: 'config',
  horizontalpodautoscalers: 'config',
  poddisruptionbudgets: 'config',
  priorityclasses: 'config',

  // === Network ===
  services: 'network',
  endpoints: 'network',
  endpointslices: 'network',
  ingresses: 'network',
  ingressclasses: 'network',
  networkpolicies: 'network',

  // === Storage ===
  persistentvolumes: 'storage',
  persistentvolumeclaims: 'storage',
  storageclasses: 'storage',
  volumeattachments: 'storage',
  csidrivers: 'storage',
  csinodes: 'storage',

  // === Cluster ===
  nodes: 'cluster',
  namespaces: 'cluster',
  events: 'cluster',
  clusterroles: 'cluster',
  clusterrolebindings: 'cluster',
  roles: 'cluster',
  rolebindings: 'cluster',
  leases: 'cluster',
  componentstatuses: 'cluster',
  customresourcedefinitions: 'cluster',
  mutatingwebhookconfigurations: 'cluster',
  validatingwebhookconfigurations: 'cluster',
}

/**
 * Get category for a resource type
 *
 * @param resourceType - Plural resource name (e.g., 'pods', 'deployments')
 * @returns Category key ('workloads', 'config', etc.) or 'custom' if not found
 */
export function getCategory(resourceType: string): string {
  return RESOURCE_CATEGORIES[resourceType] ?? 'custom'
}

/**
 * Get category info for a resource type
 */
export function getCategoryInfo(resourceType: string): CategoryInfo {
  const category = getCategory(resourceType)
  return CATEGORIES[category]
}

/**
 * Get sorted category keys
 */
export function getSortedCategories(): string[] {
  return Object.entries(CATEGORIES)
    .sort(([, a], [, b]) => a.order - b.order)
    .map(([key]) => key)
}
