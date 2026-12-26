/**
 * useNodeGroupChoice.test.ts — the labels last chosen per cluster: kept apart by
 * cluster, dropped with it, and neither read nor written while the user is not
 * known.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'

const storageKey = { value: 'vorp:node-groups' as string | null }
vi.mock('@/composables/useUserScopedKey', () => ({ useUserScopedKey: () => storageKey }))

import { useNodeGroupChoice } from '../useNodeGroupChoice'

beforeEach(() => {
  localStorage.clear()
  storageKey.value = 'vorp:node-groups'
})

describe('useNodeGroupChoice', () => {
  it('remembers per cluster and forgets one', () => {
    const { choiceOf, remember, forgetCluster } = useNodeGroupChoice()
    remember('a', ['pool'])
    remember('b', ['zone', 'pool'])
    expect(choiceOf('b')).toEqual(['zone', 'pool'])
    forgetCluster('a')
    expect(choiceOf('a')).toEqual([])
    expect(choiceOf('b')).toEqual(['zone', 'pool'])
  })

  it('does nothing before the user is known', () => {
    localStorage.setItem('vorp:node-groups', JSON.stringify({ a: ['someone-elses'] }))
    storageKey.value = null
    const { choiceOf, remember } = useNodeGroupChoice()
    remember('a', ['pool'])
    expect(choiceOf('a')).toEqual([])
    expect(localStorage.getItem('vorp:node-groups')).toContain('someone-elses')
  })

  it('takes nothing from broken storage', () => {
    const { choiceOf } = useNodeGroupChoice()
    for (const raw of ['{', '[]', '{"a":"pool"}', '{"a":[1,""]}']) {
      localStorage.setItem('vorp:node-groups', raw)
      expect(choiceOf('a')).toEqual([])
    }
  })
})
