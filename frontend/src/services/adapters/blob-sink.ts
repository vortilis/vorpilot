/**
 * blob-sink.ts — BlobSink: accumulates chunks in memory, triggers browser download on close.
 *
 * Used as fallback when StreamSaver.js is unavailable (Safari, private browsing,
 * non-secure context, etc.).
 *
 * Memory characteristics:
 *   During receive:  ~N bytes (chunks array)
 *   At close():      ~2N briefly (chunks array + Blob both reference underlying buffers)
 *   After close():   chunks array released; Blob GC'd after URL revoked
 *
 * The maxSize guard prevents OOM on large files. Default 100 MB, configurable in
 * Settings > Downloads. Exceeding limit aborts with a user-friendly error message.
 */

import type { ChunkSink } from './chunk-sink'
import { formatBytes } from '@/lib/format-utils'

export class BlobSink implements ChunkSink {
  readonly kind = 'blob' as const

  private chunks: Uint8Array[] = []
  private bytesAccumulated = 0

  constructor(
    private readonly fileName: string,
    private readonly maxSize: number
  ) {}

  async write(chunk: Uint8Array): Promise<void> {
    this.bytesAccumulated += chunk.length
    if (this.bytesAccumulated > this.maxSize) {
      this.abort()
      throw new Error(
        `File exceeds maximum download size (${formatBytes(this.maxSize)}). ` +
        `Increase the limit in Settings > Downloads.`
      )
    }
    this.chunks.push(chunk)
  }

  async close(): Promise<void> {
    const blob = new Blob(this.chunks as BlobPart[])
    // Release array reference (underlying buffers shared with Blob until GC)
    this.chunks = []
    this.bytesAccumulated = 0

    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = this.fileName
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(url)
  }

  abort(): void {
    this.chunks = []
    this.bytesAccumulated = 0
  }
}
