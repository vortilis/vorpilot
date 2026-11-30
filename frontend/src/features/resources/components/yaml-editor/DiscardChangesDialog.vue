<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="max-w-sm">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Discard Changes?</DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        {{ message }}
      </DialogDescription>

      <DialogFooter>
        <Button variant="ghost" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button variant="destructive" tabindex="-1" @click="handleDiscard">
          Discard
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<script setup lang="ts">
/**
 * DiscardChangesDialog - Confirmation dialog for discarding unsaved changes.
 *
 * Used when switching templates with unsaved changes.
 */
import { computed, useId, onUnmounted, watch } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const props = defineProps<{
  open: boolean
  message: string
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  cancel: []
  discard: []
}>()

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `discard-changes-${useId()}`

watch(
  () => props.open,
  (open) => {
    if (open) {
      store.pushDialog(dialogId)
    } else {
      store.popDialog(dialogId)
    }
  },
  { immediate: true }
)

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: handleCancel,
  onConfirm: handleDiscard,
  depth: computed(() => store.getDialogDepth(dialogId)),
})

function handleCancel() {
  emit('cancel')
  emit('update:open', false)
}

function handleDiscard() {
  emit('discard')
  emit('update:open', false)
}

function handleOpenChange(open: boolean) {
  if (!open) {
    emit('cancel')
  }
  emit('update:open', open)
}
</script>
