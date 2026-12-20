<!--
  HelmChartUpgradeDialog — upgrade the latest revision to another version of
  its chart from a chart source, in three steps: choose (the source and the
  version, the values to apply, prefilled with the current ones), preview
  (Scout downloads the version and dry-runs it: what it deletes — a grave
  delete waits for a checkbox, reset by each preview —, the manifest change,
  the defaults it changes for values the user does not set and the whole
  change of the chart's own defaults, the user's values the new version no
  longer declares, the upgrade hooks it would run, what would stop the
  apply), apply (progress and result).
  The whole chart renders, subcharts included as the new archive vendors them.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, useId, watch } from 'vue'
import { AlertTriangle, ArrowUpCircle } from 'lucide-vue-next'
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
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform } from '@/lib/kubectlEquivalent'
import { helmChartRef, helmRepoAddCommand, helmUpgradeValuesCommand } from '@/lib/helmEquivalent'
import { useScoutClient } from '@/services/scoutClient'
import {
  helmErrorMessage,
  type HelmChartSourceVersions,
  type HelmChartUpgradePreview,
  type HelmReleaseDetail,
  type HelmSource,
} from '@/services/adapters/types-helm'
import HelmChangedDefaults from './HelmChangedDefaults.vue'
import HelmOperationStatus from './HelmOperationStatus.vue'
import HelmPicker from './HelmPicker.vue'
import HelmRemovedObjects from './HelmRemovedObjects.vue'
import { needsConfirmation } from './removedObjects'
import HelmPreviewHooks from './HelmPreviewHooks.vue'
import HelmPreviewProblems from './HelmPreviewProblems.vue'
import { defaultChartVersion, parseValuesYaml, PREVIEW_SIZE } from './helmView'
import { useHelmOperation } from './useHelmOperation'
import type { HelmReleaseRef } from './useHelmRelease'

const props = defineProps<{
  open: boolean
  target: HelmReleaseRef
  detail: HelmReleaseDetail
  /** The source and version picked in the versions list, when opened from it. */
  initial?: { source: string; version: string }
  /** Called when the operation finished (a prop: a closed dialog emits nothing). */
  onDone?: () => void
  /** Stops listening when the page goes away; the operation runs on. */
  signal?: AbortSignal
}>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()
const editorBox = ref<HTMLElement | null>(null)

const client = useScoutClient()
const op = useHelmOperation()
type Step = 'choose' | 'preview'
const step = ref<Step>('choose')
const chart = computed(() => props.detail.summary.chart)
const installed = computed(() => props.detail.summary.chartVersion)

const sources = shallowRef<HelmSource[]>([])
const holders = shallowRef<HelmChartSourceVersions[] | null>(null)
const loadError = ref('')
const sourceName = ref('')
const version = ref('')
const text = ref('')
const showChanges = ref(false)
const preview = shallowRef<HelmChartUpgradePreview | null>(null)
const previewError = ref('')
const previewing = ref(false)
const deletesConfirmed = ref(false)
const view = ref<'manifest' | 'defaults'>('manifest')
/** Sources that could not be read ("name (reason)"): shown only when no source holds the chart. */
const sourceErrors = ref<string[]>([])
// Closing the dialog stops asking the sources (gRPC-Web).
const life = new AbortController()
onUnmounted(() => life.abort())

async function loadVersions() {
  holders.value = null
  loadError.value = ''
  if (!client.listHelmSources || !client.getHelmChartVersions) return
  try {
    const configured = await client.listHelmSources()
    sources.value = configured.sources
    if (!configured.outboundEnabled || configured.sources.length === 0) {
      holders.value = []
      return
    }
    const summary = props.detail.summary
    const project = { home: summary.chartHome ?? '', sources: summary.chartSources ?? [] }
    const all = await client.getHelmChartVersions(chart.value, installed.value, project, life.signal)
    sourceErrors.value = all.filter(entry => entry.error).map(entry => `${entry.source} (${entry.error})`)
    // Another project's chart of the same name is no upgrade for this one.
    const found = all.filter(entry => !entry.error && !entry.foreign && entry.versions.length > 0)
    holders.value = found
    const picked = defaultChartVersion(found, props.initial)
    sourceName.value = picked.source
    version.value = picked.version
  } catch (err) {
    if (!life.signal.aborted) loadError.value = helmErrorMessage(err)
  }
}

watch(() => props.open, open => {
  if (!open) return
  step.value = 'choose'
  text.value = props.detail.userValuesYaml
  showChanges.value = false
  preview.value = null
  previewError.value = ''
  sourceName.value = ''
  sourceErrors.value = []
  version.value = ''
  void loadVersions()
  void op.loadPlan(props.target, 'upgrade-chart')
}, { immediate: true })

// Another source or version makes a preview stale.
watch([sourceName, version], () => {
  preview.value = null
  previewError.value = ''
})
// A confirmation is for the deletes it was given for: going back drops it.
watch(step, () => { deletesConfirmed.value = false })
// A source switch picks that source's own default version.
function pickSource(name: string) {
  if (name === sourceName.value) return
  const entry = holders.value?.find(h => h.source === name)
  sourceName.value = name
  version.value = entry ? defaultChartVersion([entry]).version : ''
}

