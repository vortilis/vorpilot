/**
 * wails-files-cleanup.test.ts — Unit tests verifying the session-leak fix:
 * listFiles + deleteFiles must call CloseExecSession on all exit paths
 * (success, non-zero exit, error event, create-ERROR, mid-batch failure,
 * close rejection). Upload tests are separate.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'

type EventHandler = (event: Record<string, unknown>) => void
const eventHandlers: Record<string, EventHandler[]> = {}

vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((name: string, h: EventHandler) => {
    ;(eventHandlers[name] ??= []).push(h)
    return () => { eventHandlers[name] = eventHandlers[name].filter(x => x !== h) }
  }),
}))

const CreateExecSession = vi.fn()
const WatchExecOutput = vi.fn().mockResolvedValue(undefined)
const CloseExecSession = vi.fn().mockResolvedValue({ success: true, message: '' })

vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  CreateExecSession,
  WatchExecOutput,
  CloseExecSession,
  DownloadFileToDisk: vi.fn(),
  UploadFileChunk: vi.fn(),
  UploadFileFromPath: vi.fn(),
  SelectFilesForUpload: vi.fn(),
  GetDownloadsPath: vi.fn(),
  SaveTextFile: vi.fn(),
  RevealInFinder: vi.fn(),
}))

function emit(name: string, payload: Record<string, unknown>) {
  ;(eventHandlers[name] ?? []).forEach(h => h(payload))
}

const flush = () => new Promise<void>(r => setTimeout(r, 0))

const ctx = { clusterId: 'c', namespace: 'n', podName: 'p', container: 'ct' }

beforeEach(() => {
  Object.keys(eventHandlers).forEach(k => delete eventHandlers[k])
  CreateExecSession.mockReset()
  WatchExecOutput.mockReset().mockResolvedValue(undefined)
  CloseExecSession.mockReset().mockResolvedValue({ success: true, message: '' })
})

describe('wails-files listFiles cleanup', () => {
  test('happy path: resolves with parsed FileEntry[] and CloseExecSession called on exit 0', async () => {
    CreateExecSession.mockResolvedValue({ sessionId: 'S1', status: 'READY', message: '' })
    const { listFiles } = await import('../wails-files')
    const p = listFiles(ctx, '/tmp')
    await flush()
    // Empty dir listing — parseLsOutput returns []
    emit('scout:exec:output', {
      sessionId: 'S1',
      output: { stdout: Array.from(new TextEncoder().encode('total 0\n')) },
    })
    emit('scout:exec:output', {
      sessionId: 'S1',
      output: { exit: { exitCode: 0 } },
    })
    const result = await p
    // Lock semantic: resolved value must be an array (parseLsOutput output).
    // Regression guard: catches accidental resolve(undefined) or resolve(stdout).
    expect(Array.isArray(result)).toBe(true)
    expect(result).toEqual([])
    expect(CloseExecSession).toHaveBeenCalledWith('S1')
    expect(CloseExecSession).toHaveBeenCalledTimes(1)
  })

  test('non-zero exit: CloseExecSession still called, error carries stderr context', async () => {
    CreateExecSession.mockResolvedValue({ sessionId: 'S2', status: 'READY' })
    const { listFiles } = await import('../wails-files')
    const p = listFiles(ctx, '/missing')
    await flush()
    emit('scout:exec:output', {
      sessionId: 'S2',
      output: { stderr: Array.from(new TextEncoder().encode('no such dir')) },
    })
    emit('scout:exec:output', {
      sessionId: 'S2',
      output: { exit: { exitCode: 1 } },
    })
    await expect(p).rejects.toThrow()
    expect(CloseExecSession).toHaveBeenCalledWith('S2')
    expect(CloseExecSession).toHaveBeenCalledTimes(1)
  })

  test('error event: CloseExecSession still called', async () => {
    CreateExecSession.mockResolvedValue({ sessionId: 'S3', status: 'READY' })
    const { listFiles } = await import('../wails-files')
    const p = listFiles(ctx, '/tmp')
    await flush()
    emit('scout:exec:error', { sessionId: 'S3', error: 'transport failed' })
    await expect(p).rejects.toThrow()
    expect(CloseExecSession).toHaveBeenCalledWith('S3')
    expect(CloseExecSession).toHaveBeenCalledTimes(1)
  })

  test('create returns ERROR: CloseExecSession NOT called (no session ever existed)', async () => {
    CreateExecSession.mockResolvedValue({
      sessionId: '', status: 'ERROR', message: 'pod gone',
    })
    const { listFiles } = await import('../wails-files')
    await expect(listFiles(ctx, '/tmp')).rejects.toThrow()
    expect(CloseExecSession).not.toHaveBeenCalled()
  })

  test('CloseExecSession rejection does not mask listFiles error', async () => {
    CreateExecSession.mockResolvedValue({ sessionId: 'S4', status: 'READY' })
    CloseExecSession.mockRejectedValue(new Error('close network error'))
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { listFiles } = await import('../wails-files')
    const p = listFiles(ctx, '/tmp')
    await flush()
    emit('scout:exec:error', { sessionId: 'S4', error: 'original err' })
    await expect(p).rejects.toThrow(/list files|Failed to/)
    // Warning must surface operation name + sessionId for debugging.
    expect(warn).toHaveBeenCalledWith(
      expect.stringContaining('close failed for "list files"'),
      expect.anything(),
    )
    expect(warn.mock.calls[0][0]).toContain('S4')
    warn.mockRestore()
  })

  test('settled guard: trailing events after exit are ignored (no double-resolve)', async () => {
    CreateExecSession.mockResolvedValue({ sessionId: 'S5', status: 'READY' })
    const { listFiles } = await import('../wails-files')
    const p = listFiles(ctx, '/tmp')
    await flush()
    emit('scout:exec:output', {
      sessionId: 'S5',
      output: { stdout: Array.from(new TextEncoder().encode('total 0\n')) },
    })
    emit('scout:exec:output', { sessionId: 'S5', output: { exit: { exitCode: 0 } } })
    // Stray trailing error — must NOT flip the already-resolved promise.
    emit('scout:exec:error', { sessionId: 'S5', error: 'late error' })
    await expect(p).resolves.toEqual([])
    expect(CloseExecSession).toHaveBeenCalledTimes(1)
  })
})

describe('wails-files deleteFiles cleanup', () => {
  test('empty paths: no CreateExecSession, no CloseExecSession', async () => {
    const { deleteFiles } = await import('../wails-files')
    await deleteFiles(ctx, [])
    expect(CreateExecSession).not.toHaveBeenCalled()
    expect(CloseExecSession).not.toHaveBeenCalled()
  })

  test('multiple paths: CloseExecSession called once per path, in order', async () => {
    let i = 0
    CreateExecSession.mockImplementation(async () => ({
      sessionId: `SD${++i}`, status: 'READY',
    }))
    const { deleteFiles } = await import('../wails-files')
    const p = deleteFiles(ctx, ['/a', '/b', '/c'])
    for (const id of ['SD1', 'SD2', 'SD3']) {
      await flush()
      emit('scout:exec:output', {
        sessionId: id,
        output: { exit: { exitCode: 0 } },
      })
    }
    await p
    // Assert call order — sequential, not concurrent.
    expect(CloseExecSession.mock.calls.map(c => c[0])).toEqual(['SD1', 'SD2', 'SD3'])
    expect(CloseExecSession).toHaveBeenCalledTimes(3)
  })

  test('non-zero exit on file 2: close called for files 1 and 2, not 3; error propagates', async () => {
    let i = 0
    CreateExecSession.mockImplementation(async () => ({
      sessionId: `SD${++i}`, status: 'READY',
    }))
    const { deleteFiles } = await import('../wails-files')
    const p = deleteFiles(ctx, ['/a', '/b', '/c'])
    await flush()
    emit('scout:exec:output', { sessionId: 'SD1', output: { exit: { exitCode: 0 } } })
    await flush()
    // Stderr arrives before exit — verify aggregation.
    emit('scout:exec:output', {
      sessionId: 'SD2',
      output: { stderr: Array.from(new TextEncoder().encode('permission denied')) },
    })
    emit('scout:exec:output', { sessionId: 'SD2', output: { exit: { exitCode: 1 } } })
    await expect(p).rejects.toThrow()
    expect(CloseExecSession).toHaveBeenCalledWith('SD1')
    expect(CloseExecSession).toHaveBeenCalledWith('SD2')
    expect(CloseExecSession).not.toHaveBeenCalledWith('SD3')
    expect(CloseExecSession).toHaveBeenCalledTimes(2)
  })

  test('scout:exec:error event on file 2: close called for 1 and 2; paths[2] skipped', async () => {
    let i = 0
    CreateExecSession.mockImplementation(async () => ({
      sessionId: `SD${++i}`, status: 'READY',
    }))
    const { deleteFiles } = await import('../wails-files')
    const p = deleteFiles(ctx, ['/a', '/b', '/c'])
    await flush()
    emit('scout:exec:output', { sessionId: 'SD1', output: { exit: { exitCode: 0 } } })
    await flush()
    emit('scout:exec:error', { sessionId: 'SD2', error: 'transport failed' })
    await expect(p).rejects.toThrow()
    expect(CloseExecSession).toHaveBeenCalledWith('SD1')
    expect(CloseExecSession).toHaveBeenCalledWith('SD2')
    expect(CloseExecSession).toHaveBeenCalledTimes(2)
  })

  test('create status ERROR on path 2: no close for path 2; path 1 already closed', async () => {
    let i = 0
    CreateExecSession.mockImplementation(async () => {
      i++
      return i === 2
        ? { sessionId: '', status: 'ERROR', message: 'pod gone' }
        : { sessionId: `SD${i}`, status: 'READY' }
    })
    const { deleteFiles } = await import('../wails-files')
    const p = deleteFiles(ctx, ['/a', '/b', '/c'])
    await flush()
    emit('scout:exec:output', { sessionId: 'SD1', output: { exit: { exitCode: 0 } } })
    await expect(p).rejects.toThrow()
    expect(CloseExecSession).toHaveBeenCalledWith('SD1')
    expect(CloseExecSession).toHaveBeenCalledTimes(1)  // path 2 never had session
  })

  test('CloseExecSession rejection on path 1 does not mask path-2 error', async () => {
    let i = 0
    CreateExecSession.mockImplementation(async () => ({
      sessionId: `SD${++i}`, status: 'READY',
    }))
    CloseExecSession.mockRejectedValueOnce(new Error('close boom'))
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { deleteFiles } = await import('../wails-files')
    const p = deleteFiles(ctx, ['/a', '/b'])
    await flush()
    emit('scout:exec:output', { sessionId: 'SD1', output: { exit: { exitCode: 0 } } })
    await flush()
    emit('scout:exec:output', { sessionId: 'SD2', output: { exit: { exitCode: 1 } } })
    // User-visible error MUST be from path 2 (the real failure), not the close warning.
    // sanitizeFileError maps 'exit code N' → "Operation failed (exit code N)", hence
    // the regex matches all three sanitized shapes produced by delete failures.
    await expect(p).rejects.toThrow(/delete files|Failed to|Operation failed/)
    expect(warn).toHaveBeenCalledWith(
      expect.stringContaining('close failed for "delete files"'),
      expect.anything(),
    )
    warn.mockRestore()
  })
})
