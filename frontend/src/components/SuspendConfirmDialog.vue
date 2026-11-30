<script lang="ts" setup>
/**
 * SuspendConfirmDialog - Confirmation dialog with force cleanup option
 *
 * Shows confirmation before suspending a namespace. Includes checkbox
 * for force cleanup (kill pods with grace-period=0 after scaling).
 */
import { ref, computed, watch, useId, onUnmounted, type ComponentPublicInstance } from 'vue'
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
import { AlertTriangle } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useTimeout } from '@/composables/useTimeout'
import type { SuspendStats } from '@/composables/namespace'

const props = defineProps<{
  open: boolean
  namespaceName: string
  stats: SuspendStats
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  confirm: [options: { forceCleanup: boolean }]
  cancel: []
}>()

// Force cleanup option
const forceCleanup = ref(false)

// Checkbox ref for auto-focus (safety measure)
const checkboxRef = ref<ComponentPublicInstance | null>(null)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// One tile per kind the Suspend stops, none for a kind it has none of
const tiles = computed(() => [
  { count: props.stats.deployments, label: 'Deploy' },
  { count: props.stats.statefulsets, label: 'STS' },
  { count: props.stats.cronjobs, label: 'CronJob' },
  { count: props.stats.daemonsets, label: 'DS' },
  { count: props.stats.replicasets, label: 'Orphan RS' },
].filter((tile) => tile.count > 0))

// Warning when force cleanup is enabled (the Jobs and pods deleted are told
// once, in the cleanup section)
const warnings = computed(() =>
  forceCleanup.value ? ['Pods will be killed immediately after scaling (no graceful termination)'] : []
)

// Check if there are deletable items
const hasCleanupItems = computed(() =>
  props.stats.jobs > 0 || props.stats.orphanPods > 0
)

function handleConfirm() {
  emit('confirm', { forceCleanup: forceCleanup.value })
  emit('update:open', false)
}

function handleCancel() {
  emit('cancel')
  emit('update:open', false)
}

// Reset options when dialog opens
function handleOpenChange(open: boolean) {
  if (open) {
    forceCleanup.value = false
    // Focus checkbox after dialog opens (safety measure - user sees force cleanup option)
    focusTimeout.set(() => {
      const el = checkboxRef.value?.$el as HTMLElement | undefined
      el?.focus()
    }, 100)
  }
  emit('update:open', open)
}

// Keyboard integration
const store = useActionDialogsStore()
const dialogId = `suspend-confirm-${useId()}`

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
  onCancel: () => emit('cancel'),
  onConfirm: handleConfirm,
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="suspend-dialog max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="suspend-title font-medium">
          Suspend Namespace?
        </DialogTitle>
      </DialogHeader>

      <div class="namespace-badge">
        <code>{{ namespaceName }}</code>
      </div>

      <DialogDescription class="pt-1">
        Scale all workloads to 0 replicas. Original state will be saved for restore.
      </DialogDescription>

      <!-- Stats summary -->
      <div v-if="tiles.length > 0" class="stats-section">
        <div class="stats-grid">
          <div v-for="tile in tiles" :key="tile.label" class="stat-item">
            <span class="stat-value">{{ tile.count }}</span>
            <span class="stat-label">{{ tile.label }}</span>
          </div>
        </div>
      </div>

      <!-- Cleanup items info -->
      <div v-if="hasCleanupItems" class="cleanup-section">
        <div class="cleanup-header">Will be deleted (not restored):</div>
        <div class="cleanup-items">
          <span v-if="stats.jobs > 0" class="cleanup-item">
            {{ stats.jobs }} running Job(s)
          </span>
          <span v-if="stats.orphanPods > 0" class="cleanup-item">
            {{ stats.orphanPods }} orphan Pod(s)
          </span>
        </div>
      </div>

      <!-- Force cleanup option -->
      <label class="option-row cursor-pointer">
        <Checkbox
          ref="checkboxRef"
          id="force-cleanup"
          v-model="forceCleanup"
          tabindex="0"
        />
        <span class="option-label option-label--danger">
          Force cleanup (kill pods immediately after scaling)
        </span>
      </label>

      <!-- Warnings -->
      <div v-if="warnings.length > 0" class="warnings">
        <div v-for="warning in warnings" :key="warning" class="warning">
          <AlertTriangle class="size-4 shrink-0 mt-0.5" />
          <span>{{ warning }}</span>
        </div>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button variant="destructive" tabindex="-1" @click="handleConfirm">
          Suspend
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.suspend-dialog {
  overflow: hidden;
}

.suspend-title {
  color: var(--status-warning);
}

.namespace-badge {
  margin-top: 4px;
}

.namespace-badge code {
  padding: 2px 8px;
  background: var(--muted);
  border-radius: var(--radius);
  font-size: 0.875rem;
  color: var(--foreground);
}

.stats-section {
  margin-top: 12px;
}

.stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(70px, 1fr));
  gap: 8px;
}

.stat-item {
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: 8px;
  background: var(--muted);
  border-radius: var(--radius);
}

.stat-value {
  font-size: 1.25rem;
  font-weight: 600;
  color: var(--foreground);
}

.stat-label {
  font-size: 0.75rem;
  color: var(--muted-foreground);
}

.cleanup-section {
  margin-top: 12px;
  padding: 8px 12px;
  background: oklch(from var(--destructive) l c h / 0.1);
  border-radius: var(--radius);
}

.cleanup-header {
  font-size: 0.875rem;
  font-weight: 500;
  color: var(--destructive);
  margin-bottom: 4px;
}

.cleanup-items {
  display: flex;
  gap: 12px;
  font-size: 0.875rem;
  color: var(--muted-foreground);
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

.option-label--danger {
  color: var(--destructive);
}

.warnings {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 12px;
}

.warning {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 12px;
  background: oklch(from var(--status-warning) l c h / 0.1);
  border-radius: var(--radius);
  font-size: 0.875rem;
  color: var(--status-warning);
}

</style>
