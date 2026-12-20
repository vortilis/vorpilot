<!--
  HelmRollbackDialog — confirm and run a rollback to a revision, or a redeploy
  (a rollback to the current revision). Shows the manifest change, what it
  deletes (a grave delete waits for a checkbox), what the plan found
  (permissions, the release this server runs from, GitOps), then the progress
  and result. The run carries the revision the plan saw: a release changed
  meanwhile is refused. Emits done after an operation finished, so the page
  reloads the release and its history.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, useId, watch } from 'vue'
import { History, RotateCcw } from 'lucide-vue-next'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import ReadOnlyDiff from '@/components/ReadOnlyDiff.vue'
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform } from '@/lib/kubectlEquivalent'
import { helmRollbackCommand } from '@/lib/helmEquivalent'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useScoutClient } from '@/services/scoutClient'
import { helmErrorMessage } from '@/services/adapters/types-helm'
import HelmOperationStatus from './HelmOperationStatus.vue'
import HelmRemovedObjects from './HelmRemovedObjects.vue'
import { needsConfirmation } from './removedObjects'
import { useHelmOperation } from './useHelmOperation'
import type { HelmReleaseRef } from './useHelmRelease'

const props = defineProps<{
  open: boolean
  target: HelmReleaseRef
  /** The revision to roll back to; the current one for a redeploy. */
  revision: number
  currentRevision: number
  /** The latest revision's manifest; '' when the page does not hold it. */
  currentManifest: string
  /** The release was uninstalled with its history: the rollback restores it. */
  restore?: boolean
  /**
   * Called when the operation finished — a prop, not an event: a dialog
   * closed mid-operation is unmounted, and its events go nowhere.
   */
  onDone?: () => void
  /** Stops listening when the page goes away; the operation runs on. */
  signal?: AbortSignal
}>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()

const client = useScoutClient()
const op = useHelmOperation()
// Fixed when the dialog opens: the page reloads after the operation, and the
// new current revision must not turn a finished redeploy into a rollback.
const redeploy = ref(props.revision === props.currentRevision)
const restoring = ref(!!props.restore)
const currentText = ref('')
const targetManifest = ref('')
const manifestError = ref('')
const deletesConfirmed = ref(false)

async function manifestOf(revision: number): Promise<string> {
  const t = props.target
  return client.getHelmRelease ? (await client.getHelmRelease(t.cluster, t.namespace, t.name, revision)).manifest : ''
}

// The page passes the latest manifest when it shows the latest revision;
// otherwise (History of an older one) the dialog reads it.
watch(() => props.open, async open => {
  if (!open) return
  redeploy.value = props.revision === props.currentRevision
  restoring.value = !!props.restore
  currentText.value = props.currentManifest
  targetManifest.value = redeploy.value ? props.currentManifest : ''
  manifestError.value = ''
  deletesConfirmed.value = false
  void op.loadPlan(props.target, 'rollback', props.revision)
  if (redeploy.value) return
  try {
    const [current, target] = await Promise.all([
      currentText.value ? Promise.resolve(currentText.value) : manifestOf(0),
      manifestOf(props.revision),
    ])
    currentText.value = current
    targetManifest.value = target
  } catch (err) {
    manifestError.value = helmErrorMessage(err)
  }
}, { immediate: true })

const title = computed(() => {
  if (restoring.value) return `Restore ${props.target.name} from revision ${props.revision}?`
  return redeploy.value
    ? `Redeploy ${props.target.name} (revision ${props.revision})?`
    : `Roll back ${props.target.name} to revision ${props.revision}?`
})
const verb = computed(() => (restoring.value ? 'Restore' : redeploy.value ? 'Redeploy' : 'Roll back'))
const successText = computed(() => {
  if (restoring.value) return `Restored from revision ${props.revision}.`
  return redeploy.value ? 'Redeployed.' : `Rolled back to revision ${props.revision}.`
})
const desktop = isDesktopMode()
const helmCommand = computed(() => [helmRollbackCommand(
  { clusterId: props.target.cluster, namespace: props.target.namespace, name: props.target.name },
  props.revision, contextOfPlatform(desktop), op.plan.value?.timeoutSeconds ?? 0)])
const finished = computed(() => !!op.result.value || !!op.runError.value)
const removed = computed(() => op.plan.value?.removedObjects ?? [])
const canConfirm = computed(() => op.allowed.value && !op.running.value && !finished.value &&
  (!needsConfirmation(removed.value) || deletesConfirmed.value))

async function confirm() {
  if (!canConfirm.value) return
  await op.run(props.target, 'rollback', props.revision, false, '', props.signal,
    { expectedRevision: op.plan.value?.currentRevision })
  props.onDone?.()
}

function close() {
  emit('update:open', false)
}

const store = useActionDialogsStore()
const dialogId = `helm-rollback-${useId()}`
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
    <DialogContent ref="dialogRef" class="max-w-2xl">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <RotateCcw v-if="redeploy" class="size-5 shrink-0" />
          <History v-else class="size-5 shrink-0" />
          {{ title }}
        </DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        <template v-if="restoring">
          The release was uninstalled with its history: this brings its resources back from revision {{ revision }}'s
          manifest and values, as a new revision.
        </template>
        <template v-else-if="redeploy">
          Applies the current revision's manifest again as a new revision. Only fields written in the manifest are
          restored; anything else changed by hand stays.
        </template>
        <template v-else>
          Applies revision {{ revision }}'s manifest and values as a new revision; the chart is not needed.
        </template>
      </DialogDescription>

      <div v-if="!redeploy" class="h-64 rounded-sm border border-border overflow-hidden">
        <p v-if="manifestError" class="p-2 text-sm text-status-error">Could not read revision {{ revision }}: {{ manifestError }}</p>
        <ReadOnlyDiff v-else :original="currentText" :modified="targetManifest" />
      </div>
      <HelmRemovedObjects v-model="deletesConfirmed" :objects="removed" :disabled="op.running.value || finished" />

      <HelmOperationStatus
        :plan="op.plan.value" :plan-loading="op.planLoading.value" :plan-error="op.planError.value"
        :running="op.running.value" :progress="op.progress.value" :result="op.result.value" :run-error="op.runError.value"
        :success-text="successText"
      />
      <KubectlEquivalent tool="helm" :commands="helmCommand" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="close">
          {{ finished ? 'Close' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button v-if="!finished" tabindex="-1" :disabled="!canConfirm" data-testid="helm-rollback-confirm" @click="confirm">
          {{ verb }}
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
