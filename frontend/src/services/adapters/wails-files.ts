/**
 * wails-files.ts — File browser operations for WailsAdapter.
 * Standalone functions delegated from the main WailsAdapter class.
 * Includes: listFiles, downloadFile, uploadFile, deleteFiles, save/reveal.
 */

import { EventsOn } from '../../../wailsjs/runtime/runtime'
import {
  CreateExecSession,
  WatchExecOutput,
  CloseExecSession,
  DownloadFileToDisk,
  CancelDownload,
  CancelUpload,
  UploadFileChunk,
  UploadFileFromPath,
  SelectFilesForUpload,
  GetDownloadsPath,
  SaveTextFile,
  RevealInFinder,
} from '../../../wailsjs/go/backend/ScoutBackend'
import type {
  FileContext,
  FileEntry,
  DownloadProgress,
  UploadProgress,
  DownloadResult,
} from './types-core'
import type { ExecOutput } from './types-sessions'
import {
  parseLsOutput,
  sanitizeFileError,
  withExecSession,
  type ExecSessionAdapter,
} from './adapter-utils'
import { cancelListenersLater } from './wails-listeners'
import { TransferCancelledError, throwIfCancelled, untilCancelled } from './transfer-cancel'

// ─────────────────────────────────────────────────────────────────────────────
// Exec Session Adapter — wraps Wails bindings into ExecSessionAdapter.
// Shared by listFiles (here), deleteFiles, and upload.
//
// Stateless module constant: safe for concurrent callers because all mutable
// state lives in the per-call Promise spun up inside `watch`.
// ─────────────────────────────────────────────────────────────────────────────
const wailsExecAdapter: ExecSessionAdapter = {
  async create(req) {
    // Map nested initialSize (types-sessions) → flat initialRows/initialCols
    // (Wails binding expects both fields, non-optional).
    // audit: adapter-factory — only this site may call CreateExecSession directly
    const resp = await CreateExecSession({
      clusterId: req.clusterId,
      namespace: req.namespace,
      podName: req.podName,
      container: req.container ?? '',
      command: req.command,
      tty: req.tty ?? false,
      initialRows: req.initialSize?.rows ?? 0,
      initialCols: req.initialSize?.cols ?? 0,
    })
    return {
      sessionId: resp.sessionId,
      status: resp.status as 'READY' | 'ERROR',
      message: resp.message,
    }
  },

  watch(sessionId, onEvent) {
    // Set by cancel(); the shared-channel listeners go one microtask later —
    // listFiles / deleteFiles cancel from their own exit or error event, inside
    // the dispatch, which would put the listener back for good (wails-listeners.ts)
    let cancelled = false
    const cancelOutput = EventsOn('scout:exec:output', (data: { sessionId: string; output: ExecOutput }) => {
      if (cancelled || data.sessionId !== sessionId) return
      if (data.output.stdout) {
        onEvent({ kind: 'stdout', data: new Uint8Array(data.output.stdout as unknown as number[]) })
      }
      if (data.output.stderr) {
        onEvent({ kind: 'stderr', data: new Uint8Array(data.output.stderr as unknown as number[]) })
      }
      if (data.output.exit) {
        onEvent({ kind: 'exit', exitCode: data.output.exit.exitCode })
      }
      if (data.output.error) {
        onEvent({ kind: 'error', message: data.output.error.message })
      }
    })
    const cancelError = EventsOn('scout:exec:error', (error: { sessionId: string; error: string }) => {
      if (cancelled || error.sessionId !== sessionId) return
      onEvent({ kind: 'error', message: error.error })
    })
    // Start backend stream — errors in the start call are surfaced as error events.
    WatchExecOutput(sessionId).catch(err => {
      onEvent({ kind: 'error', message: err instanceof Error ? err.message : String(err) })
    })
    return {
      cancel: () => {
        if (cancelled) return     // idempotent
        cancelled = true
        cancelListenersLater(cancelOutput, cancelError)
        // NOTE: do NOT call StopWatchExecOutput here. Backend watcher cleanup
        // is driven by CloseExecSession (invoked by withExecSession's finally),
        // which routes through the subscription
        // registry under subId "exec:" + sessionId. Calling StopWatchExecOutput
        // from this `cancel` would be a redundant idempotent no-op.
      },
    }
  },

  async close(sessionId) {
    const resp = await CloseExecSession(sessionId)
    return { success: resp.success, message: resp.message }
  },
}

// ============================================================
// File Operations (File Browser)
// ============================================================

