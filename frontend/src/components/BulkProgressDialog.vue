<script lang="ts" setup>
/**
 * BulkProgressDialog - Progress dialog for bulk operations
 *
 * Shows real-time progress of bulk operations (nodes, CronJobs, etc.):
 * - List of items with status (pending/in progress/done/error/cancelled),
 *   each with its namespace when the list spans more than one
 * - Progress bar, counts and, once the pace is known, the time left
 * - On a long list, the rows follow the first one still running until the
 *   user scrolls them
 * - Cancel/Close button
 *
 * Cancel only emits `cancel`: the parent stops the operation and the dialog
 * stays to show what was done, or closes it when the operation cannot be
 * stopped. While it runs, the close button is Cancel and a click outside the
 * dialog is ignored, so the operation never stops unseen.
 *
 * Usage:
 * ```vue
 * <BulkProgressDialog
 *   v-model:open="showDialog"
 *   title="Suspending CronJobs"
 *   :items="itemStatuses"
 *   :cancelling="cancelling"
 *   @close="handleClose"
 *   @cancel="handleCancel"
 * />
 * ```
 */
import { computed, nextTick, ref, watch, useId, onUnmounted, type ComponentPublicInstance } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Ban, Check, Circle, Loader2, XCircle } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore, type ProgressItem } from '@/stores/actionDialogsStore'
import { useTimeout } from '@/composables/useTimeout'
import { estimateRemainingMs, formatRemaining } from '@/lib/bulkProgressEta'

export type ItemProgress = ProgressItem

const props = defineProps<{
  /** Whether dialog is open (v-model) */
  open: boolean
  /** Dialog title (e.g., "Suspending CronJobs") */
  title: string
  /** Item statuses */
  items: ItemProgress[]
  /** Cancel was asked for and the operation is stopping */
  cancelling?: boolean
  /** When the operation started (Date.now()), for the remaining-time estimate */
  startedAt?: number
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  close: []
  cancel: []
}>()

// Close button ref for auto-focus on complete
const closeButtonRef = ref<ComponentPublicInstance | null>(null)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Progress stats, in one pass over the rows (a list may hold a thousand),
// with the first row still without a result: the list follows it.
const stats = computed(() => {
  let done = 0
  let error = 0
  let cancelled = 0
  let firstActive = -1
  props.items.forEach((n, i) => {
    if (n.status === 'done') done++
    else if (n.status === 'error') error++
    else if (n.status === 'cancelled') cancelled++
    else if (firstActive < 0) firstActive = i
  })
  return { done, error, cancelled, firstActive }
})
const doneCount = computed(() => stats.value.done)
const errorCount = computed(() => stats.value.error)
const cancelledCount = computed(() => stats.value.cancelled)
const totalCount = computed(() => props.items.length)
const finishedCount = computed(() => doneCount.value + errorCount.value + cancelledCount.value)
const progressPercent = computed(() => {
  if (totalCount.value === 0) return 0
  return Math.round((finishedCount.value / totalCount.value) * 100)
})

// A row's namespace is shown only when the rows span more than one: within a
// single namespace it would repeat on every line.
const showNamespace = computed(() =>
  new Set(props.items.map((n) => n.namespace ?? '')).size > 1
)

// Whether operation is complete
const isComplete = computed(() => stats.value.firstActive < 0)

// Whether operation is in progress
const isInProgress = computed(() => !isComplete.value)

// The clock of the remaining-time estimate: ticks once a second while the
// operation runs, so the estimate moves even between two results.
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | null = null
function stopClock(): void {
  if (clock) clearInterval(clock)
  clock = null
}
watch(isInProgress, (running) => {
  stopClock()
  if (running) {
    now.value = Date.now()
    clock = setInterval(() => { now.value = Date.now() }, 1000)
  }
}, { immediate: true })
onUnmounted(stopClock)

const remainingText = computed(() => {
  if (props.startedAt === undefined || props.cancelling) return ''
  const ms = estimateRemainingMs(props.startedAt, now.value, finishedCount.value, totalCount.value)
  return ms === null ? '' : formatRemaining(ms)
})

