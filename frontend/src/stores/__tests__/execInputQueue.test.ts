/**
 * execInputQueue.test.ts — ExecInputQueue: RPC order, byte merging up to a
 * signal, buffer bounds, close and timeout without a spurious failure, and
 * the resend of an input Scout refused for its rate, web and
 * Desktop forms.
 */
import { describe, expect, test, vi } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import { ExecInputQueue } from '../execInputQueue'
import type { SendExecInputRequest } from '@/services/adapters/types'
import { INPUT_RATE_LIMIT_PAUSE_MS, INPUT_RATE_LIMIT_RETRIES } from '@/services/adapters/exec-input-rate'

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

async function flush() {
  for (let i = 0; i < 12; i++) await Promise.resolve()
}

describe('ExecInputQueue', () => {
  test('keeps data, resize and signal in one RPC order', async () => {
    const first = deferred<{ success: boolean }>()
    const requests: SendExecInputRequest[] = []
    const send = vi.fn((request: SendExecInputRequest) => {
      requests.push(request)
      return requests.length === 1 ? first.promise : Promise.resolve({ success: true })
    })
    const failed = vi.fn()
    const queue = new ExecInputQueue('session-1', send, failed)

    queue.enqueueData(new Uint8Array([65]))
    queue.enqueueData(new Uint8Array([66]))
    queue.enqueueResize({ rows: 30, cols: 80 })
    queue.enqueueResize({ rows: 40, cols: 90 })
    queue.enqueueSignal('SIGINT')
    expect(requests).toEqual([{ sessionId: 'session-1', data: new Uint8Array([65]) }])

    first.resolve({ success: true })
    await flush()
    expect(requests).toEqual([
      { sessionId: 'session-1', data: new Uint8Array([65]) },
      { sessionId: 'session-1', data: new Uint8Array([66]) },
      { sessionId: 'session-1', resize: { rows: 40, cols: 90 } },
      { sessionId: 'session-1', signal: 'SIGINT' },
    ])
    expect(failed).not.toHaveBeenCalled()
  })

  test('coalesces pending bytes but never crosses a signal boundary', async () => {
    const first = deferred<{ success: boolean }>()
    const requests: SendExecInputRequest[] = []
    const send = vi.fn((request: SendExecInputRequest) => {
      requests.push(request)
      return requests.length === 1 ? first.promise : Promise.resolve({ success: true })
    })
    const queue = new ExecInputQueue('session-1', send, vi.fn())

    queue.enqueueData(new Uint8Array([1]))
    queue.enqueueData(new Uint8Array([2]))
    queue.enqueueData(new Uint8Array([3]))
    queue.enqueueSignal('SIGTERM')
    queue.enqueueData(new Uint8Array([4]))
    first.resolve({ success: true })
    await flush()

    expect(requests.map((request) => request.data ? [...request.data] : request.signal)).toEqual([
      [1], [2, 3], 'SIGTERM', [4],
    ])
  })

  test('bounds pending data and reports overflow without silently dropping input', async () => {
    const first = deferred<{ success: boolean }>()
    const send = vi.fn(() => first.promise)
    const failed = vi.fn()
    const queue = new ExecInputQueue('session-1', send, failed)

    queue.enqueueData(new Uint8Array([1]))
    queue.enqueueData(new Uint8Array(1024 * 1024))
    queue.enqueueData(new Uint8Array([2]))
    expect(failed).toHaveBeenCalledOnce()
    expect(failed.mock.calls[0][0]).toContain('buffer is full')

    first.resolve({ success: true })
    await flush()
    expect(send).toHaveBeenCalledTimes(1)
  })

  test('close discards pending work and ignores a late in-flight failure', async () => {
    const first = deferred<{ success: boolean; error?: string }>()
    const send = vi.fn(() => first.promise)
    const failed = vi.fn()
    const queue = new ExecInputQueue('session-1', send, failed)

    queue.enqueueData(new Uint8Array([1]))
    queue.enqueueData(new Uint8Array([2]))
    queue.close()
    first.resolve({ success: false, error: 'session closed' })
    await flush()
    expect(send).toHaveBeenCalledTimes(1)
    expect(failed).not.toHaveBeenCalled()
  })

  test('reports transport failure once and stops following requests', async () => {
    const first = deferred<{ success: boolean }>()
    const send = vi.fn(() => first.promise)
    const failed = vi.fn()
    const queue = new ExecInputQueue('session-1', send, failed)

    queue.enqueueData(new Uint8Array([1]))
    queue.enqueueData(new Uint8Array([2]))
    first.resolve({ success: false })
    await flush()
    queue.enqueueSignal('SIGINT')
    expect(failed).toHaveBeenCalledOnce()
    expect(send).toHaveBeenCalledTimes(1)
  })

  test('aborts a never-resolving RPC and fails closed within the input deadline', async () => {
    vi.useFakeTimers()
    try {
      let signal: AbortSignal | undefined
      const send = vi.fn((_request: SendExecInputRequest, currentSignal: AbortSignal) => {
        signal = currentSignal
        return new Promise<{ success: boolean }>(() => {})
      })
      const failed = vi.fn()
      const queue = new ExecInputQueue('session-1', send, failed)
      queue.enqueueData(new Uint8Array([1]))
      queue.enqueueData(new Uint8Array([2]))

      await vi.advanceTimersByTimeAsync(15_000)
      expect(signal?.aborted).toBe(true)
      expect(failed).toHaveBeenCalledOnce()
      expect(failed.mock.calls[0][0]).toContain('timed out')
      expect(send).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  describe('input refused for the rate', () => {
    const webRefusal = () => new ConnectError('input rate limit exceeded: max 100 calls per second', Code.ResourceExhausted)
    const desktopRefusal = {
      success: false,
      error: 'rpc error: code = ResourceExhausted desc = input rate limit exceeded: max 100 calls per second',
    }

    test('is resent after the pause, ahead of the input queued behind it', async () => {
      vi.useFakeTimers()
      try {
        const requests: SendExecInputRequest[] = []
        const send = vi.fn((request: SendExecInputRequest) => {
          requests.push(request)
          return requests.length === 1 ? Promise.reject(webRefusal()) : Promise.resolve({ success: true })
        })
        const failed = vi.fn()
        const queue = new ExecInputQueue('session-1', send, failed)
        queue.enqueueData(new Uint8Array([1]))
        queue.enqueueSignal('SIGINT')

        await vi.advanceTimersByTimeAsync(INPUT_RATE_LIMIT_PAUSE_MS)
        expect(requests.map((request) => request.data ? [...request.data] : request.signal)).toEqual([[1], [1], 'SIGINT'])
        expect(failed).not.toHaveBeenCalled()
      } finally {
        vi.useRealTimers()
      }
    })

    test('Desktop reports it as a failed response with the status text; resent the same way', async () => {
      vi.useFakeTimers()
      try {
        const send = vi.fn()
          .mockResolvedValueOnce(desktopRefusal)
          .mockResolvedValue({ success: true })
        const failed = vi.fn()
        const queue = new ExecInputQueue('session-1', send, failed)
        queue.enqueueData(new Uint8Array([1]))

        await vi.advanceTimersByTimeAsync(INPUT_RATE_LIMIT_PAUSE_MS)
        expect(send).toHaveBeenCalledTimes(2)
        expect(failed).not.toHaveBeenCalled()
      } finally {
        vi.useRealTimers()
      }
    })

    test('a refusal that persists fails the terminal after the resends', async () => {
      vi.useFakeTimers()
      try {
        const send = vi.fn(() => Promise.reject(webRefusal()))
        const failed = vi.fn()
        const queue = new ExecInputQueue('session-1', send, failed)
        queue.enqueueData(new Uint8Array([1]))

        await vi.advanceTimersByTimeAsync(INPUT_RATE_LIMIT_RETRIES * INPUT_RATE_LIMIT_PAUSE_MS)
        expect(send).toHaveBeenCalledTimes(1 + INPUT_RATE_LIMIT_RETRIES)
        expect(failed).toHaveBeenCalledOnce()
        expect(failed.mock.calls[0][0]).toContain('faster than the server accepts')
      } finally {
        vi.useRealTimers()
      }
    })

    test('another ResourceExhausted (a server-side limit) is not resent', async () => {
      const send = vi.fn(() => Promise.reject(new ConnectError('server limit reached', Code.ResourceExhausted)))
      const failed = vi.fn()
      const queue = new ExecInputQueue('session-1', send, failed)
      queue.enqueueData(new Uint8Array([1]))
      await flush()
      expect(send).toHaveBeenCalledTimes(1)
      expect(failed).toHaveBeenCalledOnce()
    })

    test('close during the pause stops without a resend or a failure', async () => {
      vi.useFakeTimers()
      try {
        const send = vi.fn(() => Promise.reject(webRefusal()))
        const failed = vi.fn()
        const queue = new ExecInputQueue('session-1', send, failed)
        queue.enqueueData(new Uint8Array([1]))
        await flush()
        queue.close()

        await vi.advanceTimersByTimeAsync(INPUT_RATE_LIMIT_PAUSE_MS)
        expect(send).toHaveBeenCalledTimes(1)
        expect(failed).not.toHaveBeenCalled()
      } finally {
        vi.useRealTimers()
      }
    })
  })

  test('close aborts a stuck RPC without surfacing an input failure', async () => {
    let signal: AbortSignal | undefined
    const send = vi.fn((_request: SendExecInputRequest, currentSignal: AbortSignal) => {
      signal = currentSignal
      return new Promise<{ success: boolean }>(() => {})
    })
    const failed = vi.fn()
    const queue = new ExecInputQueue('session-1', send, failed)
    queue.enqueueData(new Uint8Array([1]))
    queue.close()
    await flush()
    expect(signal?.aborted).toBe(true)
    expect(failed).not.toHaveBeenCalled()
  })
})
