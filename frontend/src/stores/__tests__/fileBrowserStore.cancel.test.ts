/**
 * fileBrowserStore.cancel.test.ts — Cancel and the stall watchdog of the
 * file browser's transfers.
 *
 * Covers: Cancel aborts the download or upload in flight through its signal
 * and starts no further file of the batch, with a warning that says how far
 * the batch got (and, for an upload, that an incomplete file may remain);
 * the listing is refreshed after a cancelled upload; a download with no
 * progress for STALL_TIMEOUT_MS fails as stalled while progress keeps it
 * alive; Cancel reaches only the transfer the view shows.
 */
import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import type { DownloadProgress, FileContext, FileEntry } from '@/services/adapters/types'
import { TransferCancelledError } from '@/services/adapters/transfer-cancel'

const mockClient = {
  listFiles: vi.fn(),
  downloadFile: vi.fn(),
  uploadFile: vi.fn(),
  selectFilesForUpload: vi.fn(),
  uploadFileByPath: vi.fn(),
  deleteFiles: vi.fn(),
  revealInFinder: undefined,
}

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => mockClient,
  ScoutClientKey: Symbol('ScoutClientKey'),
  isWailsMode: false,
}))

import { useFileBrowserStore, STALL_TIMEOUT_MS } from '@/stores/fileBrowserStore'
import { useNotificationStore } from '@/stores/notificationStore'

const hub: FileContext = { clusterId: 'hub-cluster', namespace: 'ns', podName: 'pod', container: 'app' }
const remote: FileContext = { ...hub, clusterId: 'remote-cluster' }

function entry(name: string, size = 1): FileEntry {
  return { name, type: 'file', size } as FileEntry
}

function fileList(...names: string[]): FileList {
  return names.map(name => new File(['x'], name)) as unknown as FileList
}

/** What an adapter does with a transfer it cannot finish: wait for the abort. */
function untilAborted(signal: AbortSignal): Promise<never> {
  return new Promise((_, reject) => {
    signal.addEventListener('abort', () => reject(new TransferCancelledError()), { once: true })
  })
}

function lastNotification() {
  return useNotificationStore().notifications.at(-1)
}

