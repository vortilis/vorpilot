/**
 * fileBrowserStore.target.test.ts — operations stay bound to the
 * target (cluster, namespace, pod, container) and directory they started on.
 *
 * Covers: switching the target resets the view state; a late listing (or a
 * late failure) of the previous target or directory is dropped; upload and
 * download batches stop between files once the target changed or the view
 * was left, with a warning naming the target and its cluster; an operation
 * of the previous target never clears the state of the next one; delete goes
 * where it started; a native-dialog upload does not start after the target
 * changed. Also: the selection never outlives its directory, and
 * a download batch keeps the sizes it started with.
 */
import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import type { FileContext, FileEntry, UploadProgress } from '@/services/adapters/types'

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

import { useFileBrowserStore } from '@/stores/fileBrowserStore'
import { useNotificationStore } from '@/stores/notificationStore'
import { useClustersStore } from '@/stores/clustersStore'

const hub: FileContext = { clusterId: 'hub-cluster', namespace: 'upload-test', podName: 'upload-target', container: 'upload-target' }
const remote: FileContext = { ...hub, clusterId: 'remote-92eebd93' }

function deferred<T = void>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

function entry(name: string, size = 1): FileEntry {
  return { name, type: 'file', size } as FileEntry
}

function fileList(...names: string[]): FileList {
  return names.map(name => new File(['x'], name)) as unknown as FileList
}

function lastNotification() {
  return useNotificationStore().notifications.at(-1)
}

