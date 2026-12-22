/**
 * HelmReleasePage - one Helm release
 *
 * Tabs: Overview, Failure (a failed or pending revision, or a failed hook),
 * History (view, compare and roll back to revisions), Values, Subcharts,
 * Manifest, Resources, README (the chart's, as stored with the revision, when
 * it has one). The page shows the latest revision unless History
 * picked another. Upgrade (another chart version), Edit values, Redeploy and
 * Uninstall act on the latest; a release stuck in
 * pending-* offers a rollback to its last good revision; one whose records
 * name APIs the cluster no longer serves offers to map them. While an
 * operation on it may still be running (Scout's operation_running — after a
 * reload, or one started elsewhere) the page offers no operation, says so and
 * reads the release again every few seconds until it ends. Read and changed with
 * the user's own permissions; without access to Secrets the page says so and
 * nothing else.
 */
<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute } from 'vue-router'
import { AlertTriangle, ArrowUpCircle, FileCode2, Package, RefreshCw, RotateCcw, ShieldOff, Trash2 } from 'lucide-vue-next'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'
import { Button } from '@/components/ui/button'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import ReadOnlyCode from '@/components/ReadOnlyCode.vue'
import ReportPageHeader from '../components/ReportPageHeader.vue'
import HelmStatusBadge from './HelmStatusBadge.vue'
import HelmOverviewTab from './HelmOverviewTab.vue'
import HelmFailureTab from './HelmFailureTab.vue'
import HelmHistoryTab from './HelmHistoryTab.vue'
import HelmValuesTab from './HelmValuesTab.vue'
import HelmSubchartsTab from './HelmSubchartsTab.vue'
import HelmResourcesTab from './HelmResourcesTab.vue'
import HelmRollbackDialog from './HelmRollbackDialog.vue'
import HelmUninstallDialog from './HelmUninstallDialog.vue'
import HelmMapAPIsDialog from './HelmMapAPIsDialog.vue'
import HelmValuesDialog from './HelmValuesDialog.vue'
import HelmChartUpgradeDialog from './HelmChartUpgradeDialog.vue'
import { useHelmRelease, type HelmReleaseRef } from './useHelmRelease'
import { hookFailed, isPending, lastGoodRevision, needsFailureReason } from './helmView'
import { useClusterDisplayName } from '@/lib/clusterDisplay'
import { useScoutClient } from '@/services/scoutClient'

/** How often the page reads a release whose operation is running. */
const RUNNING_POLL_MS = 5000

const route = useRoute()
const clusterName = useClusterDisplayName()
// An operation the page started keeps its stream while the page lives; the
// operation itself runs on in Scout whatever happens here.
const pageLife = new AbortController()
onUnmounted(() => pageLife.abort())
const target = computed<HelmReleaseRef>(() => ({
  cluster: route.params.cluster as string,
  namespace: route.params.namespace as string,
  name: route.params.release as string,
}))
// Back without history: the report of the release's own namespace.
const reportPath = computed(() =>
  `/c/${encodeURIComponent(target.value.cluster)}/reports/helm-releases?ns=${encodeURIComponent(target.value.namespace)}`)

const {
  revision, detail, history, failure,
  loading, historyLoading, failureLoading,
  error, historyError, failureError,
  loadHistory, loadFailure, refresh,
} = useHelmRelease(target)

type Tab = 'overview' | 'failure' | 'history' | 'values' | 'subcharts' | 'manifest' | 'resources' | 'readme'
const tab = ref<Tab>('overview')

const denied = computed(() => error.value?.kind === 'denied')
const notFound = computed(() => error.value?.kind === 'notFound')
const showFailure = computed(() =>
  !!detail.value && (needsFailureReason(detail.value.summary.status) || detail.value.hooks.some(hookFailed)),
)

// A tab that the next revision has no content for falls back to Overview; an
// open Failure tab explains the newly shown revision (the tab loads only on
// mount).
watch(detail, () => {
  if (tab.value === 'readme' && !detail.value?.readme) tab.value = 'overview'
  if (tab.value !== 'failure') return
  if (!showFailure.value) tab.value = 'overview'
  else if (!failure.value && !failureLoading.value) void loadFailure()
})

function viewRevision(rev: number) {
  revision.value = rev
}

// Operations act on the latest revision: offered while it is shown.
const client = useScoutClient()
const operationsSupported = !!client.planHelmOperation && !!client.runHelmOperation
const latestShown = computed(() => revision.value === 0 && !!detail.value)
const latestStatus = computed(() => (latestShown.value ? detail.value!.summary.status : ''))
const latestRevision = computed(() => history.value?.revisions[0]?.revision ?? (latestShown.value ? detail.value!.summary.revision : 0))
const pending = computed(() => isPending(latestStatus.value))
const goodRevision = computed(() => (history.value ? lastGoodRevision(history.value.revisions, latestRevision.value) : 0))

