<script lang="ts" setup>
/**
 * DrainConfirmDialog - Confirmation dialog with drain options
 *
 * Shows confirmation before draining a node. Includes expandable
 * options section for advanced drain settings.
 *
 * Usage:
 * ```vue
 * <DrainConfirmDialog
 *   v-model:open="showDialog"
 *   :node-name="nodeName"
 *   @confirm="handleDrain"
 *   @cancel="showDialog = false"
 * />
 * ```
 */
import { ref, computed, watch, useId, onUnmounted } from 'vue'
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
import { Input } from '@/components/ui/input'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { ChevronDown, AlertTriangle } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import type { DrainOptions } from '@/services/adapters/types'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const props = defineProps<{
  /** Whether dialog is open (v-model) */
  open: boolean
  /** Name of node to drain */
  nodeName: string
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  confirm: [options: DrainOptions]
  cancel: []
}>()

// Options state (with defaults)
const ignoreDaemonsets = ref(true)
const deleteEmptydirData = ref(false)
const force = ref(false)
const gracePeriodSeconds = ref(30)
const timeoutSeconds = ref(300)
const disableEviction = ref(false)

// Expandable options section
// Expanded by default so checkboxes are tabbable (Group B: B4a)
const optionsExpanded = ref(true)

// Computed options object
const drainOptions = computed<DrainOptions>(() => ({
  ignoreDaemonsets: ignoreDaemonsets.value,
  deleteEmptydirData: deleteEmptydirData.value,
  force: force.value,
  gracePeriodSeconds: gracePeriodSeconds.value,
  timeoutSeconds: timeoutSeconds.value,
  disableEviction: disableEviction.value,
}))

// Warning messages for dangerous options
const warnings = computed(() => {
  const msgs: string[] = []
  if (force.value) {
    msgs.push('PodDisruptionBudgets will be ignored — may cause service disruption')
  }
  if (disableEviction.value) {
    msgs.push('Using Delete API instead of Eviction — pods won\'t be gracefully terminated')
  }
  return msgs
})

function handleConfirm() {
  emit('confirm', drainOptions.value)
  emit('update:open', false)
}

function handleCancel() {
  emit('cancel')
  emit('update:open', false)
}

// Reset options when dialog opens
function handleOpenChange(open: boolean) {
  if (open) {
    // Reset to defaults
    ignoreDaemonsets.value = true
    deleteEmptydirData.value = false
    force.value = false
    gracePeriodSeconds.value = 30
    timeoutSeconds.value = 300
    disableEviction.value = false
    optionsExpanded.value = false
  }
  emit('update:open', open)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `drain-confirm-${useId()}`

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
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('cancel'),
  onConfirm: handleConfirm,
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="drain-dialog max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="drain-title font-medium">
          Drain Node?
        </DialogTitle>
      </DialogHeader>

      <div class="node-badge">
        <code>{{ nodeName }}</code>
      </div>

      <DialogDescription class="pt-1">
        This will evict all pods from the node. The node will be cordoned first.
      </DialogDescription>

      <!-- Warnings -->
      <div v-if="warnings.length > 0" class="warnings">
        <div v-for="warning in warnings" :key="warning" class="warning">
          <AlertTriangle class="warning-icon" />
          <span>{{ warning }}</span>
        </div>
      </div>

      <!-- Expandable options -->
      <Collapsible v-model:open="optionsExpanded" class="options-section">
        <CollapsibleTrigger as-child>
          <Button variant="ghost" size="sm" class="options-trigger">
            <span>Advanced Options</span>
            <ChevronDown
              :class="['options-chevron', { 'options-chevron--open': optionsExpanded }]"
            />
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent class="options-content">
          <!-- Ignore DaemonSets -->
          <div class="option-row">
            <Checkbox
              id="ignore-daemonsets"
              v-model="ignoreDaemonsets"
              tabindex="0"
            />
            <label for="ignore-daemonsets" class="option-label">
              Ignore DaemonSet pods
            </label>
          </div>

          <!-- Delete emptyDir data -->
          <div class="option-row">
            <Checkbox
              id="delete-emptydir"
              v-model="deleteEmptydirData"
              tabindex="0"
            />
            <label for="delete-emptydir" class="option-label">
              Delete emptyDir data
            </label>
          </div>

          <!-- Force (ignore PDB) -->
          <div class="option-row">
            <Checkbox id="force" v-model="force" tabindex="0" />
            <label for="force" class="option-label option-label--danger">
              Force (ignore PodDisruptionBudgets)
            </label>
          </div>

          <!-- Disable eviction (use Delete API) -->
          <div class="option-row">
            <Checkbox id="disable-eviction" v-model="disableEviction" tabindex="0" />
            <label for="disable-eviction" class="option-label option-label--danger">
              Disable eviction (use Delete API)
            </label>
          </div>

          <!-- Grace period -->
          <div class="option-row option-row--input">
            <label for="grace-period" class="option-label">
              Grace period (seconds)
            </label>
            <Input
              id="grace-period"
              v-model.number="gracePeriodSeconds"
              type="number"
              min="0"
              class="option-input"
            />
          </div>

          <!-- Timeout -->
          <div class="option-row option-row--input">
            <label for="timeout" class="option-label">
              Timeout (seconds)
            </label>
            <Input
              id="timeout"
              v-model.number="timeoutSeconds"
              type="number"
              min="0"
              class="option-input"
            />
          </div>
        </CollapsibleContent>
      </Collapsible>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button variant="destructive" tabindex="-1" @click="handleConfirm">
          Drain
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.drain-dialog {
  overflow: hidden;
}

.drain-title {
  color: var(--destructive);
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

.warnings {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 8px;
}

.warning {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 12px;
  background: hsl(var(--destructive) / 0.1);
  border-radius: var(--radius);
  font-size: 0.875rem;
  color: var(--destructive);
}

.warning-icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  margin-top: 2px;
}

.options-section {
  margin-top: 16px;
  margin-bottom: 16px;
}

.options-trigger {
  width: 100%;
  justify-content: space-between;
  font-weight: 500;
}

.options-chevron {
  width: 16px;
  height: 16px;
  transition: transform 0.2s;
}

.options-chevron--open {
  transform: rotate(180deg);
}

.options-content {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 12px;
}


.option-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.option-row--input {
  justify-content: space-between;
}

.option-label {
  font-size: 0.875rem;
  cursor: pointer;
}

.option-label--danger {
  color: var(--destructive);
}

.option-input {
  width: 100px;
}
</style>
