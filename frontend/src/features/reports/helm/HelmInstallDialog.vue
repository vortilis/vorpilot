<!--
  HelmInstallDialog — install a chart from a chart source (or, when on, from
  Artifact Hub: the repository the catalog names, the catalog's versions and
  marks, and a warning that anyone may publish there) as a new release,
  in three steps: find (HelmChartSearch), configure (the version, the chart's
  description, README, Kubernetes range and CRDs; namespace, whether to create
  it, the release name; the values to override — the editor starts empty, the
  chart's defaults beside it, and only the overrides are sent: sending the
  defaults would pin them in the release for good), preview (Scout checks the
  name, renders and checks each object with your permissions: what it
  creates, what stops it, what is checked later), install (progress and
  result, then a link to the release). The equivalent helm command follows
  the choices.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, useId, watch } from 'vue'
import { useRouter } from 'vue-router'
import { AlertTriangle, GitBranch, Info, PackagePlus, ShieldOff } from 'lucide-vue-next'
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
import CodeEditor from '@/components/CodeEditor.vue'
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform } from '@/lib/kubectlEquivalent'
import { helmChartRef, helmInstallCommand, helmRepoAddCommand, type HelmSourceRef } from '@/lib/helmEquivalent'
import { detectGitOpsFromLabels } from '@/composables/namespace/gitops-detection'
import { useScoutClient } from '@/services/scoutClient'
import {
  helmErrorMessage,
  type HelmChartDetails,
  type HelmChartSearchResult,
  type HelmChartVersion,
  type HelmInstallPreview,
  type HelmSource,
} from '@/services/adapters/types-helm'
import HelmChartSearch from './HelmChartSearch.vue'
import HelmOperationStatus from './HelmOperationStatus.vue'
import HelmPicker from './HelmPicker.vue'
import HelmPreviewHooks from './HelmPreviewHooks.vue'
import HelmPreviewProblems from './HelmPreviewProblems.vue'
import { artifactHubSourceRef, manifestObjects, parseValuesYaml, PREVIEW_SIZE } from './helmView'
import { useHelmOperation } from './useHelmOperation'

const props = defineProps<{
  open: boolean
  cluster: string
  /** The namespace the form starts with. */
  namespace?: string
  /** Called when the install finished (a prop: a closed dialog emits nothing). */
  onDone?: () => void
  /** Stops listening when the page goes away; the install runs on. */
  signal?: AbortSignal
}>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()

const client = useScoutClient()
const router = useRouter()
const op = useHelmOperation()
type Step = 'find' | 'configure' | 'preview'
const step = ref<Step>('find')
const editorBox = ref<HTMLElement | null>(null)

const sources = shallowRef<HelmSource[]>([])
const artifactHub = ref(false)
const picked = shallowRef<HelmChartSearchResult | null>(null)
const versions = shallowRef<HelmChartVersion[]>([])
const version = ref('')
const details = shallowRef<HelmChartDetails | null>(null)
const detailsError = ref('')
const formNamespace = ref('')
const createNamespace = ref(false)
const releaseName = ref('')
const text = ref('')
const view = ref<'values' | 'defaults' | 'readme'>('values')
const preview = shallowRef<HelmInstallPreview | null>(null)
const previewError = ref('')
const previewing = ref(false)
const gitops = ref<string[]>([])
let detailsRequest = 0

watch(() => props.open, open => {
  if (!open) return
  step.value = 'find'
  picked.value = null
  preview.value = null
  op.reset()
  formNamespace.value = props.namespace || 'default'
  createNamespace.value = false
  text.value = ''
  void client.listHelmSources?.().then(list => {
    sources.value = list.sources
    artifactHub.value = list.artifactHub
  }).catch(() => {})
}, { immediate: true })

/** Where the picked chart is, as the calls name it. */
const origin = computed(() => ({ source: picked.value?.source ?? '', artifactHubRepository: picked.value?.artifactHubRepository ?? '' }))
const fromArtifactHub = computed(() => !!picked.value?.artifactHubRepository)

async function pick(result: HelmChartSearchResult) {
  picked.value = result
  releaseName.value = result.name
  version.value = result.version
  versions.value = []
  step.value = 'configure'
  // A chart from Artifact Hub: its versions come with its details.
  if (result.artifactHubRepository) return
  try {
    const all = await client.getHelmChartVersions?.(result.name, '') ?? []
    // A late answer for a chart picked before is dropped.
    if (picked.value === result) versions.value = all.find(entry => entry.source === result.source)?.versions ?? []
  } catch {
    // The search's version stays offered.
  }
}