/**
 * List files in container directory using exec (ls -la).
 * Returns parsed FileEntry[] from ls output. Sizes are exact bytes, not `-h`:
 * busybox rounds `-h` to the nearest step, so a size read back
 * from it can be smaller than the file.
 *
 * Session lifecycle managed by withExecSession → CloseExecSession
 * is guaranteed on every exit path (success, non-zero exit, error, watch failure).
 * See adapter-utils.ts for helper semantics.
 */
export async function listFiles(ctx: FileContext, path: string): Promise<FileEntry[]> {
  return withExecSession(
    wailsExecAdapter,
    {
      clusterId: ctx.clusterId,
      namespace: ctx.namespace,
      podName: ctx.podName,
      container: ctx.container,
      command: ['ls', '-la', path],
      tty: false,
    },
    'list files',
    (sessionId, adapter) => new Promise<FileEntry[]>((resolve, reject) => {
      let stdout = ''
      let stderr = ''
      let settled = false  // guards double-settle if multiple events arrive

      const handle = adapter.watch(sessionId, ev => {
        if (settled) return
        if (ev.kind === 'stdout') {
          stdout += new TextDecoder().decode(ev.data)
        } else if (ev.kind === 'stderr') {
          stderr += new TextDecoder().decode(ev.data)
        } else if (ev.kind === 'exit') {
          settled = true
          handle.cancel()
          if (ev.exitCode === 0) {
            resolve(parseLsOutput(stdout))
          } else {
            reject(sanitizeFileError(stderr || `exit code ${ev.exitCode}`, 'list files'))
          }
        } else if (ev.kind === 'error') {
          settled = true
          handle.cancel()
          reject(sanitizeFileError(ev.message, 'list files'))
        }
        // Note: 'terminated' is NOT emitted by Wails factory (no parity with
        // grpc-web state events). Wails path always reaches 'exit' or 'error'.
      })
    }),
  )
}

/**
 * Download file from container directly to ~/Downloads/ (Go writes to disk).
 * No file data passes through JavaScript — only progress events.
 * Returns DownloadResult with path and totalBytes on success.
 *
 * `signal` cancels: CancelDownload ends the Go side, which removes the
 * temporary file and emits nothing more, so the call rejects with
 * TransferCancelledError at once instead of waiting for an event.
 */
export async function downloadFile(
  ctx: FileContext,
  sourcePath: string,
  onProgress: (p: DownloadProgress) => void,
  signal?: AbortSignal,
): Promise<DownloadResult> {
  const fileName = sourcePath.split('/').pop() || 'file'

  throwIfCancelled(signal)
  // Start download — returns sessionId immediately (Go goroutine streams to disk)
  const sessionId = await DownloadFileToDisk({
    clusterId: ctx.clusterId,
    namespace: ctx.namespace,
    podName: ctx.podName,
    container: ctx.container,
    sourcePath,
    chunkSize: 262144, // 256KB — larger chunks reduce gRPC round-trips and increase Scout exec→tar buffer
  })

  return new Promise<DownloadResult>((resolve, reject) => {
    let resolved = false

    // Progress event: bytes written to disk (no chunk data in payload)
    const progressHandler = (event: {
      sessionId: string
      bytesWritten: number
      totalSize: number
      fileName: string
    }) => {
      if (event.sessionId !== sessionId || resolved) return
      onProgress({
        sessionId,
        fileName: event.fileName || fileName,
        bytesReceived: event.bytesWritten,
        totalBytes: event.totalSize,
        isComplete: false,
      })
    }

    // Complete event: file fully written, filePath now available
    const completeHandler = (event: {
      sessionId: string
      totalBytes: number
      filePath: string
    }) => {
      if (event.sessionId !== sessionId || resolved) return
      resolved = true
      cleanup()
      onProgress({
        sessionId,
        fileName,
        bytesReceived: event.totalBytes,
        totalBytes: event.totalBytes,
        isComplete: true,
      })
      resolve({ method: 'direct', path: event.filePath, totalBytes: event.totalBytes })
    }

    // Error event
    const errorHandler = (event: { sessionId: string; error: string }) => {
      if (event.sessionId !== sessionId || resolved) return
      resolved = true
      cleanup()
      reject(sanitizeFileError(event.error, 'download file'))
    }

    const abortHandler = () => {
      if (resolved) return
      resolved = true
      cleanup()
      CancelDownload(sessionId).catch(() => {})
      reject(new TransferCancelledError())
    }

    const cancelProgress = EventsOn('scout:file:progress', progressHandler)
    const cancelComplete = EventsOn('scout:file:complete', completeHandler)
    const cancelError = EventsOn('scout:file:error', errorHandler)
    signal?.addEventListener('abort', abortHandler, { once: true })

    // Deferred: the complete / error handler runs this inside its own channel's
    // dispatch, which would put the listener back (wails-listeners.ts);
    // the handlers already ignore events once `resolved`
    function cleanup() {
      signal?.removeEventListener('abort', abortHandler)
      cancelListenersLater(cancelProgress, cancelComplete, cancelError)
    }

    // Cancelled while the download was being started
    if (signal?.aborted) abortHandler()
  })
}

