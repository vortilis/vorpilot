/**
 * grpcWeb-files.ts — File browser operations for GrpcWebAdapter.
 * Standalone functions delegated from the main GrpcWebAdapter class.
 * Includes: listFiles, downloadFile, uploadFile, deleteFiles.
 *
 * downloadFile uses ActionService.DownloadFile RPC (server-streaming, tar-based).
 * listFiles/uploadFile/deleteFiles use SessionService exec sessions.
 */

import type { Client } from '@connectrpc/connect'
import type { ActionService } from '@/gen/scout/v1/action_pb.js'
import type { SessionService } from '@/gen/scout/v1/session_pb.js'

import {
  createExecSession,
  sendExecInput,
  watchExecOutput,
  closeExecSession,
} from './grpcWeb-sessions'
import { INPUT_RATE_LIMIT_PAUSE_MS, INPUT_RATE_LIMIT_RETRIES, isInputRateLimited } from './exec-input-rate'
import {
  parseLsOutput,
  sanitizeFileError,
  withExecSession,
  type ExecSessionAdapter,
  type ExecWatchHandle,
} from './adapter-utils'
import { createChunkSink } from './chunk-sink'
import { TransferCancelledError, isTransferCancelled, throwIfCancelled, untilCancelled } from './transfer-cancel'
import { useSettingsStore } from '@/stores/settingsStore'
import type {
  FileContext,
  FileEntry,
  DownloadProgress,
  UploadProgress,
  DownloadResult,
} from './types-core'
import type { SendExecInputRequest } from './types-sessions'

// ─────────────────────────────────────────────────────────────────────────────
// Exec Session Adapter — wraps gRPC-Web bindings.
//
// Factory (not a module constant): each call captures the caller's `client`
// + `activeStreams` so that concurrent listFiles calls don't clobber each
// other's AbortController registration. The underlying `watchExecOutput`
// helper handles activeStreams add/delete internally.
// ─────────────────────────────────────────────────────────────────────────────
function makeGrpcWebExecAdapter(
  client: Client<typeof SessionService>,
  activeStreams: Set<AbortController>,
): ExecSessionAdapter {
  return {
    async create(req) {
      // createExecSession in grpcWeb-sessions.ts already accepts the shared
      // ExecSessionRequest type and performs the proto-field mapping.
      // audit: adapter-factory — only this site may call createExecSession directly
      return createExecSession(client, req)
    },

    watch(sessionId, onEvent) {
      const cancel = watchExecOutput(client, activeStreams, sessionId, output => {
        if (output.stdout) onEvent({ kind: 'stdout', data: output.stdout })
        if (output.stderr) onEvent({ kind: 'stderr', data: output.stderr })
        if (output.exit) onEvent({ kind: 'exit', exitCode: output.exit.exitCode })
        if (output.error) onEvent({ kind: 'error', message: output.error.message })
        if (output.state?.status === 'TERMINATED') onEvent({ kind: 'terminated' })
      })
      let cancelled = false
      return {
        cancel: () => {
          if (cancelled) return   // idempotent
          cancelled = true
          cancel()
        },
      }
    },

    async close(sessionId) {
      return closeExecSession(client, sessionId)
    },
  }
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
 * withExecSession guarantees closeExecSession on all exit paths.
 * Semantics preserved from pre-refactor code — including the "TERMINATED → resolve
 * with partial stdout" edge case.
 */
export async function listFiles(
  client: Client<typeof SessionService>,
  activeStreams: Set<AbortController>,
  ctx: FileContext,
  path: string,
): Promise<FileEntry[]> {
  return withExecSession(
    makeGrpcWebExecAdapter(client, activeStreams),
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
      let settled = false  // guards double-settle on trailing events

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
        } else if (ev.kind === 'terminated') {
          // PRESERVED existing semantic: TERMINATED without prior exit →
          // resolve with whatever stdout we have.
          settled = true
          handle.cancel()
          resolve(parseLsOutput(stdout))
        }
      })
    }),
  )
}

/** A download whose byte count differs from the file's size. */
function downloadSizeError(received: number, size: number): Error {
  return new Error(
    `Download integrity check failed: received ${received} of ${size} bytes. Please retry.`
  )
}