// The chart's details follow the version; a late answer for another is dropped.
watch([picked, version], async ([chart, v]) => {
  details.value = null
  detailsError.value = ''
  preview.value = null
  if (!chart || !v || !client.getHelmChart) return
  const mine = ++detailsRequest
  try {
    const got = await client.getHelmChart(origin.value, chart.name, v)
    if (mine !== detailsRequest) return
    details.value = got
    if (chart.artifactHubRepository && !versions.value.length && got.versions.length) {
      versions.value = got.versions.map(version => ({ version, appVersion: '', changelog: '', newer: false }))
    }
  } catch (err) {
    if (mine === detailsRequest) detailsError.value = helmErrorMessage(err)
  }
})
// Any other change makes a preview stale.
watch([formNamespace, createNamespace, releaseName, text], () => { preview.value = null })

const versionOptions = computed(() => {
  const list = versions.value.length ? versions.value : picked.value ? [{ version: picked.value.version, appVersion: picked.value.appVersion }] : []
  return list.map(v => ({ value: v.version, label: [v.version, v.appVersion && `app ${v.appVersion}`].filter(Boolean).join(' · ') }))
})
// The source the equivalent command names: a configured one, or what the
// catalog's chart amounts to (helmView.artifactHubSourceRef).
const source = computed<(HelmSourceRef & { origin?: string }) | null | undefined>(() => {
  const chart = picked.value
  // A chart's OCI address typed on Desktop is a source named by its address.
  if (chart?.source.startsWith('oci://')) return { name: chart.source, kind: 'oci', url: chart.source }
  if (!chart?.artifactHubRepository) return sources.value.find(s => s.name === chart?.source)
  return artifactHubSourceRef(chart.artifactHubRepository, details.value?.repositoryUrl || chart.repositoryUrl, details.value?.contentUrl ?? '')
})
const validation = computed(() => {
  const parsed = parseValuesYaml(text.value)
  return 'error' in parsed ? parsed.error : ''
})
const overrides = computed(() => text.value.trim() !== '' && !validation.value)
const finished = computed(() => !!op.result.value || !!op.runError.value)
const canPreview = computed(() => step.value === 'configure' && !!picked.value && !!version.value && !!formNamespace.value.trim() &&
  !!releaseName.value.trim() && !validation.value && !previewing.value)
const previewBlocks = computed(() => !!preview.value &&
  (!!preview.value.blockedReason || preview.value.denied.length > 0 || preview.value.applyErrors.length > 0))
const canInstall = computed(() => step.value === 'preview' && !!preview.value && !previewBlocks.value && !op.running.value && !finished.value)
const objects = computed(() => (preview.value ? manifestObjects(preview.value.manifest) : []))

const desktop = isDesktopMode()
const helmCommand = computed(() => {
  if (!source.value || !picked.value || !version.value || !releaseName.value.trim() || !formNamespace.value.trim()) return []
  const install = helmInstallCommand(
    { clusterId: props.cluster, namespace: formNamespace.value.trim(), name: releaseName.value.trim() },
    helmChartRef(source.value, picked.value.name), version.value,
    { createNamespace: createNamespace.value, overrides: overrides.value },
    contextOfPlatform(desktop), preview.value?.timeoutSeconds ?? 0)
  // The user's own Helm already knows its repositories; the server's may not.
  const add = source.value.origin === 'helm' ? '' : helmRepoAddCommand(source.value)
  return add ? [add, install] : [install]
})

// GitOps tools pruning or fighting a release installed by hand: told, best
// effort, from the namespace's workloads.
let gitopsRequest = 0
async function checkGitOps(ns: string) {
  gitops.value = []
  if (!client.listResources) return
  const mine = ++gitopsRequest
  try {
    const list = await client.listResources({ clusterId: props.cluster, namespace: ns, resourceType: 'deployments' })
    // A late answer for a namespace previewed before is dropped.
    if (mine !== gitopsRequest) return
    gitops.value = [...detectGitOpsFromLabels(list.items)].map(id => id.replace(/^argocd:/, 'Argo CD application ')
      .replace(/^flux-kustomize:/, 'Flux Kustomization ').replace(/^flux-helm:/, 'Flux HelmRelease '))
  } catch {
    // Unknown: nothing to say.
  }
}

async function toPreview() {
  if (!canPreview.value || !client.previewHelmInstall || !picked.value) return
  previewing.value = true
  previewError.value = ''
  preview.value = null
  gitops.value = [] // the last preview's namespace, not this one's
  gitopsRequest++ // and its answer, still on its way, is dropped
  step.value = 'preview'
  const ns = formNamespace.value.trim()
  try {
    preview.value = await client.previewHelmInstall(props.cluster, ns, releaseName.value.trim(), origin.value, picked.value.name,
      version.value, text.value, createNamespace.value)
    if (!preview.value.namespaceMissing) void checkGitOps(ns)
  } catch (err) {
    previewError.value = helmErrorMessage(err)
  } finally {
    previewing.value = false
  }
}

