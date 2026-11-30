<script lang="ts" setup>
/**
 * ResumeWorkloadsDialog - confirms Resume of workloads (custom dialog
 * 'action.resumeWorkload') and asks for the replicas of those with nothing
 * recorded.
 *
 * Resume brings each workload back to what Suspend recorded; a workload at 0
 * with no recorded count gets "Replicas where none was recorded" (default 1),
 * a running one is left as it is. A DaemonSet has no count, so with only
 * DaemonSets selected the field is hidden. The dialog reads and resolves its
 * own store entry (resourceActions-suspend.ts opens it and runs the action).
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
import { Input } from '@/components/ui/input'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useTimeout } from '@/composables/useTimeout'
import {
  RESUME_WORKLOADS_DIALOG as DIALOG_ID,
  type ResumeWorkloadsContext,
  type ResumeWorkloadsResult,
} from '@/services/resourceActions-suspend'

const MIN_REPLICAS = 0
const MAX_REPLICAS = 100
const DEFAULT_REPLICAS = 1

const store = useActionDialogsStore()
const state = computed(() => store.getCustomDialog<ResumeWorkloadsContext>(DIALOG_ID))
const open = computed(() => state.value?.open ?? false)
const resources = computed(() => state.value?.context?.resources ?? [])

/** The count field matters only for kinds that have replicas */
const hasReplicaKinds = computed(() => resources.value.some(r => !r.resourceType.endsWith('daemonsets')))

const replicas = ref(DEFAULT_REPLICAS)
const inputRef = ref<ComponentPublicInstance | null>(null)
const focusTimeout = useTimeout()

watch(open, (isOpen) => {
  if (!isOpen) return
  replicas.value = DEFAULT_REPLICAS
  focusTimeout.set(() => {
    const el = inputRef.value?.$el as HTMLInputElement | undefined
    el?.focus()
    el?.select()
  }, 100)
}, { immediate: true })

function handleInput(val: string | number): void {
  const value = typeof val === 'number' ? val : parseInt(val, 10)
  replicas.value = isNaN(value) ? MIN_REPLICAS : Math.max(MIN_REPLICAS, Math.min(MAX_REPLICAS, value))
}

function confirm(): void {
  const result: ResumeWorkloadsResult = { defaultReplicas: replicas.value }
  store.resolveCustomDialog(DIALOG_ID, result)
}

function cancel(): void {
  store.closeCustomDialog(DIALOG_ID)
}

// Keyboard: Enter confirms, Esc cancels, in the dialog stack
const stackId = `resume-workloads-${useId()}`
watch(open, (isOpen) => (isOpen ? store.pushDialog(stackId) : store.popDialog(stackId)), { immediate: true })
onUnmounted(() => store.popDialog(stackId))
const { dialogRef } = useDialogKeyboard({
  open,
  onCancel: cancel,
  onConfirm: confirm,
  depth: computed(() => store.getDialogDepth(stackId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="(value: boolean) => { if (!value) cancel() }">
    <DialogContent ref="dialogRef" class="max-w-sm">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">
          {{ resources.length > 1 ? `Resume ${resources.length} workloads` : `Resume ${resources[0]?.name ?? ''}` }}
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        Each workload goes back to what Suspend recorded. Running workloads are left as they are.
      </DialogDescription>

      <div v-if="hasReplicaKinds" class="flex flex-col gap-2 py-2">
        <label class="text-sm text-muted-foreground" for="resume-default-replicas">
          Replicas where none was recorded
        </label>
        <Input
          id="resume-default-replicas"
          ref="inputRef"
          type="number"
          :model-value="String(replicas)"
          :min="MIN_REPLICAS"
          :max="MAX_REPLICAS"
          class="replicas-input w-20 text-center"
          @update:model-value="handleInput"
        />
        <p class="text-xs text-muted-foreground">
          For workloads at 0 with no recorded count.
        </p>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="cancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" @click="confirm">
          Resume
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.replicas-input::-webkit-outer-spin-button,
.replicas-input::-webkit-inner-spin-button {
  -webkit-appearance: none;
  margin: 0;
}

.replicas-input[type='number'] {
  -moz-appearance: textfield;
}
</style>