/**
 * Download file from container using ActionService.DownloadFile RPC.
 * Scout runs tar in pod, parses tar header, streams FileChunk messages.
 * Proper backpressure via io.Pipe (no outputChan bottleneck).
 *
 * Integrity: the first chunk's `metadata.fileSize` is the size in
 * the tar header — exactly what Scout sends, even for a file that grew since
 * the listing. More bytes than that fail at once, fewer fail at the end.
 * `expectedSize` (from the listing) stands in only when no metadata came.
 *
 * ChunkSink strategy:
 *   StreamSaverSink (Chrome/FF/Edge): pipes to Service Worker, no JS accumulation
 *   BlobSink (Safari/fallback): accumulates up to maxDownloadSize
 *
 * `signal` cancels: the stream is closed (Scout ends its exec), the sink is
 * aborted — the browser marks a streamed download failed, a Blob is never
 * saved — and the call rejects with TransferCancelledError.
 */
export async function downloadFile(
  actionClient: Client<typeof ActionService>,
  activeStreams: Set<AbortController>,
  ctx: FileContext,
  sourcePath: string,
  onProgress: (p: DownloadProgress) => void,
  expectedSize?: number,
  signal?: AbortSignal,
): Promise<DownloadResult> {
  const fileNameFromPath = sourcePath.split('/').pop() || 'file'

  const settingsStore = useSettingsStore()
  const maxDownloadSize = settingsStore.maxDownloadSize

  throwIfCancelled(signal)
  // Create best available sink for this environment
  const sink = await createChunkSink(fileNameFromPath, maxDownloadSize)

  // Size the received bytes must match: the tar header's once the first chunk
  // arrives, the listing's until then (or when no metadata comes at all).
  let fileSize = expectedSize && expectedSize > 0 ? expectedSize : 0
  let sizeFromHeader = false

  // AbortController for stream cancellation; the caller's signal aborts it
  const abortController = new AbortController()
  activeStreams.add(abortController)
  const onCancel = () => abortController.abort()
  signal?.addEventListener('abort', onCancel, { once: true })

  let bytesReceived = 0
  let fileName = fileNameFromPath

  try {
    // The signal may have fired while the sink was being made
    throwIfCancelled(signal)
    // Server-streaming RPC: Scout runs tar in pod, streams chunks with metadata
    for await (const chunk of actionClient.downloadFile(
      {
        clusterId: ctx.clusterId,
        namespace: ctx.namespace,
        podName: ctx.podName,
        container: ctx.container,
        sourcePath,
        chunkSize: 262144, // 256KB — larger chunks reduce gRPC round-trips and increase Scout exec→tar buffer
      },
      { signal: abortController.signal }
    )) {
      // Metadata comes with the first chunk only
      if (chunk.metadata) {
        if (chunk.metadata.fileName) fileName = chunk.metadata.fileName
        fileSize = Number(chunk.metadata.fileSize)
        sizeFromHeader = true
      }

      // Write chunk data to sink
      if (chunk.data.length > 0) {
        bytesReceived += chunk.data.length
        // More than the file holds: a replayed or duplicated stream
        if (fileSize > 0 && bytesReceived > fileSize) {
          throw downloadSizeError(bytesReceived, fileSize)
        }
        // A sink that stopped taking data (the browser's save stalled) must
        // not hold a cancel back
        await untilCancelled(sink.write(chunk.data), signal)

        onProgress({
          sessionId: '',
          fileName,
          bytesReceived,
          totalBytes: fileSize,
          isComplete: false,
        })
      }

      // Last chunk — stream may continue with empty trailing message
      if (chunk.isLast) {
        break
      }
    }

    // Fewer than the tar header promised: the stream ended early. The listing's
    // size cannot decide this — the file may have changed since the listing.
    if (sizeFromHeader && bytesReceived !== fileSize) {
      throw downloadSizeError(bytesReceived, fileSize)
    }

    await sink.close()
    onProgress({ sessionId: '', fileName, bytesReceived, totalBytes: bytesReceived, isComplete: true })
    return { method: sink.kind, totalBytes: bytesReceived }
  } catch (e) {
    // Abort sink on any error (idempotent — safe to call after throw from size guard)
    sink.abort()

    // Cancelled: whatever the stream threw on its abort, not a failure
    if (signal?.aborted) throw new TransferCancelledError()

    // Re-throw integrity errors as-is (already have clear user message)
    if (e instanceof Error && (e.message.includes('integrity check') || e.message.includes('size mismatch'))) {
      throw e
    }
    // Wrap gRPC/network errors with sanitized message
    throw sanitizeFileError(e instanceof Error ? e.message : String(e), 'download file')
  } finally {
    signal?.removeEventListener('abort', onCancel)
    abortController.abort() // Cancel stream if still running
    activeStreams.delete(abortController)
  }
}