// A stuck release needs its history to name the revision to go back to.
watch(pending, stuck => {
  if (stuck && !history.value && !historyLoading.value) void loadHistory()
}, { immediate: true })

// Scout's word that an operation on the release may still be running — a
// pending-* or uninstalling record recent enough (a reload mid-operation, or
// one started elsewhere). Nothing is offered over it, on any revision shown: a
// rollback would run on top of it. A pending record without it is stuck. A
// Scout that predates the field never sends it, and the page behaves as before.
//
// runningStatus is the latest revision's status while its operation runs, ''
// otherwise. It comes from every detail of the latest revision and stays while
// an older one is shown. While it is set the page reads the latest revision's
// detail alone every few seconds — not the history or the failure, which are
// read once when it ends. Scout stops saying "running" once the operation's
// time is up, which bounds the polling; a generation stops a superseded chain.
const runningStatus = ref('')
watch(detail, d => {
  if (revision.value === 0) runningStatus.value = d?.operationRunning ? d.summary.status : ''
}, { immediate: true })
const running = computed(() => runningStatus.value !== '')
// The revision shown is the one being written: its Overview and its tab speak of
// progress, not failure (an older revision shown keeps its own words).
const shownRunning = computed(() => latestShown.value && running.value)
const stuck = computed(() => pending.value && !running.value)
const offerOperations = computed(() => operationsSupported && !running.value)
let runningPoll: ReturnType<typeof setTimeout> | undefined
let pollGeneration = 0

async function readLatest(): Promise<HelmReleaseDetail | null> {
  const t = target.value
  try {
    return (await client.getHelmRelease?.(t.cluster, t.namespace, t.name, 0)) ?? null
  } catch {
    return null
  }
}

function pollWhileRunning(generation: number) {
  runningPoll = setTimeout(async () => {
    runningPoll = undefined
    const latest = await readLatest()
    if (generation !== pollGeneration || pageLife.signal.aborted) return
    if (latest?.operationRunning) {
      runningStatus.value = latest.summary.status
      pollWhileRunning(generation)
      return
    }
    // Ended (or unreadable): one full read shows what it left.
    runningStatus.value = ''
    if (revision.value === 0) void refresh()
    else void loadHistory()
  }, RUNNING_POLL_MS)
}
watch(running, on => {
  pollGeneration++
  clearTimeout(runningPoll)
  runningPoll = undefined
  if (on) pollWhileRunning(pollGeneration)
}, { immediate: true })
onUnmounted(() => {
  pollGeneration++
  clearTimeout(runningPoll)
})

const valuesSupported = !!client.previewHelmValues
// The dialog keeps the revision it was opened on: the page reloads after the
// upgrade, and the finished dialog must still show what it applied against.
const valuesOpen = ref(false)
const valuesDetail = shallowRef<HelmReleaseDetail | null>(null)

function openValues() {
  valuesDetail.value = detail.value
  valuesOpen.value = true
}

// The same for an upgrade to another chart version, from the header or from
// a version in the Overview's list (which names the source and version).
const chartUpgradeSupported = !!client.previewHelmChartUpgrade && !!client.getHelmChartVersions
const canChangeLatest = computed(() => latestStatus.value === 'deployed' || latestStatus.value === 'failed')
const canUpgradeChart = computed(() => operationsSupported && chartUpgradeSupported && latestShown.value && canChangeLatest.value)
const upgradeOpen = ref(false)
const upgradeDetail = shallowRef<HelmReleaseDetail | null>(null)
const upgradeInitial = ref<{ source: string; version: string } | undefined>(undefined)

function openUpgrade(source?: string, version?: string) {
  upgradeDetail.value = detail.value
  upgradeInitial.value = source && version ? { source, version } : undefined
  upgradeOpen.value = true
}

const rollbackOpen = ref(false)
const rollbackRevision = ref(0)
const uninstallOpen = ref(false)

// The APIs of the revision Helm upgrades from that the cluster no longer
// serves: Scout reports them with the latest revision only.
const unservedApis = computed(() => (latestShown.value ? detail.value!.unservedApis : []))
const mapOpen = ref(false)

function openRollback(rev: number) {
  rollbackRevision.value = rev
  rollbackOpen.value = true
}

