/**
 * actionDialogsStore.bulkProgress.test.ts — the rows of a bulk progress list:
 * found by kind, namespace and name (same-named resources of two namespaces
 * or kinds stay apart), a row with a result keeps it, Cancel reaches the
 * operation, and the rows an operation left without a result are closed by
 * how it ended.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import {
  CANCELLED_IN_FLIGHT_MESSAGE,
  NO_RESULT_MESSAGE,
  NOT_STARTED_MESSAGE,
  progressEntryOf,
  progressKeyOf,
  useActionDialogsStore,
} from '../actionDialogsStore'

const web = (namespace: string, resourceType = 'deployments') => ({ resourceType, namespace, name: 'web' })

describe('bulk progress rows', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('keeps same-named resources of two namespaces and two kinds apart', () => {
    const store = useActionDialogsStore()
    const refs = [web('team-a'), web('team-b'), web('team-a', 'statefulsets')]
    store.startBulkProgress('bulk', 'Scaling', refs.map(progressEntryOf))

    store.updateBulkNodeStatus('bulk', progressKeyOf(web('team-b')), 'done')
    store.updateBulkNodeStatus('bulk', progressKeyOf(web('team-a', 'statefulsets')), 'error', 'denied')

    const items = store.getBulkProgress('bulk')!.items!
    expect(items.map((i) => [i.namespace, i.status])).toEqual([
      ['team-a', 'pending'],
      ['team-b', 'done'],
      ['team-a', 'error'],
    ])
    expect(items[2].message).toBe('denied')
    expect(store.getBulkProgress('bulk')!.current).toBe(2)
  })

  it('a plain name is its own key (nodes, display names)', () => {
    const store = useActionDialogsStore()
    store.startBulkProgress('bulk', 'Cordoning', ['node-1', 'node-2'])
    store.updateBulkNodeStatus('bulk', 'node-2', 'done')
    expect(store.getBulkProgress('bulk')!.items!.map((i) => i.status)).toEqual(['pending', 'done'])
  })

  it('a row with a result is not turned back into in progress', () => {
    const store = useActionDialogsStore()
    const key = progressKeyOf(web('a'))
    store.startBulkProgress('bulk', 'Scaling', [progressEntryOf(web('a'))])
    store.updateBulkNodeStatus('bulk', key, 'done')
    store.updateBulkNodeStatus('bulk', key, 'in_progress')
    expect(store.getBulkProgress('bulk')!.items![0].status).toBe('done')
    expect(store.getBulkProgress('bulk')!.current).toBe(1)
  })

  it('cancel reaches the operation once, and says whether there was one', () => {
    const store = useActionDialogsStore()
    const cancel = vi.fn()
    store.startBulkProgress('bulk', 'Scaling', ['a'], cancel)
    expect(store.cancelBulkProgress('bulk')).toBe(true)
    expect(store.cancelBulkProgress('bulk')).toBe(true)
    expect(cancel).toHaveBeenCalledTimes(1)
    expect(store.getBulkProgress('bulk')!.cancelling).toBe(true)

    store.startBulkProgress('other', 'Cordoning', ['n'])
    expect(store.cancelBulkProgress('other')).toBe(false)
  })

  it('a cancelled operation marks what never started and what was in flight', () => {
    const store = useActionDialogsStore()
    store.startBulkProgress('bulk', 'Scaling', ['a', 'b', 'c'], () => {})
    store.updateBulkNodeStatus('bulk', 'a', 'done')
    store.updateBulkNodeStatus('bulk', 'b', 'in_progress')
    store.cancelBulkProgress('bulk')
    store.finishBulkProgress('bulk', { kind: 'cancelled' })

    const state = store.getBulkProgress('bulk')!
    expect(state.items!.map((i) => [i.status, i.message])).toEqual([
      ['done', undefined],
      ['cancelled', CANCELLED_IN_FLIGHT_MESSAGE],
      ['cancelled', NOT_STARTED_MESSAGE],
    ])
    expect(state.current).toBe(3)
    expect(state.cancelling).toBe(false)
    expect(state.cancel).toBeUndefined()
  })

  it('a failed operation gives its rows without a result its message; a completed one says none came', () => {
    const store = useActionDialogsStore()
    store.startBulkProgress('bulk', 'Scaling', ['a', 'b'])
    store.updateBulkNodeStatus('bulk', 'a', 'done')
    store.finishBulkProgress('bulk', { kind: 'failed', message: 'cluster unreachable' })
    expect(store.getBulkProgress('bulk')!.items!.map((i) => [i.status, i.message])).toEqual([
      ['done', undefined],
      ['error', 'cluster unreachable'],
    ])

    store.startBulkProgress('bulk', 'Scaling', ['x'])
    store.finishBulkProgress('bulk', { kind: 'completed' })
    expect(store.getBulkProgress('bulk')!.items![0]).toMatchObject({ status: 'error', message: NO_RESULT_MESSAGE })
  })
})
