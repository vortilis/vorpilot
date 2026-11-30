<template>
  <Dialog :open="open" @update:open="emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-sm">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Save as Template</DialogTitle>
      </DialogHeader>
      <div class="space-y-3">
        <!-- Short Name -->
        <div class="space-y-1">
          <label class="text-sm font-medium">Name:</label>
          <Input
            ref="inputRef"
            v-model="shortNameInput"
            placeholder="Max 2 words..."
            :class="{ 'border-destructive': shortNameError }"
          />
          <p v-if="shortNameError" class="text-xs text-destructive">
            {{ shortNameError }}
          </p>
        </div>
        <!-- Description -->
        <div class="space-y-1">
          <label class="text-sm font-medium">Description:</label>
          <textarea
            v-model="descriptionInput"
            placeholder="Optional..."
            rows="4"
            class="flex min-h-[120px] w-full rounded-md border border-input bg-transparent px-3 py-2 text-sm shadow-xs placeholder:text-muted-foreground focus-visible:outline-hidden focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 resize-none"
          />
        </div>

        <!-- Storage limit exceeded: show template list -->
        <div v-if="wouldExceedTotalLimit && !isOverSizeLimit" class="space-y-2">
          <div class="flex items-center gap-2 text-destructive text-sm">
            <AlertCircle class="size-4" />
            <span>Storage limit exceeded ({{ formatSize(templatesStore.totalTemplatesSize) }}/3 MB)</span>
          </div>
          <p class="text-xs text-muted-foreground">
            Delete some templates to free space. This template needs {{ formatSize(contentSize) }}.
          </p>
          <div class="max-h-32 overflow-y-auto border rounded-md">
            <div
              v-for="t in templatesStore.templateSizes"
              :key="t.shortName"
              class="flex items-center justify-between px-3 py-1.5 text-sm hover:bg-muted/50"
            >
              <span :class="{ 'text-muted-foreground': t.isDefault }">
                {{ t.shortName }}
                <span v-if="t.isDefault" class="text-xs">(default)</span>
              </span>
              <div class="flex items-center gap-2">
                <span class="text-xs text-muted-foreground">{{ formatSize(t.size) }}</span>
                <Button
                  v-if="!t.isDefault"
                  variant="ghost"
                  size="sm"
                  class="h-6 w-6 p-0 text-destructive hover:text-destructive"
                  @click="emit('delete-template', t.shortName)"
                >
                  <Trash2 class="size-3" />
                </Button>
              </div>
            </div>
          </div>
        </div>
      </div>
      <DialogFooter>
        <p v-if="isOverSizeLimit" class="text-destructive text-sm mr-auto">
          Manifest too large (max 512 KB)
        </p>
        <Button variant="ghost" tabindex="-1" @click="emit('update:open', false)">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" :disabled="!canSave" @click="handleSave">
          Save
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<script setup lang="ts">
/**
 * SaveTemplateDialog - Dialog for saving YAML content as a named template.
 * Validates name (max 2 words, unique).
 * Keyboard integration via useDialogKeyboard (Enter submits, Escape cancels).
 * Enter in description textarea inserts newlines (handled by composable guard).
 */
import { ref, computed, watch, onUnmounted, useId } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  useYamlTemplatesStore,
  MAX_TEMPLATE_SIZE_BYTES,
  MAX_TOTAL_TEMPLATES_SIZE_BYTES,
  getContentSizeBytes,
} from '@/stores/yamlTemplatesStore'
import { useTimeout } from '@/composables/useTimeout'
import { useNotifications } from '@/composables/useNotifications'
import { AlertCircle, Trash2 } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { formatBytes } from '@/lib/format-utils'

const props = defineProps<{
  open: boolean
  content: string
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  saved: [shortName: string]
  'delete-template': [shortName: string]
}>()

const templatesStore = useYamlTemplatesStore()
const { error: showError } = useNotifications()
const shortNameInput = ref('')
const descriptionInput = ref('')
const inputRef = ref<HTMLInputElement | null>(null)
const focusTimeout = useTimeout()

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `save-template-${useId()}`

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
  // NOTE: second watch on props.open — existing watch below handles focus and form reset.
  // Both watches coexist without conflict.
)

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: () => {
    // No textarea guard here - handled by useDialogKeyboard
    handleSave()
  },
  depth: computed(() => store.getDialogDepth(dialogId)),
})

// Validation
const shortNameError = computed(() => {
  const shortName = shortNameInput.value.trim()
  if (!shortName) return null
  if (!templatesStore.isValidShortName(shortName)) return 'Max 2 words'
  if (templatesStore.isDuplicateShortName(shortName)) return 'Already exists'
  return null
})

const contentSize = computed(() => getContentSizeBytes(props.content))

const isOverSizeLimit = computed(() =>
  contentSize.value > MAX_TEMPLATE_SIZE_BYTES
)

// Would adding this template exceed total storage limit?
const wouldExceedTotalLimit = computed(() =>
  templatesStore.totalTemplatesSize + contentSize.value > MAX_TOTAL_TEMPLATES_SIZE_BYTES
)

// formatSize: alias for formatBytes (previously inline, now shared utility)
function formatSize(bytes: number): string {
  return formatBytes(bytes)
}

const canSave = computed(() =>
  shortNameInput.value.trim() &&
  !shortNameError.value &&
  !isOverSizeLimit.value &&
  !wouldExceedTotalLimit.value
)

function handleSave() {
  if (!canSave.value) return
  const shortName = shortNameInput.value.trim()
  const description = descriptionInput.value.trim() || undefined
  if (templatesStore.add(shortName, props.content, description)) {
    emit('saved', shortName)
    emit('update:open', false)
    shortNameInput.value = ''
    descriptionInput.value = ''
  } else {
    // Fallback for race condition (another process added template)
    showError('Save failed', 'Could not save template. Please try again.')
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      focusTimeout.set(() => inputRef.value?.focus(), 100)
    } else {
      shortNameInput.value = ''
      descriptionInput.value = ''
    }
  }
)
</script>
