<!--
  HelmUninstallDialog — confirm and run an uninstall: what it deletes, each
  object with what its delete takes with it (a CRD's objects, a namespace's
  contents, a volume's data: a grave one asks for a checkbox the run waits
  for; one gone or not the release's own is not listed), what stays by its
  resource policy, the option to keep the history (the release stays as
  uninstalled and can be rolled back), and the release's name typed to
  confirm. The run carries the revision the plan saw. Emits done after the
  operation finished.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, useId, watch } from 'vue'
import { Trash2 } from 'lucide-vue-next'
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
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import type { HelmResource } from '@/services/adapters/types-helm'
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform } from '@/lib/kubectlEquivalent'
import { helmUninstallCommand } from '@/lib/helmEquivalent'
import HelmOperationStatus from './HelmOperationStatus.vue'
import HelmRemovedObjects from './HelmRemovedObjects.vue'
import { needsConfirmation } from './removedObjects'
import { useHelmOperation } from './useHelmOperation'
import type { HelmReleaseRef } from './useHelmRelease'

const props = defineProps<{
  open: boolean
  target: HelmReleaseRef
  /** Called when the operation finished (a prop: a closed dialog emits nothing). */
  onDone?: () => void
  /** Stops listening when the page goes away; the operation runs on. */
  signal?: AbortSignal
}>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()

const op = useHelmOperation()
const keepHistory = ref(false)
const typedName = ref('')
const deletesConfirmed = ref(false)

watch(() => props.open, open => {
  if (!open) return
  keepHistory.value = false
  typedName.value = ''
  deletesConfirmed.value = false
  void op.loadPlan(props.target, 'uninstall')
}, { immediate: true })

const desktop = isDesktopMode()
const helmCommand = computed(() => [helmUninstallCommand(
  { clusterId: props.target.cluster, namespace: props.target.namespace, name: props.target.name },
  keepHistory.value, contextOfPlatform(desktop), op.plan.value?.timeoutSeconds ?? 0)])
const finished = computed(() => !!op.result.value || !!op.runError.value)
const nameMatches = computed(() => typedName.value.trim() === props.target.name)
const removedObjects = computed(() => op.plan.value?.removedObjects ?? [])
const canConfirm = computed(() => op.allowed.value && nameMatches.value && !op.running.value && !finished.value &&
  (!needsConfirmation(removedObjects.value) || deletesConfirmed.value))

function resourceText(r: HelmResource): string {
  return `${r.kind} ${r.namespace ? `${r.namespace}/` : ''}${r.name}`
}

async function confirm() {
  if (!canConfirm.value) return
  await op.run(props.target, 'uninstall', 0, keepHistory.value, '', props.signal,
    { expectedRevision: op.plan.value?.currentRevision })
  props.onDone?.()
}

function close() {
  emit('update:open', false)
}

const store = useActionDialogsStore()
const dialogId = `helm-uninstall-${useId()}`
watch(() => props.open, open => (open ? store.pushDialog(dialogId) : store.popDialog(dialogId)), { immediate: true })
onUnmounted(() => store.popDialog(dialogId))
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: close,
  onConfirm: () => void confirm(),
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium text-destructive">
          <Trash2 class="size-5 shrink-0" />
          Uninstall {{ target.name }}?
        </DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        Runs the chart's delete hooks and deletes the release's resources in {{ target.namespace }}.
      </DialogDescription>

      <div v-if="op.plan.value" class="flex flex-col gap-2 text-sm">
        <HelmRemovedObjects
          v-model="deletesConfirmed" :objects="removedObjects" :disabled="op.running.value || finished"
          :title="`Will be deleted, where this release owns them (${removedObjects.length}):`"
        />
        <p v-if="!removedObjects.length" class="text-muted-foreground" data-testid="helm-uninstall-nothing">
          Nothing of it is left in the cluster to delete.
        </p>
        <div v-if="op.plan.value.kept.length">
          <p class="text-muted-foreground">Stays (resource policy keep):</p>
          <ul class="mt-1 ml-5 list-disc max-h-24 overflow-y-auto text-xs" data-testid="helm-uninstall-kept">
            <li v-for="r in op.plan.value.kept" :key="resourceText(r)">{{ resourceText(r) }}</li>
          </ul>
        </div>
      </div>

      <label class="flex items-center gap-2 text-sm">
        <Checkbox v-model="keepHistory" :disabled="op.running.value || finished" />
        Keep history (the release stays as uninstalled and can be rolled back)
      </label>
      <div v-if="!finished" class="flex flex-col gap-1 text-sm">
        <span class="text-muted-foreground">Type <b class="font-mono">{{ target.name }}</b> to confirm:</span>
        <Input v-model="typedName" class="h-8" :disabled="op.running.value" data-testid="helm-uninstall-name" />
      </div>

      <HelmOperationStatus
        :plan="op.plan.value" :plan-loading="op.planLoading.value" :plan-error="op.planError.value"
        :running="op.running.value" :progress="op.progress.value" :result="op.result.value" :run-error="op.runError.value"
        :success-text="keepHistory ? 'Uninstalled; the history is kept.' : 'Uninstalled.'"
      />
      <KubectlEquivalent tool="helm" :commands="helmCommand" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="close">
          {{ finished ? 'Close' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button v-if="!finished" variant="destructive" tabindex="-1" :disabled="!canConfirm" data-testid="helm-uninstall-confirm" @click="confirm">
          Uninstall
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
