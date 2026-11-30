/**
 * transfer-cancel.test.ts — the cancellation helpers of the file browser's
 * transfers: throwIfCancelled and untilCancelled (settles with the promise,
 * or rejects as cancelled once the signal fires, and lets go of the signal).
 */
import { describe, test, expect } from 'vitest'
import {
  TransferCancelledError,
  isTransferCancelled,
  throwIfCancelled,
  untilCancelled,
} from '../transfer-cancel'

describe('transfer-cancel', () => {
  test('throwIfCancelled throws only once the signal fired', () => {
    const cancel = new AbortController()
    expect(() => throwIfCancelled(undefined)).not.toThrow()
    expect(() => throwIfCancelled(cancel.signal)).not.toThrow()
    cancel.abort('stalled')
    expect(() => throwIfCancelled(cancel.signal)).toThrow(TransferCancelledError)
  })

  test('untilCancelled settles with the promise while the signal is quiet', async () => {
    const cancel = new AbortController()
    await expect(untilCancelled(Promise.resolve(7), cancel.signal)).resolves.toBe(7)
    await expect(untilCancelled(Promise.reject(new Error('boom')), cancel.signal)).rejects.toThrow('boom')
    await expect(untilCancelled(Promise.resolve(1), undefined)).resolves.toBe(1)
  })

  test('untilCancelled rejects as cancelled when the signal fires first, whatever the reason', async () => {
    const cancel = new AbortController()
    const waiting = untilCancelled(new Promise(() => {}), cancel.signal)
    cancel.abort('stalled')
    const error = await waiting.catch(e => e)
    expect(isTransferCancelled(error)).toBe(true)
  })

  test('untilCancelled on a signal already fired rejects at once', async () => {
    const cancel = new AbortController()
    cancel.abort()
    await expect(untilCancelled(Promise.resolve(1), cancel.signal)).rejects.toBeInstanceOf(TransferCancelledError)
  })

  test('a plain Error is not a cancel', () => {
    expect(isTransferCancelled(new Error('Transfer cancelled'))).toBe(false)
  })
})
