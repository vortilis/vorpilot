/**
 * stream-saver-sink.ts — StreamSaverSink: pipes file chunks via StreamSaver.js.
 *
 * Uses a self-hosted Service Worker (public/mitm.html + public/sw.js) to intercept
 * the download and write directly to disk without accumulating in JS heap.
 *
 * Supported: Chrome, Firefox, Edge (any browser with Service Worker + WritableStream
 * + secure context). NOT available in WKWebView (wails:// is not a secure context).
 *
 * IMPORTANT: write() is async — always await to respect backpressure.
 *
 * Setup:
 *   npm install streamsaver@~2.0 @types/streamsaver
 *   Copy mitm.html + sw.js from node_modules/streamsaver/ → frontend/public/
 *   (postinstall script handles this — see package.json)
 */

import streamSaver from 'streamsaver'
import type { ChunkSink } from './chunk-sink'

export class StreamSaverSink implements ChunkSink {
  readonly kind = 'stream-saver' as const

  private writer: WritableStreamDefaultWriter<Uint8Array>

  constructor(fileName: string) {
    // Self-hosted MITM page — required for Service Worker registration.
    // Use BASE_URL for deployments under a subpath (e.g. /vorpilot/).
    streamSaver.mitm = `${import.meta.env.BASE_URL}mitm.html`

    const fileStream = streamSaver.createWriteStream(fileName)
    this.writer = fileStream.getWriter()
  }

  /**
   * Verify the Service Worker stream is functional.
   * Awaits writer.ready — resolves when the underlying sink is ready to accept data.
   * Throws if SW registration failed or stream is broken.
   */
  async probe(): Promise<void> {
    await this.writer.ready
  }

  async write(chunk: Uint8Array): Promise<void> {
    // Await write to respect backpressure — crucial for streaming correctness
    await this.writer.write(chunk)
  }

  async close(): Promise<void> {
    await this.writer.close()
  }

  abort(): void {
    this.writer.abort().catch(() => {
      // Abort errors are expected (stream may already be closed)
    })
  }
}
