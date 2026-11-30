/**
 * grpcWeb-files-upload.test.ts — gRPC-Web uploadFile protocol.
 *
 * The upload command keeps its stdout (`sh -c 'cat > "$1" && wc -c < "$1"'`),
 * the file goes in 384 KiB stdin chunks, stdin is closed instead of sending
 * 0x04, the output is read only once the input ended or was refused (Scout
 * keeps it until then), and the upload succeeds only on a clean end with the
 * size `wc` reports equal to the file's. Failures carry the command's stderr;
 * the session is closed on every path.
 *
 * The watch mock replays the command's output on subscription, like Scout's
 * WatchExecOutput: a failed command reports stderr, an ErrorEvent and the end
 * of the stream — no exit event.
 *
 * An input Scout refuses for its rate is resent after a pause, other
 * ResourceExhausted answers are not, and an input call that hangs past its
 * bound is given up without a resend.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import { INPUT_RATE_LIMIT_PAUSE_MS, INPUT_RATE_LIMIT_RETRIES } from '../exec-input-rate'

const createExecSession = vi.fn()
const sendExecInput = vi.fn()
const closeExecSessionFn = vi.fn()

/** What the command has written by the time the watch opens. */
let scripted: Record<string, unknown>[] = []
let watchCancel = vi.fn()
const watchExecOutput = vi.fn((_client, _streams, _id, cb: (o: Record<string, unknown>) => void) => {
  watchCancel = vi.fn()
  const events = scripted
  queueMicrotask(() => events.forEach(e => cb(e)))
  return watchCancel
})

vi.mock('../grpcWeb-sessions', () => ({
  createExecSession,
  sendExecInput,
  watchExecOutput,
  closeExecSession: closeExecSessionFn,
}))

const CHUNK = 384 * 1024
const ctx = { clusterId: 'c', namespace: 'n', podName: 'p', container: 'ct' }
const streams = new Set<AbortController>()
const client = {} as never
const enc = (s: string) => new TextEncoder().encode(s)

const out = (s: string) => ({ stdout: enc(s) })
const err = (s: string) => ({ stderr: enc(s) })
const exit = (code: number) => ({ exit: { exitCode: code } })
const failed = (message: string) => ({ error: { message } })
const ended = { state: { status: 'TERMINATED' } }
const commandOutput = (...events: Record<string, unknown>[]) => { scripted = events }

const inputs = () => sendExecInput.mock.calls.map(c => c[1] as { data?: Uint8Array; closeStdin?: boolean })
const closeStdinOrder = () => sendExecInput.mock.invocationCallOrder[
  sendExecInput.mock.calls.findIndex(c => (c[1] as { closeStdin?: boolean }).closeStdin)
]
const tenBytes = () => new File([new Uint8Array(10)], 'a')

beforeEach(() => {
  createExecSession.mockReset().mockResolvedValue({ sessionId: 'U1', status: 'READY' })
  sendExecInput.mockReset().mockResolvedValue({ success: true })
  closeExecSessionFn.mockReset().mockResolvedValue({ success: true })
  watchExecOutput.mockClear()
  scripted = []
})

afterEach(() => {
  vi.useRealTimers()
})

