<script lang="ts" setup>
/**
 * DrainProgressDialog - Progress modal for drain operation
 *
 * Shows real-time progress of node drain operation:
 * - Progress bar with pods evicted/total
 * - List of evicted and remaining pods
 * - Cancel button (if supported)
 * - Error display on failure
 *
 * When user tries to close during active drain, emits `requestClose` event.
 * Parent should show confirmation dialog before closing.
 *
 * TODO: Implement Background Operations Center
 * When closed during active operation, drain should continue in background
 * and be trackable via a global operations panel. This would allow:
 * - Multiple concurrent drain operations
 * - Navigation without losing progress visibility
 * - Centralized cancel/retry controls
 *
 * Usage:
 * ```vue
 * <DrainProgressDialog
 *   v-model:open="showDialog"
 *   :node-name="nodeName"
 *   :progress="drainProgress"
 *   @cancel="handleCancel"
 *   @requestClose="handleCloseRequest"
 * />
 * ```
 */
import { computed, useId, watch, ref, onUnmounted, type ComponentPublicInstance } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Check, Circle, Loader2, AlertCircle, XCircle } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import type { DrainProgress } from '@/composables/useNodeAction'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useTimeout } from '@/composables/useTimeout'

const props = defineProps<{
  /** Whether dialog is open (v-model) */
  open: boolean
  /** Name of node being drained */
  nodeName: string
  /** Current drain progress */
  progress: DrainProgress
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  cancel: []
  close: []
  /** Emitted when user tries to close during active drain */
  requestClose: []
}>()

// Close button ref for auto-focus on complete
const closeButtonRef = ref<ComponentPublicInstance | null>(null)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Progress percentage
const progressPercent = computed(() => {
  if (props.progress.podsToEvict === 0) return 0
  return Math.round(
    (props.progress.podsEvicted / props.progress.podsToEvict) * 100
  )
})

// Whether drain is complete (success or error)
const isComplete = computed(() =>
  ['completed', 'error'].includes(props.progress.status)
)

// Whether dialog can be closed
const canClose = computed(() => isComplete.value)

// Status text
const statusText = computed(() => {
  switch (props.progress.status) {
    case 'pending':
      return 'Preparing to drain...'
    case 'draining':
      return `Draining ${props.progress.podsEvicted}/${props.progress.podsToEvict} pods`
    case 'cancelling':
      return 'Cancelling drain...'
    case 'completed':
      return 'Drain completed'
    case 'error':
      return 'Drain failed'
    default:
      return ''
  }
})

// Focus close button when complete
watch(
  () => props.progress.status,
  (status) => {
    if (['completed', 'error'].includes(status)) {
      focusTimeout.set(() => {
        const el = closeButtonRef.value?.$el as HTMLElement | undefined
        el?.focus()
      }, 100)
    }
  }
)

function handleClose() {
  if (canClose.value) {
    emit('update:open', false)
  }
}

function handleCancel() {
  emit('cancel')
}

