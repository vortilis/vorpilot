/**
 * TaintsSection.test.ts — Unit tests for Node taints parsing logic.
 *
 * Tests the taint extraction and effect chip class logic that TaintsSection.vue uses.
 * Mirrors the component's computed logic for spec.taints parsing.
 */

import { describe, test, expect } from 'vitest'

interface Taint {
  key: string
  value?: string
  effect: string
}

/** Extracted taint parsing logic — mirrors TaintsSection.vue computed */
function parseTaints(spec: Record<string, unknown> | undefined): Taint[] {
  const raw = spec?.taints as Array<Record<string, unknown>> | undefined
  if (!raw) return []
  return raw.map(t => ({
    key: (t.key as string) ?? '',
    value: t.value as string | undefined,
    effect: (t.effect as string) ?? '',
  }))
}

/** Chip coloring — mirrors TaintsSection.effectChipClass() */
function effectChipClass(effect: string): string {
  switch (effect) {
    case 'NoSchedule': return 'chip--secret'
    case 'NoExecute': return 'chip--env'
    case 'PreferNoSchedule': return 'chip--port'
    default: return 'chip--port'
  }
}

describe('TaintsSection — parseTaints', () => {
  test('returns empty when no taints', () => {
    expect(parseTaints(undefined)).toEqual([])
    expect(parseTaints({})).toEqual([])
    expect(parseTaints({ taints: undefined })).toEqual([])
  })

  test('parses key/value/effect from spec.taints', () => {
    const taints = parseTaints({
      taints: [
        { key: 'node.kubernetes.io/unschedulable', value: undefined, effect: 'NoSchedule' },
        { key: 'dedicated', value: 'gpu', effect: 'NoExecute' },
      ],
    })
    expect(taints).toHaveLength(2)
    expect(taints[0].key).toBe('node.kubernetes.io/unschedulable')
    expect(taints[0].value).toBeUndefined()
    expect(taints[0].effect).toBe('NoSchedule')
    expect(taints[1].key).toBe('dedicated')
    expect(taints[1].value).toBe('gpu')
    expect(taints[1].effect).toBe('NoExecute')
  })

  test('shows undefined for missing value', () => {
    const taints = parseTaints({ taints: [{ key: 'test', effect: 'NoSchedule' }] })
    expect(taints[0].value).toBeUndefined()
  })
})

describe('TaintsSection — effectChipClass', () => {
  test('NoSchedule returns chip--secret class', () => {
    expect(effectChipClass('NoSchedule')).toBe('chip--secret')
  })

  test('NoExecute returns chip--env class', () => {
    expect(effectChipClass('NoExecute')).toBe('chip--env')
  })

  test('PreferNoSchedule returns chip--port class', () => {
    expect(effectChipClass('PreferNoSchedule')).toBe('chip--port')
  })

  test('unknown effect returns chip--port class', () => {
    expect(effectChipClass('SomethingElse')).toBe('chip--port')
  })
})
