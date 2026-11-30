/**
 * chunk-sink.ts — ChunkSink abstraction for streaming file downloads.
 *
 * ChunkSink decouples the data source (gRPC stream) from the save mechanism.
 * Two implementations:
 *   StreamSaverSink — Chrome/Firefox/Edge: pipes to Service Worker (no JS accumulation)
 *   BlobSink        — Safari/fallback: accumulates with size guard
 *
 * Used only by GrpcWebAdapter (web mode). Wails mode uses Go DownloadFileToDisk.
 */

import { StreamSaverSink } from './stream-saver-sink'
import { BlobSink } from './blob-sink'

/**
 * ChunkSink — receives file chunks and saves them to disk.
 *
 * write() and close() MUST be awaited: WritableStreamDefaultWriter.write() is async.
 * Ignoring the returned Promise defeats backpressure and defeats streaming.
 *
 * Lifecycle contract:
 *   Success: write()... → close() — file saved to disk
 *   Error/cancel: abort() — resources freed, no partial file
 *
 * The `kind` property identifies the sink type without relying on constructor.name
 * (which is mangled by minifiers in production builds).
 */
export interface ChunkSink {
  readonly kind: 'stream-saver' | 'blob'
  /** Optional probe — verify sink is functional before first real write */
  probe?(): Promise<void>
  write(chunk: Uint8Array): Promise<void>
  close(): Promise<void>
  abort(): void
}

/**
 * Create the best available ChunkSink for the current environment.
 *
 * Uses sync feature detection as a fast check, then an async probe write
 * to verify the Service Worker stream is functional before committing.
 * Falls back to BlobSink on any failure.
 *
 * @param fileName       Target file name (used for download prompt / SW stream)
 * @param maxDownloadSize  BlobSink size guard in bytes (from settingsStore)
 */
export async function createChunkSink(
  fileName: string,
  maxDownloadSize: number
): Promise<ChunkSink> {
  if (isStreamSaverSupported()) {
    let sink: StreamSaverSink | undefined
    try {
      sink = new StreamSaverSink(fileName)
      // Probe: await writer.ready to detect async SW registration failures
      // without writing any data into the stream.
      // (sync try/catch cannot catch async errors from createWriteStream)
      await sink.probe()
      return sink
    } catch {
      // Clean up failed StreamSaverSink — constructor opens a write stream
      // that must be aborted to avoid resource leak
      sink?.abort()
      console.warn('[ChunkSink] StreamSaver.js probe failed, falling back to BlobSink')
    }
  }
  return new BlobSink(fileName, maxDownloadSize)
}

/**
 * Sync feature detection. Necessary but not sufficient — SW can still fail async.
 * The factory does an async probe (writer.ready) to confirm before committing.
 */
function isStreamSaverSupported(): boolean {
  return (
    'serviceWorker' in navigator &&
    'WritableStream' in window &&
    window.isSecureContext
  )
}
