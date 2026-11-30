/**
 * xtermFlowControl — async backpressure for xterm.js write()
 *
 * Shared by stores/xtermStore.ts (shell/exec PTY) and
 * stores/xtermLogsStore.ts (read-only log streaming).
 *
 * Algorithm aligned with Tabby xtermFrontend.ts:
 * - bytesWritten: cumulative counter, reset when crossing bytesThreshold
 * - pendingCallbacks: xterm.write() calls whose callback has not fired
 * - highWatermark: block when pending > 10
 * - lowWatermark: unblock when pending < 5
 * - bytesThreshold: register callback-tracked write every 128KB cumulative
 *
 * Unlike a synchronous queue, blocked callers await a shared Promise instead
 * of pushing to a queue. The caller's writeLock Promise chain handles
 * ordering — no extra synchronous queue needed here.
 *
 * Extracted from xtermStore.ts so xtermLogsStore can
 * share the same backpressure machinery without copy-paste.
 */
import type { Terminal } from '@xterm/xterm'

/** Public API for FlowControl (avoids Vue ref() unwrapping private fields). */
export interface IFlowControl {
  write(data: Uint8Array | string): Promise<void>
  flush(): void
  dispose(): void
}

export class FlowControl implements IFlowControl {
  private pendingCallbacks = 0
  private bytesWritten = 0
  private blocked = false
  private unblockPromise: Promise<void> | null = null
  private unblockResolve: (() => void) | null = null

  private readonly lowWatermark = 5
  private readonly highWatermark = 10
  private readonly bytesThreshold = 128 * 1024  // 128KB

  constructor(private terminal: Terminal) {}

  async write(data: Uint8Array | string): Promise<void> {
    // If blocked, wait for pending callbacks to drain below lowWatermark
    if (this.blocked) {
      if (!this.unblockPromise) {
        this.unblockPromise = new Promise<void>(resolve => {
          this.unblockResolve = resolve
        })
      }
      await this.unblockPromise
    }

    const size = typeof data === 'string' ? data.length : data.byteLength
    this.bytesWritten += size

    if (this.bytesWritten > this.bytesThreshold) {
      this.pendingCallbacks++
      this.bytesWritten = 0

      if (this.pendingCallbacks > this.highWatermark) {
        this.blocked = true
      }

      try {
        this.terminal.write(data as Uint8Array | string, () => {
          // Guard: flush() resets pendingCallbacks to 0 but previously registered
          // callbacks in xterm.js queue may still fire. Prevent going negative.
          if (this.pendingCallbacks > 0) {
            this.pendingCallbacks--
          }
          if (this.blocked && this.pendingCallbacks < this.lowWatermark) {
            this.blocked = false
            // Resolve the shared unblock Promise — waiter proceeds
            if (this.unblockResolve) {
              this.unblockResolve()
              this.unblockPromise = null
              this.unblockResolve = null
            }
          }
        })
      } catch (err) {
        console.error('[FlowControl] terminal.write with callback failed:', err)
      }
    } else {
      try {
        this.terminal.write(data as Uint8Array | string)
      } catch (err) {
        console.error('[FlowControl] terminal.write failed:', err)
      }
    }
  }

  /** Flush: reset state and resolve blocked waiters (used on detach). */
  flush(): void {
    this.blocked = false
    this.pendingCallbacks = 0
    this.bytesWritten = 0
    // Resolve any waiters so they don't hang
    if (this.unblockResolve) {
      this.unblockResolve()
      this.unblockPromise = null
      this.unblockResolve = null
    }
  }

  /** Discard state (used on destroy — terminal about to dispose). */
  dispose(): void {
    this.flush()
  }
}
