/**
 * adapter-utils.withExecSession.test.ts — Unit tests for the shared
 * exec-session lifecycle helper. All dependencies injected
 * via ExecSessionAdapter — no Wails runtime or gRPC client required.
 */
import { describe, test, expect, vi } from 'vitest'
import {
  withExecSession,
  type ExecSessionAdapter,
  type ExecSessionEvent,
} from '../adapter-utils'
import type { ExecSessionRequest } from '../types-sessions'

function makeAdapter(
  overrides: Partial<ExecSessionAdapter> = {},
): ExecSessionAdapter & { closeCalls: string[] } {
  const closeCalls: string[] = []
  const defaults: ExecSessionAdapter = {
    create: vi.fn().mockResolvedValue({ sessionId: 'sess-1', status: 'READY' }),
    watch: vi.fn((_id, _cb) => ({ cancel: vi.fn() })),
    close: vi.fn(async (id: string) => {
      closeCalls.push(id)
      return { success: true }
    }),
  }
  return { ...defaults, ...overrides, closeCalls } as ExecSessionAdapter & {
    closeCalls: string[]
  }
}

// Reuses existing ExecSessionRequest shape from types-sessions.ts
// (uses nested `initialSize` — flat initialRows/Cols are Wails-binding-only).
const REQ: ExecSessionRequest = {
  clusterId: 'c', namespace: 'n', podName: 'p', container: 'ct',
  command: ['ls'], tty: false,
}

describe('withExecSession', () => {
  test('happy path: fn resolves, close called once', async () => {
    const adapter = makeAdapter()
    const result = await withExecSession(adapter, REQ, 'test', async () => 'OK')
    expect(result).toBe('OK')
    expect(adapter.closeCalls).toEqual(['sess-1'])
  })

  test('fn throws: close still called, original error propagated', async () => {
    const adapter = makeAdapter()
    const boom = new Error('fn failed')
    await expect(
      withExecSession(adapter, REQ, 'test', async () => { throw boom }),
    ).rejects.toBe(boom)
    expect(adapter.closeCalls).toEqual(['sess-1'])
  })

  test('fn rejects with non-Error value, close still called', async () => {
    const adapter = makeAdapter()
    await expect(
      withExecSession(adapter, REQ, 'test', async () => { throw 'string-error' }),
    ).rejects.toBe('string-error')
    expect(adapter.closeCalls).toEqual(['sess-1'])
  })

  test('create returns status ERROR: close NOT called, sanitized error thrown', async () => {
    const adapter = makeAdapter({
      create: vi.fn().mockResolvedValue({
        sessionId: '', status: 'ERROR', message: 'no such pod',
      }),
    })
    const fn = vi.fn()
    await expect(
      withExecSession(adapter, REQ, 'list files', fn),
    ).rejects.toThrow(/list files|Failed to/)
    expect(fn).not.toHaveBeenCalled()
    expect(adapter.closeCalls).toEqual([])
  })

  test('create rejects: close NOT called, rejection propagated', async () => {
    const adapter = makeAdapter({
      create: vi.fn().mockRejectedValue(new Error('network')),
    })
    await expect(
      withExecSession(adapter, REQ, 'test', async () => 'unused'),
    ).rejects.toThrow('network')
    expect(adapter.closeCalls).toEqual([])
  })

  test('close rejects after fn resolves: helper still resolves with fn value', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const adapter = makeAdapter({
      close: vi.fn().mockRejectedValue(new Error('close boom')),
    })
    const result = await withExecSession(adapter, REQ, 'test', async () => 'OK')
    expect(result).toBe('OK')
    expect(warn).toHaveBeenCalledWith(
      expect.stringContaining('close failed for "test"'),
      expect.anything(),
    )
    warn.mockRestore()
  })

  test('close rejects after fn rejects: helper rejects with fn error (not close)', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const adapter = makeAdapter({
      close: vi.fn().mockRejectedValue(new Error('close boom')),
    })
    const fnErr = new Error('fn failed')
    await expect(
      withExecSession(adapter, REQ, 'list files', async () => { throw fnErr }),
    ).rejects.toBe(fnErr)
    // Assert the warn message carries enough context to debug later:
    // operation name + sessionId must both be present.
    expect(warn).toHaveBeenCalledWith(
      expect.stringContaining('close failed for "list files"'),
      expect.anything(),
    )
    expect(warn.mock.calls[0][0]).toContain('sess-1')
    warn.mockRestore()
  })

  test('close returns {success:false} on TERMINATED: helper still resolves', async () => {
    const adapter = makeAdapter({
      close: vi.fn().mockResolvedValue({
        success: false, message: 'Failed to close session: already terminated',
      }),
    })
    const result = await withExecSession(adapter, REQ, 'test', async () => 'OK')
    expect(result).toBe('OK')
  })

  test('close failure increments execSessionCloseErrorCounter', async () => {
    const { execSessionCloseErrorCounter } = await import('../adapter-utils')
    execSessionCloseErrorCounter.reset()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const adapter = makeAdapter({
      close: vi.fn().mockRejectedValue(new Error('close boom')),
    })
    await withExecSession(adapter, REQ, 'list files', async () => 'OK')
    const snap = execSessionCloseErrorCounter.snapshot()
    expect(snap.total).toBe(1)
    expect(snap.byOperation).toEqual({ 'list files': 1 })
    // reset isolates the counter for any subsequent test run.
    execSessionCloseErrorCounter.reset()
    expect(execSessionCloseErrorCounter.snapshot()).toEqual({
      total: 0,
      byOperation: {},
    })
    warn.mockRestore()
  })

  test('fn can use watch() via injected adapter and observe events', async () => {
    const events: ExecSessionEvent[] = []
    let emit: ((ev: ExecSessionEvent) => void) | null = null
    const adapter = makeAdapter({
      watch: vi.fn((_id, cb) => {
        emit = cb
        return { cancel: vi.fn() }
      }),
    })
    const p = withExecSession(adapter, REQ, 'test', (id, a) => new Promise<number>(resolve => {
      const h = a.watch(id, ev => {
        events.push(ev)
        if (ev.kind === 'exit') { h.cancel(); resolve(ev.exitCode) }
      })
    }))
    // Flush microtasks so the withExecSession → fn() → new Promise(...) chain
    // has a chance to register the watch callback before we emit.
    await Promise.resolve()
    await Promise.resolve()
    emit!({ kind: 'stdout', data: new Uint8Array([0x41]) })
    emit!({ kind: 'exit', exitCode: 0 })
    await expect(p).resolves.toBe(0)
    expect(events).toHaveLength(2)
  })
})
