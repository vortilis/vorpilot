/**
 * grpcWeb-exec-signal.test.ts — the exec calls of the gRPC-Web adapter hand
 * the caller's AbortSignal to the client: the store's Close timeout and the
 * upload's bounded input both depend on aborting the call they started.
 */
import { describe, expect, test, vi } from 'vitest'
import type { Client } from '@connectrpc/connect'
import type { SessionService } from '@/gen/scout/v1/session_pb.js'
import { closeExecSession, sendExecInput } from '../grpcWeb-sessions'

function fakeClient() {
  const send = vi.fn().mockResolvedValue({ success: true, error: '' })
  const close = vi.fn().mockResolvedValue({ success: true, message: '' })
  const client = { sendExecInput: send, closeExecSession: close } as unknown as Client<typeof SessionService>
  return { client, send, close }
}

describe('gRPC-Web exec calls pass the AbortSignal on', () => {
  test('sendExecInput', async () => {
    const { client, send } = fakeClient()
    const abort = new AbortController()
    await sendExecInput(client, { sessionId: 's1', data: Uint8Array.of(65) }, abort.signal)
    expect(send.mock.calls[0][0]).toMatchObject({ sessionId: 's1' })
    expect(send.mock.calls[0][1]).toEqual({ signal: abort.signal })
  })

  test('closeExecSession', async () => {
    const { client, close } = fakeClient()
    const abort = new AbortController()
    expect(await closeExecSession(client, 's1', abort.signal)).toEqual({ success: true, message: undefined })
    expect(close).toHaveBeenCalledWith({ sessionId: 's1' }, { signal: abort.signal })
  })
})
