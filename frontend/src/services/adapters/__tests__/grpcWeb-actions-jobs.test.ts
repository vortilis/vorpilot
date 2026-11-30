/**
 * grpcWeb-actions-jobs.test.ts — the Job and CronJob action streams over
 * gRPC-Web: no time limit of their own (Scout ends the stream), an abort
 * reports nothing more, and a signal aborted before the call sends nothing.
 */
import { describe, it, expect, vi, afterEach } from 'vitest'
import type { Client } from '@connectrpc/connect'
import type { ActionService } from '@/gen/scout/v1/action_pb'
import { executeCronJobAction, executeJobAction } from '../grpcWeb-actions'

type Run = (client: Client<typeof ActionService>, signal: AbortSignal | undefined,
  onComplete: () => void, onError: (e: Error) => void) => void

const runs: Array<[string, 'executeCronJobAction' | 'executeJobAction', Run]> = [
  ['CronJob', 'executeCronJobAction', (client, signal, onComplete, onError) =>
    executeCronJobAction(client, new Set(), { clusterId: 'c1', namespace: 'ns', action: 'TRIGGER', names: ['a'] },
      () => {}, signal, onComplete, onError)],
  ['Job', 'executeJobAction', (client, signal, onComplete, onError) =>
    executeJobAction(client, new Set(), { clusterId: 'c1', namespace: 'ns', action: 'RETRIGGER', names: ['a'] },
      () => {}, signal, onComplete, onError)],
]

/** A stream that ends when end() is called, or fails when its signal aborts */
function pendingStream(method: string) {
  let end!: () => void
  const ended = new Promise<void>((r) => { end = r })
  const call = vi.fn(async function* (_req: unknown, opts: { signal: AbortSignal }) {
    await Promise.race([
      ended,
      new Promise((_, reject) => opts.signal.addEventListener('abort', () => reject(new Error('aborted')))),
    ])
  })
  return { client: { [method]: call } as unknown as Client<typeof ActionService>, call, end: () => end() }
}

afterEach(() => {
  vi.useRealTimers()
})

describe.each(runs)('gRPC-Web %s action stream', (_kind, method, run) => {
  it('runs as long as Scout keeps the stream open', async () => {
    vi.useFakeTimers()
    const { client, end } = pendingStream(method)
    const onComplete = vi.fn()
    const onError = vi.fn()
    run(client, undefined, onComplete, onError)

    await vi.advanceTimersByTimeAsync(10 * 60_000)
    expect(onError).not.toHaveBeenCalled()
    expect(onComplete).not.toHaveBeenCalled()

    end()
    await vi.waitFor(() => expect(onComplete).toHaveBeenCalledTimes(1))
    expect(onError).not.toHaveBeenCalled()
  })

  it('an aborted stream reports nothing more', async () => {
    const { client, call } = pendingStream(method)
    const controller = new AbortController()
    const onComplete = vi.fn()
    const onError = vi.fn()
    run(client, controller.signal, onComplete, onError)
    await vi.waitFor(() => expect(call).toHaveBeenCalled())

    controller.abort()
    await new Promise((r) => setTimeout(r, 0))
    expect(onComplete).not.toHaveBeenCalled()
    expect(onError).not.toHaveBeenCalled()
  })

  it('a signal aborted before the call sends nothing', () => {
    const { client, call } = pendingStream(method)
    const controller = new AbortController()
    controller.abort()
    run(client, controller.signal, vi.fn(), vi.fn())
    expect(call).not.toHaveBeenCalled()
  })
})
