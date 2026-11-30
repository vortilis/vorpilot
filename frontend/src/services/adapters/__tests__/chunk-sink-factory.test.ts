/**
 * Tests for chunk-sink.ts — createChunkSink factory function.
 *
 * Tests feature detection and fallback logic. StreamSaver.js import is mocked.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { BlobSink } from '../blob-sink'

// Mock streamsaver module before importing chunk-sink
vi.mock('streamsaver', () => ({
  default: {
    mitm: '',
    createWriteStream: vi.fn(),
  },
}))

const MAX_SIZE = 100 * 1024 * 1024

// Helper: configure navigator/window feature flags
function setFeatureFlags(opts: {
  serviceWorker?: boolean
  writableStream?: boolean
  secureContext?: boolean
}) {
  const nav = navigator as unknown as Record<string, unknown>
  const win = window as unknown as Record<string, unknown>

  if (opts.serviceWorker !== undefined) {
    if (opts.serviceWorker) {
      nav['serviceWorker'] = {}
    } else {
      delete nav['serviceWorker']
    }
  }
  if (opts.writableStream !== undefined) {
    if (opts.writableStream) {
      win['WritableStream'] = class MockWritableStream {}
    } else {
      delete win['WritableStream']
    }
  }
  if (opts.secureContext !== undefined) {
    Object.defineProperty(window, 'isSecureContext', {
      value: opts.secureContext,
      configurable: true,
    })
  }
}

describe('createChunkSink factory', () => {
  beforeEach(() => {
    setFeatureFlags({ serviceWorker: false, writableStream: false, secureContext: true })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  test('returns BlobSink when serviceWorker not in navigator', async () => {
    setFeatureFlags({ serviceWorker: false, writableStream: true, secureContext: true })
    const { createChunkSink } = await import('../chunk-sink')
    const sink = await createChunkSink('file.txt', MAX_SIZE)
    expect(sink).toBeInstanceOf(BlobSink)
    expect(sink.kind).toBe('blob')
  })

  test('returns BlobSink when WritableStream not in window', async () => {
    setFeatureFlags({ serviceWorker: true, writableStream: false, secureContext: true })
    const { createChunkSink } = await import('../chunk-sink')
    const sink = await createChunkSink('file.txt', MAX_SIZE)
    expect(sink).toBeInstanceOf(BlobSink)
  })

  test('returns BlobSink when !window.isSecureContext', async () => {
    setFeatureFlags({ serviceWorker: true, writableStream: true, secureContext: false })
    const { createChunkSink } = await import('../chunk-sink')
    const sink = await createChunkSink('file.txt', MAX_SIZE)
    expect(sink).toBeInstanceOf(BlobSink)
  })

  test('returns BlobSink when StreamSaverSink.probe() throws', async () => {
    setFeatureFlags({ serviceWorker: true, writableStream: true, secureContext: true })

    const streamSaver = (await import('streamsaver')).default
    const mockWriter = {
      ready: Promise.reject(new Error('SW registration failed')),
      write: vi.fn(),
      close: vi.fn(),
      abort: vi.fn().mockResolvedValue(undefined),
    }
    ;(streamSaver.createWriteStream as ReturnType<typeof vi.fn>).mockReturnValue({
      getWriter: () => mockWriter,
    })

    const { createChunkSink } = await import('../chunk-sink')
    const sink = await createChunkSink('file.txt', MAX_SIZE)
    expect(sink).toBeInstanceOf(BlobSink)
    expect(sink.kind).toBe('blob')
  })

  test('returns StreamSaverSink when all checks pass and probe succeeds', async () => {
    setFeatureFlags({ serviceWorker: true, writableStream: true, secureContext: true })

    const streamSaver = (await import('streamsaver')).default
    const mockWriter = {
      ready: Promise.resolve(),
      write: vi.fn().mockResolvedValue(undefined),
      close: vi.fn().mockResolvedValue(undefined),
      abort: vi.fn().mockResolvedValue(undefined),
    }
    ;(streamSaver.createWriteStream as ReturnType<typeof vi.fn>).mockReturnValue({
      getWriter: () => mockWriter,
    })

    const { createChunkSink } = await import('../chunk-sink')
    const { StreamSaverSink } = await import('../stream-saver-sink')
    const sink = await createChunkSink('file.txt', MAX_SIZE)
    expect(sink).toBeInstanceOf(StreamSaverSink)
    expect(sink.kind).toBe('stream-saver')
  })
})
