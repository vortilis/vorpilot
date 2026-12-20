<!--
  HelmMapAPIsDialog — map the APIs a release's records name that the cluster
  no longer serves. Lists what the plan maps (hooks marked; an object whose
  kind no version serves is removed from the records), says what the mapping
  does and does not do — for a release stuck pending, that the stuck
  operation ends with its revision mapped — then the progress and result.
  Nothing in the cluster changes: Helm only writes a new revision of the
  records, which the next upgrade builds from. The run carries the revision and the mapping the plan
  showed: a release changed meanwhile is refused. Emits done after an
  operation finished, so the page reloads the release.
-->
<script setup lang="ts">
import { computed, onUnmounted, useId, watch } from 'vue'
import { Replace } from 'lucide-vue-next'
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
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform } from '@/lib/kubectlEquivalent'
import { helmMapAPIsCommands } from '@/lib/helmEquivalent'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import HelmOperationStatus from './HelmOperationStatus.vue'
import { useHelmOperation } from './useHelmOperation'
import type { HelmReleaseRef } from './useHelmRelease'

const props = defineProps<{
  open: boolean
  target: HelmReleaseRef
  /** The latest revision's status, when the page holds it: a pending one is what gets mapped. */
  latestStatus?: string
  /**
   * Called when the operation finished — a prop, not an event: a dialog
   * closed mid-operation is unmounted, and its events go nowhere.
   */
  onDone?: () => void
  /** Stops listening when the page goes away; the operation runs on. */
  signal?: AbortSignal
}>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()

const op = useHelmOperation()

watch(() => props.open, open => {
  if (open) void op.loadPlan(props.target, 'map-apis')
}, { immediate: true })

const mappings = computed(() => op.plan.value?.mappedApis ?? [])
const pending = computed(() => !!props.latestStatus?.startsWith('pending-'))
const desktop = isDesktopMode()
const helmCommands = computed(() => helmMapAPIsCommands(
  { clusterId: props.target.cluster, namespace: props.target.namespace, name: props.target.name },
  contextOfPlatform(desktop)))
const finished = computed(() => !!op.result.value || !!op.runError.value)
const canConfirm = computed(() => op.allowed.value && mappings.value.length > 0 && !op.running.value && !finished.value)

async function confirm() {
  if (!canConfirm.value) return
  const plan = op.plan.value!
  await op.run(props.target, 'map-apis', 0, false, '', props.signal,
    { expectedRevision: plan.currentRevision, mappingDigest: plan.mappingDigest })
  props.onDone?.()
}

function close() {
  emit('update:open', false)
}

const store = useActionDialogsStore()
const dialogId = `helm-map-apis-${useId()}`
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
          <Replace class="size-5 shrink-0" />
          Map removed APIs of {{ target.name }}?
        </DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1 space-y-1.5">
        <span class="block">
          Helm builds the release's current objects from its stored records, which name APIs this cluster no longer
          serves, so an upgrade fails. This writes a new revision of the records with each such API replaced by one the
          cluster serves. An object whose kind no version serves is dropped from the records: its API is gone, so the
          object cannot exist in the cluster.
        </span>
        <span class="block">
          Nothing in the cluster changes. Upgrade the release next. Do not roll back past this revision: the older ones
          still name the removed APIs.
        </span>
      </DialogDescription>
      <p
        v-if="pending" class="rounded-sm bg-status-warning/10 px-3 py-2 text-sm text-status-warning"
        data-testid="helm-map-apis-pending"
      >
        The release is stuck in {{ latestStatus }}. As helm mapkubeapis does, the mapped copy of this revision becomes
        the deployed one and the stuck operation ends. Whatever it left half applied stays as it is: upgrade the
        release next to bring the cluster in line.
      </p>

      <ul
        v-if="mappings.length > 0"
        class="max-h-56 overflow-y-auto rounded-sm border border-border divide-y divide-border text-xs"
        data-testid="helm-map-apis-list"
      >
        <li v-for="(m, i) in mappings" :key="i" class="flex flex-wrap items-baseline gap-x-2 px-2 py-1.5">
          <span class="font-medium">{{ m.resource.kind }}</span>
          <span>{{ m.resource.namespace ? `${m.resource.namespace}/` : '' }}{{ m.resource.name }}</span>
          <span v-if="m.hook" class="rounded-sm bg-muted px-1 text-muted-foreground">hook</span>
          <span class="ml-auto font-mono text-muted-foreground">
            {{ m.fromApiVersion }} →
            <template v-if="m.toApiVersion">{{ m.toApiVersion }}</template>
            <span v-else class="font-sans text-status-warning">dropped from the records</span>
          </span>
        </li>
      </ul>

      <HelmOperationStatus
        :plan="op.plan.value" :plan-loading="op.planLoading.value" :plan-error="op.planError.value"
        :running="op.running.value" :progress="op.progress.value" :result="op.result.value" :run-error="op.runError.value"
        success-text="Mapped: upgrade the release next."
      />
      <KubectlEquivalent tool="helm" :commands="helmCommands" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="close">
          {{ finished ? 'Close' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button v-if="!finished" tabindex="-1" :disabled="!canConfirm" data-testid="helm-map-apis-confirm" @click="confirm">
          Map
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
