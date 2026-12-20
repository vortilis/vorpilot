<!--
  HelmValuesDialog — new values for the latest revision, in three steps:
  edit (with a diff to the previous values), preview (what it deletes — a
  grave delete waits for a checkbox, reset by each preview — and the manifest
  change from Scout's server dry run), apply (progress and result). A chart with
  subcharts renders the parent only by default (with its warning; values
  aimed at a subchart are refused here before the preview, and by Scout
  whatever the client does), or in full when Scout can fetch the subcharts:
  then subchart values apply, and versions no lock pins are confirmed before
  the apply.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, useId, watch } from 'vue'
import { AlertTriangle, FileCode2 } from 'lucide-vue-next'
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
import CodeEditor from '@/components/CodeEditor.vue'
import ReadOnlyDiff from '@/components/ReadOnlyDiff.vue'
import ReadOnlyCode from '@/components/ReadOnlyCode.vue'
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform } from '@/lib/kubectlEquivalent'
import { helmUpgradeValuesCommand } from '@/lib/helmEquivalent'
import { useScoutClient } from '@/services/scoutClient'
import { helmErrorMessage, type HelmReleaseDetail, type HelmValuesPreview } from '@/services/adapters/types-helm'
import HelmOperationStatus from './HelmOperationStatus.vue'
import HelmPreviewHooks from './HelmPreviewHooks.vue'
import HelmPreviewProblems from './HelmPreviewProblems.vue'
import HelmRemovedObjects from './HelmRemovedObjects.vue'
import HelmSubchartVersions from './HelmSubchartVersions.vue'
import { needsConfirmation } from './removedObjects'
import { parseValuesYaml, PREVIEW_SIZE, subchartValueChanges } from './helmView'
import { useHelmOperation } from './useHelmOperation'
import type { HelmReleaseRef } from './useHelmRelease'

const props = defineProps<{
  open: boolean
  target: HelmReleaseRef
  detail: HelmReleaseDetail
  /** Called when the operation finished (a prop: a closed dialog emits nothing). */
  onDone?: () => void
  /** Stops listening when the page goes away; the operation runs on. */
  signal?: AbortSignal
}>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()
const editorBox = ref<HTMLElement | null>(null)

const client = useScoutClient()
const op = useHelmOperation()
type Step = 'edit' | 'preview'
const step = ref<Step>('edit')
const text = ref('')
/** The editor's view: edit, the diff to the previous values, or every value (read-only). */
type View = 'edit' | 'changes' | 'all'
const VIEWS: { value: View; label: string }[] = [
  { value: 'edit', label: 'Edit' }, { value: 'changes', label: 'Changes' }, { value: 'all', label: 'All values' },
]
const view = ref<View>('edit')
const preview = ref<HelmValuesPreview | null>(null)
const previewError = ref('')
const previewing = ref(false)
/** Render the whole chart, subcharts fetched (only with subcharts). */
const full = ref(false)
const rangesConfirmed = ref(false)
const deletesConfirmed = ref(false)
// A confirmation is for the deletes it was given for: going back drops it.
watch(step, () => { deletesConfirmed.value = false })

watch(() => props.open, open => {
  if (!open) return
  step.value = 'edit'
  text.value = props.detail.userValuesYaml
  view.value = 'edit'
  preview.value = null
  previewError.value = ''
  full.value = false
  void op.loadPlan(props.target, 'upgrade-values')
}, { immediate: true })
watch(full, () => { preview.value = null })

const hasSubcharts = computed(() => props.detail.subcharts.length > 0)
/** Why the full render is off: '' once the plan says it can run. */
const fullUnavailable = computed(() => {
  if (!op.plan.value) return op.planLoading.value ? 'checking whether the subcharts can be fetched' : 'the plan could not be checked'
  return op.plan.value.fullRenderUnavailable
})
const previous = computed(() => {
  const parsed = parseValuesYaml(props.detail.userValuesYaml)
  return 'values' in parsed ? parsed.values : {}
})
const validation = computed(() => {
  const parsed = parseValuesYaml(text.value)
  if ('error' in parsed) return parsed.error
  if (full.value) return ''
  const changed = subchartValueChanges(props.detail.subcharts, previous.value, parsed.values)
  return changed.length
    ? `Subchart values cannot change in this mode (only the parent chart is rendered): ${changed.join(', ')}`
    : ''
})
const unchanged = computed(() => text.value.trim() === props.detail.userValuesYaml.trim())
const finished = computed(() => !!op.result.value || !!op.runError.value)
// A full render with the same values still renders the subcharts afresh.
const canPreview = computed(() => !validation.value && (full.value || !unchanged.value) && !previewing.value)
/** The preview found what would stop the apply: missing permissions, refusals. */
const previewBlocks = computed(() => !!preview.value && (preview.value.denied.length > 0 || preview.value.applyErrors.length > 0))
/** Versions picked within a range, which the user confirms. */
const pins = computed(() => Object.fromEntries((preview.value?.subchartVersions ?? [])
  .filter(v => v.fromRange).map(v => [v.valuesKey, v.version])))
