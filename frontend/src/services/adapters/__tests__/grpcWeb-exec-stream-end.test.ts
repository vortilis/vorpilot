/**
 * grpcWeb-exec-stream-end.test.ts — how the gRPC-Web exec output stream ends
 * Scout ends the stream right after its terminal ExitEvent or
 * ErrorEvent, and through Envoy that end can surface as a transport error
 * ("network error"). After a terminal event it must not be reported as a new
 * STREAM_INTERRUPTED error (a detached tab would turn a clean exit into an
 * error); without one it is still a real interruption.
 */
import { describe, expect, test, vi } from 'vitest'
import type { Client } from '@connectrpc/connect'
import type { SessionService } from '@/gen/scout/v1/session_pb.js'
import { watchExecOutput } from '../grpcWeb-sessions'

function clientYielding(messages: unknown[], failure: Error) {
  const watch = vi.fn(async function* () {
    for (const message of messages) yield message
    throw failure
  })
  return { watchExecOutput: watch } as unknown as Client<typeof SessionService>
}

const exitMessage = { output: { case: 'exit', value: { exitCode: 0, signal: '', reason: 0, message: '' } } }
const stdoutMessage = { output: { case: 'stdout', value: new TextEncoder().encode('alive') } }

describe('gRPC-Web exec output stream end', () => {
  test('a transport error after the exit event is the normal end', async () => {
    const callback = vi.fn()
    watchExecOutput(clientYielding([stdoutMessage, exitMessage], new Error('[unknown] network error')), new Set(), 's1', callback)

    await vi.waitFor(() => expect(callback).toHaveBeenCalledWith(expect.objectContaining({ exit: expect.objectContaining({ exitCode: 0 }) })))
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(callback).not.toHaveBeenCalledWith(expect.objectContaining({ error: expect.anything() }))
  })

  test('a transport error before any terminal event is still an interruption', async () => {
    const callback = vi.fn()
    watchExecOutput(clientYielding([stdoutMessage], new Error('[unknown] network error')), new Set(), 's2', callback)

    await vi.waitFor(() => expect(callback).toHaveBeenCalledWith({
      error: { errorCode: 'STREAM_INTERRUPTED', message: '[unknown] network error', recoverable: false },
    }))
  })
})