// Handle close attempts - emit requestClose for confirmation during active drain
function handleOpenChange(open: boolean) {
  if (!open && !canClose.value) {
    // User trying to close during active drain - request confirmation
    emit('requestClose')
    return
  }
  emit('update:open', open)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `drain-progress-${useId()}`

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

// Setup keyboard handling with state-dependent behavior
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => {
    if (canClose.value) {
      emit('close')
    } else {
      emit('requestClose')  // shows confirmation dialog
    }
  },
  onConfirm: () => {
    if (canClose.value) {
      emit('close')
    }
    // During active drain: Enter does nothing
  },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="drain-progress-dialog max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">
          <span v-if="progress.status === 'error'" class="title--error">
            <XCircle class="size-5 shrink-0" />
            Drain Failed
          </span>
          <span v-else-if="progress.status === 'completed'" class="title--success">
            <Check class="size-5 shrink-0" />
            Drain Completed
          </span>
          <span v-else>
            Draining Node
          </span>
        </DialogTitle>
      </DialogHeader>

      <!-- Node name badge -->
      <div class="node-badge">
        <code>{{ nodeName }}</code>
      </div>

      <DialogDescription class="pt-1">
        {{ statusText }}
      </DialogDescription>

      <!-- Progress bar -->
      <div v-if="progress.status !== 'pending'" class="progress-section">
        <div class="progress-bar">
          <div class="progress-fill" :style="{ width: `${progressPercent}%` }" />
        </div>
        <div class="progress-text">
          {{ progress.podsEvicted }}/{{ progress.podsToEvict }} pods evicted
        </div>
      </div>

      <!-- Spinner for pending -->
      <div v-if="progress.status === 'pending'" class="pending-spinner">
        <Loader2 class="spinner" />
      </div>

      <!-- Error message -->
      <div v-if="progress.status === 'error' && progress.errorMessage" class="error-section">
        <AlertCircle class="error-icon" />
        <span>{{ progress.errorMessage }}</span>
      </div>

      <!-- Pod lists -->
      <div
        v-if="progress.evictedPods.length > 0 || progress.remainingPods.length > 0"
        class="pods-section"
      >
        <!-- Evicted pods -->
        <div v-if="progress.evictedPods.length > 0" class="pod-list">
          <div class="pod-list-header">Evicted ({{ progress.evictedPods.length }})</div>
          <div class="pod-list-scroll">
            <div
              v-for="pod in progress.evictedPods"
              :key="pod"
              class="pod-item pod-item--evicted"
            >
              <Check class="pod-icon pod-icon--evicted" />
              <span class="pod-name">{{ pod }}</span>
            </div>
          </div>
        </div>

        <!-- Remaining pods -->
        <div v-if="progress.remainingPods.length > 0" class="pod-list">
          <div class="pod-list-header">Remaining ({{ progress.remainingPods.length }})</div>
          <div class="pod-list-scroll">
            <div
              v-for="pod in progress.remainingPods"
              :key="pod"
              class="pod-item pod-item--remaining"
            >
              <Circle class="pod-icon pod-icon--remaining" />
              <span class="pod-name">{{ pod }}</span>
            </div>
          </div>
        </div>
      </div>

      <DialogFooter>
        <!-- Active: Cancel with Esc hint -->
        <Button
          v-if="!isComplete"
          variant="outline"
          tabindex="-1"
          :disabled="progress.status === 'cancelling'"
          @click="handleCancel"
        >
          {{ progress.status === 'cancelling' ? 'Cancelling...' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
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
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.drain-progress-dialog {
  overflow: hidden;
}

.title--error {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--destructive);
}

.title--success {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--status-success);
}

.node-badge {
  margin-top: 4px;
}

.node-badge code {
  padding: 2px 8px;
  background: var(--muted);
  border-radius: var(--radius);
  font-size: 0.875rem;
  color: var(--foreground);
}

.progress-section {
  margin-top: 16px;
}

.progress-bar {
  height: 8px;
  background: var(--muted);
  border-radius: 4px;
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  background: var(--primary);
  border-radius: 4px;
  transition: width 0.3s ease;
}

.progress-text {
  margin-top: 8px;
  font-size: 0.875rem;
  color: var(--muted-foreground);
  text-align: center;
}

.pending-spinner {
  display: flex;
  justify-content: center;
  padding: 24px;
}

.spinner {
  width: 32px;
  height: 32px;
  color: var(--muted-foreground);
  animation: spin 1s linear infinite;
}

@keyframes spin {
  from {
    transform: rotate(0deg);
  }
  to {
    transform: rotate(360deg);
  }
}

.error-section {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin-top: 16px;
  padding: 12px;
  background: oklch(from var(--destructive) l c h / 0.1);
  border-radius: var(--radius);
  color: var(--destructive);
  font-size: 0.875rem;
}

.error-icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  margin-top: 2px;
}

.pods-section {
  display: flex;
  flex-direction: column;
  gap: 16px;
  margin-top: 16px;
  min-width: 0;
  overflow: hidden;
}

.pod-list {
  display: flex;
  flex-direction: column;
}

.pod-list-header {
  font-size: 0.75rem;
  font-weight: 500;
  color: var(--muted-foreground);
  text-transform: uppercase;
  letter-spacing: 0.05em;
  margin-bottom: 8px;
}

.pod-list-scroll {
  max-height: 120px;
  overflow-y: auto;
}

.pod-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 0;
  font-size: 0.875rem;
  min-width: 0;
}

.pod-icon {
  width: 14px;
  height: 14px;
  flex-shrink: 0;
}

.pod-icon--evicted {
  color: var(--status-success);
}

.pod-icon--remaining {
  color: var(--muted-foreground);
}

.pod-name {
  color: var(--muted-foreground);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.pod-item--evicted .pod-name {
  color: var(--foreground);
}
</style>