// The list follows the first row still running, as the operation moves down
// a long list, until the user scrolls it.
const listRef = ref<HTMLElement | null>(null)
const following = ref(true)
function stopFollowing(): void {
  following.value = false
}
watch(() => stats.value.firstActive, async (index) => {
  if (!following.value || index < 0) return
  await nextTick()
  const list = listRef.value
  const row = list?.children[index] as HTMLElement | undefined
  if (!list || !row) return
  const top = row.offsetTop
  if (top < list.scrollTop || top + row.offsetHeight > list.scrollTop + list.clientHeight) {
    list.scrollTop = Math.max(0, top - list.clientHeight / 3)
  }
})

function plural(count: number, word: string): string {
  return `${count} ${word}${count === 1 ? '' : 's'}`
}

// Status text
const statusText = computed(() => {
  if (isComplete.value) {
    if (cancelledCount.value > 0) {
      const parts = [`${doneCount.value} done`]
      if (errorCount.value > 0) parts.push(plural(errorCount.value, 'error'))
      parts.push(`${cancelledCount.value} cancelled`)
      return `Cancelled: ${parts.join(', ')}`
    }
    if (errorCount.value > 0) {
      return `Completed with ${plural(errorCount.value, 'error')}`
    }
    return 'Completed successfully'
  }
  const processed = `${doneCount.value + errorCount.value} of ${totalCount.value} processed`
  if (props.cancelling) {
    return `Cancelling… ${processed}`
  }
  const parts = [processed]
  if (errorCount.value > 0) parts.push(`${errorCount.value} failed`)
  if (remainingText.value) parts.push(remainingText.value)
  return parts.join(' · ')
})

// Focus close button when complete
watch(isComplete, (complete) => {
  if (complete) {
    focusTimeout.set(() => {
      const el = closeButtonRef.value?.$el as HTMLElement | undefined
      el?.focus()
    }, 100)
  }
})

function handleClose() {
  emit('close')
  emit('update:open', false)
}

function handleCancel() {
  emit('cancel')
}

// While the operation runs, the close button (and the dialog's own Escape)
// is Cancel: the dialog stays to show what was done. Once it ended, closing
// closes. A parent whose operation cannot be stopped closes the dialog on
// cancel itself.
function handleOpenChange(open: boolean) {
  if (!open && isInProgress.value) {
    emit('cancel')
    return
  }
  if (!open) emit('close')
  emit('update:open', open)
}

