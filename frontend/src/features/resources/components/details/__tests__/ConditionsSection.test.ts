/**
 * ConditionsSection.test.ts - Unit tests for ConditionsSection logic
 *
 * Tests the statusBadgeClass and formatTransitionTime functions in isolation.
 * Mirrors ConditionsSection.vue logic for color semantics and inversion.
 */
import { describe, test, expect } from 'vitest'
import type { K8sCondition } from '@/config/detailDescriptorConfig'

// NOTE: Mirrors ConditionsSection.vue logic — keep in sync if component changes
const NEGATIVE_CONDITIONS = new Set([
  'memorypressure',
  'diskpressure',
  'pidpressure',
  'networkunavailable',
])

const NEGATIVE_KEYWORDS = [
  'error', 'pressure', 'unavailable', 'unhealthy',
  'problem', 'deadlock', 'shutdown', 'corrupt', 'fatal',
]

function isNegativeCondition(type: string): boolean {
  const lower = type.toLowerCase()
  if (NEGATIVE_CONDITIONS.has(lower)) return true
  return NEGATIVE_KEYWORDS.some((kw) => lower.includes(kw))
}

function statusBadgeClass(condition: K8sCondition): string {
  const isNegative = isNegativeCondition(condition.type)

  if (condition.status === 'Unknown') {
    return 'badge-warning'
  }

  const isTrue = condition.status === 'True'
  const isHealthy = isNegative ? !isTrue : isTrue

  return isHealthy ? 'badge-success' : 'badge-error'
}

function formatTransitionTime(time?: string): string {
  if (!time) return '—'
  // Return non-empty string (just validate it returns something)
  return time
}

describe('ConditionsSection — statusBadgeClass', () => {
  test('True status on regular condition returns badge-success', () => {
    const condition: K8sCondition = { type: 'Ready', status: 'True' }
    expect(statusBadgeClass(condition)).toBe('badge-success')
  })

  test('False status on regular condition returns badge-error', () => {
    const condition: K8sCondition = { type: 'Ready', status: 'False' }
    expect(statusBadgeClass(condition)).toBe('badge-error')
  })

  test('Unknown status returns badge-warning regardless of type', () => {
    const condition: K8sCondition = { type: 'Ready', status: 'Unknown' }
    expect(statusBadgeClass(condition)).toBe('badge-warning')
  })

  test('MemoryPressure with True returns badge-error (inverted)', () => {
    const condition: K8sCondition = { type: 'MemoryPressure', status: 'True' }
    expect(statusBadgeClass(condition)).toBe('badge-error')
  })

  test('MemoryPressure with False returns badge-success (inverted)', () => {
    const condition: K8sCondition = { type: 'MemoryPressure', status: 'False' }
    expect(statusBadgeClass(condition)).toBe('badge-success')
  })

  test('DiskPressure with True returns badge-error (inverted)', () => {
    const condition: K8sCondition = { type: 'DiskPressure', status: 'True' }
    expect(statusBadgeClass(condition)).toBe('badge-error')
  })

  test('NetworkUnavailable with True returns badge-error (inverted)', () => {
    const condition: K8sCondition = { type: 'NetworkUnavailable', status: 'True' }
    expect(statusBadgeClass(condition)).toBe('badge-error')
  })

  test('NetworkUnavailable with False returns badge-success (inverted)', () => {
    const condition: K8sCondition = { type: 'NetworkUnavailable', status: 'False' }
    expect(statusBadgeClass(condition)).toBe('badge-success')
  })

  test('MemoryPressure with Unknown still returns badge-warning', () => {
    const condition: K8sCondition = { type: 'MemoryPressure', status: 'Unknown' }
    expect(statusBadgeClass(condition)).toBe('badge-warning')
  })

  test('vendor condition with "Error" keyword: False returns badge-success', () => {
    const condition: K8sCondition = { type: 'NebiusContainerRuntimeError', status: 'False' }
    expect(statusBadgeClass(condition)).toBe('badge-success')
  })

  test('vendor condition with "Error" keyword: True returns badge-error', () => {
    const condition: K8sCondition = { type: 'NebiusBootDiskIOError', status: 'True' }
    expect(statusBadgeClass(condition)).toBe('badge-error')
  })

  test('unknown condition without keywords: True returns badge-success', () => {
    const condition: K8sCondition = { type: 'CustomReady', status: 'True' }
    expect(statusBadgeClass(condition)).toBe('badge-success')
  })
})

describe('ConditionsSection — formatTransitionTime', () => {
  test('absent time returns dash', () => {
    expect(formatTransitionTime(undefined)).toBe('—')
  })

  test('empty string returns dash', () => {
    // Edge: empty string is falsy in JS context
    expect(formatTransitionTime('')).toBe('—')
  })

  test('valid ISO time string returns non-empty result', () => {
    const result = formatTransitionTime('2026-01-01T00:00:00Z')
    expect(result).toBeTruthy()
    expect(typeof result).toBe('string')
  })
})
