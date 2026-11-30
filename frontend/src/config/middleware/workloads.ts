/**
 * middleware/workloads.ts — Column middleware for workload controllers.
 *
 * Hides containers/images/selector for all workloads.
 * Adds colored cell components:
 * - Deployments/StatefulSets: ReadyRatioCell for READY "X/Y" + metric bars (CPU, MEM)
 * - DaemonSets/ReplicaSets: ReadyCountCell for DESIRED/CURRENT/READY + metric bars (CPU, MEM)
 * - Jobs: JobStatusCell for STATUS
 * - CronJobs: SuspendCell for SUSPEND
 */

import ReadyRatioCell from '@/features/resources/components/cells/ReadyRatioCell.vue'
import ReadyCountCell from '@/features/resources/components/cells/ReadyCountCell.vue'
import JobStatusCell from '@/features/resources/components/cells/JobStatusCell.vue'
import SuspendCell from '@/features/resources/components/cells/SuspendCell.vue'
import RelativeTimeCell from '@/features/resources/components/cells/RelativeTimeCell.vue'
import WlMetricBarCell from '@/features/resources/components/cells/WlMetricBarCell.vue'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'
import type { ColumnMiddlewareConfig, CustomColumnDef } from './types'

const WORKLOAD_HIDE_COLUMNS = ['containers', 'images', 'selector']

// =============================================================================
// Workload Metric Bar Columns (CPU + MEM)
// =============================================================================

/**
 * Shared CPU/MEM metric bar columns for workloads.
 * insertAfter param differs between Deployments ('ready') and DaemonSets ('ready_c').
 */
function makeWorkloadMetricColumns(insertAfterCpu: string): CustomColumnDef[] {
  return [
    {
      key: 'cpu_bar',
      header: 'CPU',
      insertAfter: insertAfterCpu,
      width: '180px',
      component: WlMetricBarCell,
      meta: { type: 'cpu' },
      getValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        return m ? String(m.cpu_usage ?? '-') : '-'
      },
      // Numeric sort by absolute usage (millicores). Explicit undefined check
      // prevents sortValue=0 from being treated as null (v2 fix, same as nodes.ts).
      sortValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (m?.cpu_usage === undefined || m.cpu_usage === '') return null
        return parseCpuValue(String(m.cpu_usage))
      },
    },
    {
      key: 'mem_bar',
      header: 'MEM',
      insertAfter: 'cpu_bar',
      width: '180px',
      component: WlMetricBarCell,
      meta: { type: 'mem' },
      getValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        return m ? String(m.memory_usage ?? '-') : '-'
      },
      sortValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (m?.memory_usage === undefined || m.memory_usage === '') return null
        return parseMemValue(String(m.memory_usage))
      },
    },
  ]
}

// =============================================================================
// Deployments & StatefulSets — READY "X/Y" format + metric bars
// =============================================================================

export const deploymentsMiddleware: ColumnMiddlewareConfig = {
  hideColumns: WORKLOAD_HIDE_COLUMNS,
  mutateColumns: {
    ready: { component: ReadyRatioCell },
  },
  customColumns: makeWorkloadMetricColumns('ready'),
  columnOrder: ['ready', 'cpu_bar', 'mem_bar', 'age'],
}

export const statefulsetsMiddleware = deploymentsMiddleware

// =============================================================================
// DaemonSets & ReplicaSets — separate DESIRED, CURRENT, READY columns
// =============================================================================

/** Create colored DESIRED/CURRENT/READY custom columns with cross-column comparison */
function makeReadyCountColumns(insertAfter: string): CustomColumnDef[] {
  return [
    {
      key: 'desired_c',
      header: 'DESIRED',
      insertAfter,
      width: '80px',
      component: ReadyCountCell,
      deps: ['desired', 'ready'],
      meta: { displayColumn: 'desired' },
      getValue: (row, di) => row.cells[di.desired] ?? '',
      sortValue: (row, di) => parseInt(row.cells[di.desired]) || null,
    },
    {
      key: 'current_c',
      header: 'CURRENT',
      insertAfter: 'desired_c',
      width: '80px',
      component: ReadyCountCell,
      deps: ['desired', 'ready', 'current'],
      meta: { displayColumn: 'current' },
      getValue: (row, di) => row.cells[di.current] ?? '',
      sortValue: (row, di) => parseInt(row.cells[di.current]) || null,
    },
    {
      key: 'ready_c',
      header: 'READY',
      insertAfter: 'current_c',
      width: '80px',
      component: ReadyCountCell,
      deps: ['desired', 'ready'],
      meta: { displayColumn: 'ready' },
      getValue: (row, di) => row.cells[di.ready] ?? '',
      sortValue: (row, di) => parseInt(row.cells[di.ready]) || null,
    },
  ]
}

export const daemonsetsMiddleware: ColumnMiddlewareConfig = {
  hideColumns: [...WORKLOAD_HIDE_COLUMNS, 'desired', 'current', 'ready', 'node_selector'],
  customColumns: [
    ...makeReadyCountColumns('name'),
    ...makeWorkloadMetricColumns('ready_c'),
  ],
  columnOrder: ['desired_c', 'current_c', 'ready_c', 'cpu_bar', 'mem_bar', 'age'],
}

export const replicasetsMiddleware: ColumnMiddlewareConfig = {
  hideColumns: [...WORKLOAD_HIDE_COLUMNS, 'desired', 'current', 'ready'],
  customColumns: makeReadyCountColumns('name'),
}

// =============================================================================
// Jobs & CronJobs
// =============================================================================

export const jobsMiddleware: ColumnMiddlewareConfig = {
  hideColumns: WORKLOAD_HIDE_COLUMNS,
  mutateColumns: {
    status: { component: JobStatusCell },
    duration: { component: RelativeTimeCell },
  },
}

export const cronjobsMiddleware: ColumnMiddlewareConfig = {
  hideColumns: WORKLOAD_HIDE_COLUMNS,
  mutateColumns: {
    suspend: { component: SuspendCell },
    last_schedule: { component: RelativeTimeCell },
  },
}
