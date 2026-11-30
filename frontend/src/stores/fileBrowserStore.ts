/**
 * fileBrowserStore - State management for file browser feature
 *
 * Manages file listing, selection, and operations (download/upload/delete)
 * for container file browsing via kubectl cp UI.
 *
 * Target binding: the store shows one target (cluster, namespace,
 * pod, container); setContext switches it and bumps `epoch`. An operation
 * takes the target and directory at its start, sends every RPC there, and
 * writes the listing, error, progress and activeOperation only while the
 * epoch is unchanged, so a late answer for the previous pod never lands in the
 * view of the next one. A batch of files stops between files once the target
 * changed: the file in flight finishes where it started, the rest are not
 * sent, and a warning says how many went through.
 *
 * Cancel: cancelOperation() stops the transfer batch shown in the progress
 * modal — the file in flight is aborted (an upload may leave an incomplete
 * file in the container) and the rest are not started. A download that
 * receives nothing for STALL_TIMEOUT_MS is aborted as stalled: that file
 * fails, the batch goes on.
 * Result toasts are global and still shown after the view moved on, then
 * naming the target with its cluster. The listing and selection belong to
 * one directory: navigating away or a failed listing drops both, so names
 * picked in one directory are never joined to another.
 *
 * Pattern: Composition API (standard vorp pattern)
 * Key state: context, currentPath, files, selectedFiles, activeOperation, progress
 */
import { defineStore } from 'pinia'
import { ref, shallowRef, computed, triggerRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useNotificationStore } from '@/stores/notificationStore'
import { useClustersStore } from '@/stores/clustersStore'
import { clusterDisplayName } from '@/lib/clusterDisplay'
import { isTransferCancelled } from '@/services/adapters/transfer-cancel'
import type {
  FileContext,
  FileEntry,
  DownloadProgress,
  UploadProgress,
  DownloadResult,
} from '@/services/adapters/types'

// Common writable location in containers; every new target starts here.
const DEFAULT_PATH = '/tmp'

/**
 * A download with no progress for this long is aborted as stalled. Progress
 * comes per 256 KiB chunk on both platforms (on Desktop Scout reports every
 * chunk size it writes), so only a transfer slower than ~4 KiB/s is cut.
 */
export const STALL_TIMEOUT_MS = 60_000

/** Why a transfer's AbortController fired. */
type AbortReason = 'cancelled' | 'stalled'

/** The target an operation runs against, fixed when it starts. */
interface OperationTarget {
  ctx: FileContext
  dir: string
  epoch: number
}

/** One file of an upload batch: `send` performs the RPC against the batch target. */
interface UploadItem {
  /** Progress shown before the first callback; a path upload reports its own. */
  initialProgress?: UploadProgress
  send: (onProgress: (p: UploadProgress) => void, signal: AbortSignal) => Promise<void> | undefined
}

/** How one download of a batch ended. */
type DownloadOutcome =
  | { kind: 'saved'; path: string }
  | { kind: 'failed' }
  | { kind: 'cancelled' }

function joinPath(dir: string, name: string): string {
  return dir === '/' ? `/${name}` : `${dir}/${name}`
}

/**
 * How a toast names a target — with its cluster as the UI labels it (display
 * name of a remote cluster): the same pod name on two clusters is what made
 * a bare pod name ambiguous.
 */
function describeTarget(target: OperationTarget): string {
  const { clusterId, namespace, podName, container } = target.ctx
  const cluster = clusterDisplayName(clusterId, useClustersStore().clusters)
  return `${namespace}/${podName}/${container} on ${cluster}`
}