describe('grpcWeb-files uploadFile', () => {
  test('happy path: command, 384 KiB chunks, closeStdin, output read afterwards, size verified', async () => {
    const size = CHUNK + 10
    commandOutput(out(`${size}\n`), exit(0))
    const { uploadFile } = await import('../grpcWeb-files')
    const bytes = new Uint8Array(size).map((_, i) => i % 251)
    const progress = vi.fn()

    await uploadFile(client, streams, ctx, "/tmp/it's a.bin", new File([bytes], "it's a.bin"), progress)

    const req = createExecSession.mock.calls[0][1]
    expect(req.command).toEqual(['sh', '-c', 'cat > "$1" && wc -c < "$1"', 'sh', "/tmp/it's a.bin"])
    expect(req.tty).toBe(false)

    const sent = inputs()
    expect(sent).toHaveLength(3)
    expect(sent[0].data).toEqual(bytes.slice(0, CHUNK))
    expect(sent[1].data).toEqual(bytes.slice(CHUNK))
    expect(sent[2]).toEqual({ sessionId: 'U1', closeStdin: true })
    expect(sent.some(s => s.data?.length === 1 && s.data[0] === 0x04)).toBe(false)
    // No watch is held through the transfer: it opens once the input ended.
    expect(watchExecOutput).toHaveBeenCalledTimes(1)
    expect(watchExecOutput.mock.invocationCallOrder[0]).toBeGreaterThan(closeStdinOrder())

    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
    expect(closeExecSessionFn).toHaveBeenCalledWith(client, 'U1')
    expect(watchCancel).toHaveBeenCalled()

    const calls = progress.mock.calls.map(c => c[0])
    expect(calls.filter(p => p.isComplete)).toHaveLength(1)
    expect(calls[calls.length - 2]).toMatchObject({ bytesUploaded: size, isFinalizing: true, isComplete: false })
    expect(calls[calls.length - 1]).toMatchObject({
      fileName: "it's a.bin", bytesUploaded: size, totalBytes: size, chunksUploaded: 2, totalChunks: 2, isComplete: true,
    })
  })

  test('empty file: no data, stdin closed at once, size 0 accepted', async () => {
    commandOutput(out('0\n'), exit(0))
    const { uploadFile } = await import('../grpcWeb-files')
    await uploadFile(client, streams, ctx, '/tmp/empty', new File([], 'empty'), vi.fn())
    expect(inputs()).toEqual([{ sessionId: 'U1', closeStdin: true }])
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('stream ends without an exit event: the matching size still proves the write', async () => {
    commandOutput(out('10\n'), ended)
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())).resolves.toBeUndefined()
  })

  test('failed command as Scout reports it — stderr, ErrorEvent, end: the error names the cause', async () => {
    commandOutput(err("sh: can't create /sys/a: Read-only file system\n"), failed('command terminated with exit code 1'), ended)
    const { uploadFile } = await import('../grpcWeb-files')
    const progress = vi.fn()
    await expect(uploadFile(client, streams, ctx, '/sys/a', tenBytes(), progress))
      .rejects.toThrow('Cannot upload file: read-only file system')
    expect(progress.mock.calls.some(c => c[0].isComplete)).toBe(false)
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('non-zero exit event with stderr: the error names the cause', async () => {
    commandOutput(err("sh: can't create /ro/a: Permission denied\n"), exit(1))
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/ro/a', tenBytes(), vi.fn()))
      .rejects.toThrow('Cannot upload file: permission denied')
  })

  test('stderr with exit 0 is a warning, not a failure', async () => {
    commandOutput(err('warning: something\n'), out('10\n'), exit(0))
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())).resolves.toBeUndefined()
  })

  test('size mismatch: integrity error, no completion', async () => {
    commandOutput(out('4\n'), exit(0))
    const { uploadFile } = await import('../grpcWeb-files')
    const progress = vi.fn()
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), progress))
      .rejects.toThrow('Upload integrity check failed: the container holds 4 of 10 bytes')
    expect(progress.mock.calls.some(c => c[0].isComplete)).toBe(false)
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('error event without stderr: generic failure, session closed', async () => {
    commandOutput(failed('stream gone'), ended)
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())).rejects.toThrow('Failed to upload file')
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('refused chunk after the command failed: the watch opens then, its stderr explains the refusal', async () => {
    commandOutput(err("sh: can't create /nope/a: nonexistent directory\n"), failed('command terminated with exit code 2'), ended)
    sendExecInput.mockRejectedValue(new Error('[failed_precondition] session is not active'))
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/nope/a', tenBytes(), vi.fn()))
      .rejects.toThrow('Cannot upload file: file or directory not found')
    expect(watchExecOutput.mock.invocationCallOrder[0]).toBeGreaterThan(sendExecInput.mock.invocationCallOrder[0])
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('refused chunk after a clean exit: the command stopped reading early', async () => {
    commandOutput(out('0\n'), exit(0))
    sendExecInput.mockRejectedValue(new Error('[failed_precondition] session is not active'))
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn()))
      .rejects.toThrow('finished before the whole file was sent')
  })

  test('refused chunk without any command result: the original error propagates after the wait', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const refusal = new Error('[permission_denied] refused by the server')
    sendExecInput.mockRejectedValue(refusal)
    const { uploadFile, UPLOAD_FAILURE_RESULT_WAIT_MS } = await import('../grpcWeb-files')
    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())
    const settled = expect(p).rejects.toBe(refusal)
    await vi.advanceTimersByTimeAsync(UPLOAD_FAILURE_RESULT_WAIT_MS)
    await settled
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('closeStdin lost in transport after it took effect: the matching size still completes the upload', async () => {
    commandOutput(out('10\n'), exit(0))
    sendExecInput.mockImplementation(async (_c, req: { closeStdin?: boolean }) => {
      if (req.closeStdin) throw new Error('[unavailable] network error')
      return { success: true }
    })
    const { uploadFile } = await import('../grpcWeb-files')
    const progress = vi.fn()
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), progress)).resolves.toBeUndefined()
    expect(progress.mock.calls.at(-1)?.[0]).toMatchObject({ isComplete: true })
  })

  test('closeStdin refused and the size does not match: integrity error', async () => {
    commandOutput(out('3\n'), exit(0))
    sendExecInput.mockImplementation(async (_c, req: { closeStdin?: boolean }) => {
      if (req.closeStdin) throw new Error('[unavailable] network error')
      return { success: true }
    })
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn()))
      .rejects.toThrow('Upload integrity check failed')
  })

  test('no result after closeStdin: times out, session closed', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const { uploadFile, UPLOAD_RESULT_TIMEOUT_MS } = await import('../grpcWeb-files')
    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())
    const settled = expect(p).rejects.toThrow('did not confirm the write in time')
    await vi.advanceTimersByTimeAsync(UPLOAD_RESULT_TIMEOUT_MS)
    await settled
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
    expect(watchCancel).toHaveBeenCalled()
  })

  test('a close that reports an already ended session does not fail the upload', async () => {
    commandOutput(out('10\n'), exit(0))
    closeExecSessionFn.mockResolvedValue({ success: false, message: 'Failed to close session: already terminated' })
    const { uploadFile } = await import('../grpcWeb-files')
    await expect(uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())).resolves.toBeUndefined()
  })
})

