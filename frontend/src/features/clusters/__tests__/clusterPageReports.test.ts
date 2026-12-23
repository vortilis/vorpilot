/**
 * clusterPageReports.test.ts — the cluster page's report buttons keep the
 * sidebar's order (the dashboard first) and drop Port Forwards where
 * port-forward is not offered.
 */
import { describe, test, expect } from 'vitest'
import { clusterPageReports } from '../lib/clusterPageReports'
import { CLUSTER_REPORTS } from '@/lib/appScreens'

describe('clusterPageReports', () => {
  test('lists the cluster reports in the sidebar order, each opening its own report', () => {
    const reports = clusterPageReports(true)
    expect(reports.map(r => r.id)).toEqual([...CLUSTER_REPORTS])
    expect(reports[0].id).toBe('cluster-dashboard')
    for (const r of reports) expect(r.report).toBe(r.id)
  })

  test('drops Port Forwards where port-forward is not offered', () => {
    expect(clusterPageReports(false).map(r => r.id)).not.toContain('port-forwards')
  })
})