const sourceOptions = computed(() => (holders.value ?? []).map(h => ({ value: h.source, label: h.source })))
const versions = computed(() => holders.value?.find(h => h.source === sourceName.value)?.versions ?? [])
const versionOptions = computed(() => versions.value.map(v => ({
  value: v.version,
  label: [v.version, v.appVersion && `app ${v.appVersion}`, v.version === installed.value && 'installed'].filter(Boolean).join(' · '),
})))
const selected = computed(() => versions.value.find(v => v.version === version.value))
const source = computed(() => sources.value.find(s => s.name === sourceName.value))

const validation = computed(() => {
  const parsed = parseValuesYaml(text.value)
  return 'error' in parsed ? parsed.error : ''
})
const finished = computed(() => !!op.result.value || !!op.runError.value)
const canPreview = computed(() => !!version.value && !validation.value && !previewing.value)
const previewBlocks = computed(() => !!preview.value && (preview.value.denied.length > 0 || preview.value.applyErrors.length > 0))
const deletesOk = computed(() => !needsConfirmation(preview.value?.removedObjects ?? []) || deletesConfirmed.value)
const canApply = computed(() => step.value === 'preview' && !!preview.value && !previewBlocks.value && deletesOk.value &&
  op.allowed.value && !op.running.value && !finished.value)

const desktop = isDesktopMode()
const helmCommand = computed(() => {
  if (!source.value || !version.value) return []
  const upgrade = helmUpgradeValuesCommand(
    { clusterId: props.target.cluster, namespace: props.target.namespace, name: props.target.name },
    helmChartRef(source.value, chart.value), version.value, contextOfPlatform(desktop), op.plan.value?.timeoutSeconds ?? 0)
  // The user's own Helm already knows its repositories; the server's may not.
  const add = source.value.origin === 'helm' ? '' : helmRepoAddCommand(source.value)
  return add ? [add, upgrade] : [upgrade]
})

async function toPreview() {
  if (!canPreview.value || !client.previewHelmChartUpgrade) return
  previewing.value = true
  previewError.value = ''
  preview.value = null
  deletesConfirmed.value = false
  view.value = 'manifest'
  step.value = 'preview'
  try {
    const t = props.target
    preview.value = await client.previewHelmChartUpgrade(t.cluster, t.namespace, t.name, sourceName.value, version.value, text.value)
  } catch (err) {
    previewError.value = helmErrorMessage(err)
  } finally {
    previewing.value = false
  }
}

async function apply() {
  if (!canApply.value) return
  const shown = preview.value!
  await op.run(props.target, 'upgrade-chart', 0, false, text.value, props.signal, {
    source: sourceName.value, chartVersion: version.value,
    expectedRevision: shown.revision, chartDigest: shown.chartDigest,
  })
  props.onDone?.()
}

// Esc in the editor closes its own widgets (suggestions, find): it must not
// close the dialog and lose the edits.
function cancel() {
  if (step.value === 'choose' && editorBox.value?.contains(document.activeElement)) return
  emit('update:open', false)
}