/**
 * Upload file to container using chunked unary calls.
 * Emits progress via callback.
 *
 * `signal` stops between chunks and stops waiting for the chunk in flight
 * (TransferCancelledError); Scout's session of an unfinished upload expires
 * on its own. The Desktop file browser uploads by path instead.
 */
export async function uploadFile(
  ctx: FileContext,
  destinationPath: string,
  file: File,
  onProgress: (p: UploadProgress) => void,
  signal?: AbortSignal,
): Promise<void> {
  const CHUNK_SIZE = 384 * 1024 // 384KB — larger chunks reduce round-trips
  const totalChunks = Math.ceil(file.size / CHUNK_SIZE)
  let sessionId = ''
  let offset = 0
  let chunkIndex = 0

  while (offset < file.size) {
    throwIfCancelled(signal)
    const isLast = offset + CHUNK_SIZE >= file.size
    const chunkData = await readFileChunk(file, offset, CHUNK_SIZE)

    // Build request
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const req: any = {
      sessionId, // Empty for first chunk
      chunk: {
        dataBase64: uint8ToBase64(chunkData), // base64 string — 1 allocation vs 393K JSValues
        offset,
        totalSize: file.size,
        isLast,
      },
    }

    // First chunk: include metadata
    if (chunkIndex === 0) {
      req.chunk.metadata = {
        fileName: file.name,
        fileSize: file.size,
        clusterId: ctx.clusterId,
        namespace: ctx.namespace,
        podName: ctx.podName,
        container: ctx.container,
        destinationPath,
      }
    }

    // Signal "finalizing" state before last chunk — Scout FinalizeSession
    // (tar xf to pod) blocks the RPC for seconds on large files.
    if (isLast) {
      onProgress({
        fileName: file.name,
        bytesUploaded: offset + chunkData.length,
        totalBytes: file.size,
        chunksUploaded: chunkIndex + 1,
        totalChunks,
        isComplete: false,
        isFinalizing: true,
      })
    }

    // Upload chunk
    const resp = await untilCancelled(UploadFileChunk(req), signal)

    // First response contains sessionId
    if (chunkIndex === 0) {
      sessionId = resp.sessionId
    }

    // Update progress
    offset += chunkData.length
    chunkIndex++

    onProgress({
      fileName: file.name,
      bytesUploaded: offset,
      totalBytes: file.size,
      chunksUploaded: chunkIndex,
      totalChunks,
      isComplete: isLast,
    })

    // Check final response
    if (isLast && resp.finalResponse) {
      if (resp.finalResponse.status !== 'SUCCESS') {
        throw sanitizeFileError(resp.finalResponse.errorMessage || 'upload failed', 'upload file')
      }
    }
  }
}

/**
 * Open native file dialog and return selected paths (Wails only).
 * Returns empty array if cancelled.
 * Delegated from WailsAdapter — keeps Wails binding imports in wails-files.ts.
 */
export async function selectFilesForUpload(): Promise<string[]> {
  return SelectFilesForUpload()
}

/**
 * Upload file by local path (Wails embedded mode only).
 * Scout reads file directly from host filesystem — no JS chunking, no temp file.
 * Progress is indeterminate ("Writing to Container...") since all work happens server-side.
 *
 * `signal` cancels: CancelUpload(operationId) ends the Go call and Scout's
 * exec into the pod (what tar wrote so far stays there); the call rejects
 * with TransferCancelledError at once.
 */
