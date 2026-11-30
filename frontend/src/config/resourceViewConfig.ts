/**
 * resourceViewConfig.ts - Central configuration for resource views
 *
 * Maps resource types to their view configurations:
 * - viewMode: 'generic' (all resources use cells-based table)
 * - eventHandler: Handler type for cache updates
 *
 * Architecture:
 * - ResourceView.vue reads config to determine rendering mode
 * - ResourceTable.vue + VirtualTable.vue render using server-side cells
 * - Columns come from TABLE_DEFINITION event (Scout API)
 */
import type { EventHandlerType } from './resourceEventHandlers'
import { extractSimpleName } from '@/lib/resourceUtils'

// =============================================================================
// Types
// =============================================================================

/**
 * View configuration for a resource type
 */
export interface ResourceViewConfig {
  /** Resource type identifier (e.g., 'pods', 'deployments') */
  type: string
  /** Display label for UI */
  label: string
  /** View rendering mode (always 'generic' - cells-based) */
  viewMode: 'generic'
  /** Event handler type for cache updates */
  eventHandler: EventHandlerType
  /** Optional icon name */
  icon?: string
}

// =============================================================================
// View Configurations Registry
// =============================================================================

/**
 * Registry of resource types to view configurations
 *
 * All resources use generic views with server-side formatted cells.
 * This enables virtual scrolling with minimal memory footprint.
 */
export const VIEW_CONFIGS: Record<string, ResourceViewConfig> = {
  // ==========================================================================
  // Cluster Resources (generic views)
  // ==========================================================================

  nodes: {
    type: 'nodes',
    label: 'Nodes',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Server',
  },

  // ==========================================================================
  // Generic Views - Workloads
  // ==========================================================================

  pods: {
    type: 'pods',
    label: 'Pods',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Box',
  },

  deployments: {
    type: 'deployments',
    label: 'Deployments',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Layers',
  },

  statefulsets: {
    type: 'statefulsets',
    label: 'StatefulSets',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Database',
  },

  daemonsets: {
    type: 'daemonsets',
    label: 'DaemonSets',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Cpu',
  },

  replicasets: {
    type: 'replicasets',
    label: 'ReplicaSets',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Copy',
  },

  jobs: {
    type: 'jobs',
    label: 'Jobs',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Play',
  },

  cronjobs: {
    type: 'cronjobs',
    label: 'CronJobs',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Clock',
  },

  // ==========================================================================
  // Generic Views - Network
  // ==========================================================================

  services: {
    type: 'services',
    label: 'Services',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Network',
  },

  ingresses: {
    type: 'ingresses',
    label: 'Ingresses',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Globe',
  },

  networkpolicies: {
    type: 'networkpolicies',
    label: 'Network Policies',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Shield',
  },

  // ==========================================================================
  // Generic Views - Config
  // ==========================================================================

  configmaps: {
    type: 'configmaps',
    label: 'ConfigMaps',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'FileText',
  },

  secrets: {
    type: 'secrets',
    label: 'Secrets',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Key',
  },

  // ==========================================================================
  // Generic Views - Storage
  // ==========================================================================

  persistentvolumes: {
    type: 'persistentvolumes',
    label: 'Persistent Volumes',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'HardDrive',
  },

  persistentvolumeclaims: {
    type: 'persistentvolumeclaims',
    label: 'PVCs',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'HardDrive',
  },

  storageclasses: {
    type: 'storageclasses',
    label: 'Storage Classes',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Database',
  },

  // ==========================================================================
  // Generic Views - RBAC
  // ==========================================================================

  serviceaccounts: {
    type: 'serviceaccounts',
    label: 'Service Accounts',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'User',
  },

  roles: {
    type: 'roles',
    label: 'Roles',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Shield',
  },

  rolebindings: {
    type: 'rolebindings',
    label: 'Role Bindings',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Link',
  },

  clusterroles: {
    type: 'clusterroles',
    label: 'Cluster Roles',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Shield',
  },

  clusterrolebindings: {
    type: 'clusterrolebindings',
    label: 'Cluster Role Bindings',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Link',
  },

  // ==========================================================================
  // Generic Views - Cluster
  // ==========================================================================

  namespaces: {
    type: 'namespaces',
    label: 'Namespaces',
    viewMode: 'generic',
    eventHandler: 'genericCells',
    icon: 'Folder',
  },
}

/**
 * Default config for unknown resource types (CRDs, etc.)
 */
export const DEFAULT_VIEW_CONFIG: ResourceViewConfig = {
  type: 'unknown',
  label: 'Resources',
  viewMode: 'generic',
  eventHandler: 'genericCells',
}

// =============================================================================
// Helper Functions
// =============================================================================

/**
 * Get view configuration for a resource type
 *
 * All resources use generic (cells-based) views with columns from TABLE_DEFINITION.
 *
 * @param resourceType - Resource key (e.g., 'pods', 'apps.deployments', 'cert-manager.io.certificates')
 * @returns View configuration
 */
export function getViewConfig(resourceType: string): ResourceViewConfig {
  const simpleName = extractSimpleName(resourceType)

  // Direct match first (for full keys like 'apps.deployments')
  if (VIEW_CONFIGS[resourceType]) {
    return VIEW_CONFIGS[resourceType]
  }

  // Try simple name match
  if (VIEW_CONFIGS[simpleName]) {
    return VIEW_CONFIGS[simpleName]
  }

  // For unknown types (CRDs, etc.), return default generic config
  return {
    ...DEFAULT_VIEW_CONFIG,
    type: resourceType,
    label: formatResourceLabel(resourceType),
  }
}

/**
 * Format resource type to display label
 * e.g., 'deployments' -> 'Deployments', 'apps.deployments' -> 'Deployments'
 */
function formatResourceLabel(resourceType: string): string {
  // Extract simple name from key format
  const name = extractSimpleName(resourceType)

  // Capitalize first letter
  return name.charAt(0).toUpperCase() + name.slice(1)
}

// =============================================================================
// Re-exports for convenience
// =============================================================================

export type { EventHandler, EventHandlerType } from './resourceEventHandlers'
export { handleGenericCellsEvent, getEventHandlerByType } from './resourceEventHandlers'
