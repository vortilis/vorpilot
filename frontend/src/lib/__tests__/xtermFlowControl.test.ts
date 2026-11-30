/**
 * Unit tests for xtermFlowControl.
 *
 * Tests pure backpressure behaviour of the FlowControl class with a fake
 * Terminal that records write() calls. No real xterm.js Terminal is needed
 * (JSDOM cannot render canvas).
 */
import { describe, it, expect } from 'vitest'
import { FlowControl } from '../xtermFlowControl'
import type { Terminal } from '@xterm/xterm'

interface FakeWrite {
  data: Uint8Array | string
  cb: (() => void) | null
}

function makeFakeTerminal() {
  const writes: FakeWrite[] = []
  const terminal = {
    write: (data: Uint8Array | string, cb?: () => void) => {
      writes.push({ data, cb: cb ?? null })
    },
  } as unknown as Terminal
  return { writes, terminal }
}

/** Fire the most recent registered callback. Returns true if one was fired. */
function fireOneCallback(writes: FakeWrite[]): boolean {
  for (const w of writes) {
    if (w.cb) {
      const cb = w.cb
      w.cb = null
      cb()
      return true
    }
  }
  return false
}

describe('FlowControl', () => {
  it('writes small payloads through synchronously without a callback', async () => {
    const { terminal, writes } = makeFakeTerminal()
    const fc = new FlowControl(terminal)
    await fc.write('hello')
    expect(writes).toHaveLength(1)
    // Below bytesThreshold (128KB) → no callback registered
    expect(writes[0].cb).toBeNull()
  })

  it('registers a callback once bytesThreshold (128KB) is crossed', async () => {
    const { terminal, writes } = makeFakeTerminal()
    const fc = new FlowControl(terminal)
    // 130 KB string crosses the 128KB threshold in a single write
    await fc.write('x'.repeat(130 * 1024))
    expect(writes).toHaveLength(1)
    expect(writes[0].cb).not.toBeNull()
  })

  it('blocks new writes when pendingCallbacks > highWatermark (10) and unblocks at lowWatermark (5)', async () => {
    const { terminal, writes } = makeFakeTerminal()
    const fc = new FlowControl(terminal)

    // Make 11 large writes — each crosses bytesThreshold so each registers a
    // callback. After the 11th write, pendingCallbacks=11 > highWatermark=10, so
    // blocked=true. (Calling the 12th write directly would await indefinitely since
    // no callback has fired yet — instead we test the 12th call as the
    // *blocked* one and prove it resolves only after enough callbacks drain.)
    for (let i = 0; i < 11; i++) {
      await fc.write('x'.repeat(130 * 1024))
    }
    expect(writes).toHaveLength(11)
    expect(writes.every(w => w.cb !== null)).toBe(true)

    // The 12th write is blocked at entry.
    let resolved = false
    const pending = fc.write('x'.repeat(130 * 1024)).then(() => { resolved = true })

    // Yield to let any synchronous resolution land
    await Promise.resolve()
    expect(resolved).toBe(false)

    // Fire 7 callbacks → pendingCallbacks drops 11 → 4, crossing below the
    // lowWatermark=5 threshold (unblock condition is `pending < lowWatermark`).
    for (let i = 0; i < 7; i++) fireOneCallback(writes)

    await pending
    expect(resolved).toBe(true)
  })

  it('flush() drains state and unblocks waiters without hanging them', async () => {
    const { terminal, writes } = makeFakeTerminal()
    const fc = new FlowControl(terminal)
    for (let i = 0; i < 11; i++) {
      await fc.write('x'.repeat(130 * 1024))
    }

    // A waiter starts and is blocked (12th write sees blocked=true)
    let resolved = false
    const pending = fc.write('x'.repeat(130 * 1024)).then(() => { resolved = true })
    await Promise.resolve()
    expect(resolved).toBe(false)

    // flush() should release the waiter immediately
    fc.flush()
    await pending
    expect(resolved).toBe(true)

    // After flush, a small write is sync again (no callback) — bytesWritten reset
    const startCount = writes.length
    await fc.write('tiny')
    expect(writes.length).toBe(startCount + 1)
    expect(writes[writes.length - 1].cb).toBeNull()
  })

  it('dispose() releases blocked waiters', async () => {
    const { terminal } = makeFakeTerminal()
    const fc = new FlowControl(terminal)
    for (let i = 0; i < 11; i++) {
      await fc.write('x'.repeat(130 * 1024))
    }

    let resolved = false
    const pending = fc.write('x'.repeat(130 * 1024)).then(() => { resolved = true })
    await Promise.resolve()
    expect(resolved).toBe(false)

    fc.dispose()
    await pending
    expect(resolved).toBe(true)
  })

  it('does not let pendingCallbacks go negative when callbacks fire after flush', async () => {
    const { terminal, writes } = makeFakeTerminal()
    const fc = new FlowControl(terminal)
    await fc.write('x'.repeat(130 * 1024))
    expect(writes[0].cb).not.toBeNull()
    // Flush resets pendingCallbacks to 0
    fc.flush()
    // Now fire the previously registered callback — guard must prevent
    // pendingCallbacks from decrementing below zero. Easiest behavioural
    // assertion: subsequent writes still work.
    fireOneCallback(writes)
    await fc.write('after')
    expect(writes.length).toBe(2)
  })

  it('accepts Uint8Array payloads and uses byteLength for size accounting', async () => {
    const { terminal, writes } = makeFakeTerminal()
    const fc = new FlowControl(terminal)
    const buf = new Uint8Array(130 * 1024)  // > bytesThreshold
    await fc.write(buf)
    expect(writes).toHaveLength(1)
    expect(writes[0].data).toBe(buf)
    expect(writes[0].cb).not.toBeNull()
  })
})
