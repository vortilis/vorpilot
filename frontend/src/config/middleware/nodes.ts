/**
 * middleware/nodes.ts — Column middleware for nodes.
 *
 * Adds CPU/MEM metric bars, Pods count, and Taints count columns.
 * Metric bars/pods read row.structuredData.metrics (NodeMetricsEnricher push
 * model); taints read row.structuredData.taints (spec.taints, in the list stream).
 * No deps needed — customColumns access structuredData directly (no cells[] lookup).
 */

import NodeMetricBarCell from '@/features/resources/components/cells/NodeMetricBarCell.vue'
import NodePodCountCell from '@/features/resources/components/cells/NodePodCountCell.vue'
import NodeTaintCountCell from '@/features/resources/components/cells/NodeTaintCountCell.vue'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'
import type { ColumnMiddlewareConfig } from './types'

export const nodesMiddleware: ColumnMiddlewareConfig = {
  // No hideColumns: nodes have no raw metric columns in TABLE_DEFINITION.
  // All metrics arrive via structuredData.metrics (enricher push model).

  customColumns: [
    // CPU usage bar: usage/allocatable fill + requests mark
    {
      key: 'cpu_bar',
      header: 'CPU',
      insertAfter: 'roles',
      width: '180px',
      component: NodeMetricBarCell,
      // No deps: component reads row.structuredData.metrics directly
      meta: { type: 'cpu' },
      // Text value for filter ("cpu:2500m" includes "2500")
      getValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        return m ? String(m.cpu_usage ?? '-') : '-'
      },
      // Numeric value for sorting (millicores)
      // v2: explicit undefined check (fixes 0-value edge case)
      sortValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (m?.cpu_usage === undefined || m.cpu_usage === '') return null
        return parseCpuValue(String(m.cpu_usage))
      },
    },
    // MEM usage bar: usage/allocatable fill + requests mark
    {
      key: 'mem_bar',
      header: 'MEM',
      insertAfter: 'cpu_bar',
      width: '180px',
      component: NodeMetricBarCell,
      meta: { type: 'mem' },
      getValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        return m ? String(m.memory_usage ?? '-') : '-'
      },
      // v2: explicit undefined check
      sortValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (m?.memory_usage === undefined || m.memory_usage === '') return null
        return parseMemValue(String(m.memory_usage))
      },
    },
    // Pods count: "42/110" with color indication
    {
      key: 'pods',
      header: 'PODS',
      insertAfter: 'mem_bar',
      width: '80px',
      align: 'center',
      component: NodePodCountCell,
      // v4: explicit undefined check consistent with sortValue
      getValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (!m || m.pod_count === undefined) return '-'
        return `${m.pod_count}/${m.pods_capacity ?? 0}`
      },
      // v2: explicit undefined check (fixes 0-count sorting)
      sortValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (m?.pod_count === undefined) return null
        return Number(m.pod_count)
      },
    },
    // Taints count: number colored by most-severe effect, tooltip lists taints
    {
      key: 'taints',
      header: 'Taints',
      insertAfter: 'pods',
      width: '80px',
      align: 'center',
      component: NodeTaintCountCell,
      // Text value for filter/copy: count, '-' when none (mirrors visible em-dash)
      getValue: (row, _depIndices) => {
        const n = row.structuredData?.taints?.length ?? 0
        return n > 0 ? String(n) : '-'
      },
      // Numeric sort by count. Absent taints = genuinely 0 (not unknown), so 0 not null.
      sortValue: (row, _depIndices) => row.structuredData?.taints?.length ?? 0,
    },
  ],

  columnOrder: [
    'status', 'roles', 'cpu_bar', 'mem_bar', 'pods', 'taints', 'version', 'age',
  ],
}