/** Upload chunk: headroom under gRPC's 4 MB message limit. */
const UPLOAD_CHUNK_SIZE = 384 * 1024
/** Bound on the command's result once its input has ended. */
export const UPLOAD_RESULT_TIMEOUT_MS = 60_000
/** Bound on the command's result after a refused input — its stderr says why. */
export const UPLOAD_FAILURE_RESULT_WAIT_MS = 2_000
/** Slowest input rate one call may take before it is given up (with a 30 s floor). */
const UPLOAD_MIN_INPUT_RATE = 256 * 1024

/** Bound on one input call: 30 s, more for an input slower than 256 KiB/s. */
export function uploadInputTimeoutMs(bytes: number): number {
  return Math.max(30_000, Math.ceil((bytes / UPLOAD_MIN_INPUT_RATE) * 1000))
}

/**
 * One upload input call, bounded and resent while the server refuses it for
 * its input rate: a refused call wrote nothing, so the same input goes again
 * after a pause. A call cut by its timeout is not resent — part of a chunk
 * may already have reached the command; withExecSession closing the session
 * ends the write still waiting in Scout. `signal` aborts the call in flight
 * and the pause, rejecting with TransferCancelledError.
 */
async function sendBoundedInput(
  client: Client<typeof SessionService>,
  request: SendExecInputRequest,
  signal?: AbortSignal,
): Promise<{ success: boolean; error?: string }> {
  const timeoutMs = uploadInputTimeoutMs(request.data?.length ?? 0)
  for (let attempt = 0; ; attempt++) {
    throwIfCancelled(signal)
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), timeoutMs)
    const onCancel = () => controller.abort()
    signal?.addEventListener('abort', onCancel, { once: true })
    try {
      return await sendExecInput(client, request, controller.signal)
    } catch (e) {
      if (signal?.aborted) throw new TransferCancelledError()
      if (controller.signal.aborted) {
        throw new Error(`Cannot upload file: the server did not take a part of the file within ${Math.round(timeoutMs / 1000)} s`)
      }
      if (!isInputRateLimited(e)) throw e
      if (attempt >= INPUT_RATE_LIMIT_RETRIES) {
        throw new Error('Cannot upload file: the server is limiting the input rate. Please retry.')
      }
    } finally {
      clearTimeout(timer)
      signal?.removeEventListener('abort', onCancel)
    }
    await untilCancelled(new Promise(resolve => setTimeout(resolve, INPUT_RATE_LIMIT_PAUSE_MS)), signal)
  }
}

/**
 * Upload command: the path is `$1`, so it needs no quoting. The shell stays
 * the main process and keeps its stdout while `cat` reads stdin — containerd
 * 2.2+ (CRI exec) closes the stdin of a process that has released its stdout,
 * so a bare `sh -c 'cat > path'` (the shell execs `cat`) loses the input.
 * `wc` reports the bytes written.
 */
function uploadCommand(destinationPath: string): string[] {
  return ['sh', '-c', 'cat > "$1" && wc -c < "$1"', 'sh', destinationPath]
}

/** What the upload command reported by the end of its output stream. */
interface UploadOutcome {
  stdout: string
  stderr: string
  exitCode?: number   // absent when the stream ended without an exit event
  error?: string      // stream / session error event
}

/**
 * Collects the upload command's output into one outcome. `wait(ms)` resolves
 * with the outcome once the command has finished, or null after `ms`.
 *
 * The output watch opens on the first `wait` — once the input has ended or
 * was refused — not for the whole transfer: Scout keeps the output until it
 * is read, while a watch held silent through a long transfer can be cut by a
 * proxy's idle timeout, and the end of the watch ends the session.
 */