const target = computed(() => ({ cluster: props.cluster, namespace: formNamespace.value.trim(), name: releaseName.value.trim() }))

async function install() {
  if (!canInstall.value || !picked.value) return
  await op.run(target.value, 'install', 0, false, text.value, props.signal, {
    source: origin.value.source, artifactHubRepository: origin.value.artifactHubRepository, chart: picked.value.name,
    chartVersion: version.value, chartDigest: preview.value!.chartDigest, createNamespace: createNamespace.value,
  })
  props.onDone?.()
}

function openRelease() {
  emit('update:open', false)
  void router.push({ name: 'helm-release', params: { cluster: props.cluster, namespace: target.value.namespace, release: target.value.name } })
}

// Esc in the editor closes its own widgets: it must not close the dialog.
function cancel() {
  if (step.value === 'configure' && editorBox.value?.contains(document.activeElement)) return
  emit('update:open', false)
}

const store = useActionDialogsStore()
const dialogId = `helm-install-${useId()}`
watch(() => props.open, open => (open ? store.pushDialog(dialogId) : store.popDialog(dialogId)), { immediate: true })
onUnmounted(() => store.popDialog(dialogId))
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: cancel,
  onConfirm: () => { if (step.value === 'preview') void install() },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" :class="step === 'find' ? 'max-w-2xl' : PREVIEW_SIZE">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <PackagePlus class="size-5 shrink-0" />
          <template v-if="step === 'find'">Install a chart</template>
          <template v-else-if="step === 'configure'">Install {{ picked?.name }}</template>
          <template v-else>Install {{ picked?.name }}-{{ version }} as {{ target.name }} in {{ target.namespace }}?</template>
        </DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        <template v-if="step === 'find'">Charts from the configured chart sources{{ artifactHub ? ' and Artifact Hub' : '' }}.</template>
        <template v-else-if="step === 'configure'">
          From {{ fromArtifactHub ? `${picked?.artifactHubRepository} on Artifact Hub` : picked?.source }}.
          Values here override the chart's defaults; leave them empty to install it as it comes.
        </template>
        <template v-else>What the install creates. Each object was checked with your permissions; nothing is created yet.</template>
      </DialogDescription>

      <HelmChartSearch v-if="step === 'find'" :artifact-hub="artifactHub" @pick="pick" />

      <template v-else-if="step === 'configure'">
        <div class="flex flex-wrap items-center gap-2 text-sm">
          <span class="text-muted-foreground">Version</span>
          <HelmPicker v-model="version" :options="versionOptions" label="Chart version" />
          <span class="text-muted-foreground ml-2">Namespace</span>
          <Input v-model="formNamespace" aria-label="Namespace" class="h-8 w-44" data-testid="helm-install-namespace" />
          <label class="flex items-center gap-1.5 text-xs text-muted-foreground">
            <Checkbox v-model="createNamespace" data-testid="helm-install-create-namespace" /> Create it if missing
          </label>
          <span class="text-muted-foreground ml-2">Release</span>
          <Input v-model="releaseName" aria-label="Release name" class="h-8 w-44" data-testid="helm-install-name" />
        </div>
        <p v-if="fromArtifactHub" class="flex items-start gap-2 text-sm text-status-warning" data-testid="helm-install-artifact-hub">
          <AlertTriangle class="size-4 mt-0.5 shrink-0" />
          <span>
            Anyone can publish on Artifact Hub: this chart comes from {{ details?.repositoryUrl || picked?.repositoryUrl }}, not from
            the configured chart sources.
            {{ picked?.verifiedPublisher ? 'Its publisher is verified.' : 'Its publisher is not verified.' }}
            {{ picked?.official ? 'It is the official chart.' : '' }}
          </span>
        </p>
        <p v-if="detailsError" class="text-sm text-status-error">Could not read the chart: {{ detailsError }}</p>
        <div v-if="details" class="space-y-1 text-sm" data-testid="helm-install-details">
          <p v-if="details.description" class="text-muted-foreground">{{ details.description }}</p>
          <p v-if="details.deprecated" class="flex items-center gap-2 text-status-warning">
            <AlertTriangle class="size-4 shrink-0" /> This chart is deprecated.
          </p>
          <p v-if="details.kubeVersion" class="text-xs text-muted-foreground">Needs Kubernetes {{ details.kubeVersion }}.</p>
          <p v-if="details.crds.length" class="text-xs text-muted-foreground">
            Creates custom resource definitions first: {{ details.crds.join(', ') }}.
          </p>
          <p v-if="details.valuesSchemaJson" class="text-xs text-muted-foreground">
            The chart checks values against its schema; the preview reports what does not fit.
          </p>
        </div>
        <div class="flex items-center gap-1">
          <Button :variant="view === 'values' ? 'secondary' : 'ghost'" size="sm" class="h-7 text-xs" @click="view = 'values'">Your values</Button>
          <Button :variant="view === 'defaults' ? 'secondary' : 'ghost'" size="sm" class="h-7 text-xs" data-testid="helm-install-view-defaults" @click="view = 'defaults'">
            Chart defaults
          </Button>
          <Button v-if="details?.readme" :variant="view === 'readme' ? 'secondary' : 'ghost'" size="sm" class="h-7 text-xs" @click="view = 'readme'">README</Button>
        </div>
        <div ref="editorBox" class="flex-1 min-h-48 rounded-sm border border-border overflow-hidden" data-testid="helm-install-editor">
          <CodeEditor v-if="view === 'values'" v-model="text" />
          <CodeEditor v-else-if="view === 'defaults'" :model-value="details?.valuesYaml ?? ''" read-only />
          <CodeEditor v-else :model-value="details?.readme ?? ''" language="markdown" read-only />
        </div>
        <p v-if="validation" class="text-sm text-status-error" data-testid="helm-install-invalid">{{ validation }}</p>
      </template>

      <template v-else>
        <p v-if="previewing" class="text-sm text-muted-foreground">Downloading, rendering and checking…</p>
        <p v-else-if="previewError" class="text-sm text-status-error" data-testid="helm-install-preview-error">{{ previewError }}</p>
        <div v-else-if="preview" class="flex-1 min-h-0 flex flex-col gap-2">
          <div v-if="preview.blockedReason" class="flex items-start gap-2 rounded-sm bg-status-error/10 p-2 text-sm text-status-error" data-testid="helm-install-blocked">
            <ShieldOff class="size-4 mt-0.5 shrink-0" /> <span>{{ preview.blockedReason }}</span>
          </div>
          <template v-else>
            <HelmPreviewProblems
              :denied="preview.denied" :apply-errors="preview.applyErrors"
              :permissions-unknown="preview.permissionsUnknown" subject="this install"
            />
            <ul v-if="preview.notes.length" class="space-y-1 text-xs text-muted-foreground" data-testid="helm-install-notes">
              <li v-for="note in preview.notes" :key="note" class="flex items-start gap-2"><Info class="size-3.5 mt-0.5 shrink-0" /> {{ note }}</li>
            </ul>
            <p v-if="gitops.length" class="flex items-start gap-2 text-sm text-status-warning" data-testid="helm-install-gitops">
              <GitBranch class="size-4 mt-0.5 shrink-0" />
              <span>GitOps manages objects in {{ target.namespace }} ({{ gitops.join(', ') }}): a release installed by hand may be pruned or overwritten.</span>
            </p>
            <HelmPreviewHooks :hooks="preview.hooks" />
            <p class="text-xs text-muted-foreground">Creates {{ objects.length }} object{{ objects.length === 1 ? '' : 's' }}:</p>
            <ul class="max-h-32 overflow-y-auto text-xs font-mono" data-testid="helm-install-objects">
              <li v-for="(o, i) in objects" :key="i">{{ o.kind }} {{ o.namespace ? `${o.namespace}/` : '' }}{{ o.name }}</li>
            </ul>
            <div class="flex-1 min-h-48 rounded-sm border border-border overflow-hidden">
              <CodeEditor :model-value="preview.manifest" read-only />
            </div>
          </template>
        </div>
      </template>

      <HelmOperationStatus
        :plan="null" :plan-loading="false" plan-error=""
        :running="op.running.value" :progress="op.progress.value" :result="op.result.value" :run-error="op.runError.value"
        :success-text="`Installed ${picked?.name}-${version} as ${target.name}.`"
      />
      <KubectlEquivalent v-if="step !== 'find' && helmCommand.length" tool="helm" :commands="helmCommand" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="emit('update:open', false)">
          {{ finished ? 'Close' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button v-if="step !== 'find' && !finished && !op.running.value" variant="outline" tabindex="-1"
                @click="step = step === 'preview' ? 'configure' : 'find'">
          Back
        </Button>
        <Button v-if="step === 'configure'" tabindex="-1" :disabled="!canPreview" data-testid="helm-install-preview" @click="toPreview">
          Preview
        </Button>
        <Button v-else-if="step === 'preview' && !finished" tabindex="-1" :disabled="!canInstall" data-testid="helm-install-apply" @click="install">
          Install
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
        <Button v-else-if="op.result.value?.success" tabindex="-1" data-testid="helm-install-open" @click="openRelease">
          Open the release
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
