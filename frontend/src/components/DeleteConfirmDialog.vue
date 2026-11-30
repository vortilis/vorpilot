<script lang="ts" setup>
/**
 * DeleteConfirmDialog - Confirmation dialog for delete operations
 *
 * Shows a confirmation dialog before deleting resources.
 * Supports single and bulk delete with optional force delete.
 *
 * Usage:
 * ```vue
 * <DeleteConfirmDialog
 *   v-model:open="showDialog"
 *   :resource-type="resourceType"
 *   :resource-names="selectedNames"
 *   @confirm="handleDelete"
 * />
 * ```
 */
import { computed, ref, watch, useId, onUnmounted, type ComponentPublicInstance } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useTimeout } from '@/composables/useTimeout'
import { AlertTriangle } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, deleteCommands, type KubectlTarget } from '@/lib/kubectlEquivalent'
import KubectlEquivalent from './KubectlEquivalent.vue'

const props = defineProps<{
  /** Whether dialog is open */
  open: boolean
  /** Resource type being deleted */
  resourceType: string
  /** Names of resources to delete */
  resourceNames: string[]
  /** The deleted resources for the kubectl equivalent; absent: no line. */
  kubectlTargets?: KubectlTarget[]
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  /** Emits force option on confirm */
  confirm: [options: { force: boolean }]
}>()

// Force delete option
const forceDelete = ref(false)

// The same delete as kubectl, following the force option.
const desktop = isDesktopMode()
const kubectlCommands = computed(() =>
  props.kubectlTargets ? deleteCommands(props.kubectlTargets, forceDelete.value, contextOfPlatform(desktop)) : [])

// Checkbox ref for auto-focus (B3: focus on checkbox, not delete button - safety measure)
const checkboxRef = ref<ComponentPublicInstance | null>(null)

const isBulk = computed(() => props.resourceNames.length > 1)

const title = computed(() => {
  if (isBulk.value) {
    return `Delete ${props.resourceNames.length} ${props.resourceType}?`
  }
  return `Delete ${props.resourceNames[0]}?`
})

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Reset state when dialog opens/closes
watch(() => props.open, (open) => {
  if (open) {
    forceDelete.value = false
    // Focus checkbox after dialog opens (B3: safety measure - user sees Force delete option)
    focusTimeout.set(() => {
      const el = checkboxRef.value?.$el as HTMLElement | undefined
      el?.focus()
    }, 100)
  }
}, { immediate: true })

function handleConfirm(): void {
  emit('confirm', { force: forceDelete.value })
  emit('update:open', false)
}

function handleCancel(): void {
  emit('update:open', false)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `delete-${useId()}`

watch(() => props.open, (open) => {
  if (open) {
    store.pushDialog(dialogId)
  } else {
    store.popDialog(dialogId)
  }
}, { immediate: true })

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: handleConfirm,
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="delete-dialog max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="delete-title font-medium">
          <AlertTriangle class="size-5 shrink-0" />
          {{ title }}
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        This action cannot be undone.
      </DialogDescription>

      <!-- Resource list -->
      <div class="delete-content">
        <div class="resource-section">
          <span class="section-label">Resources to delete:</span>
          <ul class="resource-list">
            <li v-for="name in resourceNames" :key="name">{{ name }}</li>
          </ul>
        </div>

        <!-- Force delete option -->
        <div class="force-option">
          <Checkbox
            ref="checkboxRef"
            id="force-delete"
            v-model="forceDelete"
            tabindex="0"
          />
          <label for="force-delete" class="force-label">
            Force delete (skip graceful shutdown)
          </label>
        </div>
      </div>

      <KubectlEquivalent :commands="kubectlCommands" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button
          variant="destructive"
          tabindex="-1"
          @click="handleConfirm"
        >
          Delete
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.delete-dialog {
  overflow: hidden;
}

.delete-title {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--destructive);
  overflow-wrap: anywhere;
}

.delete-content {
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding: 8px 0;
}

.resource-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.section-label {
  font-size: 0.875rem;
  color: var(--muted-foreground);
}

.resource-list {
  max-height: 160px;
  overflow-y: auto;
  padding-left: 20px;
  margin: 0;
  font-size: 0.875rem;
  color: var(--foreground);
}

.resource-list li {
  padding: 2px 0;
  overflow-wrap: anywhere;
}

.force-option {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px;
  background: oklch(from var(--destructive) l c h / 0.1);
  border-radius: var(--radius);
}

.force-label {
  font-size: 0.875rem;
  color: var(--foreground);
  cursor: pointer;
}
</style>
