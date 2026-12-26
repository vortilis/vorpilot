/**
 * Action Dialogs Store
 *
 * Manages state for action confirmation dialogs:
 * - Generic confirmation (yes/no)
 * - Custom dialogs (drain options, scale replicas, etc.)
 * - Progress dialogs (drain progress, bulk operations)
 * - Notices: one-button dialogs queued after an operation (the API server's
 *   warnings of an apply). Shown one at a time, never over a confirmation, a
 *   custom dialog or a dialog that holds them (holdNotices); a route change
 *   leaves the queue alone, a cluster leaving the catalog drops its notices.
 *   Modal and not kept in the notification history: they carry server text.
 *
 * Usage:
 *   const store = useActionDialogsStore()
 *   const confirmed = await store.confirm({ title: 'Delete?', ... })
 *   const options = await store.showCustomDialog<DrainOptions>('action.drain', { node })
 */
import { defineStore } from 'pinia'
import { ref, computed, shallowRef, readonly } from 'vue'
import type { ResourceRef } from '@/composables/keyboard/types'
import type { DeployPreviewView } from '@/lib/deployPreview'

// ─────────────────────────────────────────────────────────────────────────────
// Types
// ─────────────────────────────────────────────────────────────────────────────

/** Result of confirmation dialog */
export type ConfirmResult = 'confirm' | 'cancel' | 'secondary'

/** Result of confirmation dialog with checkbox state */
export interface ConfirmWithCheckboxResult {
  result: ConfirmResult
  checkboxValue: boolean
}

/** Options for generic confirmation dialog */
export interface ConfirmOptions {
  title: string
  message: string
  resourceNames: string[]
  /** Lines shown under the resource list and not counted as resources (dry-run deferrals) */
  notes?: string[]
  confirmLabel?: string
  danger?: boolean
  warning?: boolean
  /** Optional secondary action button (e.g., "Deploy Anyway") */
  secondaryLabel?: string
  /** Whether secondary action is destructive (red styling) */
  secondaryDanger?: boolean
  /** Wide mode for long error messages (validation errors, etc.) */
  wide?: boolean
  /**
   * Which button Enter key triggers in ConfirmDialog.
   * 'confirm' = primary action (default)
   * 'secondary' = secondary action (e.g. Deploy Anyway after validation errors)
   */
  enterAction?: 'confirm' | 'secondary'
  /**
   * The same operation as kubectl commands (lib/kubectlEquivalent.ts), shown
   * with a copy button; absent where kubectl has no single equivalent.
   */
  kubectlCommands?: string[]
  /**
   * The API server's warnings of a dry-run, as display lines
   * (lib/applyWarnings.ts groupWarnings). Named so, not `warnings`: `warning`
   * above is the dialog's styling.
   */
  clusterWarnings?: string[]
  /** What a deploy removes, leaves and what the cluster changes (lib/deployPreview.ts) */
  deployPreview?: DeployPreviewView
  /** Optional checkbox configuration */
  checkbox?: {
    /** Checkbox label text */
    label: string
    /** Default checked state (default: false) */
    defaultChecked?: boolean
    /** Unique id for checkbox (for label association) */
    id?: string
  }
}

/** A notice to queue: what an operation already did tells the user afterwards */
export interface NoticeOptions {
  /** The cluster it is about: the notice goes when the cluster leaves the catalog */
  clusterId: string
  title: string
  /** Names the cluster: the notice may open on another page */
  message: string
  /** The API server's warnings, as display lines */
  clusterWarnings?: string[]
}

/** A queued notice */
export interface Notice extends NoticeOptions {
  id: number
}

/** State for custom dialogs (drain, scale, etc.) */
export interface CustomDialogState<T = unknown> {
  open: boolean
  context: T
}

/** Status of one row of a bulk progress list */
export type ProgressItemStatus = 'pending' | 'in_progress' | 'done' | 'error' | 'cancelled'

/** Item in progress list */
export interface ProgressItem {
  /**
   * What updates find the row by. For a resource it is progressKeyOf (kind,
   * namespace and name): a name alone collides across namespaces and kinds.
   * A row started from a bare string (a node, a display name) keys by it.
   */
  key: string
  name: string
  /** Shown with the name when the rows span more than one namespace */
  namespace?: string
  status: ProgressItemStatus
  message?: string
}

