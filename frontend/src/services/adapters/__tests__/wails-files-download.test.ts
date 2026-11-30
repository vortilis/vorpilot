/**
 * wails-files-download.test.ts — Unit tests for downloadFile in wails-files.ts.
 *
 * Tests event-driven download flow: progress events, complete event, error event.
 * Mocks Wails runtime (EventsOn) and DownloadFileToDisk binding.
 *
 * Note: DownloadFileToDisk mock uses Promise.resolve (microtask). Events are emitted
 * after awaiting a microtask flush to ensure EventsOn handlers are registered first.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'

// Map of event handlers registered via EventsOn
type EventHandler = (event: Record<string, unknown>) => void
const eventHandlers: Record<string, EventHandler[]> = {}

// Mock Wails runtime
vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((eventName: string, handler: EventHandler) => {
    if (!eventHandlers[eventName]) eventHandlers[eventName] = []
    eventHandlers[eventName].push(handler)
    const cancel = () => {
      eventHandlers[eventName] = eventHandlers[eventName].filter(h => h !== handler)
    }
    return cancel
  }),
}))

// Mock DownloadFileToDisk binding — resolves synchronously via Promise.resolve
const SESSION_ID = 'test-session-123'
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  CreateExecSession: vi.fn(),
  WatchExecOutput: vi.fn(),
  DownloadFileToDisk: vi.fn().mockResolvedValue(SESSION_ID),
  CancelDownload: vi.fn().mockResolvedValue(undefined),
  CancelUpload: vi.fn().mockResolvedValue(undefined),
  UploadFileFromPath: vi.fn(),
  UploadFileChunk: vi.fn(),
  GetDownloadsPath: vi.fn(),
  SaveTextFile: vi.fn(),
  RevealInFinder: vi.fn(),
}))

// Flush microtask queue so Promise.resolve callbacks execute before we emit events
function flushMicrotasks() {
  return new Promise<void>(resolve => setTimeout(resolve, 0))
}

// Helper: emit event to all registered handlers
function emitEvent(eventName: string, payload: Record<string, unknown>) {
  const handlers = eventHandlers[eventName] ?? []
  handlers.forEach(h => h(payload))
}

const ctx = {
  clusterId: 'cluster1',
  namespace: 'default',
  podName: 'pod1',
  container: 'main',
}

describe('wails-files downloadFile', () => {
  beforeEach(() => {
    Object.keys(eventHandlers).forEach(k => delete eventHandlers[k])
  })

  test('resolves with { method: "direct", path, totalBytes } on scout:file:complete', async () => {
    const { downloadFile } = await import('../wails-files')
    const onProgress = vi.fn()

    const promise = downloadFile(ctx, '/tmp/file.txt', onProgress)

    // Wait for DownloadFileToDisk Promise to resolve so EventsOn handlers are registered
    await flushMicrotasks()

    emitEvent('scout:file:complete', {
      sessionId: SESSION_ID,
      totalBytes: 1024,
      filePath: '/Users/test/Downloads/file.txt',
    })

    const result = await promise
    expect(result).toEqual({
      method: 'direct',
      path: '/Users/test/Downloads/file.txt',
      totalBytes: 1024,
    })
  })

  test('rejects on scout:file:error', async () => {
    const { downloadFile } = await import('../wails-files')
    const onProgress = vi.fn()

    const promise = downloadFile(ctx, '/tmp/file.txt', onProgress)
    await flushMicrotasks()

    emitEvent('scout:file:error', {
      sessionId: SESSION_ID,
      error: 'permission denied',
    })

    await expect(promise).rejects.toThrow()
  })

  test('calls onProgress on scout:file:progress events', async () => {
    const { downloadFile } = await import('../wails-files')
    const onProgress = vi.fn()

    const promise = downloadFile(ctx, '/tmp/file.txt', onProgress)
    await flushMicrotasks()

    emitEvent('scout:file:progress', {
      sessionId: SESSION_ID,
      bytesWritten: 512,
      totalSize: 1024,
      fileName: 'file.txt',
    })

    emitEvent('scout:file:complete', {
      sessionId: SESSION_ID,
      totalBytes: 1024,
      filePath: '/Users/test/Downloads/file.txt',
    })

    await promise
    expect(onProgress).toHaveBeenCalledWith(expect.objectContaining({
      bytesReceived: 512,
      totalBytes: 1024,
      isComplete: false,
    }))
  })

  test('calls onProgress with isComplete: true on complete event', async () => {
    const { downloadFile } = await import('../wails-files')
    const onProgress = vi.fn()

    const promise = downloadFile(ctx, '/tmp/file.txt', onProgress)
    await flushMicrotasks()

    emitEvent('scout:file:complete', {
      sessionId: SESSION_ID,
      totalBytes: 2048,
      filePath: '/Users/test/Downloads/file.txt',
    })

    await promise
    expect(onProgress).toHaveBeenCalledWith(expect.objectContaining({
      isComplete: true,
      bytesReceived: 2048,
    }))
  })

  test('ignores events with different sessionId', async () => {
    const { downloadFile } = await import('../wails-files')
    const onProgress = vi.fn()

    const promise = downloadFile(ctx, '/tmp/file.txt', onProgress)
    await flushMicrotasks()

    // Wrong sessionId — should be ignored
    emitEvent('scout:file:progress', {
      sessionId: 'other-session',
      bytesWritten: 512,
      totalSize: 1024,
      fileName: 'file.txt',
    })

    // Correct sessionId — resolves promise
    emitEvent('scout:file:complete', {
      sessionId: SESSION_ID,
      totalBytes: 1024,
      filePath: '/Downloads/file.txt',
    })

    await promise
    // Only the complete callback should have called onProgress (from the correct session)
    expect(onProgress).toHaveBeenCalledTimes(1)
  })

  test('event listeners are cleaned up after resolve (no leak)', async () => {
    const { downloadFile } = await import('../wails-files')
    const onProgress = vi.fn()

    const promise = downloadFile(ctx, '/tmp/file.txt', onProgress)
    await flushMicrotasks()

    emitEvent('scout:file:complete', {
      sessionId: SESSION_ID,
      totalBytes: 100,
      filePath: '/Downloads/f.txt',
    })

    await promise

    // After resolve, emitting another complete event should not call onProgress again
    const callCount = onProgress.mock.calls.length
    emitEvent('scout:file:complete', {
      sessionId: SESSION_ID,
      totalBytes: 200,
      filePath: '/Downloads/f.txt',
    })

    expect(onProgress.mock.calls.length).toBe(callCount) // no additional calls
  })
})

describe('wails-files transfer cancel', () => {
  beforeEach(async () => {
    Object.keys(eventHandlers).forEach(k => delete eventHandlers[k])
    const backend = await import('../../../../wailsjs/go/backend/ScoutBackend')
    vi.mocked(backend.CancelDownload).mockClear()
    vi.mocked(backend.CancelUpload).mockClear()
    vi.mocked(backend.UploadFileFromPath).mockReset()
  })

  test('a download cancelled in flight calls CancelDownload and rejects at once, without waiting for an event', async () => {
    const { downloadFile } = await import('../wails-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    const backend = await import('../../../../wailsjs/go/backend/ScoutBackend')
    const onProgress = vi.fn()
    const cancel = new AbortController()

    const promise = downloadFile(ctx, '/tmp/file.txt', onProgress, cancel.signal)
    await flushMicrotasks()
    cancel.abort()

    await expect(promise).rejects.toBeInstanceOf(TransferCancelledError)
    expect(backend.CancelDownload).toHaveBeenCalledWith(SESSION_ID)
    // A late event of the cancelled session is ignored, its listeners are gone
    await flushMicrotasks()
    emitEvent('scout:file:progress', { sessionId: SESSION_ID, bytesWritten: 1, totalSize: 2, fileName: 'file.txt' })
    expect(onProgress).not.toHaveBeenCalled()
    expect(eventHandlers['scout:file:progress'] ?? []).toHaveLength(0)
  })

  test('a download cancelled while it was being started is cancelled once its session exists', async () => {
    const { downloadFile } = await import('../wails-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    const backend = await import('../../../../wailsjs/go/backend/ScoutBackend')
    const cancel = new AbortController()

    const promise = downloadFile(ctx, '/tmp/file.txt', vi.fn(), cancel.signal)
    cancel.abort()   // DownloadFileToDisk has not answered yet

    await expect(promise).rejects.toBeInstanceOf(TransferCancelledError)
    expect(backend.CancelDownload).toHaveBeenCalledWith(SESSION_ID)
  })

  test('an upload by path carries an operation ID, and a cancel ends it by that ID at once', async () => {
    const { uploadFileByPath } = await import('../wails-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    const backend = await import('../../../../wailsjs/go/backend/ScoutBackend')
    vi.mocked(backend.UploadFileFromPath).mockReturnValue(new Promise(() => {}))   // Scout's tar is still running
    const cancel = new AbortController()

    const promise = uploadFileByPath('/Users/me/a.bin', ctx, '/tmp/a.bin', vi.fn(), cancel.signal)
    await flushMicrotasks()
    const operationId = vi.mocked(backend.UploadFileFromPath).mock.calls[0][0].operationId
    expect(operationId).toBeTruthy()
    cancel.abort()

    await expect(promise).rejects.toBeInstanceOf(TransferCancelledError)
    expect(backend.CancelUpload).toHaveBeenCalledWith(operationId)
  })

  test('a chunked upload stops between chunks and stops waiting for the chunk in flight', async () => {
    const { uploadFile } = await import('../wails-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    const backend = await import('../../../../wailsjs/go/backend/ScoutBackend')
    const cancel = new AbortController()
    vi.mocked(backend.UploadFileChunk).mockReset()
      .mockResolvedValueOnce({ sessionId: 'S1', bytesWritten: 1 } as never)
      .mockImplementationOnce(() => { cancel.abort(); return new Promise(() => {}) })   // hangs

    const file = new File([new Uint8Array(3 * 384 * 1024)], 'big.bin')
    await expect(uploadFile(ctx, '/tmp/big.bin', file, vi.fn(), cancel.signal))
      .rejects.toBeInstanceOf(TransferCancelledError)
    expect(backend.UploadFileChunk).toHaveBeenCalledTimes(2)   // the third chunk is never sent
  })

  test('an upload by path with a signal aborted before the start is not sent', async () => {
    const { uploadFileByPath } = await import('../wails-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    const backend = await import('../../../../wailsjs/go/backend/ScoutBackend')
    const cancel = new AbortController()
    cancel.abort()

    await expect(uploadFileByPath('/Users/me/a.bin', ctx, '/tmp/a.bin', vi.fn(), cancel.signal))
      .rejects.toBeInstanceOf(TransferCancelledError)
    expect(backend.UploadFileFromPath).not.toHaveBeenCalled()
  })
})
