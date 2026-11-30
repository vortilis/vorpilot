/**
 * exec-input-rate.test.ts — recognising Scout's stdin rate-limit refusal
 * in the web (ConnectError) and Desktop (status text) forms, and
 * not mistaking other ResourceExhausted answers for it.
 */
import { describe, expect, test } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import { isInputRateLimited } from '../exec-input-rate'

describe('isInputRateLimited', () => {
  test('web: ResourceExhausted with Scout message', () => {
    expect(isInputRateLimited(new ConnectError('input rate limit exceeded: max 100 calls per second', Code.ResourceExhausted)))
      .toBe(true)
  })

  test('web: other ResourceExhausted answers and the message under another code are not it', () => {
    expect(isInputRateLimited(new ConnectError('server limit reached', Code.ResourceExhausted))).toBe(false)
    expect(isInputRateLimited(new ConnectError('input rate limit exceeded: max 100 calls per second', Code.Internal)))
      .toBe(false)
  })

  test('Desktop: the gRPC status text, as a string or an Error', () => {
    const text = 'rpc error: code = ResourceExhausted desc = input rate limit exceeded: max 100 calls per second'
    expect(isInputRateLimited(text)).toBe(true)
    expect(isInputRateLimited(new Error(text))).toBe(true)
    expect(isInputRateLimited('rpc error: code = Internal desc = failed to send input: broken pipe')).toBe(false)
  })

  test('anything else is not it', () => {
    expect(isInputRateLimited(undefined)).toBe(false)
    expect(isInputRateLimited(new Error('Exec input timed out; reconnect the terminal'))).toBe(false)
  })
})
