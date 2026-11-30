/**
 * adapter-utils.ts — Shared utility functions for ScoutClientAdapter implementations.
 * Extracted from WailsAdapter and GrpcWebAdapter to eliminate code duplication.
 * Used by: wails-files.ts, wails-actions.ts, grpcWeb.ts, grpcWeb-files.ts
 *
 * Exports:
 *   - parseLsOutput, parseSize — ls output parsing
 *   - sanitizeFileError — error message sanitization for user display
 *   - calculateNodeOperationTimeout — node action timeouts
 *   - FIELD_MANAGER_KEY — localStorage key
 *   - withExecSession + ExecSessionAdapter / ExecSessionEvent / ExecWatchHandle —
 *     guaranteed-close lifecycle helper for exec-session file-browser ops
 */

import type { FileEntry } from './types-core'
import type { NodeActionRequest } from './types-actions'
import type { ExecSessionRequest, ExecSessionResponse } from './types-sessions'

/**
 * Shared localStorage key for the SSA field manager override.
 * Used by wails-actions.ts (reads at apply time) and SettingsPage.vue (writes from UI).
 */
export const FIELD_MANAGER_KEY = 'fieldManager'

/**
 * One `ls -l` line: permissions, links, owner, group, size (bytes, a `-h`
 * size, or `major, minor` of a device), month, day, time or year, name. The
 * name is everything after the eighth field, spaces included — found by
 * position, never by searching for the time text, which a byte size or the
 * name itself can contain (a year "2023" inside the size 120234).
 */