describe('fileBrowserStore — target binding', () => {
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

  it('switching the target drops the path, listing, selection, error and progress of the previous one', async () => {
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValue([entry('big.bin')])
    await store.open(hub)
    await store.navigateTo('/var')
    store.toggleSelection('big.bin')
    expect(store.files).toHaveLength(1)
    store.error = 'boom'
    store.activeOperation = 'upload'

    store.setContext(remote)

    expect(store.context).toEqual(remote)
    expect(store.currentPath).toBe('/tmp')
    expect(store.files).toEqual([])
    expect(store.selectedCount).toBe(0)
    expect(store.error).toBeNull()
    expect(store.activeOperation).toBeNull()
  })

  it('drops a listing of the previous target that answers after the new one (the stale-listing scenario)', async () => {
    const store = useFileBrowserStore()
    const slowHub = deferred<FileEntry[]>()
    mockClient.listFiles
      .mockImplementationOnce(() => slowHub.promise)
      .mockResolvedValueOnce([])

    const opening = store.open(hub)
    await store.open(remote)
    slowHub.resolve([entry('only-on-hub.bin')])
    await opening

    expect(mockClient.listFiles).toHaveBeenNthCalledWith(1, hub, '/tmp')
    expect(mockClient.listFiles).toHaveBeenNthCalledWith(2, remote, '/tmp')
    expect(store.files).toEqual([])
    expect(store.isLoading).toBe(false)
  })

  it('drops a listing of the previous directory that answers after the next one', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    const slowA = deferred<FileEntry[]>()
    mockClient.listFiles
      .mockImplementationOnce(() => slowA.promise)
      .mockResolvedValueOnce([entry('b.txt')])

    const toA = store.navigateTo('/a')
    await store.navigateTo('/b')
    slowA.resolve([entry('a.txt')])
    await toA

    expect(store.currentPath).toBe('/b')
    expect(store.files.map(f => f.name)).toEqual(['b.txt'])
    expect(store.isLoading).toBe(false)
  })

  it('stops an upload batch between files when the target changed and sends nothing to the new one', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    const first = deferred()
    let report: ((p: UploadProgress) => void) | undefined
    mockClient.uploadFile.mockImplementationOnce((_ctx, _dest, _file, onProgress) => {
      report = onProgress
      return first.promise
    })

    const uploading = store.uploadFiles(fileList('a.txt', 'b.txt'))
    expect(store.activeOperation).toBe('upload')
    await store.open(remote)
    report?.({ fileName: 'a.txt', bytesUploaded: 1, totalBytes: 1, chunksUploaded: 1, totalChunks: 1, isComplete: true })
    expect(store.uploadProgress).toBeNull()
    first.resolve()
    await uploading

    expect(mockClient.uploadFile).toHaveBeenCalledTimes(1)
    expect(mockClient.uploadFile).toHaveBeenCalledWith(hub, '/tmp/a.txt', expect.any(File), expect.any(Function), expect.any(AbortSignal))
    expect(lastNotification()?.title).toBe('Upload stopped')
    expect(lastNotification()?.message).toBe(
      'Uploaded 1 of 2 file(s) to upload-test/upload-target/upload-target on hub-cluster. ' +
        'The rest were not sent: the file browser left that container.',
    )
    // No refresh of the previous target after the batch: only the two opens listed.
    expect(mockClient.listFiles).toHaveBeenCalledTimes(2)
    expect(store.activeOperation).toBeNull()
  })

  it('never lets an operation of the previous target clear the operation of the next one', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    const upload = deferred()
    mockClient.uploadFile.mockImplementationOnce(() => upload.promise)
    const uploading = store.uploadFiles(fileList('a.txt'))

    await store.open(remote)
    mockClient.listFiles.mockResolvedValueOnce([entry('c.txt', 10)])
    await store.refresh()
    const download = deferred<{ method: 'web' }>()
    mockClient.downloadFile.mockImplementationOnce(() => download.promise)
    const downloading = store.downloadFile('c.txt')
    expect(store.activeOperation).toBe('download')

    upload.reject(new Error('stream reset'))
    await uploading
    expect(store.activeOperation).toBe('download')
    expect(store.downloadProgress?.fileName).toBe('c.txt')
    expect(store.error).toBeNull()
    // The failure of the previous target still reaches the user.
    expect(lastNotification()?.title).toBe('Upload failed')

    download.resolve({ method: 'web' })
    await downloading
    expect(store.activeOperation).toBeNull()
  })

  it('stops a download batch between files when the target changed', async () => {
    vi.useFakeTimers()
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('a.txt'), entry('b.txt')])
    await store.open(hub)
    store.toggleSelectAll()
    const first = deferred<{ method: 'web' }>()
    mockClient.downloadFile.mockImplementationOnce(() => first.promise)

    const downloading = store.downloadSelected()
    await store.open(remote)
    first.resolve({ method: 'web' })
    await vi.runAllTimersAsync()
    await downloading

    expect(mockClient.downloadFile).toHaveBeenCalledTimes(1)
    expect(mockClient.downloadFile.mock.calls[0][0]).toEqual(hub)
    expect(mockClient.downloadFile.mock.calls[0][1]).toBe('/tmp/a.txt')
    expect(lastNotification()?.title).toBe('Download stopped')
    expect(lastNotification()?.message).toBe(
      'Downloaded 1 of 2 files from upload-test/upload-target/upload-target on hub-cluster. ' +
        'The rest were not started: the file browser left that container.',
    )
  })

  it('deletes on the target where the delete started and does not relist it after a switch', async () => {
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('big.bin')])
    await store.open(hub)
    store.toggleSelection('big.bin')
    const removal = deferred()
    mockClient.deleteFiles.mockImplementationOnce(() => removal.promise)

    const deleting = store.deleteSelected()
    expect(mockClient.deleteFiles).toHaveBeenCalledWith(hub, ['/tmp/big.bin'])
    await store.open(remote)
    removal.resolve()
    await deleting

    expect(mockClient.listFiles).toHaveBeenCalledTimes(2)
    expect(mockClient.listFiles).toHaveBeenLastCalledWith(remote, '/tmp')
    expect(lastNotification()?.title).toBe('Delete complete')
    expect(store.activeOperation).toBeNull()
  })

  it('does not start a native-dialog upload when the target changed while the dialog was open', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    const dialog = deferred<string[]>()
    mockClient.selectFilesForUpload.mockImplementationOnce(() => dialog.promise)

    const uploading = store.uploadFilesFromDisk()
    await store.open(remote)
    dialog.resolve(['/Users/me/a.txt'])
    await uploading

    expect(mockClient.uploadFileByPath).not.toHaveBeenCalled()
    expect(lastNotification()?.title).toBe('Upload stopped')
    expect(lastNotification()?.message).toContain('Uploaded 0 of 1 file(s)')
    expect(store.activeOperation).toBeNull()
  })

  it('stops a batch when the view is left (reset), and names the target in the warning', async () => {
    useClustersStore().clusters = [
      { context: 'remote-92eebd93', name: 'edge-west', provider: 'CLUSTER_PROVIDER_REMOTE' },
    ] as never
    const store = useFileBrowserStore()
    await store.open(remote)
    const first = deferred()
    mockClient.uploadFile.mockImplementationOnce(() => first.promise)

    const uploading = store.uploadFiles(fileList('a.txt', 'b.txt'))
    store.reset()
    first.resolve()
    await uploading

    expect(mockClient.uploadFile).toHaveBeenCalledTimes(1)
    expect(lastNotification()?.message).toContain('upload-test/upload-target/upload-target on edge-west')
    expect(store.activeOperation).toBeNull()
  })

  it('names the target in a result toast once the view has left it', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    const only = deferred()
    mockClient.uploadFile.mockImplementationOnce(() => only.promise)

    const uploading = store.uploadFiles(fileList('a.txt'))
    await store.open(remote)
    only.resolve()
    await uploading

    expect(lastNotification()?.title).toBe('Upload complete')
    expect(lastNotification()?.message).toBe('Uploaded 1 file(s) (upload-test/upload-target/upload-target on hub-cluster)')
  })

  it('drops a failed listing of the previous target without an error or a toast', async () => {
    const store = useFileBrowserStore()
    const slowHub = deferred<FileEntry[]>()
    mockClient.listFiles
      .mockImplementationOnce(() => slowHub.promise)
      .mockResolvedValueOnce([entry('remote.txt')])

    const opening = store.open(hub)
    await store.open(remote)
    const before = useNotificationStore().notifications.length
    slowHub.reject(new Error('pod not found'))
    await opening

    expect(store.error).toBeNull()
    expect(store.files.map(f => f.name)).toEqual(['remote.txt'])
    expect(useNotificationStore().notifications.length).toBe(before)
  })

  it('ignores download progress of the previous target', async () => {
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('a.txt', 10)])
    await store.open(hub)
    const download = deferred<{ method: 'web' }>()
    let report: ((p: { bytesReceived: number; totalBytes: number; isComplete: boolean }) => void) | undefined
    mockClient.downloadFile.mockImplementationOnce((_ctx, _path, onProgress) => {
      report = onProgress
      return download.promise
    })

    const downloading = store.downloadFile('a.txt')
    await store.open(remote)
    report?.({ bytesReceived: 10, totalBytes: 10, isComplete: true })
    expect(store.downloadProgress).toBeNull()
    download.resolve({ method: 'web' })
    await downloading
    expect(store.activeOperation).toBeNull()
  })

  it('drops the selection when the next directory fails to list, so delete cannot join it there', async () => {
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('config.yaml')])
    await store.open(hub)
    store.toggleSelection('config.yaml')
    const secret = deferred<FileEntry[]>()
    mockClient.listFiles.mockImplementationOnce(() => secret.promise)

    const navigating = store.navigateTo('/etc/secret')
    // Still loading: nothing selected, nothing to act on.
    expect(store.selectedCount).toBe(0)
    expect(store.canDelete).toBe(false)
    secret.reject(new Error('Permission denied'))
    await navigating

    expect(store.files).toEqual([])
    expect(store.selectedCount).toBe(0)
    await store.deleteSelected()
    expect(mockClient.deleteFiles).not.toHaveBeenCalled()
  })

  it('keeps the sizes of the listing a download batch started from', async () => {
    vi.useFakeTimers()
    const store = useFileBrowserStore()
    mockClient.listFiles.mockResolvedValueOnce([entry('a.txt', 10), entry('b.txt', 20)])
    await store.open(hub)
    store.toggleSelectAll()
    const first = deferred<{ method: 'web' }>()
    mockClient.downloadFile
      .mockImplementationOnce(() => first.promise)
      .mockResolvedValueOnce({ method: 'web' })

    const downloading = store.downloadSelected()
    mockClient.listFiles.mockResolvedValueOnce([entry('b.txt', 999)])
    await store.navigateTo('/other')
    first.resolve({ method: 'web' })
    await vi.runAllTimersAsync()
    await downloading

    expect(mockClient.downloadFile).toHaveBeenCalledTimes(2)
    const [firstCall, secondCall] = mockClient.downloadFile.mock.calls
    expect([firstCall[1], firstCall[3]]).toEqual(['/tmp/a.txt', 10])
    // Same directory and size as selected, not the 999 of the listing opened meanwhile.
    expect([secondCall[1], secondCall[3]]).toEqual(['/tmp/b.txt', 20])
  })

  it('uploads a whole batch to its target and relists it while the target is unchanged', async () => {
    const store = useFileBrowserStore()
    await store.open(hub)
    await store.navigateTo('/data')
    mockClient.uploadFile.mockResolvedValue(undefined)

    await store.uploadFiles(fileList('a.txt', 'b.txt'))

    expect(mockClient.uploadFile.mock.calls.map(call => call[1])).toEqual(['/data/a.txt', '/data/b.txt'])
    expect(lastNotification()?.title).toBe('Upload complete')
    expect(mockClient.listFiles).toHaveBeenLastCalledWith(hub, '/data')
    expect(store.activeOperation).toBeNull()
  })
})