const store = useActionDialogsStore()
const dialogId = `helm-chart-upgrade-${useId()}`
watch(() => props.open, open => (open ? store.pushDialog(dialogId) : store.popDialog(dialogId)), { immediate: true })
onUnmounted(() => store.popDialog(dialogId))
// Enter belongs to the editor while choosing; the buttons drive the steps.
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: cancel,
  onConfirm: () => { if (step.value === 'preview') void apply() },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" :class="step === 'preview' ? PREVIEW_SIZE : 'max-w-2xl'">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <ArrowUpCircle class="size-5 shrink-0" />
          {{ step === 'choose' ? `Upgrade ${target.name}` : `Upgrade ${target.name} to ${chart}-${version}?` }}
        </DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        <template v-if="step === 'choose'">
          Installed: {{ chart }}-{{ installed }}. The values replace the previous ones as a whole; the whole chart
          renders, its subcharts as the new version ships them.
        </template>
        <template v-else>
          The change. Each object was dry-run applied with your permissions; nothing is changed yet.
        </template>
      </DialogDescription>

      <template v-if="step === 'choose'">
        <p v-if="loadError" class="text-sm text-status-error">Could not read the chart sources: {{ loadError }}</p>
        <p v-else-if="!holders" class="text-sm text-muted-foreground">Asking the chart sources…</p>
        <div v-else-if="holders.length === 0" class="space-y-1" data-testid="helm-upgrade-no-source">
          <p class="text-sm text-muted-foreground">
            {{ sourceErrors.length ? `No readable chart source holds ${chart}.` : `No configured chart source holds ${chart}.` }}
          </p>
          <!-- Only here: they may be why nothing holds it. With a source to
               upgrade from, the others' troubles are beside the point. -->
          <p v-if="sourceErrors.length" class="text-xs text-muted-foreground" data-testid="helm-upgrade-source-errors">
            Not read: {{ sourceErrors.join('; ') }}
          </p>
        </div>
        <div v-else class="flex flex-wrap items-center gap-2 text-sm">
          <template v-if="sourceOptions.length > 1">
            <span class="text-muted-foreground">Source</span>
            <HelmPicker :model-value="sourceName" :options="sourceOptions" label="Chart source" @update:model-value="pickSource" />
          </template>
          <span v-else class="text-muted-foreground">From {{ sourceName }}</span>
          <span class="text-muted-foreground">Version</span>
          <HelmPicker v-model="version" :options="versionOptions" label="Chart version" />
          <a
            v-if="selected?.changelog" :href="selected.changelog" target="_blank" rel="noopener noreferrer"
            class="text-xs underline underline-offset-2"
          >changelog</a>
        </div>
        <div class="flex items-center justify-between">
          <span class="text-xs text-muted-foreground">Values</span>
          <Button variant="ghost" size="sm" class="h-7 text-xs" @click="showChanges = !showChanges">
            {{ showChanges ? 'Edit' : 'Show changes' }}
          </Button>
        </div>
        <div ref="editorBox" class="h-60 rounded-sm border border-border overflow-hidden" data-testid="helm-upgrade-editor">
          <ReadOnlyDiff v-if="showChanges" :original="detail.userValuesYaml" :modified="text" />
          <CodeEditor v-else v-model="text" />
        </div>
        <p v-if="validation" class="text-sm text-status-error" data-testid="helm-upgrade-invalid">{{ validation }}</p>
      </template>

      <template v-else>
        <p v-if="previewing" class="text-sm text-muted-foreground">Downloading and rendering…</p>
        <p v-else-if="previewError" class="text-sm text-status-error" data-testid="helm-upgrade-preview-error">{{ previewError }}</p>
        <div v-else-if="preview" class="flex-1 min-h-0 flex flex-col gap-2">
          <HelmRemovedObjects
            v-model="deletesConfirmed" :objects="preview.removedObjects" :disabled="op.running.value || finished"
          />
          <HelmChangedDefaults :changes="preview.changedDefaults" :more="preview.moreChangedDefaults" />
          <div
            v-if="preview.droppedValues.length"
            class="flex items-start gap-2 rounded-sm bg-status-warning/10 p-2 text-sm text-status-warning"
            data-testid="helm-upgrade-dropped"
          >
            <AlertTriangle class="size-4 mt-0.5 shrink-0" />
            <div>
              <p>You set values the new version's defaults no longer declare; the chart may ignore them:</p>
              <p class="mt-1 text-xs font-mono break-words">{{ preview.droppedValues.join(', ') }}</p>
            </div>
          </div>
          <HelmPreviewProblems
            :denied="preview.denied" :apply-errors="preview.applyErrors"
            :permissions-unknown="preview.permissionsUnknown" subject="this version"
          />
          <HelmPreviewHooks :hooks="preview.hooks" />
          <div class="flex items-center gap-1">
            <Button
              :variant="view === 'manifest' ? 'secondary' : 'ghost'" size="sm" class="h-7 text-xs"
              data-testid="helm-upgrade-view-manifest" @click="view = 'manifest'"
            >Manifest</Button>
            <Button
              :variant="view === 'defaults' ? 'secondary' : 'ghost'" size="sm" class="h-7 text-xs"
              data-testid="helm-upgrade-view-defaults" @click="view = 'defaults'"
            >Chart defaults</Button>
            <span v-if="preview.appVersion" class="ml-auto text-xs text-muted-foreground">
              app {{ detail.summary.appVersion || '—' }} → {{ preview.appVersion }}
            </span>
          </div>
          <div class="flex-1 min-h-48 rounded-sm border border-border overflow-hidden">
            <ReadOnlyDiff v-if="view === 'manifest'" :original="detail.manifest" :modified="preview.manifest" />
            <ReadOnlyDiff v-else :original="preview.defaultValuesFrom" :modified="preview.defaultValuesTo" />
          </div>
        </div>
      </template>

      <HelmOperationStatus
        :plan="op.plan.value" :plan-loading="op.planLoading.value" :plan-error="op.planError.value"
        :running="op.running.value" :progress="op.progress.value" :result="op.result.value" :run-error="op.runError.value"
        :success-text="`Upgraded to ${chart}-${version}.`"
      />
      <KubectlEquivalent v-if="helmCommand.length" tool="helm" :commands="helmCommand" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="emit('update:open', false)">
          {{ finished ? 'Close' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button v-if="step === 'preview' && !finished && !op.running.value" variant="outline" tabindex="-1" @click="step = 'choose'">
          Back
        </Button>
        <Button v-if="step === 'choose'" tabindex="-1" :disabled="!canPreview" data-testid="helm-upgrade-preview" @click="toPreview">
          Preview
        </Button>
        <Button v-else-if="!finished" tabindex="-1" :disabled="!canApply" data-testid="helm-upgrade-apply" @click="apply">
          Apply
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