const LS_LINE = /^(\S+)\s+\S+\s+(\S+)\s+(\S+)\s+(\d+,\s*\d+|\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(.+)$/

/**
 * Parse `ls -la` output into FileEntry[] (sizes in bytes; `-h`
 * sizes still parse).
 * Handles files, directories, symlinks, devices (size 0).
 */
export function parseLsOutput(output: string): FileEntry[] {
  const lines = output.trim().split('\n')
  const entries: FileEntry[] = []

  for (const line of lines) {
    // Skip "total XXX" line
    if (line.startsWith('total ')) continue

    // ls -la output format:
    // drwxr-xr-x  2 root root      4096 Jan 22 10:00 subdir
    // -rw-r--r--  1 root root 195985299 Oct  8 19:10 archive name.rar
    // lrwxrwxrwx  1 root root        11 May 18  2023 link -> /tmp/target
    // crw-rw-rw-  1 root root    1,   3 Oct  8 19:02 null
    const fields = LS_LINE.exec(line)
    if (!fields) continue

    const [, permissions, owner, group, sizeStr, month, day, time] = fields
    let name = fields[8].trim()

    // Skip '.' and '..' - navigation handled by UI
    if (name === '.' || name === '..') continue

    // Determine type from first character
    let type: 'file' | 'directory' | 'symlink' = 'file'
    let linkTarget: string | undefined

    if (permissions.startsWith('d')) {
      type = 'directory'
    } else if (permissions.startsWith('l')) {
      type = 'symlink'
      // Parse symlink target: "name -> /target/path"
      const arrowIndex = name.indexOf(' -> ')
      if (arrowIndex !== -1) {
        linkTarget = name.slice(arrowIndex + 4)
        name = name.slice(0, arrowIndex)
      }
    }

    // Bytes from ls -la; a device's "major, minor" is not a size (parseSize → 0)
    const size = parseSize(sizeStr)

    entries.push({
      name,
      type,
      size,
      permissions,
      owner,
      group,
      modified: `${month} ${day} ${time}`,
      linkTarget,
    })
  }

  return entries
}

/**
 * Parse an ls size: bytes ("195985299", from ls -la) or a `-h` size ("4.0K",
 * "1.2M"; approximate — busybox rounds to the nearest step).
 */
export function parseSize(sizeStr: string): number {
  const match = sizeStr.match(/^([\d.]+)([KMGT]?)$/i)
  if (!match) return 0

  const value = parseFloat(match[1])
  const unit = match[2].toUpperCase()

  switch (unit) {
    case 'K': return value * 1024
    case 'M': return value * 1024 * 1024
    case 'G': return value * 1024 * 1024 * 1024
    case 'T': return value * 1024 * 1024 * 1024 * 1024
    default: return value
  }
}

/**
 * Sanitize file operation error messages for user display.
 * Removes technical details (OCI runtime, container IDs, exec paths).
 * Matching ignores case: shells print "Permission denied", the API
 * "permission denied".
 */
export function sanitizeFileError(error: unknown, operation: string): Error {
  const rawMessage = error instanceof Error ? error.message : String(error)
  const lower = rawMessage.toLowerCase()

  // Check for common container exec issues
  if (rawMessage.includes('executable file not found')) {
    return new Error(`Cannot ${operation}: required command not available in container`)
  }
  if (rawMessage.includes('OCI runtime') || rawMessage.includes('failed to exec')) {
    return new Error(`Cannot ${operation}: container does not support this operation`)
  }
  if (lower.includes('permission denied')) {
    return new Error(`Cannot ${operation}: permission denied`)
  }
  if (lower.includes('read-only file system')) {
    return new Error(`Cannot ${operation}: read-only file system`)
  }
  if (lower.includes('no space left on device')) {
    return new Error(`Cannot ${operation}: no space left on device`)
  }
  if (lower.includes('no such file or directory') || lower.includes('nonexistent directory')) {
    return new Error(`Cannot ${operation}: file or directory not found`)
  }
  if (rawMessage.includes('exit code')) {
    // Extract just the exit code number if possible
    const match = rawMessage.match(/exit code (\d+)/)
    if (match) {
      return new Error(`Operation failed (exit code ${match[1]})`)
    }
  }

  // Default: return generic message without internal details
  return new Error(`Failed to ${operation}`)
}

/**
 * Calculate operation timeout based on action type and node count.
 * DRAIN operations get longer timeouts as they involve pod eviction.
 */
export function calculateNodeOperationTimeout(request: NodeActionRequest): number {
  if (request.action !== 'DRAIN') {
    return 30_000 // 30 seconds for CORDON/UNCORDON
  }

  const nodeCount = request.names?.length || 1
  if (nodeCount > 100) return 30 * 60_000 // 30 minutes
  if (nodeCount > 10) return 15 * 60_000 // 15 minutes
  return 5 * 60_000 // 5 minutes
}

// ============================================================
// Exec Session Lifecycle
// ============================================================

/**
 * Discriminated-union event shape produced by the `watch` callback on the
 * platform-agnostic {@link ExecSessionAdapter}. Wails and gRPC-Web adapters
 * translate their native event/stream shapes into this common form so that
 * {@link withExecSession} consumers can be written once.
 *
 * NOTE: This is deliberately a narrower subset of `ExecOutput` from
 * `types-sessions.ts`. It drops fields the helper does not need
 * (timestamp, rich error codes, state messages) and flattens stdout/stderr
 * into explicit `kind` variants. Mappers live in the factories.
 */
export type ExecSessionEvent =
  | { kind: 'stdout'; data: Uint8Array }
  | { kind: 'stderr'; data: Uint8Array }
  | { kind: 'exit'; exitCode: number }
  | { kind: 'error'; message: string }
  | { kind: 'terminated' }

export interface ExecWatchHandle {
  /** Idempotent: safe to call multiple times. Detaches event listeners and/or
   *  cancels the underlying AbortController. Does NOT close the session — that
   *  is `adapter.close()`'s job, invoked by withExecSession's finally. */
  cancel: () => void
}

/**
 * Transport-agnostic adapter used by {@link withExecSession}.
 * Implementations: `wailsExecAdapter` (module-level) in `wails-files.ts`,
 * `makeGrpcWebExecAdapter(client, activeStreams)` factory in `grpcWeb-files.ts`.
 *
 * Reuses `ExecSessionRequest` / `ExecSessionResponse` from `types-sessions.ts`
 * to keep a single source of truth for exec-session shapes across the codebase.
 */
export interface ExecSessionAdapter {
  create(req: ExecSessionRequest): Promise<ExecSessionResponse>
  watch(sessionId: string, onEvent: (ev: ExecSessionEvent) => void): ExecWatchHandle
  close(sessionId: string): Promise<{ success: boolean; message?: string }>
}

/**
 * withExecSession — run `fn` inside an exec session with guaranteed cleanup.
 *
 * Lifecycle:
 *   1. adapter.create(req). If resp.status !== 'READY' → throw sanitized error
 *      (no session to close; guaranteed by the early-throw before the try).
 *   2. try { await fn(sessionId, adapter) }
 *   3. finally: await adapter.close(sessionId). Close errors are logged (warn)
 *      and swallowed — they must NEVER mask errors from fn().
 *
 * Idempotency:
 *   If fn() transitions the session to TERMINATED (e.g. upload sends EOF and
 *   cat exits), close() still resolves: Scout returns {success:false, message:
 *   "Failed to close session: ..."} without raising (Scout's
 *   SessionService.CloseExecSession, internal/service/session_exec.go).
 *
 * Concurrency:
 *   Helper is re-entrant — each invocation gets its own sessionId. Factories
 *   that capture state (e.g. gRPC `activeStreams`) must be constructed fresh
 *   per call (see `makeGrpcWebExecAdapter`) or be stateless module constants
 *   (see `wailsExecAdapter`).
 */
export async function withExecSession<T>(
  adapter: ExecSessionAdapter,
  req: ExecSessionRequest,
  operation: string,
  fn: (sessionId: string, adapter: ExecSessionAdapter) => Promise<T>,
): Promise<T> {
  const resp = await adapter.create(req)
  if (resp.status !== 'READY') {
    throw sanitizeFileError(resp.message || 'exec session failed', operation)
  }
  const { sessionId } = resp
  try {
    return await fn(sessionId, adapter)
  } finally {
    try {
      await adapter.close(sessionId)
    } catch (err) {
      execSessionCloseErrorCounter.increment(operation)
      console.warn(
        `[withExecSession] close failed for "${operation}" (${sessionId}):`,
        err instanceof Error ? err.message : err,
      )
    }
  }
}

// ============================================================
// Telemetry — Close-failure counter
// ============================================================

/**
 * Lightweight telemetry counter for canary validation in
 * production. Counts close-failures from {@link withExecSession} (both
 * thrown rejections and — via no-op close on TERMINATED — benign failures
 * that arrive as `{success:false}` are NOT counted here; only rejections
 * reach this catch block).
 *
 * Memory: bounded — `byOperation` keys are a finite set of string literals
 * passed by call sites (`'list files'`, `'delete files'`, `'upload file'`),
 * so the Map has at most ~3 entries in practice. O(1) memory.
 *
 * Non-reactive (plain class, not Pinia / ref) to avoid Vue re-render churn.
 * For debug-UI readout call `.snapshot()`; for test isolation call `.reset()`.
 */
class CloseErrorCounter {
  private total = 0
  private byOperation = new Map<string, number>()

  increment(operation: string): void {
    this.total++
    this.byOperation.set(operation, (this.byOperation.get(operation) ?? 0) + 1)
  }

  snapshot(): { total: number; byOperation: Record<string, number> } {
    return {
      total: this.total,
      byOperation: Object.fromEntries(this.byOperation),
    }
  }

  reset(): void {
    this.total = 0
    this.byOperation.clear()
  }
}

export const execSessionCloseErrorCounter = new CloseErrorCounter()
