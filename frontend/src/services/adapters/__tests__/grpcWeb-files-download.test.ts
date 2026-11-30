/**
 * grpcWeb-files-download.test.ts — gRPC-Web downloadFile integrity.
 *
 * The size in the first chunk's metadata (the tar header) decides: more bytes
 * fail at once and are not written, fewer fail at the end, a listing size that
 * is smaller (busybox rounded `-h` down) or stale (the file grew) does not
 * matter. Without metadata the listing size stands in.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'

const sink = {
  kind: 'blob' as const,
  write: vi.fn(async (_data: Uint8Array) => {}),
  close: vi.fn(async () => {}),
  abort: vi.fn(),
}

vi.mock('../chunk-sink', () => ({ createChunkSink: vi.fn(async () => sink) }))
vi.mock('@/stores/settingsStore', () => ({ useSettingsStore: () => ({ maxDownloadSize: 0 }) }))
vi.mock('../grpcWeb-sessions', () => ({
  createExecSession: vi.fn(), sendExecInput: vi.fn(), watchExecOutput: vi.fn(), closeExecSession: vi.fn(),
}))

interface Chunk { metadata?: { fileName: string; fileSize: bigint }; data: Uint8Array; isLast?: boolean }

/** An ActionService client whose DownloadFile streams the given chunks. */
function clientStreaming(chunks: Chunk[]) {
  return {
    downloadFile: () => (async function* () {
      for (const c of chunks) yield { isLast: false, ...c }
    })(),
  } as never
}

const bytes = (n: number) => new Uint8Array(n).fill(7)
const header = (size: number): Chunk => ({ metadata: { fileName: 'a.rar', fileSize: BigInt(size) }, data: new Uint8Array() })
const ctx = { clusterId: 'c', namespace: 'n', podName: 'p', container: 'ct' }
const streams = new Set<AbortController>()

beforeEach(() => {
  sink.write.mockClear()
  sink.close.mockClear()
  sink.abort.mockClear()
})

describe('grpcWeb-files downloadFile integrity', () => {
  test('the tar header size wins over a listing size rounded down (busybox -h)', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const progress = vi.fn()
    const client = clientStreaming([header(1005), { data: bytes(600) }, { data: bytes(405) }, { data: new Uint8Array(), isLast: true }])

    const result = await downloadFile(client, streams, ctx, '/tmp/a.rar', progress, 1000.4)

    expect(result).toEqual({ method: 'blob', totalBytes: 1005 })
    expect(sink.close).toHaveBeenCalled()
    expect(progress.mock.calls[0][0]).toMatchObject({ fileName: 'a.rar', bytesReceived: 600, totalBytes: 1005 })
  })

  test('a file that grew since the listing downloads by its tar header size', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const client = clientStreaming([header(1200), { data: bytes(1200) }, { data: new Uint8Array(), isLast: true }])
    await expect(downloadFile(client, streams, ctx, '/tmp/log', vi.fn(), 1000)).resolves.toMatchObject({ totalBytes: 1200 })
  })

  test('more bytes than the tar header: fails at once, the excess is not written', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const client = clientStreaming([header(1000), { data: bytes(800) }, { data: bytes(400) }, { data: new Uint8Array(), isLast: true }])
    await expect(downloadFile(client, streams, ctx, '/tmp/a', vi.fn(), 1000))
      .rejects.toThrow('Download integrity check failed: received 1200 of 1000 bytes')
    expect(sink.write).toHaveBeenCalledTimes(1)
    expect(sink.abort).toHaveBeenCalled()
    expect(sink.close).not.toHaveBeenCalled()
  })

  test('fewer bytes than the tar header: the stream ended early, fails', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const client = clientStreaming([header(1005), { data: bytes(900) }, { data: new Uint8Array(), isLast: true }])
    await expect(downloadFile(client, streams, ctx, '/tmp/a', vi.fn(), 1005))
      .rejects.toThrow('Download integrity check failed: received 900 of 1005 bytes')
    expect(sink.abort).toHaveBeenCalled()
  })

  test('empty file: size 0 in the header, no data, completes', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const client = clientStreaming([header(0), { data: new Uint8Array(), isLast: true }])
    await expect(downloadFile(client, streams, ctx, '/tmp/empty', vi.fn(), 0)).resolves.toMatchObject({ totalBytes: 0 })
  })

  test('no metadata: the listing size stands in for the overflow check', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    await expect(downloadFile(
      clientStreaming([{ data: bytes(1000) }, { data: new Uint8Array(), isLast: true }]), streams, ctx, '/tmp/a', vi.fn(), 1000,
    )).resolves.toMatchObject({ totalBytes: 1000 })
    await expect(downloadFile(
      clientStreaming([{ data: bytes(1001) }, { data: new Uint8Array(), isLast: true }]), streams, ctx, '/tmp/a', vi.fn(), 1000,
    )).rejects.toThrow('received 1001 of 1000 bytes')
  })
})

/**
 * An ActionService client whose DownloadFile sends a header and some data,
 * then waits — a slow or stuck pod — until its call signal aborts.
 */
function clientHanging() {
  const seen: { signal?: AbortSignal } = {}
  const client = {
    downloadFile: (_req: unknown, opts: { signal: AbortSignal }) => {
      seen.signal = opts.signal
      return (async function* () {
        yield { isLast: false, ...header(1000) }
        yield { isLast: false, data: bytes(100) }
        await new Promise((_, reject) => {
          const aborted = () => reject(new Error('[canceled] This operation was aborted'))
          if (opts.signal.aborted) aborted()
          opts.signal.addEventListener('abort', aborted, { once: true })
        })
      })()
    },
  } as never
  return { client, seen }
}

describe('grpcWeb-files downloadFile cancel', () => {
  test('the signal closes the stream, aborts the sink and rejects as cancelled', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    const { client, seen } = clientHanging()
    const cancel = new AbortController()
    const progress = vi.fn(() => cancel.abort())   // cancel once data is flowing

    await expect(downloadFile(client, streams, ctx, '/tmp/a', progress, 1000, cancel.signal))
      .rejects.toBeInstanceOf(TransferCancelledError)
    expect(seen.signal?.aborted).toBe(true)
    expect(sink.abort).toHaveBeenCalled()
    expect(sink.close).not.toHaveBeenCalled()
    expect(streams.size).toBe(0)
  })

  test('a sink that stopped taking data does not hold the cancel back', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    sink.write.mockImplementationOnce(() => new Promise(() => {}))   // never settles
    const { client } = clientHanging()
    const cancel = new AbortController()

    const downloading = downloadFile(client, streams, ctx, '/tmp/a', vi.fn(), 1000, cancel.signal)
    await vi.waitFor(() => expect(sink.write).toHaveBeenCalled())
    cancel.abort()
    await expect(downloading).rejects.toBeInstanceOf(TransferCancelledError)
    expect(sink.abort).toHaveBeenCalled()
  })

  test('a signal aborted before the start sends no request', async () => {
    const { downloadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')
    const downloadRpc = vi.fn()
    const cancel = new AbortController()
    cancel.abort()

    await expect(downloadFile({ downloadFile: downloadRpc } as never, streams, ctx, '/tmp/a', vi.fn(), 1000, cancel.signal))
      .rejects.toBeInstanceOf(TransferCancelledError)
    expect(downloadRpc).not.toHaveBeenCalled()
  })
})
