/**
 * LimitRangeSection.test.ts - Unit tests for LimitRange flattening logic
 *
 * Tests the LimitRangeItem flattening into per-resource rows.
 * Mirrors the flatRows computed property in LimitRangeSection.vue.
 */

import { describe, test, expect } from 'vitest'

interface LimitRow {
  type: string
  resource: string
  min?: string
  max?: string
  defaultRequest?: string
  defaultLimit?: string
}

/** Mirror of component's flatRows logic */
function flattenLimits(limits: Record<string, unknown>[]): LimitRow[] {
  const rows: LimitRow[] = []
  for (const item of limits) {
    const type = (item.type as string) ?? '—'
    const allKeys = new Set([
      ...Object.keys((item.min as object | undefined) ?? {}),
      ...Object.keys((item.max as object | undefined) ?? {}),
      ...Object.keys((item.defaultRequest as object | undefined) ?? {}),
      ...Object.keys((item.default as object | undefined) ?? {}),
    ])
    for (const key of allKeys) {
      rows.push({
        type,
        resource: key,
        min: (item.min as Record<string, string> | undefined)?.[key],
        max: (item.max as Record<string, string> | undefined)?.[key],
        defaultRequest: (item.defaultRequest as Record<string, string> | undefined)?.[key],
        defaultLimit: (item.default as Record<string, string> | undefined)?.[key],
      })
    }
  }
  return rows
}

describe('LimitRangeSection — flattenLimits', () => {
  test('empty limits returns empty array', () => {
    expect(flattenLimits([])).toEqual([])
  })

  test('one Container item with cpu/memory min+max produces 2 rows', () => {
    const limits = [{
      type: 'Container',
      min: { cpu: '100m', memory: '128Mi' },
      max: { cpu: '2', memory: '4Gi' },
    }]
    const rows = flattenLimits(limits)
    expect(rows).toHaveLength(2)
    const cpuRow = rows.find(r => r.resource === 'cpu')
    expect(cpuRow?.type).toBe('Container')
    expect(cpuRow?.min).toBe('100m')
    expect(cpuRow?.max).toBe('2')
    const memRow = rows.find(r => r.resource === 'memory')
    expect(memRow?.min).toBe('128Mi')
    expect(memRow?.max).toBe('4Gi')
  })

  test('multiple limit types produce all rows', () => {
    const limits = [
      { type: 'Container', min: { cpu: '100m' }, max: { cpu: '2' } },
      { type: 'Pod', min: { memory: '256Mi' }, max: { memory: '8Gi' } },
    ]
    const rows = flattenLimits(limits)
    expect(rows).toHaveLength(2)
    expect(rows[0].type).toBe('Container')
    expect(rows[1].type).toBe('Pod')
  })

  test('missing min/max fields produce undefined', () => {
    const limits = [{
      type: 'Container',
      max: { cpu: '4' },
      default: { cpu: '500m' },
    }]
    const rows = flattenLimits(limits)
    expect(rows).toHaveLength(1)
    expect(rows[0].min).toBeUndefined()
    expect(rows[0].max).toBe('4')
    expect(rows[0].defaultLimit).toBe('500m')
    expect(rows[0].defaultRequest).toBeUndefined()
  })

  test('defaultRequest and default (defaultLimit) are captured', () => {
    const limits = [{
      type: 'Container',
      defaultRequest: { cpu: '200m', memory: '256Mi' },
      default: { cpu: '500m', memory: '512Mi' },
    }]
    const rows = flattenLimits(limits)
    expect(rows).toHaveLength(2)
    const cpuRow = rows.find(r => r.resource === 'cpu')
    expect(cpuRow?.defaultRequest).toBe('200m')
    expect(cpuRow?.defaultLimit).toBe('500m')
  })
})