/** A row to start a bulk progress list with; a string is its own key and name */
export type ProgressEntry = string | { key: string; name: string; namespace?: string }

/** How a bulk operation ended, for the rows it left without a result */
export type BulkOutcome =
  | { kind: 'completed' }
  | { kind: 'cancelled' }
  | { kind: 'failed'; message: string }

/** State for progress dialogs */
export interface ProgressState {
  open: boolean
  title: string
  current: number
  total: number
  items?: ProgressItem[]
  errorMessage?: string
  /** Stops the running operation; absent when it cannot be stopped */
  cancel?: () => void
  /** Cancel was asked for and the operation has not ended yet */
  cancelling?: boolean
  /** When the bulk operation started (Date.now()), for its remaining-time estimate */
  startedAt?: number
}

/** A row's key for a resource: kind, namespace and name (see ProgressItem.key) */
export function progressKeyOf(ref: { resourceType: string; namespace?: string; name: string }): string {
  return `${ref.resourceType}/${ref.namespace ?? ''}/${ref.name}`
}

/** A resource's row: its key, name and namespace */
export function progressEntryOf(ref: { resourceType: string; namespace?: string; name: string }): ProgressEntry {
  return { key: progressKeyOf(ref), name: ref.name, namespace: ref.namespace || undefined }
}

/** Messages of rows a cancelled operation left without a result */
export const NOT_STARTED_MESSAGE = 'Not started'
export const CANCELLED_IN_FLIGHT_MESSAGE = 'Cancelled while in progress; the change may have been applied'
/** Message of a row a completed operation never reported */
export const NO_RESULT_MESSAGE = 'No result reported'

function isTerminal(status: ProgressItemStatus): boolean {
  return status === 'done' || status === 'error' || status === 'cancelled'
}

/** The rows of items after the operation ended as outcome; rows with a result keep it */
export function settleProgressItems(items: ProgressItem[], outcome: BulkOutcome): ProgressItem[] {
  return items.map((item) => {
    if (isTerminal(item.status)) return item
    switch (outcome.kind) {
      case 'cancelled':
        return {
          ...item,
          status: 'cancelled',
          message: item.status === 'in_progress' ? CANCELLED_IN_FLIGHT_MESSAGE : NOT_STARTED_MESSAGE,
        }
      case 'failed':
        return { ...item, status: 'error', message: outcome.message }
      case 'completed':
        return { ...item, status: 'error', message: NO_RESULT_MESSAGE }
    }
  })
}

/** Context for drain dialog */
export interface DrainDialogContext {
  node: ResourceRef
}

// ─────────────────────────────────────────────────────────────────────────────
// Store
// ─────────────────────────────────────────────────────────────────────────────