// Back to the latest revision after an operation: switching the revision
// loads its detail, refresh() reloads the latest and the history it had.
function afterOperation() {
  if (revision.value !== 0) {
    revision.value = 0
    void loadHistory()
    return
  }
  void refresh()
}
</script>

<template>
  <div class="h-full flex flex-col bg-background">
    <ReportPageHeader
      :title="target.name"
      :subtitle="`${target.namespace} · ${clusterName(target.cluster)}`"
      :fallback-route="() => reportPath"
    >
      <template #icon>
        <Package class="size-5 text-muted-foreground" />
      </template>
      <template #actions>
        <template v-if="detail">
          <HelmStatusBadge :status="detail.summary.status" />
          <span class="text-xs text-muted-foreground tabular-nums">
            revision {{ detail.summary.revision }}<template v-if="revision === 0"> (latest)</template>
          </span>
          <Button v-if="revision !== 0" variant="ghost" size="sm" @click="viewRevision(0)">Back to latest</Button>
        </template>
        <template v-if="offerOperations && latestShown">
          <Button v-if="canUpgradeChart" variant="ghost" size="sm" data-testid="helm-upgrade-chart" @click="openUpgrade()">
            <ArrowUpCircle class="size-4" />
            <span class="ml-2">Upgrade</span>
          </Button>
          <Button
            v-if="valuesSupported && canChangeLatest"
            variant="ghost" size="sm" data-testid="helm-edit-values"
            @click="openValues"
          >
            <FileCode2 class="size-4" />
            <span class="ml-2">Edit values</span>
          </Button>
          <Button
            v-if="canChangeLatest"
            variant="ghost" size="sm" data-testid="helm-redeploy"
            title="Apply this revision's manifest again"
            @click="openRollback(detail!.summary.revision)"
          >
            <RotateCcw class="size-4" />
            <span class="ml-2">Redeploy</span>
          </Button>
          <Button variant="ghost" size="sm" class="text-destructive" data-testid="helm-uninstall" @click="uninstallOpen = true">
            <Trash2 class="size-4" />
            <span class="ml-2">Uninstall</span>
          </Button>
        </template>
        <Button variant="ghost" size="sm" :disabled="loading" @click="refresh">
          <RefreshCw class="size-4" :class="{ 'animate-spin': loading }" />
          <span class="ml-2">Refresh</span>
        </Button>
      </template>
    </ReportPageHeader>

    <div v-if="denied" class="flex-1 flex flex-col items-center justify-center text-muted-foreground" data-testid="helm-denied">
      <ShieldOff class="size-12 mb-4 opacity-50" />
      <p class="text-lg">Access denied</p>
      <p class="text-sm mt-1">Helm keeps releases in Secrets, and you may not read Secrets here.</p>
    </div>
    <div v-else-if="notFound" class="flex-1 flex flex-col items-center justify-center text-muted-foreground">
      <Package class="size-12 mb-4 opacity-50" />
      <p class="text-lg">Release not found</p>
      <p class="text-sm mt-1">It may have been uninstalled without keeping its history.</p>
    </div>
    <div v-else-if="error" class="p-4 text-sm text-status-error">Could not load the release: {{ error.message }}</div>
    <div v-else-if="!detail" class="p-4 text-sm text-muted-foreground">Loading…</div>

    <template v-else>
      <div
        v-if="running"
        class="mx-4 mt-2 flex items-center gap-2 rounded-sm bg-status-info/10 px-3 py-2 text-sm text-status-info"
        data-testid="helm-running-banner"
      >
        <RefreshCw class="size-4 shrink-0 animate-spin" />
        <span class="flex-1">
          An operation on this release is running ({{ runningStatus }}). This page refreshes when it ends.
        </span>
      </div>
      <div
        v-else-if="operationsSupported && stuck"
        class="mx-4 mt-2 flex items-center gap-2 rounded-sm bg-status-warning/10 px-3 py-2 text-sm text-status-warning"
        data-testid="helm-pending-banner"
      >
        <AlertTriangle class="size-4 shrink-0" />
        <span class="flex-1">
          The release is stuck in {{ latestStatus }}: the operation that set it never finished, and Helm refuses new ones
          until it is resolved.
        </span>
        <Button v-if="goodRevision" size="sm" variant="outline" @click="openRollback(goodRevision)">
          Roll back to revision {{ goodRevision }}
        </Button>
      </div>
      <div
        v-if="unservedApis.length > 0"
        class="mx-4 mt-2 flex items-center gap-2 rounded-sm bg-status-error/10 px-3 py-2 text-sm text-status-error"
        data-testid="helm-unserved-banner"
      >
        <AlertTriangle class="size-4 shrink-0" />
        <span class="flex-1">
          The release uses APIs this cluster no longer serves ({{ unservedApis.join(', ') }}): Helm cannot upgrade it
          until they are mapped.
        </span>
        <Button
          v-if="offerOperations" size="sm" variant="outline" data-testid="helm-map-apis"
          @click="mapOpen = true"
        >
          Map removed APIs
        </Button>
      </div>
      <div class="px-4 pt-2 border-b border-border">
        <Tabs :model-value="tab" @update:model-value="(v) => (tab = v as Tab)">
          <TabsList class="h-8">
            <TabsTrigger value="overview" class="text-xs">Overview</TabsTrigger>
            <TabsTrigger
              v-if="showFailure" value="failure" class="text-xs" :class="{ 'text-status-error': !shownRunning }"
              data-testid="helm-tab-failure"
            >
              {{ shownRunning ? 'Progress' : 'Failure' }}
            </TabsTrigger>
            <TabsTrigger value="history" class="text-xs">History</TabsTrigger>
            <TabsTrigger value="values" class="text-xs">Values</TabsTrigger>
            <TabsTrigger v-if="detail.subcharts.length > 0" value="subcharts" class="text-xs">
              Subcharts ({{ detail.subcharts.length }})
            </TabsTrigger>
            <TabsTrigger value="manifest" class="text-xs">Manifest</TabsTrigger>
            <TabsTrigger value="resources" class="text-xs">Resources ({{ detail.resources.length }})</TabsTrigger>
            <TabsTrigger v-if="detail.readme" value="readme" class="text-xs" data-testid="helm-tab-readme">README</TabsTrigger>
          </TabsList>
        </Tabs>
      </div>

      <div class="flex-1 min-h-0">
        <HelmOverviewTab
          v-if="tab === 'overview'" :detail="detail" :can-upgrade="canUpgradeChart" :running="shownRunning"
          @show-failure="tab = 'failure'" @upgrade="openUpgrade"
        />
        <HelmFailureTab
          v-else-if="tab === 'failure'"
          :cluster="target.cluster"
          :failure="failure"
          :loading="failureLoading"
          :error="failureError"
          :running="shownRunning"
          @load="loadFailure"
        />
        <HelmHistoryTab
          v-else-if="tab === 'history'"
          :target="target"
          :history="history"
          :loading="historyLoading"
          :error="historyError"
          :current="revision"
          :can-roll-back="offerOperations"
          @load="loadHistory"
          @view="viewRevision"
          @rollback="openRollback"
        />
        <HelmValuesTab v-else-if="tab === 'values'" :detail="detail" />
        <HelmSubchartsTab v-else-if="tab === 'subcharts'" :subcharts="detail.subcharts" />
        <div v-else-if="tab === 'manifest'" class="h-full">
          <ReadOnlyCode :text="detail.manifest" />
        </div>
        <HelmResourcesTab v-else-if="tab === 'resources'" :resources="detail.resources" />
        <div v-else-if="tab === 'readme'" class="h-full" data-testid="helm-readme">
          <ReadOnlyCode :text="detail.readme" language="markdown" />
        </div>
      </div>
    </template>

    <!-- Outside the states above: an uninstall turns the page into "not found"
         while its dialog still shows the result. -->
    <HelmRollbackDialog
      v-if="rollbackOpen"
      v-model:open="rollbackOpen"
      :target="target"
      :revision="rollbackRevision"
      :current-revision="latestRevision"
      :current-manifest="latestShown ? detail!.manifest : ''"
      :restore="rollbackRevision === latestRevision && history?.revisions[0]?.status === 'uninstalled'"
      :on-done="afterOperation"
      :signal="pageLife.signal"
    />
    <HelmUninstallDialog
      v-if="uninstallOpen" v-model:open="uninstallOpen" :target="target" :on-done="afterOperation" :signal="pageLife.signal"
    />
    <HelmMapAPIsDialog
      v-if="mapOpen" v-model:open="mapOpen" :target="target" :latest-status="latestStatus"
      :on-done="afterOperation" :signal="pageLife.signal"
    />
    <HelmValuesDialog
      v-if="valuesOpen && valuesDetail" v-model:open="valuesOpen" :target="target" :detail="valuesDetail"
      :on-done="afterOperation" :signal="pageLife.signal"
    />
    <HelmChartUpgradeDialog
      v-if="upgradeOpen && upgradeDetail" v-model:open="upgradeOpen" :target="target" :detail="upgradeDetail"
      :initial="upgradeInitial" :on-done="afterOperation" :signal="pageLife.signal"
    />
  </div>
</template>
