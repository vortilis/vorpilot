/**
 * ResourceQuotaSection.test.ts - Unit tests for ResourceQuota parsing logic
 *
 * Tests scope extraction and used/hard row generation.
 * Mirrors the computed properties in ResourceQuotaSection.vue.
 */

import { describe, test, expect } from 'vitest'

interface UsageRow {
  resource: string
  used?: string
  hard: string
}

function parseQuota(spec: Record<string, unknown> | undefined, status: Record<string, unknown> | undefined) {
  const scopes = Array.isArray(spec?.scopes) ? (spec!.scopes as string[]) : []
  const hard = (status?.hard as Record<string, string> | undefined) ?? {}
  const used = (status?.used as Record<string, string> | undefined) ?? {}
  const hasData = Object.keys(hard).length > 0
  const usageRows: UsageRow[] = Object.keys(hard).map(key => ({
    resource: key,
    used: used[key],
    hard: hard[key],
  }))
  return { scopes, hasData, usageRows }
}

describe('ResourceQuotaSection — parseQuota', () => {
  test('status.hard absent renders nothing', () => {
    const { hasData } = parseQuota(undefined, undefined)
    expect(hasData).toBe(false)
  })

  test('scopes present are extracted', () => {
    const { scopes } = parseQuota(
      { scopes: ['BestEffort', 'NotTerminating'] },
      { hard: { pods: '10' } },
    )
    expect(scopes).toEqual(['BestEffort', 'NotTerminating'])
  })

  test('used < hard produces correct values', () => {
    const { usageRows } = parseQuota(
      undefined,
      { hard: { cpu: '4', memory: '8Gi' }, used: { cpu: '2', memory: '4Gi' } },
    )
    expect(usageRows).toHaveLength(2)
    const cpuRow = usageRows.find(r => r.resource === 'cpu')
    expect(cpuRow?.used).toBe('2')
    expect(cpuRow?.hard).toBe('4')
  })

  test('missing used entry produces undefined', () => {
    const { usageRows } = parseQuota(
      undefined,
      { hard: { pods: '10', services: '5' }, used: { pods: '3' } },
    )
    const svcRow = usageRows.find(r => r.resource === 'services')
    expect(svcRow?.used).toBeUndefined()
    expect(svcRow?.hard).toBe('5')
  })

  test('empty scopes returns empty array', () => {
    const { scopes } = parseQuota({}, { hard: { pods: '10' } })
    expect(scopes).toEqual([])
  })
})