function lazyUploadOutcome(adapter: ExecSessionAdapter, sessionId: string) {
  const stdoutDecoder = new TextDecoder()
  const stderrDecoder = new TextDecoder()
  const outcome: UploadOutcome = { stdout: '', stderr: '' }
  let finish!: () => void
  const finished = new Promise<UploadOutcome>(resolve => {
    finish = () => resolve(outcome)
  })
  let handle: ExecWatchHandle | null = null
  const open = () => {
    handle ??= adapter.watch(sessionId, ev => {
      if (ev.kind === 'stdout') outcome.stdout += stdoutDecoder.decode(ev.data, { stream: true })
      else if (ev.kind === 'stderr') outcome.stderr += stderrDecoder.decode(ev.data, { stream: true })
      else if (ev.kind === 'exit') { outcome.exitCode = ev.exitCode; finish() }
      else if (ev.kind === 'error') { outcome.error = ev.message; finish() }
      else finish()   // terminated
    })
  }
  return {
    async wait(ms: number): Promise<UploadOutcome | null> {
      open()
      let timer: ReturnType<typeof setTimeout> | undefined
      const timeout = new Promise<null>(resolve => { timer = setTimeout(() => resolve(null), ms) })
      try {
        return await Promise.race([finished, timeout])
      } finally {
        clearTimeout(timer)
      }
    },
    // Also settles a wait still pending (a cancelled upload stopped waiting):
    // its race ends and its timer is cleared instead of running out
    cancel: () => {
      handle?.cancel()
      finish()
    },
  }
}

type UploadOutcomeWatch = ReturnType<typeof lazyUploadOutcome>

/**
 * The command's own account of a failure — a stream error or a non-zero exit,
 * with its stderr — or null when it did not fail. stderr alone is not a
 * failure: a command that exits 0 may still warn.
 */
function describeUploadFailure(outcome: UploadOutcome | null): string | null {
  if (!outcome) return null
  const stderr = outcome.stderr.trim()
  if (outcome.error) return stderr || outcome.error
  if (outcome.exitCode !== undefined && outcome.exitCode !== 0) {
    return stderr ? `${stderr} (exit code ${outcome.exitCode})` : `exit code ${outcome.exitCode}`
  }
  return null
}

/**
 * Send one upload input. A refusal usually means the command has already
 * ended: its failure (e.g. "Permission denied") replaces the bare transport
 * error. A clean end after a refused chunk means it stopped reading before
 * the whole file arrived; after a refused closeStdin the close may have taken
 * effect before the transport failed, so the size check decides. Otherwise
 * the original error propagates unchanged — it may be a refusal the
 * store recognises. A cancel is never a failure to explain.
 */
async function sendUploadInput(
  client: Client<typeof SessionService>,
  request: SendExecInputRequest,
  watched: UploadOutcomeWatch,
  signal?: AbortSignal,
): Promise<void> {
  let failure: unknown
  try {
    const result = await sendBoundedInput(client, request, signal)
    if (result.success) return
    failure = new Error(result.error || 'Failed to send data')
  } catch (e) {
    if (isTransferCancelled(e)) throw e
    failure = e
  }
  const outcome = await untilCancelled(watched.wait(UPLOAD_FAILURE_RESULT_WAIT_MS), signal)
  const explained = describeUploadFailure(outcome)
  if (explained) throw sanitizeFileError(explained, 'upload file')
  if (outcome && request.closeStdin) return
  if (outcome?.exitCode === 0) {
    throw new Error('Cannot upload file: the command in the container finished before the whole file was sent')
  }
  throw failure
}

/**
 * Upload file to container through an exec session.
 *
 * Flow: send the file in 384 KiB stdin chunks, read one slice at a time (no
 * copy of the whole file) → close stdin (the command's only EOF; a 0x04 byte
 * is plain data without a TTY) → read the command's output → require exit 0
 * and the size `wc` reports to equal the file's. Each input call is bounded
 * and resent while Scout refuses it for its input rate. 384 KiB
 * measured fastest on a LAN: the exec stdin stream (~20 MiB/s per call), not
 * the number of calls, is the ceiling.
 *
 * withExecSession closes the session on every path. `signal` cancels: the
 * input in flight is aborted, nothing more is sent and stdin is never closed
 * by the upload — closing the session ends the command, and what it wrote
 * so far stays at the destination. Rejects with TransferCancelledError.
 */
