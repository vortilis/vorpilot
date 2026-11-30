/**
 * execInputQueue.ts — terminal input for one exec session, one RPC at a time.
 *
 * Keystrokes merge into chunks of up to 16 KiB while an RPC is in flight;
 * resizes collapse to the latest; signals are never merged across. The queue
 * bounds what it buffers (1 MiB, 1024 operations) and each RPC (15 s), and
 * fails the terminal once on a refusal or overflow instead of dropping input.
 */
import type { SendExecInputRequest, TerminalSize } from '@/services/adapters/types'
import { INPUT_RATE_LIMIT_PAUSE_MS, INPUT_RATE_LIMIT_RETRIES, isInputRateLimited } from '@/services/adapters/exec-input-rate'

type ExecSignal = 'SIGINT' | 'SIGTERM' | 'SIGKILL'
type InputOperation =
  | { kind: 'data'; data: Uint8Array }
  | { kind: 'resize'; size: TerminalSize }
  | { kind: 'signal'; signal: ExecSignal }

const MAX_CHUNK_BYTES = 16 * 1024
const MAX_BUFFERED_BYTES = 1024 * 1024
const MAX_BUFFERED_OPERATIONS = 1024
const INPUT_RPC_TIMEOUT_MS = 15_000

/**
 * Serializes unary exec input RPCs so keystrokes, resizes and signals cannot overtake each other.
 * An input Scout refused for its rate (a large paste) wrote nothing and goes again after a pause,
 * still ahead of everything queued behind it.
 */
export class ExecInputQueue {
  private pending: InputOperation[] = []
  private bufferedBytes = 0
  private sending = false
  private closed = false
  private currentAbort: AbortController | null = null

  constructor(
    private readonly sessionId: string,
    private readonly send: (request: SendExecInputRequest, signal: AbortSignal) => Promise<{ success: boolean; error?: string }>,
    private readonly onFailure: (message: string) => void,
  ) {}

  enqueueData(data: Uint8Array): void {
    if (this.closed || data.length === 0) return
    if (this.bufferedBytes + data.length > MAX_BUFFERED_BYTES) {
      this.fail('Exec input buffer is full; reconnect the terminal')
      return
    }

    const chunks: Uint8Array[] = []
    for (let offset = 0; offset < data.length; offset += MAX_CHUNK_BYTES) {
      chunks.push(data.slice(offset, offset + MAX_CHUNK_BYTES))
    }
    const tail = this.pending.at(-1)
    const canMergeTail = tail?.kind === 'data' && tail.data.length + chunks[0].length <= MAX_CHUNK_BYTES
    if (this.pending.length + chunks.length - (canMergeTail ? 1 : 0) > MAX_BUFFERED_OPERATIONS) {
      this.fail('Exec input buffer is full; reconnect the terminal')
      return
    }

    if (canMergeTail && tail?.kind === 'data') {
      const merged = new Uint8Array(tail.data.length + chunks[0].length)
      merged.set(tail.data)
      merged.set(chunks.shift()!, tail.data.length)
      tail.data = merged
    }
    for (const chunk of chunks) this.pending.push({ kind: 'data', data: chunk })
    this.bufferedBytes += data.length
    this.startSending()
  }

  enqueueResize(size: TerminalSize): void {
    if (this.closed) return
    const tail = this.pending.at(-1)
    if (tail?.kind === 'resize') {
      tail.size = { ...size }
    } else {
      if (this.pending.length >= MAX_BUFFERED_OPERATIONS) {
        this.fail('Exec input buffer is full; reconnect the terminal')
        return
      }
      this.pending.push({ kind: 'resize', size: { ...size } })
    }
    this.startSending()
  }

  enqueueSignal(signal: ExecSignal): void {
    if (this.closed) return
    if (this.pending.length >= MAX_BUFFERED_OPERATIONS) {
      this.fail('Exec input buffer is full; reconnect the terminal')
      return
    }
    this.pending.push({ kind: 'signal', signal })
    this.startSending()
  }

  close(): void {
    this.closed = true
    this.pending = []
    this.bufferedBytes = 0
    this.currentAbort?.abort()
  }

  private startSending(): void {
    if (this.sending || this.closed) return
    this.sending = true
    void this.drain()
  }

  private async drain(): Promise<void> {
    while (!this.closed && this.pending.length > 0) {
      const operation = this.pending.shift()!
      if (operation.kind === 'data') this.bufferedBytes -= operation.data.length

      let request: SendExecInputRequest
      switch (operation.kind) {
        case 'data': request = { sessionId: this.sessionId, data: operation.data }; break
        case 'resize': request = { sessionId: this.sessionId, resize: operation.size }; break
        case 'signal': request = { sessionId: this.sessionId, signal: operation.signal }; break
      }

      for (let attempt = 0; !this.closed; attempt++) {
        try {
          await this.sendOnce(request)
          break
        } catch (error) {
          if (this.closed) break
          if (isInputRateLimited(error) && attempt < INPUT_RATE_LIMIT_RETRIES) {
            await new Promise(resolve => setTimeout(resolve, INPUT_RATE_LIMIT_PAUSE_MS))
            continue
          }
          this.fail(isInputRateLimited(error)
            ? 'Exec input is faster than the server accepts; reconnect the terminal'
            : error instanceof Error ? error.message : 'Exec input failed')
        }
      }
    }
    this.sending = false
  }

  /** One input RPC within the input deadline; a refusal or failed response throws. */
  private async sendOnce(request: SendExecInputRequest): Promise<void> {
    const controller = new AbortController()
    this.currentAbort = controller
    const timeout = setTimeout(() => controller.abort(new Error('Exec input timed out; reconnect the terminal')), INPUT_RPC_TIMEOUT_MS)
    let rejectAborted!: (reason: unknown) => void
    const aborted = new Promise<never>((_, reject) => { rejectAborted = reject })
    const onAbort = () => rejectAborted(controller.signal.reason)
    controller.signal.addEventListener('abort', onAbort, { once: true })
    let result: { success: boolean; error?: string }
    try {
      result = await Promise.race([this.send(request, controller.signal), aborted])
    } finally {
      clearTimeout(timeout)
      controller.signal.removeEventListener('abort', onAbort)
      if (this.currentAbort === controller) this.currentAbort = null
    }
    if (!result.success) throw new Error(result.error || 'Exec input was rejected')
  }

  private fail(message: string): void {
    this.close()
    this.onFailure(message)
  }
}