// A click outside the dialog while the operation runs must not stop it
// unseen: it is ignored, Cancel and the close button stay.
function handleInteractOutside(event: Event) {
  if (isInProgress.value) event.preventDefault()
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `bulk-progress-${useId()}`

// Track in stack for depth calculation
watch(() => props.open, (open) => {
  if (open) {
    store.pushDialog(dialogId)
  } else {
    store.popDialog(dialogId)
  }
}, { immediate: true })

// Cleanup on unmount (if dialog still open)
onUnmounted(() => {
  store.popDialog(dialogId)
})

// Setup keyboard handling (always closable)
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => {
    if (isInProgress.value) {
      handleCancel()
    } else {
      handleClose()
    }
  },
  onConfirm: () => {
    handleClose()
  },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent
      ref="dialogRef"
      class="bulk-progress-dialog max-w-lg"
      @interact-outside="handleInteractOutside"
    >
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">
          <span v-if="isComplete && cancelledCount > 0" class="title--cancelled">
            <Ban class="size-5 shrink-0" />
            {{ title }} - Cancelled
          </span>
          <span v-else-if="isComplete && errorCount === 0" class="title--success">
            <Check class="size-5 shrink-0" />
            {{ title }} - Complete
          </span>
          <span v-else-if="isComplete && errorCount > 0" class="title--error">
            <XCircle class="size-5 shrink-0" />
            {{ title }} - Errors
          </span>
          <span v-else>
            {{ title }}
          </span>
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        {{ statusText }}
      </DialogDescription>

        <!-- Progress bar -->
        <div class="progress-section">
          <div class="progress-bar">
            <div class="progress-fill" :style="{ width: `${progressPercent}%` }" />
          </div>
        </div>

        <!-- Item list -->
        <div class="nodes-section">
          <div
            ref="listRef"
            class="nodes-list"
            @wheel.passive="stopFollowing"
            @touchmove.passive="stopFollowing"
            @pointerdown="stopFollowing"
          >
            <!-- v-memo: an update changes one row; the other rows of a long
                 list are not rendered again for it. -->
            <div
              v-for="item in items"
              :key="item.key"
              v-memo="[item.status, item.message, showNamespace]"
              :class="['node-item', `node-item--${item.status}`]"
            >
              <!-- Main row: icon + name -->
              <div class="node-row">
                <!-- Status icon -->
                <Check v-if="item.status === 'done'" class="node-icon node-icon--done" />
                <XCircle v-else-if="item.status === 'error'" class="node-icon node-icon--error" />
                <Ban v-else-if="item.status === 'cancelled'" class="node-icon node-icon--cancelled" />
                <Loader2 v-else-if="item.status === 'in_progress'" class="node-icon node-icon--progress" />
                <Circle v-else class="node-icon node-icon--pending" />

                <!-- Item name, with its namespace when the list spans several -->
                <code class="node-name">
                  <span v-if="showNamespace && item.namespace" class="node-namespace">{{ item.namespace }}/</span>{{ item.name }}
                </code>
              </div>

              <!-- Error message on separate line -->
              <span v-if="item.message" class="node-message">{{ item.message }}</span>
            </div>
          </div>
        </div>

      <DialogFooter>
        <!-- Complete: Close with Esc hint (Enter also closes, but Esc is primary) -->
        <Button
          v-if="isComplete"
          ref="closeButtonRef"
          tabindex="-1"
          @click="handleClose"
        >
          Close
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <!-- Active: Cancel with Esc hint -->
        <Button v-else variant="outline" tabindex="-1" :disabled="cancelling" @click="handleCancel">
          {{ cancelling ? 'Cancelling…' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.bulk-progress-dialog {
  overflow: hidden;
}

.title--success {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--status-success);
}

.title--error {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--destructive);
}

.title--cancelled {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--muted-foreground);
}

.progress-section {
  margin-top: 16px;
}

.progress-bar {
  height: 6px;
  background: var(--muted);
  border-radius: 3px;
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  background: var(--primary);
  border-radius: 3px;
  transition: width 0.3s ease;
}

.nodes-section {
  margin-top: 16px;
}

.nodes-list {
  /* The offsetParent of its rows, so the list can follow the running one */
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 200px;
  overflow-y: auto;
}

.node-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  background: var(--muted);
  border-radius: var(--radius);
  font-size: 0.875rem;
}

.node-item--error {
  background: oklch(from var(--destructive) l c h / 0.1);
}

.node-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.node-icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
}

.node-icon--done {
  color: var(--status-success);
}

.node-icon--error {
  color: var(--destructive);
}

.node-icon--progress {
  color: var(--primary);
  animation: spin 1s linear infinite;
}

.node-icon--pending,
.node-icon--cancelled {
  color: var(--muted-foreground);
}

.node-namespace {
  color: var(--muted-foreground);
}

/* A done or cancelled row's note ("already at 0"…) is not an error */
.node-item--done .node-message,
.node-item--cancelled .node-message {
  color: var(--muted-foreground);
}

.node-name {
  flex: 1;
  min-width: 0;
  overflow-wrap: break-word;
  word-break: break-all;
  background: transparent;
  padding: 0;
}

.node-message {
  font-size: 0.75rem;
  color: var(--destructive);
  padding-left: 24px; /* Align with name (icon width + gap) */
  word-break: break-word;
}

.spinner {
  width: 16px;
  height: 16px;
  margin-right: 8px;
  animation: spin 1s linear infinite;
}

@keyframes spin {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}
</style>
