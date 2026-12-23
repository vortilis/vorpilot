<!--
  MarkdownExportDialog — an exported report as Markdown, read-only, with Copy
  and Save as Markdown (useFileExport: Downloads on Desktop, a download in a
  browser). The save's result is shown here — where it went, with "Show in
  folder" on Desktop, or why it failed — not in a notification, which the
  modal dialog would cover. What is shown is exactly what is copied and saved:
  the raw text, in Monaco, mounted only while the dialog is open so the editor
  and its model go with it. Shared by the Cluster Dashboard tabs that export a
  report.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, useId, watch } from 'vue'
import { Check, CircleAlert, Copy, Download, FileText } from 'lucide-vue-next'
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import ReadOnlyCode from '@/components/ReadOnlyCode.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useSectionCopy } from '@/composables/useSectionCopy'
import { useFileExport } from '@/composables/useFileExport'
import { LARGE_DIALOG } from '@/lib/dialogSizes'

const props = defineProps<{
  open: boolean
  title: string
  /** The Markdown shown, copied and saved. */
  text: string
  fileName: string
}>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()

const { copyValue, isCopied } = useSectionCopy()
const { save, reveal, canReveal } = useFileExport()

/** The last save's result while the dialog stays open: where the file went, or why it did not. */
const saved = ref<{ path: string } | null>(null)
const saveError = ref('')
const saving = ref(false)

watch(() => [props.open, props.text], () => {
  saved.value = null
  saveError.value = ''
})

function close() {
  emit('update:open', false)
}

async function saveText() {
  if (saving.value) return
  saving.value = true
  saveError.value = ''
  saved.value = null
  try {
    const result = await save(props.fileName, () => props.text)
    if (result.ok) saved.value = { path: result.path ?? '' }
    else saveError.value = result.error ?? 'The file was not saved.'
  } finally {
    saving.value = false
  }
}

const store = useActionDialogsStore()
const dialogId = `markdown-export-${useId()}`
watch(() => props.open, (open) => (open ? store.pushDialog(dialogId) : store.popDialog(dialogId)), { immediate: true })
onUnmounted(() => store.popDialog(dialogId))
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: close,
  onConfirm: close, // read-only: Enter closes, as Esc does
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="(value) => !value && close()">
    <DialogContent ref="dialogRef" :class="LARGE_DIALOG" data-testid="markdown-export-dialog">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <FileText class="size-5 shrink-0" />
          {{ title }}
        </DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">The report as Markdown: copy it or save it as a file.</DialogDescription>
      <div class="flex-1 min-h-48 rounded-sm border border-border overflow-hidden" data-testid="markdown-export-text">
        <ReadOnlyCode v-if="open" :text="text" language="markdown" />
      </div>
      <div v-if="saved" class="flex items-center gap-2 text-xs" data-testid="markdown-export-saved">
        <Check class="size-3.5 shrink-0 text-status-success" />
        <span v-if="saved.path" class="min-w-0 truncate" :title="saved.path">Saved to {{ saved.path }}</span>
        <span v-else>Downloaded as {{ fileName }}</span>
        <Button
          v-if="saved.path && canReveal"
          variant="link" size="sm" class="h-auto p-0 text-xs"
          data-testid="markdown-export-reveal" @click="reveal(saved.path)"
        >Show in folder</Button>
      </div>
      <div v-else-if="saveError" class="flex items-center gap-2 text-xs text-status-error" data-testid="markdown-export-error">
        <CircleAlert class="size-3.5 shrink-0" />
        <span>Not saved: {{ saveError }}</span>
      </div>
      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="close">
          Close
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button variant="outline" tabindex="-1" data-testid="markdown-export-copy" @click="copyValue('markdown', text)">
          <Check v-if="isCopied('markdown')" class="size-4 text-status-success" />
          <Copy v-else class="size-4" />
          {{ isCopied('markdown') ? 'Copied' : 'Copy' }}
        </Button>
        <Button tabindex="-1" :disabled="saving" data-testid="markdown-export-save" @click="saveText">
          <Download class="size-4" />
          Save as Markdown
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