describe('grpcWeb-files uploadFile input bounds', () => {
  const rateLimited = () => new ConnectError('input rate limit exceeded: max 100 calls per second', Code.ResourceExhausted)
  const dataCalls = () => inputs().filter(s => s.data)

  test('input refused for the rate is resent after the pause; the upload completes', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    commandOutput(out('10\n'), exit(0))
    sendExecInput.mockRejectedValueOnce(rateLimited())
    const { uploadFile } = await import('../grpcWeb-files')
    const bytes = new Uint8Array(10).map((_, i) => i + 1)
    const p = uploadFile(client, streams, ctx, '/tmp/a', new File([bytes], 'a'), vi.fn())
    await vi.advanceTimersByTimeAsync(INPUT_RATE_LIMIT_PAUSE_MS)
    await expect(p).resolves.toBeUndefined()
    expect(dataCalls()).toHaveLength(2)
    expect(dataCalls()[1].data).toEqual(bytes)
    expect(inputs().at(-1)).toEqual({ sessionId: 'U1', closeStdin: true })
  })

  test('a rate refusal that persists gives up after the resends with a clear message', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    sendExecInput.mockRejectedValue(rateLimited())
    const { uploadFile, UPLOAD_FAILURE_RESULT_WAIT_MS } = await import('../grpcWeb-files')
    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())
    const settled = expect(p).rejects.toThrow('the server is limiting the input rate')
    await vi.advanceTimersByTimeAsync(INPUT_RATE_LIMIT_RETRIES * INPUT_RATE_LIMIT_PAUSE_MS + UPLOAD_FAILURE_RESULT_WAIT_MS)
    await settled
    expect(dataCalls()).toHaveLength(1 + INPUT_RATE_LIMIT_RETRIES)
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('another ResourceExhausted (a server-side limit) is not resent and propagates unchanged', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const limit = new ConnectError('server limit reached', Code.ResourceExhausted)
    sendExecInput.mockRejectedValue(limit)
    const { uploadFile, UPLOAD_FAILURE_RESULT_WAIT_MS } = await import('../grpcWeb-files')
    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())
    const settled = expect(p).rejects.toBe(limit)
    await vi.advanceTimersByTimeAsync(UPLOAD_FAILURE_RESULT_WAIT_MS)
    await settled
    expect(dataCalls()).toHaveLength(1)
  })

  test('an input call that hangs past its bound is given up, not resent; the session is closed', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    sendExecInput.mockImplementation((_c, _req, signal: AbortSignal) => new Promise((_, reject) => {
      signal.addEventListener('abort', () => reject(new ConnectError('aborted', Code.Canceled)))
    }))
    const { uploadFile, uploadInputTimeoutMs, UPLOAD_FAILURE_RESULT_WAIT_MS } = await import('../grpcWeb-files')
    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn())
    const settled = expect(p).rejects.toThrow('did not take a part of the file within 30 s')
    await vi.advanceTimersByTimeAsync(uploadInputTimeoutMs(10) + UPLOAD_FAILURE_RESULT_WAIT_MS)
    await settled
    expect(dataCalls()).toHaveLength(1)
    expect(closeExecSessionFn).toHaveBeenCalledTimes(1)
  })

  test('the input bound is 30 s and grows for inputs slower than 256 KiB/s', async () => {
    const { uploadInputTimeoutMs } = await import('../grpcWeb-files')
    expect(uploadInputTimeoutMs(0)).toBe(30_000)
    expect(uploadInputTimeoutMs(CHUNK)).toBe(30_000)
    expect(uploadInputTimeoutMs(16 * 1024 * 1024)).toBe(64_000)
  })
})

