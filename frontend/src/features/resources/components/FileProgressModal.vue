<!-- FileProgressModal.vue - Modal showing upload/download progress, with Cancel for a transfer -->
<script setup lang="ts">
import { computed, onMounted, onUnmounted, useId } from 'vue'
import type { DownloadProgress, UploadProgress } from '@/services/adapters/types'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { Download, Upload, Loader2 } from 'lucide-vue-next'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { formatBytes } from '@/lib/format-utils'

const props = defineProps<{
  operation: 'upload' | 'download' | 'delete'
  downloadProgress: DownloadProgress | null
  uploadProgress: UploadProgress | null
  /** Cancel was pressed; the transfer is winding down. */
  cancelling?: boolean
}>()

const emit = defineEmits<{
  (e: 'cancel'): void
}>()

// A transfer can be cancelled; a delete runs to its end.
const cancellable = computed(() => props.operation === 'upload' || props.operation === 'download')

const title = computed(() => {
  switch (props.operation) {
    case 'upload': return isFinalizing.value ? 'Writing to Container' : 'Uploading File'
    case 'download': return 'Downloading File'
    case 'delete': return 'Deleting Files'
    default: return 'Processing'
  }
})

const Icon = computed(() => {
  switch (props.operation) {
    case 'upload': return Upload
    case 'download': return Download
    default: return Loader2
  }
})

const progress = computed(() => {
  let raw = 0
  if (props.downloadProgress) {
    const { bytesReceived, totalBytes } = props.downloadProgress
    raw = totalBytes > 0 ? (bytesReceived / totalBytes) * 100 : 0
  } else if (props.uploadProgress) {
    const { bytesUploaded, totalBytes } = props.uploadProgress
    raw = totalBytes > 0 ? (bytesUploaded / totalBytes) * 100 : 0
  }
  // Clamp to [0, 100] — bytesReceived can exceed expectedSize
  // when ls-reported size differs from actual cat output
  return Math.min(Math.max(raw, 0), 100)
})

const fileName = computed(() => {
  return props.downloadProgress?.fileName || props.uploadProgress?.fileName || ''
})

const sizeText = computed(() => {
  if (props.downloadProgress) {
    const { bytesReceived, totalBytes } = props.downloadProgress
    return `${formatBytes(bytesReceived)} / ${formatBytes(totalBytes)}`
  }
  if (props.uploadProgress) {
    const { bytesUploaded, totalBytes } = props.uploadProgress
    return `${formatBytes(bytesUploaded)} / ${formatBytes(totalBytes)}`
  }
  return ''
})

const chunksText = computed(() => {
  if (props.uploadProgress) {
    const { chunksUploaded, totalChunks } = props.uploadProgress
    return `Chunk ${chunksUploaded} / ${totalChunks}`
  }
  return ''
})

const isFinalizing = computed(() => {
  return props.uploadProgress?.isFinalizing === true
})

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration (minimal - non-closable modal)
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `file-progress-${useId()}`

// Register in dialog stack on mount (always open when rendered)
onMounted(() => {
  store.pushDialog(dialogId)
})

onUnmounted(() => {
  store.popDialog(dialogId)
})

// Setup keyboard handling (no-op handlers since modal auto-closes). Esc does
// not cancel: a long transfer must not end on a stray key — only the button
// (which gets no focus on open, so Space does not press it either).
const { dialogRef } = useDialogKeyboard({
  open: computed(() => true), // Always open when rendered
  onCancel: () => {}, // Non-closable
  onConfirm: () => {}, // Non-closable
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="true">
    <!-- NOTE: Hide DialogClose (X button) - progress modal auto-closes when operation completes.
         DialogClose renders as button with tabindex="-1", positioned absolute right-4 top-4.
         Using [&>button[tabindex='-1']] for specificity (avoids hiding other buttons). -->
    <!-- No focus on open: the first focusable element is Cancel, and Space on
         a focused button would end the transfer on a stray key. -->
    <DialogContent
      ref="dialogRef"
      class="sm:max-w-md [&>button[tabindex='-1']]:hidden"
      @open-auto-focus.prevent
    >
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <component :is="Icon" class="size-5" />
          {{ title }}
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="sr-only">
        {{ fileName }} - {{ sizeText }}
      </DialogDescription>

      <div class="space-y-4">
        <!-- File name -->
        <div class="text-sm truncate" :title="fileName">
          {{ fileName }}
        </div>

        <!-- Progress bar (hidden during local-path finalization — size unknown) -->
        <template v-if="!isFinalizing">
          <Progress :model-value="progress" />

          <!-- Stats -->
          <div class="flex justify-between text-sm text-muted-foreground">
            <span>{{ sizeText }}</span>
            <span>{{ Math.round(progress) }}%</span>
          </div>

          <div v-if="chunksText" class="text-xs text-muted-foreground">
            {{ chunksText }}
          </div>
        </template>
        <div v-else class="text-xs text-muted-foreground">
          Writing file to container...
        </div>
      </div>

      <DialogFooter v-if="cancellable">
        <Button
          variant="outline"
          size="sm"
          data-testid="file-transfer-cancel"
          :disabled="cancelling"
          @click="emit('cancel')"
        >
          <Loader2 v-if="cancelling" class="size-4 mr-1 animate-spin" />
          {{ cancelling ? 'Cancelling…' : 'Cancel' }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
