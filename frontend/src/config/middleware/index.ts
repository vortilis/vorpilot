/**
 * middleware/index.ts - Column middleware registry
 *
 * Maps resource type → middleware config. getMiddleware() merges
 * global middleware with resource-specific config.
 * Normalizes resource type ('apps.deployments' → 'deployments') for lookup.
 */

import type { ColumnMiddlewareConfig, ComputedColumnDef } from './types'
import { useLabelMappingsStore } from '@/stores/labelMappingsStore'
import { podsMiddleware } from './pods'
import { globalMiddleware } from './global'
import { eventsMiddleware } from './events'
import { nodesMiddleware } from './nodes'
import { namespacesMiddleware } from './namespaces'
import {
  deploymentsMiddleware,
  statefulsetsMiddleware,
  daemonsetsMiddleware,
  replicasetsMiddleware,
  jobsMiddleware,
  cronjobsMiddleware,
} from './workloads'

const MIDDLEWARE_REGISTRY: Record<string, ColumnMiddlewareConfig> = {
  pods: podsMiddleware,
  events: eventsMiddleware,
  nodes: nodesMiddleware,
  namespaces: namespacesMiddleware,
  deployments: deploymentsMiddleware,
  statefulsets: statefulsetsMiddleware,
  daemonsets: daemonsetsMiddleware,
  replicasets: replicasetsMiddleware,
  jobs: jobsMiddleware,
  cronjobs: cronjobsMiddleware,
}

/**
 * Deep-merge mutateColumns: per-key merge so global.age.component +
 * specific.age.width = { component, width }. Shallow spread per key
 * would lose global fields when specific defines same key.
 */
function mergeMutateColumns(
  a: ColumnMiddlewareConfig['mutateColumns'],
  b: ColumnMiddlewareConfig['mutateColumns']
): ColumnMiddlewareConfig['mutateColumns'] {
  if (!a && !b) return undefined
  if (!a) return { ...b }
  if (!b) return { ...a }
  const result = { ...a }
  for (const [key, value] of Object.entries(b)) {
    result[key] = { ...(result[key] ?? {}), ...value }
  }
  return result
}

/**
 * Merge global middleware with resource-specific middleware.
 * Records: specific overrides global per-key (mutateColumns — deep per-key).
 * Arrays: concatenated. columnOrder: specific wins entirely.
 */
export function mergeMiddleware(
  global: ColumnMiddlewareConfig,
  specific: ColumnMiddlewareConfig | null
): ColumnMiddlewareConfig {
  if (!specific) return { ...global }

  return {
    hideColumns: (global.hideColumns || specific.hideColumns)
      ? [...(global.hideColumns ?? []), ...(specific.hideColumns ?? [])]
      : undefined,
    mutateColumns: mergeMutateColumns(global.mutateColumns, specific.mutateColumns),
    formatCell: (global.formatCell || specific.formatCell)
      ? { ...global.formatCell, ...specific.formatCell }
      : undefined,
    sortTransform: (global.sortTransform || specific.sortTransform)
      ? { ...global.sortTransform, ...specific.sortTransform }
      : undefined,
    computedColumns: (global.computedColumns || specific.computedColumns)
      ? [...(global.computedColumns ?? []), ...(specific.computedColumns ?? [])]
      : undefined,
    customColumns: (global.customColumns || specific.customColumns)
      ? [...(global.customColumns ?? []), ...(specific.customColumns ?? [])]
      : undefined,
    columnOrder: specific.columnOrder ?? global.columnOrder,
  }
}

/**
 * Get merged middleware config for a resource type.
 * Normalizes dotted keys: 'apps.deployments' → 'deployments'
 * Always returns a config (at minimum, globalMiddleware).
 */
export function getMiddleware(resourceType: string): ColumnMiddlewareConfig {
  const simpleName = resourceType.split('.').pop() ?? resourceType
  const specific = MIDDLEWARE_REGISTRY[simpleName] ?? null
  const merged = mergeMiddleware(globalMiddleware, specific)

  // Inject label columns from user configuration.
  const labelStore = useLabelMappingsStore()
  const labelMappings = labelStore.getMappings(simpleName)

  if (labelMappings.length > 0) {
    const labelColumns: ComputedColumnDef[] = labelMappings.map(({ labelKey, header }) => ({
      key: `label_${labelKey.replace(/[/.]/g, '_')}`,
      header,
      type: 'text' as const,
      insertAfter: 'name',
      priority: 0,
      compute: (row) => row.structuredData?.labels?.[labelKey] ?? '-',
    }))

    // Reverse so that insertColumn() (which inserts at idx+1) places them
    // in the original mapping order: first mapping = first column after 'name'
    labelColumns.reverse()

    merged.computedColumns = [
      ...(merged.computedColumns ?? []),
      ...labelColumns,
    ]
  }

  return merged
}

export { MIDDLEWARE_REGISTRY }