describe('fileBrowserStore — cancel', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.listFiles.mockReset().mockResolvedValue([])
    mockClient.downloadFile.mockReset()
    mockClient.uploadFile.mockReset()
    mockClient.selectFilesForUpload.mockReset()
    mockClient.uploadFileByPath.mockReset()
    mockClient.deleteFiles.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('cancels a download in flight: the transfer is aborted and reported as cancelled, not failed', async () => {
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('big.bin', 10)])
    await store.open(hub)
    let signal: AbortSignal | undefined
    mockClient.downloadFile.mockImplementationOnce((_ctx, _path, _onProgress, _size, s: AbortSignal) => {
      signal = s
      return untilAborted(s)
    })

    const downloading = store.downloadFile('big.bin')
    expect(store.activeOperation).toBe('download')
    store.cancelOperation()
    expect(store.cancelling).toBe(true)
    expect(signal?.aborted).toBe(true)
    await expect(downloading).resolves.toBeNull()

    expect(store.activeOperation).toBeNull()
    expect(store.cancelling).toBe(false)
    expect(store.error).toBeNull()
    expect(lastNotification()?.title).toBe('Download cancelled')
    expect(lastNotification()?.message).toBe('big.bin was not saved')
  })

  it('cancels a download batch: the file in flight is aborted and the rest are not started', async () => {
    vi.useFakeTimers()
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('a.txt'), entry('b.txt'), entry('c.txt')])
    await store.open(hub)
    store.toggleSelectAll()
    mockClient.downloadFile
      .mockResolvedValueOnce({ method: 'web' })
      .mockImplementationOnce((_ctx, _path, _onProgress, _size, s: AbortSignal) => untilAborted(s))

    const downloading = store.downloadSelected()
    await vi.advanceTimersByTimeAsync(200) // the pause between files
    expect(mockClient.downloadFile).toHaveBeenCalledTimes(2)
    store.cancelOperation()
    await downloading

    expect(mockClient.downloadFile).toHaveBeenCalledTimes(2)
    expect(lastNotification()?.title).toBe('Download cancelled')
    expect(lastNotification()?.message).toBe('Downloaded 1 of 3 files. The rest were not downloaded.')
    expect(store.activeOperation).toBeNull()
  })

  it('fails a download that receives nothing for the stall timeout', async () => {
    vi.useFakeTimers()
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('big.bin', 10)])
    await store.open(hub)
    mockClient.downloadFile.mockImplementationOnce((_ctx, _path, _onProgress, _size, s: AbortSignal) => untilAborted(s))

    const downloading = store.downloadFile('big.bin')
    await vi.advanceTimersByTimeAsync(STALL_TIMEOUT_MS)
    await expect(downloading).resolves.toBeNull()

    const message = `Download stalled: no data received for ${STALL_TIMEOUT_MS / 1000} s`
    expect(store.error).toBe(message)
    expect(lastNotification()?.title).toBe('Download failed')
    expect(lastNotification()?.message).toBe(message)
  })

  it('keeps a download alive while progress arrives, however long it takes', async () => {
    vi.useFakeTimers()
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('big.bin', 10)])
    await store.open(hub)
    let report: ((p: DownloadProgress) => void) | undefined
    let signal: AbortSignal | undefined
    let finish!: () => void
    mockClient.downloadFile.mockImplementationOnce((_ctx, _path, onProgress, _size, s: AbortSignal) => {
      report = onProgress
      signal = s
      return new Promise(resolve => { finish = () => resolve({ method: 'web' }) })
    })

    const downloading = store.downloadFile('big.bin')
    for (let i = 1; i <= 3; i++) {
      await vi.advanceTimersByTimeAsync(STALL_TIMEOUT_MS - 1_000)
      report?.({ sessionId: '', fileName: 'big.bin', bytesReceived: i, totalBytes: 10, isComplete: false })
    }
    expect(signal?.aborted).toBe(false)
    finish()
    await expect(downloading).resolves.toBe('big.bin')
    expect(lastNotification()?.title).toBe('Download complete')
  })

  it('cancels an upload in flight: the rest are not sent, the listing is refreshed, an incomplete file may remain', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    let signal: AbortSignal | undefined
    mockClient.uploadFile.mockImplementationOnce((_ctx, _dest, _file, _onProgress, s: AbortSignal) => {
      signal = s
      return untilAborted(s)
    })

    const uploading = store.uploadFiles(fileList('a.txt', 'b.txt'))
    expect(store.activeOperation).toBe('upload')
    store.cancelOperation()
    await uploading

    expect(signal?.aborted).toBe(true)
    expect(mockClient.uploadFile).toHaveBeenCalledTimes(1)
    expect(lastNotification()?.title).toBe('Upload cancelled')
    expect(lastNotification()?.message).toBe(
      'Uploaded 0 of 2 file(s). The file being sent may be left incomplete in the container.',
    )
    expect(mockClient.listFiles).toHaveBeenCalledTimes(2) // the open, then the refresh
    expect(store.activeOperation).toBeNull()
    expect(store.error).toBeNull()
  })

  it('closes the modal at once after a cancelled upload, though the listing of a hung pod never answers', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    mockClient.listFiles.mockImplementation(() => new Promise(() => {}))   // the pod hangs
    mockClient.uploadFile.mockImplementationOnce((_ctx, _dest, _file, _onProgress, s: AbortSignal) => untilAborted(s))

    const uploading = store.uploadFiles(fileList('a.txt'))
    store.cancelOperation()
    await uploading

    expect(store.activeOperation).toBeNull()
    expect(store.uploadProgress).toBeNull()
    expect(store.cancelling).toBe(false)
    expect(store.isLoading).toBe(true)   // the listing is on its way, in the list's own state
  })

  it('cancels an upload batch between files: nothing was in flight, the rest are not sent', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    mockClient.uploadFile.mockImplementationOnce(async () => { store.cancelOperation() })

    await store.uploadFiles(fileList('a.txt', 'b.txt'))

    expect(mockClient.uploadFile).toHaveBeenCalledTimes(1)
    expect(lastNotification()?.title).toBe('Upload cancelled')
    expect(lastNotification()?.message).toBe('Uploaded 1 of 2 file(s). The rest were not sent.')
    expect(store.activeOperation).toBeNull()
  })

  it('a stalled file of a download batch fails and the batch goes on', async () => {
    vi.useFakeTimers()
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('a.txt'), entry('b.txt')])
    await store.open(hub)
    store.toggleSelectAll()
    mockClient.downloadFile
      .mockImplementationOnce((_ctx, _path, _onProgress, _size, s: AbortSignal) => untilAborted(s))
      .mockResolvedValueOnce({ method: 'web' })

    const downloading = store.downloadSelected()
    await vi.advanceTimersByTimeAsync(STALL_TIMEOUT_MS + 200)
    await downloading

    expect(mockClient.downloadFile).toHaveBeenCalledTimes(2)
    expect(lastNotification()?.title).toBe('Download partial')
    expect(lastNotification()?.message).toBe('Downloaded 1/2 files')
  })

  it('cancels an upload by path (Desktop) through the signal it hands the adapter', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    mockClient.selectFilesForUpload.mockResolvedValueOnce(['/Users/me/a.bin', '/Users/me/b.bin'])
    let signal: AbortSignal | undefined
    mockClient.uploadFileByPath.mockImplementationOnce((_local, _ctx, _dest, _onProgress, s: AbortSignal) => {
      signal = s
      return untilAborted(s)
    })

    const uploading = store.uploadFilesFromDisk()
    await vi.waitFor(() => expect(mockClient.uploadFileByPath).toHaveBeenCalledTimes(1))
    store.cancelOperation()
    await uploading

    expect(signal?.aborted).toBe(true)
    expect(mockClient.uploadFileByPath).toHaveBeenCalledTimes(1)
    expect(lastNotification()?.title).toBe('Upload cancelled')
  })

  it('reaches only the transfer the view shows: a download of a target left behind is not cancelled', async () => {
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('a.txt')])
    await store.open(hub)
    let signal: AbortSignal | undefined
    let finish!: () => void
    mockClient.downloadFile.mockImplementationOnce((_ctx, _path, _onProgress, _size, s: AbortSignal) => {
      signal = s
      return new Promise(resolve => { finish = () => resolve({ method: 'web' }) })
    })

    const downloading = store.downloadFile('a.txt')
    await store.open(remote)
    store.cancelOperation()
    expect(store.cancelling).toBe(false)
    expect(signal?.aborted).toBe(false)
    finish()
    await downloading
  })

  it('does nothing without a transfer', () => {
    const store = useFileBrowserStore()
    store.cancelOperation()
    expect(store.cancelling).toBe(false)
  })
})
