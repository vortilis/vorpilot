<template>
  <Dialog :open="open" @update:open="emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-sm">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Rename Template</DialogTitle>
      </DialogHeader>
      <div class="space-y-3">
        <!-- Short Name -->
        <div class="space-y-1">
          <label class="text-sm font-medium">Name:</label>
          <Input
            ref="inputRef"
            :model-value="shortNameValue"
            @update:model-value="(v) => emit('update:shortNameValue', String(v))"
            placeholder="Max 2 words..."
            :class="{ 'border-destructive': shortNameError }"
          />
          <p v-if="shortNameError" class="text-xs text-destructive">{{ shortNameError }}</p>
        </div>
        <!-- Description -->
        <div class="space-y-1">
          <label class="text-sm font-medium">Description:</label>
          <textarea
            :value="descriptionValue"
            @input="emit('update:descriptionValue', ($event.target as HTMLTextAreaElement).value)"
            placeholder="Optional..."
            rows="4"
            class="flex min-h-[120px] w-full rounded-md border border-input bg-transparent px-3 py-2 text-sm shadow-xs placeholder:text-muted-foreground focus-visible:outline-hidden focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 resize-none"
          />
        </div>
      </div>
      <DialogFooter>
        <Button variant="ghost" tabindex="-1" @click="emit('update:open', false)">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" :disabled="!canEdit" @click="handleSubmit">
          Save
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<script setup lang="ts">
/**
 * EditTemplateDialog - Dialog for renaming template and editing description.
 *
 * Features:
 * - Auto-focus and select input on open
 * - Validation for name (max 2 words, unique)
 * - Keyboard integration via useDialogKeyboard
 * - Enter submits form; Enter in textarea inserts newlines (handled by composable guard)
 */
import { ref, watch, nextTick, computed, onUnmounted, useId } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const props = defineProps<{
  open: boolean
  shortNameValue: string
  descriptionValue: string
  shortNameError: string | null
  canEdit: boolean
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  'update:shortNameValue': [value: string]
  'update:descriptionValue': [value: string]
  'submit': []
}>()

const inputRef = ref<HTMLInputElement | null>(null)

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `edit-template-${useId()}`

watch(
  () => props.open,
  (open) => {
    if (open) {
      store.pushDialog(dialogId)
    } else {
      store.popDialog(dialogId)
    }
  },
  { immediate: true },
)

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: () => {
    // No textarea guard here - handled by useDialogKeyboard
    handleSubmit()
  },
  depth: computed(() => store.getDialogDepth(dialogId)),
})

// ─────────────────────────────────────────────────────────────────────────────
// Auto-focus (second watch on props.open, coexists without conflict)
// ─────────────────────────────────────────────────────────────────────────────

watch(() => props.open, (open) => {
  if (open) {
    nextTick(() => inputRef.value?.select())
  }
})

function handleSubmit() {
  if (props.canEdit) {
    emit('submit')
  }
}
</script>