const rangesOk = computed(() => Object.keys(pins.value).length === 0 || rangesConfirmed.value)
const deletesOk = computed(() => !needsConfirmation(preview.value?.removedObjects ?? []) || deletesConfirmed.value)
const canApply = computed(() => step.value === 'preview' && !!preview.value && !previewBlocks.value && rangesOk.value &&
  deletesOk.value && op.allowed.value && !op.running.value && !finished.value)

const desktop = isDesktopMode()
const helmCommand = computed(() => [helmUpgradeValuesCommand(
  { clusterId: props.target.cluster, namespace: props.target.namespace, name: props.target.name },
  props.detail.summary.chart, props.detail.summary.chartVersion, contextOfPlatform(desktop),
  op.plan.value?.timeoutSeconds ?? 0)])

async function toPreview() {
  if (!canPreview.value || !client.previewHelmValues) return
  previewing.value = true
  previewError.value = ''
  preview.value = null
  rangesConfirmed.value = false
  deletesConfirmed.value = false
  step.value = 'preview'
  try {
    const t = props.target
    preview.value = await client.previewHelmValues(t.cluster, t.namespace, t.name, text.value, full.value)
  } catch (err) {
    previewError.value = helmErrorMessage(err)
  } finally {
    previewing.value = false
  }
}

async function apply() {
  if (!canApply.value) return
  const shown = preview.value!
  await op.run(props.target, 'upgrade-values', 0, false, text.value, props.signal, {
    expectedRevision: shown.revision,
    ...(full.value && {
      fullRender: true, subchartVersions: pins.value,
      subchartDigests: Object.fromEntries(shown.subchartVersions.map(v => [v.valuesKey, v.digest])),
    }),
  })
  props.onDone?.()
}

// Esc in the editor closes its own widgets (suggestions, find): it must not
// close the dialog and lose the edits.
function cancel() {
  if (step.value === 'edit' && editorBox.value?.contains(document.activeElement)) return
  close()
}

function confirm() {
  if (step.value === 'edit') void toPreview()
  else void apply()
}

function close() {
  emit('update:open', false)
}

