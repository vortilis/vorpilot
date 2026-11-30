/**
 * useUsageHistory.test.ts — the detail-page history poller: a new
 * object drops the old data at once and ignores late answers, a
 * new window keeps the section shown, refresh per step, a rare poll without a
 * store, backoff while detecting or failing, a refusal hides, and nothing runs
 * while the tab is hidden.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { Code, ConnectError } from '@connectrpc/connect'
import type { UsageHistoryRequest, UsageHistoryResponse, UsageWindow } from '@/services/adapters/types-stats'
import { useUsageHistory, type UsageHistoryTarget } from '../useUsageHistory'

const getUsageHistory = vi.fn<(req: UsageHistoryRequest, signal?: AbortSignal) => Promise<UsageHistoryResponse>>()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getUsageHistory }) }))

function answer(overrides: Partial<UsageHistoryResponse> = {}): UsageHistoryResponse {
  return {
    source: 'store', reason: '', startMs: 0, stepSeconds: 15, points: 1,
    series: [{ metric: 'cpu', values: [1] }], restartsAvailable: false, restarts: [],
    requestsSource: '', partial: false, tooLarge: false, podsUnknown: false, ...overrides,
  }
}

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>(r => { resolve = r })
  return { promise, resolve }
}

const pod = (name: string): UsageHistoryTarget => ({ clusterId: 'c1', kind: 'Pod', namespace: 'prod', name })

function setup(initial: UsageHistoryTarget) {
  const target = ref<UsageHistoryTarget | null>(initial)
  const window = ref<UsageWindow>('1h')
  let api!: ReturnType<typeof useUsageHistory>
  const wrapper = mount(defineComponent({
    setup() {
      api = useUsageHistory(target, window)
      return () => h('div')
    },
  }))
  return { target, window, api, wrapper }
}

async function flush() {
  await Promise.resolve()
  await Promise.resolve()
  await nextTick()
}

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  vi.useFakeTimers()
  getUsageHistory.mockReset()
  setHidden(false)
})

afterEach(() => {
  vi.useRealTimers()
})

describe('useUsageHistory', () => {
  test('a new object drops the old data at once and ignores the old answer', async () => {
    const slow = deferred<UsageHistoryResponse>()
    getUsageHistory.mockReturnValueOnce(Promise.resolve(answer())).mockReturnValueOnce(slow.promise)
      .mockResolvedValueOnce(answer({ series: [{ metric: 'cpu', values: [9] }] }))
    const { target, api, wrapper } = setup(pod('a'))
    await flush()
    expect(api.state.value).toBe('ready')

    target.value = pod('b') // a's second answer is slow
    await nextTick()
    expect(api.history.value).toBeNull()
    expect(api.state.value).toBe('idle')
    const firstSignal = getUsageHistory.mock.calls[1][1]
    target.value = pod('c')
    await flush()
    expect(firstSignal?.aborted).toBe(true)
    slow.resolve(answer({ series: [{ metric: 'cpu', values: [666] }] }))
    await flush()
    expect(api.history.value?.series[0].values).toEqual([9])
    expect(getUsageHistory.mock.calls[2][0]).toMatchObject({ name: 'c', window: '1h' })
    wrapper.unmount()
  })

  test('a new window keeps the section shown while it loads', async () => {
    const slow = deferred<UsageHistoryResponse>()
    getUsageHistory.mockResolvedValueOnce(answer()).mockReturnValueOnce(slow.promise)
    const { window, api, wrapper } = setup(pod('a'))
    await flush()
    window.value = '7d'
    await nextTick()
    expect(api.state.value).toBe('ready')
    expect(api.history.value).toBeNull()
    expect(getUsageHistory.mock.calls[1][0].window).toBe('7d')
    wrapper.unmount()
  })

  test('refreshes once per step', async () => {
    getUsageHistory.mockResolvedValue(answer({ stepSeconds: 90 }))
    const { wrapper } = setup(pod('a'))
    await flush()
    await vi.advanceTimersByTimeAsync(89_000)
    expect(getUsageHistory).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(getUsageHistory).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  test('no store: hidden, asked again rarely, shown when the store is back', async () => {
    getUsageHistory.mockResolvedValueOnce(answer({ source: 'none', reason: 'not_found' })).mockResolvedValueOnce(answer())
    const { api, wrapper } = setup(pod('a'))
    await flush()
    expect(api.state.value).toBe('hidden')
    await vi.advanceTimersByTimeAsync(59_000)
    expect(getUsageHistory).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(api.state.value).toBe('ready')
    wrapper.unmount()
  })

  test('detecting and failures back off; data stays, marked stale', async () => {
    getUsageHistory.mockResolvedValueOnce(answer({ source: 'detecting' })).mockResolvedValueOnce(answer())
      .mockRejectedValueOnce(new ConnectError('no endpoints', Code.Unavailable))
    const { api, wrapper } = setup(pod('a'))
    await flush()
    expect(api.state.value).toBe('idle')
    await vi.advanceTimersByTimeAsync(3_000)
    expect(api.state.value).toBe('ready')
    await vi.advanceTimersByTimeAsync(15_000)
    expect(api.stale.value).toBe(true)
    expect(api.history.value).not.toBeNull()
    wrapper.unmount()
  })

  test('a refusal hides the section and stops asking', async () => {
    getUsageHistory.mockRejectedValue(new ConnectError('old scout', Code.Unimplemented))
    const { api, wrapper } = setup(pod('a'))
    await flush()
    expect(api.state.value).toBe('hidden')
    await vi.advanceTimersByTimeAsync(120_000)
    expect(getUsageHistory).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  test('a cluster not ready is retried, the data kept', async () => {
    getUsageHistory.mockResolvedValueOnce(answer())
      .mockRejectedValueOnce(new ConnectError('not ready', Code.FailedPrecondition))
      .mockResolvedValueOnce(answer({ series: [{ metric: 'cpu', values: [2] }] }))
    const { api, wrapper } = setup(pod('a'))
    await flush()
    await vi.advanceTimersByTimeAsync(15_000)
    expect(api.state.value).toBe('ready')
    expect(api.stale.value).toBe(true)
    await vi.advanceTimersByTimeAsync(3_000)
    expect(api.history.value?.series[0].values).toEqual([2])
    wrapper.unmount()
  })

  test('a wake lifts a refusal; a new identity drops the data and asks again', async () => {
    getUsageHistory.mockRejectedValueOnce(new ConnectError('no', Code.PermissionDenied))
      .mockResolvedValueOnce(answer())
      .mockReturnValueOnce(new Promise(() => {}))
    const { api, wrapper } = setup(pod('a'))
    await flush()
    expect(api.state.value).toBe('hidden')
    globalThis.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))
    await flush()
    expect(api.state.value).toBe('ready')
    globalThis.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
    await nextTick()
    expect(api.history.value).toBeNull()
    expect(api.state.value).toBe('ready') // loading, not gone
    expect(getUsageHistory).toHaveBeenCalledTimes(3)
    wrapper.unmount()
  })

  test('a new identity while the tab is hidden is asked for on return', async () => {
    getUsageHistory.mockResolvedValue(answer())
    const { wrapper } = setup(pod('a'))
    await flush()
    setHidden(true)
    globalThis.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
    await flush()
    expect(getUsageHistory).toHaveBeenCalledTimes(1)
    setHidden(false)
    await flush()
    expect(getUsageHistory).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  test('nothing runs while the tab is hidden; a stale history refreshes on return', async () => {
    getUsageHistory.mockResolvedValue(answer())
    const { wrapper } = setup(pod('a'))
    await flush()
    setHidden(true)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(getUsageHistory).toHaveBeenCalledTimes(1)
    setHidden(false)
    await flush()
    expect(getUsageHistory).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })
})
