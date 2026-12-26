<script lang="ts" setup>
/**
 * ConfirmDialog - Generic reusable confirmation dialog
 *
 * Used for dangerous operations that require user confirmation before execution.
 * Supports both regular and destructive (danger) styling.
 *
 * Usage:
 * ```vue
 * <ConfirmDialog
 *   v-model:open="showDialog"
 *   title="Cordon node?"
 *   message="New pods won't be scheduled on this node."
 *   :resource-names="['node-1', 'node-2']"
 *   confirm-label="Cordon"
 *   :danger="false"
 *   @confirm="handleConfirm"
 * />
 * ```
 *
 * clusterWarnings shows the API server's warnings (lib/applyWarnings.ts) in a
 * block of their own, scrolled past a height and interpolated only — they are
 * the server's text. deployPreview shows what a deploy removes
 * (DeployPreviewBlock). hideCancel leaves one button: the notices the action
 * dialogs store queues after an apply have nothing to cancel.
 */
import { computed, ref, watch, watchEffect, useId, onUnmounted, type ComponentPublicInstance } from 'vue'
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
import { KeyboardHint } from '@/components/ui/kbd'
import { isDesktopMode } from '@/composables/usePlatform'
import type { DeployPreviewView } from '@/lib/deployPreview'
import DeployPreviewBlock from './DeployPreviewBlock.vue'
import KubectlEquivalent from './KubectlEquivalent.vue'

const props = withDefaults(
  defineProps<{
    /** Whether dialog is open (v-model) */
    open: boolean
    /** Dialog title */
    title: string
    /** Description text explaining the action */
    message: string
    /** List of resources affected by this action */
    resourceNames: string[]
    /** Lines under the list, not counted as resources (e.g. dry-run deferrals) */
    notes?: string[]
    /** Text for confirm button */
    confirmLabel?: string
    /** Whether this is a destructive action (red styling) */
    danger?: boolean
    /** Whether this is a warning (orange styling for badges) */
    warning?: boolean
    /** Optional secondary action button (e.g., "Deploy Anyway") */
    secondaryLabel?: string
    /** Whether secondary action is destructive (red styling) */
    secondaryDanger?: boolean
    /** Wide mode for long error messages (validation errors, etc.) */
    wide?: boolean
    /**
     * Which button Enter key triggers.
     * 'confirm' = default (primary action)
     * 'secondary' = secondary action (e.g. "Deploy Anyway" after validation errors)
     */
    enterAction?: 'confirm' | 'secondary'
    /** Optional checkbox label (when provided, shows checkbox in dialog) */
    checkboxLabel?: string
    /** Checkbox id for label association */
    checkboxId?: string
    /** Current checkbox state (v-model:checked) */
    checked?: boolean
    /** The same operation as kubectl commands; shown with a copy button. */
    kubectlCommands?: string[]
    /** The API server's warnings, one display line each; makes the dialog wide */
    clusterWarnings?: string[]
    /** What a deploy removes, leaves and what the cluster changes; makes the dialog wide */
    deployPreview?: DeployPreviewView
    /** One button only (a notice): no Cancel */
    hideCancel?: boolean
  }>(),
  {
    confirmLabel: 'Confirm',
    danger: false,
    warning: false,
    secondaryDanger: true,
    wide: false,
    enterAction: 'confirm',
    checked: false,
    hideCancel: false,
  }
)

const isWide = computed(() => props.wide || !!props.deployPreview || (props.clusterWarnings?.length ?? 0) > 0)

const emit = defineEmits<{
  'update:open': [value: boolean]
  'update:checked': [value: boolean]
  confirm: []
  secondary: []
}>()

// Confirm button ref for auto-focus (component instance, access $el for DOM)
const confirmButtonRef = ref<ComponentPublicInstance | null>(null)

// Whether to show scrollable list (> 5 items)
const showScrollableList = computed(() => props.resourceNames.length > 5)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Auto-focus confirm button when dialog opens
watchEffect(() => {
  if (props.open) {
    // Small delay to wait for dialog animation
    focusTimeout.set(() => {
      const el = confirmButtonRef.value?.$el as HTMLElement | undefined
      el?.focus()
    }, 50)
  }
})

function handleConfirm() {
  emit('confirm')
  emit('update:open', false)
}

function handleSecondary() {
  emit('secondary')
  emit('update:open', false)
}

function handleCancel() {
  emit('update:open', false)
}