export async function uploadFileByPath(
  localPath: string,
  ctx: FileContext,
  destinationPath: string,
  onProgress: (p: UploadProgress) => void,
  signal?: AbortSignal,
): Promise<void> {
  // Extract fileName from path (cross-platform: handle both / and \)
  const fileName = localPath.split(/[/\\]/).pop() || 'file'
  throwIfCancelled(signal)
  const operationId = crypto.randomUUID()
  const onCancel = () => { CancelUpload(operationId).catch(() => {}) }

  // Signal "Writing to Container..." state before RPC.
  // totalBytes=0 signals unknown size — modal hides progress bar/sizes when isFinalizing.
  onProgress({
    fileName,
    bytesUploaded: 0,
    totalBytes: 0,
    chunksUploaded: 0,
    totalChunks: 1,
    isComplete: false,
    isFinalizing: true,
  })

  signal?.addEventListener('abort', onCancel, { once: true })
  let resp: Awaited<ReturnType<typeof UploadFileFromPath>>
  try {
    resp = await untilCancelled(UploadFileFromPath({
      localPath,
      clusterId: ctx.clusterId,
      namespace: ctx.namespace,
      podName: ctx.podName,
      container: ctx.container,
      destinationPath,
      operationId,
    }), signal)
  } finally {
    signal?.removeEventListener('abort', onCancel)
  }

  if (!resp.success) {
    throw sanitizeFileError(resp.error || 'upload failed', 'upload file')
  }

  onProgress({
    fileName,
    bytesUploaded: resp.bytesWritten,
    totalBytes: resp.bytesWritten,
    chunksUploaded: 1,
    totalChunks: 1,
    isComplete: true,
  })
}

/**
 * Delete files in container using exec (rm -f).
 *
 * Each per-path session closes via withExecSession's finally,
 * even when `rm` returns non-zero or transport errors. Sequential loop preserves
 * pre-refactor semantics — iteration stops on first failure; paths K+1..N never
 * had sessions created → nothing to leak. Path K itself is closed by the
 * withExecSession finally that wraps iteration K.
 */
export async function deleteFiles(ctx: FileContext, paths: string[]): Promise<void> {
  for (const path of paths) {
    await withExecSession(
      wailsExecAdapter,
      {
        clusterId: ctx.clusterId,
        namespace: ctx.namespace,
        podName: ctx.podName,
        container: ctx.container,
        command: ['rm', '-f', path],
        tty: false,
      },
      'delete files',
      (sessionId, adapter) => new Promise<void>((resolve, reject) => {
        let stderr = ''
        let settled = false

        const handle = adapter.watch(sessionId, ev => {
          if (settled) return
          if (ev.kind === 'stderr') {
            stderr += new TextDecoder().decode(ev.data)
          } else if (ev.kind === 'exit') {
            settled = true
            handle.cancel()
            if (ev.exitCode === 0) {
              resolve()
            } else {
              reject(sanitizeFileError(stderr || `exit code ${ev.exitCode}`, 'delete files'))
            }
          } else if (ev.kind === 'error') {
            settled = true
            handle.cancel()
            reject(sanitizeFileError(ev.message, 'delete files'))
          }
          // Note: 'terminated' is NOT emitted by Wails factory (parity with listFiles).
        })
      }),
    )
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// File Save/Reveal (Wails only)
// ─────────────────────────────────────────────────────────────────────────────

export async function getDownloadsPath(): Promise<string> {
  return GetDownloadsPath()
}

/** Text crosses the bridge as one string (a byte array would be a JSON array of numbers). */
export async function saveTextFile(fileName: string, text: string): Promise<{ path: string; error: string }> {
  return SaveTextFile({ fileName, text })
}

export async function revealInFinder(path: string): Promise<void> {
  await RevealInFinder(path)
}

// ─────────────────────────────────────────────────────────────────────────────
// Private helpers
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Read a chunk of file as Uint8Array.
 */
function readFileChunk(file: File, offset: number, size: number): Promise<Uint8Array> {
  return new Promise((resolve, reject) => {
    const slice = file.slice(offset, offset + size)
    const reader = new FileReader()

    reader.onload = () => {
      resolve(new Uint8Array(reader.result as ArrayBuffer))
    }
    reader.onerror = () => {
      reject(reader.error)
    }

    reader.readAsArrayBuffer(slice)
  })
}

/**
 * Encode Uint8Array as base64 string for Wails JSON bridge.
 * Single string allocation vs 393K Number JSValues per 384KB chunk —
 * reduces WebKit GC pressure ~6-7× during bulk uploads of large files.
 */
function uint8ToBase64(bytes: Uint8Array): string {
  const CHUNK = 0x8000 // 32KB sub-chunks — safe limit for String.fromCharCode spread
  const parts: string[] = []
  for (let i = 0; i < bytes.length; i += CHUNK) {
    parts.push(String.fromCharCode(...bytes.subarray(i, i + CHUNK)))
  }
  return btoa(parts.join(''))
}