const store = useActionDialogsStore()
const dialogId = `helm-values-${useId()}`
watch(() => props.open, open => (open ? store.pushDialog(dialogId) : store.popDialog(dialogId)), { immediate: true })
onUnmounted(() => store.popDialog(dialogId))
// Enter belongs to the editor while editing; the buttons drive the steps.
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: cancel,
  onConfirm: () => { if (step.value === 'preview') confirm() },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" :class="step === 'preview' ? PREVIEW_SIZE : 'max-w-2xl'">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <FileCode2 class="size-5 shrink-0" />
          {{ step === 'edit' ? `Edit values of ${target.name}` : `Apply new values to ${target.name}?` }}
        </DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        <template v-if="step === 'edit'">
          The user values of revision {{ detail.summary.revision }}. They replace the previous ones as a whole; the
          chart is the one this revision was installed from ({{ detail.summary.chart }}-{{ detail.summary.chartVersion }}).
        </template>
        <template v-else>
          The manifest change. Each object was dry-run applied with your permissions; nothing is changed yet.
        </template>
      </DialogDescription>

      <template v-if="step === 'edit'">
        <div v-if="hasSubcharts" class="flex flex-col gap-1 text-sm" data-testid="helm-values-mode">
          <div class="flex items-center gap-1">
            <span class="mr-1 text-xs text-muted-foreground">Render</span>
            <Button
              :variant="full ? 'ghost' : 'secondary'" size="sm" class="h-7 text-xs"
              data-testid="helm-values-mode-parent" @click="full = false"
            >Parent chart only</Button>
            <Button
              :variant="full ? 'secondary' : 'ghost'" size="sm" class="h-7 text-xs" :disabled="!!fullUnavailable"
              data-testid="helm-values-mode-full" @click="full = true"
            >Full chart</Button>
          </div>
          <p class="text-xs text-muted-foreground">
            <template v-if="full">The subcharts are fetched from their repositories; their values, conditions and tags apply.</template>
            <template v-else-if="fullUnavailable">
              Full chart is unavailable: {{ fullUnavailable }}. When a chart source holds this chart, Upgrade to the
              installed version renders it whole with new values.
            </template>
            <template v-else>Helm keeps no subcharts in a release: here they stay as they are. Full chart fetches them.</template>
          </p>
        </div>
        <div class="flex items-center gap-1">
          <span class="mr-auto text-xs text-muted-foreground">
            {{ view === 'all' ? 'All values (read-only): the defaults as deployed, subcharts\' included, with yours' : 'Your values' }}
          </span>
          <Button
            v-for="option in VIEWS" :key="option.value"
            :variant="view === option.value ? 'secondary' : 'ghost'" size="sm" class="h-7 text-xs"
            :data-testid="`helm-values-view-${option.value}`" @click="view = option.value"
          >{{ option.label }}</Button>
        </div>
        <div ref="editorBox" class="h-72 rounded-sm border border-border overflow-hidden" data-testid="helm-values-editor">
          <ReadOnlyDiff v-if="view === 'changes'" :original="detail.userValuesYaml" :modified="text" />
          <ReadOnlyCode v-else-if="view === 'all'" :text="detail.computedValuesYaml" />
          <CodeEditor v-else v-model="text" />
        </div>
        <p v-if="!detail.userValuesYaml.trim() && view === 'edit'" class="text-xs text-muted-foreground">
          The release was installed with no values of its own: everything comes from the chart's defaults (All values).
        </p>
        <p v-if="validation" class="text-sm text-status-error" data-testid="helm-values-invalid">{{ validation }}</p>
      </template>

      <template v-else>
        <p v-if="previewing" class="text-sm text-muted-foreground">Rendering…</p>
        <p v-else-if="previewError" class="text-sm text-status-error" data-testid="helm-values-preview-error">{{ previewError }}</p>
        <div v-else-if="preview" class="flex-1 min-h-0 flex flex-col gap-2">
          <HelmRemovedObjects
            v-model="deletesConfirmed" :objects="preview.removedObjects" :disabled="op.running.value || finished"
          />
          <div
            v-if="preview.parentOnly"
            class="flex items-start gap-2 rounded-sm bg-status-warning/10 p-2 text-sm text-status-warning"
            data-testid="helm-values-parent-only"
          >
            <AlertTriangle class="size-4 mt-0.5 shrink-0" />
            <div>
              <p>Only the parent chart is rendered: Helm keeps no subchart templates in a release.</p>
              <ul class="mt-1 ml-4 list-disc text-xs">
                <li>The subcharts stay exactly as in the previous revision.</li>
                <li>
                  Changes to global and other shared values do not reach them<template v-if="preview.globalChanges.length">
                    (changed here: {{ preview.globalChanges.join(', ') }})</template>.
                </li>
                <li>A subchart cannot be turned on or off through values; its resources stay.</li>
                <li>Subchart hooks run as they were.</li>
              </ul>
            </div>
          </div>
          <HelmSubchartVersions
            v-if="full" v-model:confirmed="rangesConfirmed"
            :versions="preview.subchartVersions" :disabled="preview.disabledSubcharts"
          />
          <HelmPreviewProblems
            :denied="preview.denied" :apply-errors="preview.applyErrors"
            :permissions-unknown="preview.permissionsUnknown" subject="these values"
          />
          <HelmPreviewHooks :hooks="preview.hooks" />
          <div class="flex-1 min-h-48 rounded-sm border border-border overflow-hidden">
            <ReadOnlyDiff :original="detail.manifest" :modified="preview.manifest" />
          </div>
        </div>
      </template>

      <HelmOperationStatus
        :plan="op.plan.value" :plan-loading="op.planLoading.value" :plan-error="op.planError.value"
        :running="op.running.value" :progress="op.progress.value" :result="op.result.value" :run-error="op.runError.value"
        success-text="New values applied."
      />
      <KubectlEquivalent tool="helm" :commands="helmCommand" :with-context="desktop" />
      <p v-if="hasSubcharts && !full" class="text-xs text-muted-foreground">
        With the full chart the CLI renders the subcharts too, unlike this dialog.
      </p>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="close">
          {{ finished ? 'Close' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button v-if="step === 'preview' && !finished && !op.running.value" variant="outline" tabindex="-1" @click="step = 'edit'">
          Back
        </Button>
        <Button v-if="step === 'edit'" tabindex="-1" :disabled="!canPreview" data-testid="helm-values-preview" @click="toPreview">
          Preview
        </Button>
        <Button v-else-if="!finished" tabindex="-1" :disabled="!canApply" data-testid="helm-values-apply" @click="apply">
          Apply
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