describe('grpcWeb-files uploadFile cancel', () => {
  test('the signal aborts the input in flight: nothing more is sent, stdin is never closed, the session is closed', async () => {
    const cancel = new AbortController()
    sendExecInput.mockImplementation((_c, _req, signal: AbortSignal) => new Promise((_, reject) => {
      signal.addEventListener('abort', () => reject(new ConnectError('aborted', Code.Canceled)))
    }))
    const { uploadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')

    const p = uploadFile(client, streams, ctx, '/tmp/a', new File([new Uint8Array(CHUNK + 10)], 'a'), vi.fn(), cancel.signal)
    await vi.waitFor(() => expect(sendExecInput).toHaveBeenCalledTimes(1))
    cancel.abort()

    await expect(p).rejects.toBeInstanceOf(TransferCancelledError)
    await vi.waitFor(() => expect(closeExecSessionFn).toHaveBeenCalledTimes(1))
    expect(inputs()).toHaveLength(1)
    // Closing stdin would make the command take the bytes so far as the whole file
    expect(inputs().some(i => i.closeStdin)).toBe(false)
  })

  test('the cancel does not wait for a session close that hangs; the close still goes out', async () => {
    const cancel = new AbortController()
    closeExecSessionFn.mockReturnValue(new Promise(() => {}))   // the pod hangs the close too
    sendExecInput.mockImplementation((_c, _req, signal: AbortSignal) => new Promise((_, reject) => {
      signal.addEventListener('abort', () => reject(new ConnectError('aborted', Code.Canceled)))
    }))
    const { uploadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')

    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn(), cancel.signal)
    await vi.waitFor(() => expect(sendExecInput).toHaveBeenCalledTimes(1))
    cancel.abort()

    await expect(p).rejects.toBeInstanceOf(TransferCancelledError)
    await vi.waitFor(() => expect(closeExecSessionFn).toHaveBeenCalledWith(client, 'U1'))
  })

  test('a cancel while the session is being created rejects at once; the session is closed once it exists', async () => {
    const cancel = new AbortController()
    let ready!: () => void
    createExecSession.mockReturnValue(new Promise(resolve => { ready = () => resolve({ sessionId: 'U1', status: 'READY' }) }))
    const { uploadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')

    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn(), cancel.signal)
    cancel.abort()
    await expect(p).rejects.toBeInstanceOf(TransferCancelledError)

    ready()
    await vi.waitFor(() => expect(closeExecSessionFn).toHaveBeenCalledWith(client, 'U1'))
    expect(sendExecInput).not.toHaveBeenCalled()
  })

  test('the signal ends the wait for the result of a command that never answers', async () => {
    const cancel = new AbortController()
    commandOutput()   // the command says nothing
    const { uploadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')

    const p = uploadFile(client, streams, ctx, '/tmp/a', tenBytes(), vi.fn(), cancel.signal)
    await vi.waitFor(() => expect(watchExecOutput).toHaveBeenCalledTimes(1))
    cancel.abort()

    await expect(p).rejects.toBeInstanceOf(TransferCancelledError)
    await vi.waitFor(() => expect(closeExecSessionFn).toHaveBeenCalledTimes(1))
    expect(watchCancel).toHaveBeenCalled()
  })

  test('a signal aborted between chunks sends no further chunk', async () => {
    const cancel = new AbortController()
    sendExecInput.mockImplementationOnce(async () => {
      cancel.abort()
      return { success: true }
    })
    const { uploadFile } = await import('../grpcWeb-files')
    const { TransferCancelledError } = await import('../transfer-cancel')

    await expect(uploadFile(client, streams, ctx, '/tmp/a', new File([new Uint8Array(CHUNK + 10)], 'a'), vi.fn(), cancel.signal))
      .rejects.toBeInstanceOf(TransferCancelledError)
    await vi.waitFor(() => expect(closeExecSessionFn).toHaveBeenCalledTimes(1))
    expect(inputs()).toHaveLength(1)
  })
})
