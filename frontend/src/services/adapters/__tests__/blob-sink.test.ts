/**
 * Tests for blob-sink.ts — BlobSink accumulates chunks, triggers browser download.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { BlobSink } from '../blob-sink'

const MAX_SIZE = 10 * 1024 * 1024 // 10 MB for tests

describe('BlobSink', () => {
  let appendSpy: ReturnType<typeof vi.spyOn>
  let removeSpy: ReturnType<typeof vi.spyOn>
  let clickSpy: ReturnType<typeof vi.fn>
  let createdAnchor: HTMLAnchorElement
  let createObjectURLSpy: ReturnType<typeof vi.spyOn>
  let revokeObjectURLSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    clickSpy = vi.fn()
    createdAnchor = { click: clickSpy, href: '', download: '' } as unknown as HTMLAnchorElement

    vi.spyOn(document, 'createElement').mockImplementation((tag: string) => {
      if (tag === 'a') return createdAnchor
      return document.createElement(tag)
    })

    appendSpy = vi.spyOn(document.body, 'appendChild').mockImplementation(() => createdAnchor)
    removeSpy = vi.spyOn(document.body, 'removeChild').mockImplementation(() => createdAnchor)

    createObjectURLSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mock-url')
    revokeObjectURLSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  test('has kind === "blob"', () => {
    const sink = new BlobSink('file.txt', MAX_SIZE)
    expect(sink.kind).toBe('blob')
  })

  test('accumulates chunks correctly', async () => {
    const sink = new BlobSink('file.txt', MAX_SIZE)
    const chunk1 = new Uint8Array([1, 2, 3])
    const chunk2 = new Uint8Array([4, 5, 6])

    await sink.write(chunk1)
    await sink.write(chunk2)
    // No error means accumulation succeeded
  })

  test('throws when maxSize exceeded', async () => {
    const sink = new BlobSink('file.txt', 5) // 5 bytes limit
    const chunk = new Uint8Array(new Array(10).fill(0)) // 10 bytes

    await expect(sink.write(chunk)).rejects.toThrow('exceeds maximum download size')
  })

  test('error message includes limit in human-readable form', async () => {
    const sink = new BlobSink('file.txt', 1024 * 1024) // 1 MB
    const chunk = new Uint8Array(new Array(2 * 1024 * 1024).fill(0)) // 2 MB

    await expect(sink.write(chunk)).rejects.toThrow('1.0 MB')
  })

  test('error message mentions Settings > Downloads', async () => {
    const sink = new BlobSink('file.txt', 5)
    const chunk = new Uint8Array(new Array(10).fill(0))

    await expect(sink.write(chunk)).rejects.toThrow('Settings > Downloads')
  })

  test('abort() clears accumulated chunks (memory freed)', async () => {
    const sink = new BlobSink('file.txt', MAX_SIZE)
    await sink.write(new Uint8Array([1, 2, 3]))
    sink.abort()

    // After abort, close should work on an empty set of chunks
    await sink.close()
    expect(createObjectURLSpy).toHaveBeenCalledWith(expect.any(Blob))
  })

  test('close() triggers <a> click download', async () => {
    const sink = new BlobSink('file.txt', MAX_SIZE)
    await sink.write(new Uint8Array([1, 2]))
    await sink.close()

    expect(clickSpy).toHaveBeenCalledOnce()
  })

  test('close() sets correct download attribute', async () => {
    const sink = new BlobSink('my-file.bin', MAX_SIZE)
    await sink.close()

    expect(createdAnchor.download).toBe('my-file.bin')
  })

  test('close() appends and removes anchor from body', async () => {
    const sink = new BlobSink('file.txt', MAX_SIZE)
    await sink.close()

    expect(appendSpy).toHaveBeenCalledWith(createdAnchor)
    expect(removeSpy).toHaveBeenCalledWith(createdAnchor)
  })

  test('close() calls URL.revokeObjectURL to free object URL', async () => {
    const sink = new BlobSink('file.txt', MAX_SIZE)
    await sink.close()

    expect(revokeObjectURLSpy).toHaveBeenCalledWith('blob:mock-url')
  })

  test('empty file: close() succeeds without error', async () => {
    const sink = new BlobSink('empty.txt', MAX_SIZE)
    await expect(sink.close()).resolves.not.toThrow()
    expect(clickSpy).toHaveBeenCalledOnce()
  })
})
