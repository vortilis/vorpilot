/**
 * middleware/namespaces.ts — Column middleware for namespaces.
 *
 * Adds CPU/MEM metric bars, Pods count, and CPU/MEM Quota columns.
 * All data is read from row.structuredData.metrics (NamespaceMetricsEnricher push model).
 * No deps needed — customColumns access structuredData directly (no cells[] lookup).
 *
 * CPU/MEM bars show usage/requests ratio (no allocatable — namespaces don't have it).
 * Quota columns aggregate all ResourceQuota objects in the namespace.
 * Pods column shows total (scheduled+pending) format.
 */

import NsMetricBarCell from '@/features/resources/components/cells/NsMetricBarCell.vue'
import NsPodCountCell from '@/features/resources/components/cells/NsPodCountCell.vue'
import NsQuotaCell from '@/features/resources/components/cells/NsQuotaCell.vue'
import { parseCpuValue, parseMemValue, formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'
import { aggregateNsQuota } from '@/lib/metricBarUtils'
import type { ColumnMiddlewareConfig } from './types'

export const namespacesMiddleware: ColumnMiddlewareConfig = {
  // No hideColumns: namespaces have no raw metric columns in TABLE_DEFINITION.
  // All metrics arrive via structuredData.metrics (enricher push model).

  customColumns: [
    // CPU usage bar: usage / scheduled_requests
    {
      key: 'cpu_bar',
      header: 'CPU',
      insertAfter: 'status',
      width: '180px',
      component: NsMetricBarCell,
      meta: { type: 'cpu' },
      // Text value for filter ("cpu:2500m" → searchable as "2500m")
      getValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        return m ? String(m.cpu_usage ?? '-') : '-'
      },
      // Numeric value for sorting (millicores)
      // Explicit undefined check (v2 pattern from nodes.ts)
      sortValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (m?.cpu_usage === undefined || m.cpu_usage === '') return null
        return parseCpuValue(String(m.cpu_usage))
      },
    },

    // MEM usage bar: memory_usage / scheduled_memory_requests
    {
      key: 'mem_bar',
      header: 'MEM',
      insertAfter: 'cpu_bar',
      width: '180px',
      component: NsMetricBarCell,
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

    // Pods count: "15 (12+3)" or "12"
    // Width 100px (vs 80px for nodes): namespace format "15 (12+3)" is wider
    // than node format "42/110" due to parens and plus sign.
    {
      key: 'pods',
      header: 'PODS',
      insertAfter: 'mem_bar',
      width: '100px',
      align: 'center',
      component: NsPodCountCell,
      getValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (!m || m.pod_count_total === undefined) return '-'
        return String(m.pod_count_total)
      },
      // Sort by total pod count (0 is a valid value — explicit undefined check)
      sortValue: (row, _depIndices) => {
        const m = row.structuredData?.metrics
        if (m?.pod_count_total === undefined) return null
        return Number(m.pod_count_total)
      },
    },

    // CPU Quota: "used/hard" aggregated across all ResourceQuota objects
    {
      key: 'cpu_quota',
      header: 'CPU QUOTA',
      insertAfter: 'pods',
      width: '100px',
      align: 'center',
      component: NsQuotaCell,
      meta: { type: 'cpu' },
      // Text value via shared helper
      getValue: (row, _depIndices) => {
        const quotas = row.structuredData?.metrics?.quotas as any[] | undefined
        const { usedTotal, hardTotal } = aggregateNsQuota(quotas, 'requests.cpu', parseCpuValue)
        if (hardTotal <= 0) return '-'
        return `${formatCpuSmart(String(usedTotal) + 'm')}/${formatCpuSmart(String(hardTotal) + 'm')}`
      },
      // Sort by used CPU (millicores). 0 is valid (used=0 with quota present).
      // null = no requests.cpu quota at all.
      sortValue: (row, _depIndices) => {
        const quotas = row.structuredData?.metrics?.quotas as any[] | undefined
        const { usedTotal, hardTotal } = aggregateNsQuota(quotas, 'requests.cpu', parseCpuValue)
        if (hardTotal <= 0) return null
        return usedTotal
      },
    },

    // MEM Quota: "used/hard" aggregated across all ResourceQuota objects
    {
      key: 'mem_quota',
      header: 'MEM QUOTA',
      insertAfter: 'cpu_quota',
      width: '100px',
      align: 'center',
      component: NsQuotaCell,
      meta: { type: 'mem' },
      // Text value via shared helper
      getValue: (row, _depIndices) => {
        const quotas = row.structuredData?.metrics?.quotas as any[] | undefined
        const { usedTotal, hardTotal } = aggregateNsQuota(quotas, 'requests.memory', parseMemValue)
        if (hardTotal <= 0) return '-'
        return `${formatMemHuman(String(usedTotal))}/${formatMemHuman(String(hardTotal))}`
      },
      sortValue: (row, _depIndices) => {
        const quotas = row.structuredData?.metrics?.quotas as any[] | undefined
        const { usedTotal, hardTotal } = aggregateNsQuota(quotas, 'requests.memory', parseMemValue)
        if (hardTotal <= 0) return null
        return usedTotal
      },
    },
  ],

  // Column order per analysis section 14
  columnOrder: [
    'status', 'cpu_bar', 'mem_bar', 'pods', 'cpu_quota', 'mem_quota', 'age',
  ],
}