export async function uploadFile(
  client: Client<typeof SessionService>,
  activeStreams: Set<AbortController>,
  ctx: FileContext,
  destinationPath: string,
  file: File,
  onProgress: (p: UploadProgress) => void,
  signal?: AbortSignal,
): Promise<void> {
  const totalChunks = Math.ceil(file.size / UPLOAD_CHUNK_SIZE)

  // A cancel rejects at once: closing (or still creating) the session of a
  // pod that hung the upload may take as long as the hang, and it finishes
  // in the background — the loop below stops at its next check.
  return untilCancelled(withExecSession(
    makeGrpcWebExecAdapter(client, activeStreams),
    {
      clusterId: ctx.clusterId,
      namespace: ctx.namespace,
      podName: ctx.podName,
      container: ctx.container,
      command: uploadCommand(destinationPath),
      tty: false,
    },
    'upload file',
    async (sessionId, adapter) => {
      const watched = lazyUploadOutcome(adapter, sessionId)
      try {
        let offset = 0
        let chunkIndex = 0
        while (offset < file.size) {
          throwIfCancelled(signal)
          const end = Math.min(offset + UPLOAD_CHUNK_SIZE, file.size)
          const chunk = new Uint8Array(await file.slice(offset, end).arrayBuffer())
          await sendUploadInput(client, { sessionId, data: chunk }, watched, signal)
          offset = end
          chunkIndex++
          onProgress({
            fileName: file.name,
            bytesUploaded: offset,
            totalBytes: file.size,
            chunksUploaded: chunkIndex,
            totalChunks,
            isComplete: false,
          })
        }

        // A cancel must not close stdin: the command would take the bytes so
        // far as the whole file and report success
        throwIfCancelled(signal)
        await sendUploadInput(client, { sessionId, closeStdin: true }, watched, signal)
        // All bytes are sent; the container is still writing and verifying.
        onProgress({
          fileName: file.name,
          bytesUploaded: file.size,
          totalBytes: file.size,
          chunksUploaded: totalChunks,
          totalChunks,
          isComplete: false,
          isFinalizing: true,
        })

        const outcome = await untilCancelled(watched.wait(UPLOAD_RESULT_TIMEOUT_MS), signal)
        if (!outcome) {
          throw new Error('Cannot upload file: the container did not confirm the write in time')
        }
        const explained = describeUploadFailure(outcome)
        if (explained) throw sanitizeFileError(explained, 'upload file')
        const written = Number.parseInt(outcome.stdout.trim(), 10)
        if (written !== file.size) {
          throw new Error(
            `Upload integrity check failed: the container holds ${Number.isNaN(written) ? 'an unknown number of' : written} ` +
            `of ${file.size} bytes. Please retry.`
          )
        }

        onProgress({
          fileName: file.name,
          bytesUploaded: file.size,
          totalBytes: file.size,
          chunksUploaded: totalChunks,
          totalChunks,
          isComplete: true,
        })
      } finally {
        watched.cancel()
      }
    },
  ), signal)
}

/**
 * Delete files in container using exec (rm -f).
 *
 * Each per-path session closes via withExecSession's finally.
 * Factory created once per deleteFiles call (NOT per path) to avoid N closure
 * allocations — sessionId uniqueness is provided by each createExecSession,
 * not by factory identity.
 *
 * TERMINATED → resolve semantic preserved (matches pre-refactor behaviour and
 * listFiles).
 */
export async function deleteFiles(
  client: Client<typeof SessionService>,
  activeStreams: Set<AbortController>,
  ctx: FileContext,
  paths: string[],
): Promise<void> {
  const adapter = makeGrpcWebExecAdapter(client, activeStreams)
  for (const path of paths) {
    await withExecSession(
      adapter,
      {
        clusterId: ctx.clusterId,
        namespace: ctx.namespace,
        podName: ctx.podName,
        container: ctx.container,
        command: ['rm', '-f', path],
        tty: false,
      },
      'delete files',
      // Callback param shadows outer `adapter` intentionally — withExecSession
      // passes the same reference; naming it `adapter` keeps parity with listFiles.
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
          } else if (ev.kind === 'terminated') {
            settled = true
            handle.cancel()
            resolve()
          }
        })
      }),
    )
  }
}