function handleEnterKey() {
  if (props.enterAction === 'secondary') {
    handleSecondary()
  } else {
    handleConfirm()
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `confirm-${useId()}`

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

// Setup keyboard handling
// Note: ConfirmDialog has no 'cancel' emit, use update:open instead
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: handleEnterKey,
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <!--
      The overflow classes sit here, not in scoped CSS: the dialog renders
      through DialogPortal/Teleport, so the component's `data-v` attribute never
      lands on it. Sideways it is a backstop only — the actual wrapping comes from
      `wrap-anywhere` on the DialogContent primitive. Down, a long deploy preview
      scrolls with the dialog, so the buttons stay within reach on a low window.
    -->
    <DialogContent
      ref="dialogRef"
      :class="['max-h-[94vh] overflow-x-hidden overflow-y-auto', isWide ? 'max-w-2xl' : 'max-w-lg']"
    >
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle :class="['font-medium', { 'title--danger': danger, 'title--warning': warning }]">
          {{ title }}
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="message-text pt-1">
        {{ message }}
      </DialogDescription>

      <!-- Single resource badge (or error block in wide mode) -->
      <div v-if="resourceNames.length === 1" :class="['resource-badge', { 'resource-badge--wide': wide }]">
        <code>{{ resourceNames[0] }}</code>
      </div>

      <!-- Multiple resources list (scrollable if > 5 items) -->
      <div v-else-if="resourceNames.length > 1" class="resource-section">
        <div class="resource-count">
          {{ resourceNames.length }} resources
        </div>
        <div
          :class="[
            'resource-list',
            { 'resource-list--scrollable': showScrollableList },
          ]"
        >
          <code
            v-for="name in resourceNames"
            :key="name"
            class="resource-item"
          >
            {{ name }}
          </code>
        </div>
      </div>

      <!-- Notes: not resources, so not in the count above -->
      <ul v-if="notes?.length" class="notes">
        <li v-for="note in notes" :key="note">{{ note }}</li>
      </ul>

      <DeployPreviewBlock v-if="deployPreview" :preview="deployPreview" />

      <!-- The API server's warnings: server text, interpolated only -->
      <div v-if="clusterWarnings?.length" class="cluster-warnings" data-testid="confirm-cluster-warnings">
        <div class="cluster-warnings__title">The cluster warns</div>
        <ul class="cluster-warnings__list">
          <li v-for="(line, i) in clusterWarnings" :key="i">{{ line }}</li>
        </ul>
      </div>

      <!-- Optional checkbox (e.g., force apply toggle) -->
      <label
        v-if="checkboxLabel"
        class="option-row cursor-pointer"
      >
        <Checkbox
          :id="checkboxId ?? 'confirm-checkbox'"
          :model-value="checked"
          tabindex="0"
          @update:model-value="$emit('update:checked', !!$event)"
        />
        <span class="option-label">
          {{ checkboxLabel }}
        </span>
      </label>

      <KubectlEquivalent v-if="kubectlCommands?.length" :commands="kubectlCommands" :with-context="isDesktopMode()" />

      <DialogFooter>
        <Button v-if="!hideCancel" variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button
          ref="confirmButtonRef"
          tabindex="-1"
          :variant="danger ? 'destructive' : 'default'"
          @click="handleConfirm"
        >
          {{ confirmLabel }}
          <KeyboardHint v-if="enterAction !== 'secondary'">Enter</KeyboardHint>
        </Button>
        <Button
          v-if="secondaryLabel"
          tabindex="-1"
          :variant="secondaryDanger ? 'destructive' : 'default'"
          @click="handleSecondary"
        >
          {{ secondaryLabel }}
          <KeyboardHint v-if="enterAction === 'secondary'">Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.message-text {
  white-space: pre-line;
}

.title--danger {
  color: var(--destructive);
}

.title--warning {
  color: var(--status-warning);
}

.resource-badge {
  margin-top: 8px;
}

/*
 * inline-block + max-width keeps the badge inside the dialog column once a
 * long name wraps — an inline <code> would paint its background as ragged
 * fragments across the wrapped lines and could still be laid out wider than the
 * column it sits in.
 */
.resource-badge code {
  display: inline-block;
  max-width: 100%;
  padding: 2px 8px;
  background: var(--muted);
  border-radius: var(--radius);
  font-size: 0.875rem;
  color: var(--foreground);
}

/* Wide mode: error block with pre-wrap for long messages */
.resource-badge--wide {
  max-height: 300px;
  overflow-y: auto;
}

.resource-badge--wide code {
  display: block;
  padding: 12px;
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 0.8125rem;
  line-height: 1.5;
}

.resource-section {
  margin-top: 12px;
}

.resource-count {
  font-size: 0.75rem;
  color: var(--muted-foreground);
  margin-bottom: 8px;
}

.resource-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.resource-list--scrollable {
  max-height: 120px;
  overflow-y: auto;
}

/* Flex items default to min-width:auto — cap them at the row width so one
   long name cannot widen the whole list. */
.resource-item {
  min-width: 0;
  max-width: 100%;
  padding: 2px 8px;
  background: var(--muted);
  border-radius: var(--radius);
  font-size: 0.875rem;
  color: var(--foreground);
}

.notes {
  margin-top: 8px;
  font-size: 0.75rem;
  color: var(--muted-foreground);
}

.cluster-warnings {
  margin-top: 12px;
  padding: 8px 12px;
  border: 1px solid var(--status-warning);
  border-radius: var(--radius);
  max-height: 220px;
  overflow-y: auto;
}

.cluster-warnings__title {
  font-size: 0.75rem;
  font-weight: 500;
  color: var(--status-warning);
  margin-bottom: 4px;
}

.cluster-warnings__list {
  font-size: 0.8125rem;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.cluster-warnings__list li + li {
  margin-top: 4px;
}

.option-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}

.option-label {
  font-size: 0.875rem;
}
</style>