export const useActionDialogsStore = defineStore('actionDialogs', () => {
  // ─────────────────────────────────────────────────────────────────────────
  // Generic Confirmation Dialog
  // ─────────────────────────────────────────────────────────────────────────

  const confirmState = ref<ConfirmOptions | null>(null)
  const confirmResolver = shallowRef<((result: ConfirmResult) => void) | null>(null)
  /** Current checkbox state, bound via ActionDialogs.vue to ConfirmDialog checkbox */
  const checkboxState = ref(false)

  const isConfirmOpen = computed(() => confirmState.value !== null)

  /**
   * Show confirmation dialog and wait for result.
   * Returns 'confirm' | 'cancel' | 'secondary'.
   */
  async function confirm(opts: ConfirmOptions): Promise<ConfirmResult> {
    // If already open, reject previous
    if (confirmResolver.value) {
      confirmResolver.value('cancel')
    }

    confirmState.value = opts
    // Reset checkbox to default value from options
    checkboxState.value = opts.checkbox?.defaultChecked ?? false

    return new Promise<ConfirmResult>((resolve) => {
      confirmResolver.value = resolve
    })
  }

  /**
   * Show confirmation dialog with checkbox and wait for result.
   * Returns both the button pressed and checkbox state.
   *
   * Safety: checkboxState is captured after the promise resolves.
   * This is safe because:
   * 1. Only one ConfirmDialog can be open at a time (confirm() cancels previous).
   * 2. checkboxState is reset at the start of each confirm() call.
   * 3. resolveConfirm() nulls confirmState but does NOT touch checkboxState.
   */
  async function confirmWithCheckbox(opts: ConfirmOptions): Promise<ConfirmWithCheckboxResult> {
    const buttonResult = await confirm(opts)
    return {
      result: buttonResult,
      checkboxValue: checkboxState.value,
    }
  }

  /** Update checkbox state (called by ActionDialogs.vue on ConfirmDialog checkbox change) */
  function setCheckboxState(value: boolean): void {
    checkboxState.value = value
  }

  /**
   * Resolve confirmation dialog.
   * Called by ConfirmDialog component.
   */
  function resolveConfirm(result: ConfirmResult): void {
    if (confirmResolver.value) {
      confirmResolver.value(result)
      confirmResolver.value = null
    }
    confirmState.value = null
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Custom Dialogs Registry
  // ─────────────────────────────────────────────────────────────────────────

  const customDialogs = ref<Map<string, CustomDialogState>>(new Map())
  const customResolvers = shallowRef<Map<string, (result: unknown) => void>>(
    new Map()
  )

  /**
   * Show custom dialog and wait for result.
   * Returns result or null if cancelled.
   *
   * @example
   * const options = await store.showCustomDialog<DrainOptions>('action.drain', { node })
   */
  async function showCustomDialog<T>(
    actionId: string,
    context: unknown
  ): Promise<T | null> {
    // If already open, reject previous
    if (customResolvers.value.has(actionId)) {
      customResolvers.value.get(actionId)!(null)
    }

    customDialogs.value.set(actionId, { open: true, context })

    return new Promise<T | null>((resolve) => {
      customResolvers.value.set(actionId, resolve as (r: unknown) => void)
    })
  }

  /**
   * Resolve custom dialog with result.
   * Called by dialog component on confirm.
   */
  function resolveCustomDialog(actionId: string, result: unknown): void {
    const resolver = customResolvers.value.get(actionId)
    if (resolver) {
      resolver(result)
      customResolvers.value.delete(actionId)
    }
    customDialogs.value.delete(actionId)
  }

  /**
   * Close custom dialog without result (cancel).
   */
  function closeCustomDialog(actionId: string): void {
    resolveCustomDialog(actionId, null)
  }

  /**
   * Get current state of custom dialog.
   */
  function getCustomDialog<T = unknown>(
    actionId: string
  ): CustomDialogState<T> | undefined {
    return customDialogs.value.get(actionId) as
      | CustomDialogState<T>
      | undefined
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Notices
  // ─────────────────────────────────────────────────────────────────────────

  const notices = ref<Notice[]>([])
  let nextNoticeId = 1
  /** Dialogs outside this store that a notice must not cover (drain close, a YAML conflict) */
  const noticeHolds = ref(0)
  /** Bumped by reset(): releases of holds taken before it do nothing. */
  let holdEpoch = 0

  /**
   * Queue a notice; it opens once nothing it would cover is open. Fire and
   * forget: the caller has nothing to wait for, and a notice outlives the
   * page that queued it. Call it only with something to say.
   */
  function notice(opts: NoticeOptions): void {
    notices.value.push({
      ...opts,
      clusterWarnings: opts.clusterWarnings ? [...opts.clusterWarnings] : undefined,
      id: nextNoticeId++,
    })
  }

  /** Close one notice; a second call (or an unknown id) does nothing */
  function dismissNotice(id: number): void {
    const index = notices.value.findIndex((n) => n.id === id)
    if (index >= 0) notices.value.splice(index, 1)
  }

  /** Drop the notices about a cluster (it left the catalog) */
  function dismissNotices(clusterId: string): void {
    notices.value = notices.value.filter((n) => n.clusterId !== clusterId)
  }

  /**
   * Keep notices closed while a dialog outside this store is open. Returns
   * the release; calling it again does nothing.
   */
  function holdNotices(): () => void {
    noticeHolds.value++
    let released = false
    const epoch = holdEpoch
    return () => {
      // A reset() since cleared every hold: this one is gone already.
      if (released || epoch !== holdEpoch) return
      released = true
      noticeHolds.value--
    }
  }

  /**
   * The notice to show: the head of the queue, while no confirmation, custom
   * dialog or hold is open. A confirmation opened over a shown notice hides it
   * until it closes. Progress dialogs do not hold it back: they stay open for
   * the whole operation, and the notice is about a step already done.
   */
  const visibleNotice = computed<Notice | null>(() => {
    if (confirmState.value !== null || customDialogs.value.size > 0 || noticeHolds.value > 0) return null
    return notices.value[0] ?? null
  })

  // ─────────────────────────────────────────────────────────────────────────
  // Progress Dialogs
  // ─────────────────────────────────────────────────────────────────────────

  const progressDialogs = ref<Map<string, ProgressState>>(new Map())

  /**
   * Show progress dialog.
   */
  function showProgress(
    id: string,
    initial: Omit<ProgressState, 'open'>
  ): void {
    progressDialogs.value.set(id, { ...initial, open: true })
  }

  /**
   * Update progress dialog state.
   */
  function updateProgress(id: string, update: Partial<ProgressState>): void {
    const current = progressDialogs.value.get(id)
    if (current) {
      progressDialogs.value.set(id, { ...current, ...update })
    }
  }

  /**
   * Close progress dialog.
   */
  function closeProgress(id: string): void {
    progressDialogs.value.delete(id)
  }

  /**
   * Get progress dialog state.
   */
  function getProgress(id: string): ProgressState | undefined {
    return progressDialogs.value.get(id)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Drain-specific helpers
  // ─────────────────────────────────────────────────────────────────────────

  /** Get drain dialog context */
  function getDrainContext(): DrainDialogContext | null {
    const state = getCustomDialog<DrainDialogContext>('action.drain')
    return state?.context ?? null
  }

  /** Check if drain progress is shown */
  const isDrainProgressOpen = computed(() =>
    progressDialogs.value.has('drain')
  )

  // ─────────────────────────────────────────────────────────────────────────
  // Bulk Operation helpers
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Start a bulk operation's progress list. cancel, when given, stops the
   * operation: Cancel then waits for it to end (cancelBulkProgress) instead
   * of closing the dialog.
   */
  function startBulkProgress(
    id: string,
    title: string,
    entries: ProgressEntry[],
    cancel?: () => void
  ): void {
    const items: ProgressItem[] = entries.map((entry) =>
      typeof entry === 'string'
        ? { key: entry, name: entry, status: 'pending' as const }
        : { ...entry, status: 'pending' as const }
    )
    showProgress(id, { title, current: 0, total: entries.length, items, cancel, startedAt: Date.now() })
  }

  /** Update one row of a bulk progress list, found by its key (ProgressItem.key) */
  function updateBulkNodeStatus(
    id: string,
    key: string,
    status: ProgressItemStatus,
    message?: string
  ): void {
    const state = progressDialogs.value.get(id)
    if (!state?.items) return
    const index = state.items.findIndex((item) => item.key === key)
    if (index < 0) return
    const previous = state.items[index]
    // A row with a result keeps it: a late update of a stream that was
    // cancelled must not turn a cancelled row back into in progress.
    if (isTerminal(previous.status) && !isTerminal(status)) return

    const items = state.items.slice()
    items[index] = { ...previous, status, message }
    const current = state.current + (isTerminal(status) ? 1 : 0) - (isTerminal(previous.status) ? 1 : 0)
    progressDialogs.value.set(id, { ...state, items, current })
  }

  /**
   * Ask the operation of a bulk progress list to stop. Returns false when it
   * cannot be stopped (no cancel was given), so the caller just closes.
   */
  function cancelBulkProgress(id: string): boolean {
    const state = progressDialogs.value.get(id)
    if (!state?.cancel) return false
    if (!state.cancelling) {
      progressDialogs.value.set(id, { ...state, cancelling: true })
      state.cancel()
    }
    return true
  }

  /** Close the rows the operation left without a result (settleProgressItems) */
  function finishBulkProgress(id: string, outcome: BulkOutcome): void {
    const state = progressDialogs.value.get(id)
    if (!state?.items) return
    const items = settleProgressItems(state.items, outcome)
    progressDialogs.value.set(id, {
      ...state,
      items,
      current: items.length,
      cancel: undefined,
      cancelling: false,
    })
  }

  /** Get bulk progress state */
  function getBulkProgress(id: string): ProgressState | undefined {
    return progressDialogs.value.get(id)
  }

  /** Check if bulk progress is shown */
  const isBulkProgressOpen = computed(() =>
    progressDialogs.value.has('bulk')
  )

  // ─────────────────────────────────────────────────────────────────────────
  // Dialog Stack (for keyboard layer priority)
  // ─────────────────────────────────────────────────────────────────────────

  /** Stack of open dialog IDs for depth calculation */
  const dialogStack = ref<string[]>([])

  /**
   * Push dialog to stack when opened.
   * Returns the depth (position in stack).
   */
  function pushDialog(id: string): number {
    dialogStack.value.push(id)
    return dialogStack.value.length - 1
  }

  /**
   * Pop dialog from stack when closed.
   */
  function popDialog(id: string): void {
    const index = dialogStack.value.indexOf(id)
    if (index !== -1) {
      dialogStack.value.splice(index, 1)
    }
  }

  /**
   * Get dialog depth (position in stack).
   * Returns 0 if not found (safety for priority calculation).
   */
  function getDialogDepth(id: string): number {
    const index = dialogStack.value.indexOf(id)
    return index === -1 ? 0 : index
  }

  /**
   * Cancel the open confirmation and every open custom dialog (drain, scale,
   * port-forward…) as if the user pressed Cancel. Used when the cluster they
   * act on leaves the catalog. Progress dialogs stay: they report an
   * operation already sent to Scout. The dialog stack is left to the dialogs,
   * which pop themselves when they close.
   */
  function dismissActionDialogs(): void {
    if (confirmResolver.value) resolveConfirm('cancel')
    else confirmState.value = null
    for (const actionId of [...customDialogs.value.keys()]) closeCustomDialog(actionId)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Reset (for testing or route changes)
  // ─────────────────────────────────────────────────────────────────────────

  function reset(): void {
    // Reject all pending dialogs
    if (confirmResolver.value) {
      confirmResolver.value('cancel')
      confirmResolver.value = null
    }
    confirmState.value = null
    checkboxState.value = false

    for (const resolver of customResolvers.value.values()) {
      resolver(null)
    }
    customDialogs.value.clear()
    customResolvers.value.clear()

    progressDialogs.value.clear()
    dialogStack.value = []

    notices.value = []
    noticeHolds.value = 0
    holdEpoch++
  }

  return {
    // Generic confirmation
    confirmState: readonly(confirmState),
    isConfirmOpen,
    confirm,
    confirmWithCheckbox,
    resolveConfirm,
    checkboxState: readonly(checkboxState),
    setCheckboxState,

    // Custom dialogs
    customDialogs: readonly(customDialogs),
    showCustomDialog,
    resolveCustomDialog,
    closeCustomDialog,
    getCustomDialog,
    dismissActionDialogs,

    // Notices
    notices: readonly(notices),
    notice,
    dismissNotice,
    dismissNotices,
    holdNotices,
    visibleNotice,

    // Progress dialogs
    progressDialogs: readonly(progressDialogs),
    showProgress,
    updateProgress,
    closeProgress,
    getProgress,

    // Drain helpers
    getDrainContext,
    isDrainProgressOpen,

    // Bulk operation helpers
    startBulkProgress,
    updateBulkNodeStatus,
    cancelBulkProgress,
    finishBulkProgress,
    getBulkProgress,
    isBulkProgressOpen,

    // Dialog stack (for keyboard layer priority)
    dialogStack: readonly(dialogStack),
    pushDialog,
    popDialog,
    getDialogDepth,

    // Utility
    reset,
  }
})
