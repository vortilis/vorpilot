/**
 * middleware/pods.ts - Column middleware for pods
 *
 * Hides raw metric columns and replaces them with graphical bars.
 * Hides rarely useful columns (nominated_node, readiness_gates).
 * Replaces raw status with computed uiStatus from podStatusCompute.
 */

import MetricBarCell from '@/features/resources/components/cells/MetricBarCell.vue'
import NodeLinkCell from '@/features/resources/components/cells/NodeLinkCell.vue'
import PodNameCell from '@/features/resources/components/cells/PodNameCell.vue'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'
import type { ColumnMiddlewareConfig } from './types'

export const podsMiddleware: ColumnMiddlewareConfig = {
  mutateColumns: {
    name: { component: PodNameCell },
    node: { component: NodeLinkCell },
  },

  // Hide columns (cpu_req/mem_req remain for sorting by request values)
  hideColumns: [
    'nominated_node',
    'readiness_gates',
    // Raw status — replaced by computed ui_status
    'status',
    // Raw usage columns — replaced by bars
    'cpu', 'mem',
    // Limits — rarely needed
    'cpu_lim', 'mem_lim',
  ],

  // Computed UI status (from podStatusCompute.ts)
  // Position controlled by columnOrder below
  computedColumns: [
    {
      key: 'ui_status',
      header: 'Status',
      compute: (row) => row.uiStatus ?? '',
    },
  ],

  // Numeric sort for metric request columns
  sortTransform: {
    cpu_req: (v) => parseCpuValue(v),
    mem_req: (v) => parseMemValue(v),
  },

  // Graphical bars for CPU and MEM
  customColumns: [
    {
      key: 'cpu_bar',
      header: 'CPU',
      insertAfter: 'age',
      width: '160px',
      component: MetricBarCell,
      deps: ['cpu', 'cpu_req'],
      meta: { type: 'cpu' },
      // Text value for filter (cpu:100 → "100m".includes("100"))
      getValue: (row, depIndices) => row.cells[depIndices.cpu] ?? '-',
      // Numeric value for sorting (millicores)
      sortValue: (row, depIndices) => parseCpuValue(row.cells[depIndices.cpu] ?? ''),
    },
    {
      key: 'mem_bar',
      header: 'MEM',
      insertAfter: 'cpu_bar',
      width: '160px',
      component: MetricBarCell,
      deps: ['mem', 'mem_req'],
      meta: { type: 'mem' },
      getValue: (row, depIndices) => row.cells[depIndices.mem] ?? '-',
      sortValue: (row, depIndices) => parseMemValue(row.cells[depIndices.mem] ?? ''),
    },
  ],

  columnOrder: [
    'ready', 'ui_status', 'restarts',
    'cpu_bar', 'mem_bar',
    'cpu_req', 'mem_req',
    'ip',
  ],
}