export const useFileBrowserStore = defineStore('fileBrowser', () => {
  const client = useScoutClient()
  const notify = useNotificationStore()

  function notifyResult(type: 'success' | 'warning' | 'error', title: string, message: string): void {
    notify.addNotification({
      id: crypto.randomUUID(),
      type,
      title,
      message,
      createdAt: Date.now(),
      dismissed: false,
    })
  }

  // ─────────────────────────────────────────────────────────────────────────
  // State (refs)
  // ─────────────────────────────────────────────────────────────────────────

  // Context
  const context = ref<FileContext | null>(null)

  // Navigation (default to /tmp - common writable location in containers)
  const currentPath = ref(DEFAULT_PATH)

  // Files
  const files = ref<FileEntry[]>([])
  const isLoading = ref(false)
  const error = ref<string | null>(null)

  // Selection (shallowRef for Set - Vue tracks reference changes, not mutations)
  const selectedFiles = shallowRef<Set<string>>(new Set())

  // Operations
  const activeOperation = ref<'upload' | 'download' | 'delete' | null>(null)
  const downloadProgress = ref<DownloadProgress | null>(null)
  const uploadProgress = ref<UploadProgress | null>(null)
  // Cancel was pressed; the shown transfer is winding down.
  const cancelling = ref(false)

  // Target generation: bumped by setContext and reset. Operations capture it
  // at start and touch the state above only while it is unchanged.
  let epoch = 0
  // The transfer batch the progress modal shows — the one Cancel stops. A
  // batch of a target the view has left is no longer shown, nor cancellable.
  let shownTransfer: AbortController | null = null
  // Latest listing request: an older answer (previous directory) is dropped.
  let listSeq = 0

  // ─────────────────────────────────────────────────────────────────────────
  // Getters (computed)
  // ─────────────────────────────────────────────────────────────────────────

  const selectedCount = computed(() => selectedFiles.value.size)
  const canDownload = computed(() => selectedFiles.value.size > 0)
  const canDelete = computed(() => selectedFiles.value.size > 0)
  // True when native file dialog is available (Wails embedded mode).
  // Used by FileBrowser.vue to choose between native dialog and HTML <input>.
  const hasNativeUpload = computed(() => !!client.selectFilesForUpload && !!client.uploadFileByPath)

  // ─────────────────────────────────────────────────────────────────────────
  // Target binding
  // ─────────────────────────────────────────────────────────────────────────

  function captureTarget(): OperationTarget | null {
    if (!context.value) return null
    return { ctx: { ...context.value }, dir: currentPath.value, epoch }
  }

  function isCurrent(target: OperationTarget): boolean {
    return target.epoch === epoch
  }

  /** A result message; names the target once the view has left it, so a global toast does not read as the current one's. */
  function aboutTarget(target: OperationTarget, message: string): string {
    return isCurrent(target) ? message : `${message} (${describeTarget(target)})`
  }

  function clearTargetState() {
    currentPath.value = DEFAULT_PATH
    files.value = []
    selectedFiles.value = new Set()  // Reassign for shallowRef reactivity
    isLoading.value = false
    error.value = null
    activeOperation.value = null
    downloadProgress.value = null
    uploadProgress.value = null
    shownTransfer = null
    cancelling.value = false
  }

  /** Starts a transfer batch on `target`; shown (and cancellable) while the target is. */
  function beginTransfer(target: OperationTarget): AbortController {
    const controller = new AbortController()
    if (isCurrent(target)) {
      shownTransfer = controller
      cancelling.value = false
    }
    return controller
  }

  function endTransfer(controller: AbortController) {
    if (shownTransfer !== controller) return
    shownTransfer = null
    cancelling.value = false
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Actions (functions)
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Cancel the transfer batch shown in the progress modal: the file in
   * flight is aborted and the rest are not started. No-op without one.
   */
  function cancelOperation() {
    if (!shownTransfer || shownTransfer.signal.aborted) return
    cancelling.value = true
    shownTransfer.abort('cancelled' satisfies AbortReason)
  }

  /**
   * Switch to a target. Drops the path, listing, selection, error and the
   * progress of an operation started on the previous target — that operation
   * carries on bound to its own target. Does not list: see open().
   */
  function setContext(ctx: FileContext) {
    epoch++
    context.value = ctx
    clearTargetState()
  }

  /** Switch to a target and list its default directory. */
  async function open(ctx: FileContext) {
    setContext(ctx)
    await refresh()
  }

  async function navigateTo(path: string) {
    if (!context.value) return
    currentPath.value = path
    // The listing and selection belong to the previous directory: an action
    // on them now would join those names to `path`.
    files.value = []
    clearSelection()
    await refresh()
  }

  async function navigateUp() {
    const parent = currentPath.value.split('/').slice(0, -1).join('/') || '/'
    await navigateTo(parent)
  }

  async function refresh() {
    const target = captureTarget()
    if (!target) return
    const seq = ++listSeq
    const latest = () => isCurrent(target) && seq === listSeq
    isLoading.value = true
    error.value = null
    try {
      const listed = await client.listFiles?.(target.ctx, target.dir) ?? []
      if (!latest()) return
      files.value = listed
      clearSelection()
    } catch (e) {
      if (!latest()) return
      const message = e instanceof Error ? e.message : 'Failed to list files'
      // Nothing listed for this directory: no names to select or act on.
      files.value = []
      clearSelection()
      error.value = message
      notifyResult('error', 'Failed to list files', message)
    } finally {
      if (latest()) isLoading.value = false
    }
  }

  function toggleSelection(fileName: string) {
    // shallowRef + reassign + triggerRef for reliable Vue reactivity with Set
    const newSet = new Set(selectedFiles.value)
    if (newSet.has(fileName)) {
      newSet.delete(fileName)
    } else {
      newSet.add(fileName)
    }
    selectedFiles.value = newSet
    triggerRef(selectedFiles)
  }

  function toggleSelectAll() {
    const fileNames = files.value.filter(f => f.type === 'file').map(f => f.name)
    const allSelected = fileNames.length > 0 && fileNames.every(n => selectedFiles.value.has(n))
    if (allSelected) {
      selectedFiles.value = new Set()
    } else {
      selectedFiles.value = new Set(fileNames)
    }
    triggerRef(selectedFiles)
  }

  function clearSelection() {
    selectedFiles.value = new Set()
    triggerRef(selectedFiles)
  }

  /**
   * Download a single file by name from the current directory.
   * @param fileName - File name to download
   * @param silent - If true, skip notifications (used for bulk download)
   * @returns Path where file was saved (Wails) or fileName (Web), null on error
   */
  async function downloadFile(fileName: string, silent = false): Promise<string | null> {
    const target = captureTarget()
    if (!target) return null
    const transfer = beginTransfer(target)
    try {
      const outcome = await downloadOne(target, fileName, sizeOf(fileName), transfer.signal, silent)
      return outcome.kind === 'saved' ? outcome.path : null
    } finally {
      endTransfer(transfer)
    }
  }

  /** Size from the current listing (ls -la, exact bytes); 0 when unknown. */
  function sizeOf(fileName: string): number {
    return files.value.find(f => f.name === fileName)?.size ?? 0
  }

  /**
   * Download `fileName` from `target`; `expectedSize` comes from the listing
   * the caller saw (a batch takes it at its start). Callers start it only
   * while the target is current. `batchSignal` is the batch's Cancel; the
   * stall watchdog aborts this file alone.
   */
  async function downloadOne(
    target: OperationTarget,
    fileName: string,
    expectedSize: number,
    batchSignal: AbortSignal,
    silent = false,
  ): Promise<DownloadOutcome> {
    const fullPath = joinPath(target.dir, fileName)

    activeOperation.value = 'download'

    downloadProgress.value = {
      sessionId: '',
      fileName,
      bytesReceived: 0,
      totalBytes: expectedSize,
      isComplete: false,
    }

    // This file's abort: the batch's Cancel, or the watchdog once nothing
    // arrived for STALL_TIMEOUT_MS (re-armed by every progress report).
    const fileAbort = new AbortController()
    const onBatchAbort = () => fileAbort.abort(batchSignal.reason)
    batchSignal.addEventListener('abort', onBatchAbort, { once: true })
    if (batchSignal.aborted) onBatchAbort()
    let stallTimer: ReturnType<typeof setTimeout> | undefined
    const armStallWatchdog = () => {
      clearTimeout(stallTimer)
      stallTimer = setTimeout(() => fileAbort.abort('stalled' satisfies AbortReason), STALL_TIMEOUT_MS)
    }
    armStallWatchdog()

    try {
      // Throttle progress updates to avoid DOM thrashing —
      // chunks arrive faster than Vue can render (256KB chunks → hundreds of updates).
      let lastProgressUpdate = 0
      const PROGRESS_THROTTLE_MS = 150

      const result: DownloadResult | undefined = await client.downloadFile?.(
        target.ctx,
        fullPath,
        (progress) => {
          // Data is arriving, whether or not the view still shows the target
          armStallWatchdog()
          if (!isCurrent(target)) return
          // Always let completion through immediately
          if (progress.isComplete) {
            downloadProgress.value = { ...progress, totalBytes: expectedSize }
            return
          }
          const now = Date.now()
          if (now - lastProgressUpdate < PROGRESS_THROTTLE_MS) return
          lastProgressUpdate = now
          downloadProgress.value = {
            ...progress,
            // Always use expectedSize from the listing (ls -la, exact bytes)
            // as denominator — stream's totalSize may flip between 0 and
            // actual value
            totalBytes: expectedSize,
          }
        },
        expectedSize,
        fileAbort.signal,
      )

      if (!result) return { kind: 'failed' }

      if (!silent) {
        if (result.method === 'direct') {
          // Wails: show saved path + "Show in Finder" button
          notify.addNotification({
            id: crypto.randomUUID(),
            type: 'success',
            title: 'Download complete',
            message: aboutTarget(target, result.path ?? fileName),
            action: client.revealInFinder && result.path ? {
              label: 'Show in Finder',
              handler: () => { client.revealInFinder!(result.path!).catch(console.error) },
            } : undefined,
            createdAt: Date.now(),
            dismissed: false,
          })
        } else {
          // Web (stream-saver or blob): browser handled the save dialog
          notifyResult('success', 'Download complete', aboutTarget(target, `Downloaded ${fileName}`))
        }
      }

      // Return path for Wails (used by downloadSelected summary), fileName for web
      return { kind: 'saved', path: result.path ?? fileName }
    } catch (e) {
      const stalled = fileAbort.signal.reason === ('stalled' satisfies AbortReason)
      if (isTransferCancelled(e) && !stalled) {
        if (!silent) notifyResult('warning', 'Download cancelled', aboutTarget(target, `${fileName} was not saved`))
        return { kind: 'cancelled' }
      }
      const message = isTransferCancelled(e)
        ? `Download stalled: no data received for ${STALL_TIMEOUT_MS / 1000} s`
        : e instanceof Error ? e.message : 'Download failed'
      if (isCurrent(target)) error.value = message
      if (!silent) notifyResult('error', 'Download failed', aboutTarget(target, message))
      return { kind: 'failed' }
    } finally {
      clearTimeout(stallTimer)
      batchSignal.removeEventListener('abort', onBatchAbort)
      if (isCurrent(target)) {
        activeOperation.value = null
        downloadProgress.value = null
      }
    }
  }

  /**
   * Download all selected files sequentially with 200ms delay.
   * Shows summary notification at the end; stops between files when the
   * target changed or Cancel was pressed (see header).
   */
  async function downloadSelected() {
    const target = captureTarget()
    if (!target) return
    const fileNames = Array.from(selectedFiles.value)
    if (fileNames.length === 0) return
    // Sizes of the listing the files were selected in: the modal closes between
    // files, and a directory opened meanwhile has a listing of its own.
    const sizes = new Map(fileNames.map(name => [name, sizeOf(name)]))

    const transfer = beginTransfer(target)
    try {
      await downloadBatch(target, fileNames, sizes, transfer.signal)
    } finally {
      endTransfer(transfer)
    }
  }

  async function downloadBatch(
    target: OperationTarget,
    fileNames: string[],
    sizes: Map<string, number>,
    signal: AbortSignal,
  ) {
    // Single file: use normal download with notification
    if (fileNames.length === 1) {
      await downloadOne(target, fileNames[0], sizes.get(fileNames[0]) ?? 0, signal)
      return
    }

    // Multiple files: sequential download with delay, summary at end
    const results: { success: string[]; failed: string[] } = { success: [], failed: [] }

    for (let i = 0; i < fileNames.length; i++) {
      if (!isCurrent(target) || signal.aborted) break
      const fileName = fileNames[i]
      const outcome = await downloadOne(target, fileName, sizes.get(fileName) ?? 0, signal, true)

      if (outcome.kind === 'cancelled') break
      if (outcome.kind === 'saved') {
        results.success.push(outcome.path)
      } else {
        results.failed.push(fileName)
      }

      // 200ms delay between downloads (except after last)
      if (i < fileNames.length - 1) {
        await new Promise(resolve => setTimeout(resolve, 200))
      }
    }

    const finished = results.success.length + results.failed.length
    if (finished < fileNames.length && signal.aborted) {
      const failed = results.failed.length > 0 ? `, ${results.failed.length} failed` : ''
      notifyResult(
        'warning',
        'Download cancelled',
        aboutTarget(target, `Downloaded ${results.success.length} of ${fileNames.length} files${failed}. ` +
          'The rest were not downloaded.'),
      )
      return
    }

    if (finished < fileNames.length) {
      const failed = results.failed.length > 0 ? `, ${results.failed.length} failed` : ''
      notifyResult(
        'warning',
        'Download stopped',
        `Downloaded ${results.success.length} of ${fileNames.length} files from ${describeTarget(target)}${failed}. ` +
          'The rest were not started: the file browser left that container.',
      )
      return
    }

    // Summary notification
    const downloadsPath = results.success.length > 0
      ? results.success[0].substring(0, results.success[0].lastIndexOf('/'))
      : null

    if (results.failed.length === 0) {
      notify.addNotification({
        id: crypto.randomUUID(),
        type: 'success',
        title: 'Download complete',
        message: aboutTarget(target, `Downloaded ${results.success.length} files`),
        action: downloadsPath && client.revealInFinder ? {
          label: 'Open Downloads',
          handler: () => {
            // Open folder (not specific file) for bulk download
            client.revealInFinder!(results.success[0]).catch(console.error)
          },
        } : undefined,
        createdAt: Date.now(),
        dismissed: false,
      })
    } else if (results.success.length === 0) {
      notifyResult('error', 'Download failed', aboutTarget(target, `Failed to download ${results.failed.length} files`))
    } else {
      notify.addNotification({
        id: crypto.randomUUID(),
        type: 'warning',
        title: 'Download partial',
        message: aboutTarget(target, `Downloaded ${results.success.length}/${fileNames.length} files`),
        action: downloadsPath && client.revealInFinder ? {
          label: 'Open Downloads',
          handler: () => {
            client.revealInFinder!(results.success[0]).catch(console.error)
          },
        } : undefined,
        createdAt: Date.now(),
        dismissed: false,
      })
    }
  }

  /**
   * The listing after a cancelled upload, not awaited: the modal closes at
   * once, and a pod that hung the upload may hang the listing too (refresh
   * has its own loading state and drops a late answer).
   */
  function refreshAfterCancel(target: OperationTarget) {
    if (isCurrent(target)) void refresh()
  }

  /**
   * Upload `items` one by one to `target`, then refresh the listing if the
   * target is still shown. Stops between files when the target changed;
   * Cancel aborts the file in flight too.
   */
  async function runUploadBatch(target: OperationTarget, items: UploadItem[]) {
    if (isCurrent(target)) activeOperation.value = 'upload'
    const transfer = beginTransfer(target)
    let uploaded = 0

    try {
      for (const item of items) {
        if (!isCurrent(target) || transfer.signal.aborted) break
        if (item.initialProgress) uploadProgress.value = item.initialProgress
        await item.send((progress) => {
          if (isCurrent(target)) uploadProgress.value = progress
        }, transfer.signal)
        uploaded++
      }

      if (uploaded < items.length && transfer.signal.aborted) {
        // Between files: nothing was in flight
        notifyResult('warning', 'Upload cancelled', aboutTarget(target,
          `Uploaded ${uploaded} of ${items.length} file(s). The rest were not sent.`))
        refreshAfterCancel(target)
        return
      }

      if (uploaded < items.length) {
        notifyResult(
          'warning',
          'Upload stopped',
          `Uploaded ${uploaded} of ${items.length} file(s) to ${describeTarget(target)}. ` +
            'The rest were not sent: the file browser left that container.',
        )
        return
      }

      notifyResult('success', 'Upload complete', aboutTarget(target, `Uploaded ${items.length} file(s)`))

      if (isCurrent(target)) await refresh()
    } catch (e) {
      if (isTransferCancelled(e)) {
        // The file in flight stopped part-way: what reached the container stays there
        notifyResult('warning', 'Upload cancelled', aboutTarget(target,
          `Uploaded ${uploaded} of ${items.length} file(s). ` +
            'The file being sent may be left incomplete in the container.'))
        refreshAfterCancel(target)
        return
      }
      const message = e instanceof Error ? e.message : 'Upload failed'
      if (isCurrent(target)) error.value = message
      notifyResult('error', 'Upload failed', aboutTarget(target, message))
    } finally {
      endTransfer(transfer)
      if (isCurrent(target)) {
        activeOperation.value = null
        uploadProgress.value = null
      }
    }
  }

  /**
   * Upload files to current directory.
   */
  async function uploadFiles(fileList: FileList) {
    const target = captureTarget()
    if (!target) return

    await runUploadBatch(target, Array.from(fileList).map((file): UploadItem => ({
      initialProgress: {
        fileName: file.name,
        bytesUploaded: 0,
        totalBytes: file.size,
        chunksUploaded: 0,
        totalChunks: Math.ceil(file.size / (32 * 1024)),
        isComplete: false,
      },
      send: (onProgress, signal) =>
        client.uploadFile?.(target.ctx, joinPath(target.dir, file.name), file, onProgress, signal),
    })))
  }

  /**
   * Upload files via native OS dialog (Wails only).
   * Opens native file picker, gets paths, uploads via local path fast-path.
   * No JS file reading — Scout reads files directly from disk. The target is
   * taken before the dialog opens: if the view moved on meanwhile, nothing is
   * sent and the batch reports 0 of N.
   */
  async function uploadFilesFromDisk() {
    const target = captureTarget()
    const uploadFileByPath = client.uploadFileByPath
    if (!target || !uploadFileByPath || !client.selectFilesForUpload) return

    // Open native file dialog via adapter (Wails runtime).
    // Wrapped in try/catch: dialog can reject on OS permission error.
    // Empty array = user cancelled — silently return.
    let paths: string[]
    try {
      paths = await client.selectFilesForUpload()
    } catch {
      return // Dialog error (OS permission denied, etc.) — silently ignore
    }
    if (!paths || paths.length === 0) return

    await runUploadBatch(target, paths.map((localPath): UploadItem => {
      // Extract fileName from path (cross-platform)
      const fileName = localPath.split(/[/\\]/).pop() || 'file'
      // No initial progress here — uploadFileByPath sets its own
      // isFinalizing state via onProgress callback before the RPC call.
      return {
        send: (onProgress, signal) =>
          uploadFileByPath(localPath, target.ctx, joinPath(target.dir, fileName), onProgress, signal),
      }
    }))
  }

  /**
   * Delete selected files.
   */
  async function deleteSelected() {
    const target = captureTarget()
    if (!target || selectedFiles.value.size === 0) return

    // Construct full paths for selected files
    const paths = Array.from(selectedFiles.value).map(name => joinPath(target.dir, name))

    activeOperation.value = 'delete'

    try {
      await client.deleteFiles?.(target.ctx, paths)

      notifyResult('success', 'Delete complete', aboutTarget(target, `Deleted ${paths.length} file(s)`))

      // Refresh file list
      if (isCurrent(target)) await refresh()
    } catch (e) {
      const message = e instanceof Error ? e.message : 'Delete failed'
      if (isCurrent(target)) error.value = message
      notifyResult('error', 'Delete failed', aboutTarget(target, message))
    } finally {
      if (isCurrent(target)) activeOperation.value = null
    }
  }

  /**
   * Reset store state. Called on component unmount; an operation still in
   * flight keeps its own target and no longer touches the state.
   */
  function reset() {
    epoch++
    context.value = null
    clearTargetState()
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Public API
  // ─────────────────────────────────────────────────────────────────────────

  return {
    // State (exposed directly - standard vorp pattern)
    context,
    currentPath,
    files,
    isLoading,
    error,
    selectedFiles,
    activeOperation,
    downloadProgress,
    uploadProgress,
    cancelling,

    // Getters
    selectedCount,
    canDownload,
    canDelete,
    hasNativeUpload,

    // Actions
    setContext,
    open,
    navigateTo,
    navigateUp,
    refresh,
    toggleSelection,
    toggleSelectAll,
    clearSelection,
    downloadFile,
    downloadSelected,
    uploadFiles,
    uploadFilesFromDisk,
    deleteSelected,
    cancelOperation,
    reset,
  }
})
