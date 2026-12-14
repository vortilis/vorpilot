<!--
  UpgradeReadinessTab — the Upgrade tab of Cluster Health: what upgrading the
  cluster's Kubernetes to a target would break, step by step.

  One check covers every step up to the newest known minor; the target is the
  route's ?target (a link opens the same target), picked here without a new
  check. Below the steps, the recognised components (EKS add-ons, third-party
  components) and how each fares on the way to the target. The last report is
  kept per cluster (useUpgradeReadiness): coming back to the tab shows it at
  once, Recheck reads the cluster again. Export gives the whole report as
  Markdown (upgradeMarkdown), shown in a dialog or saved as a file; the text is
  made when asked and dropped when the dialog closes.

  Route: /c/:cluster/reports/cluster-health/upgrade[?target=1.33]
-->
<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronDown, Download, Loader2, RefreshCw, TriangleAlert } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import MarkdownExportDialog from '@/components/MarkdownExportDialog.vue'
import ChoiceMenu from '@/features/resources/affinity/ChoiceMenu.vue'
import { useFileExport } from '@/composables/useFileExport'
import { useNotifications } from '@/composables/useNotifications'
import { useClustersStore } from '@/stores/clustersStore'
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import UpgradeFindingSection from './UpgradeFindingSection.vue'
import UpgradeCoverageList from './UpgradeCoverageList.vue'
import UpgradeComponentsTable from './UpgradeComponentsTable.vue'
import { useUpgradeReadiness } from './useUpgradeReadiness'
import { upgradeMarkdown, upgradeMarkdownFileName } from './upgradeMarkdown'
import {
  PLATFORM_TITLES, STALE_DATA_DAYS, dataAsOf, isStale, phasesText, resolveTarget, targetsOf, viewOf,
} from './upgradeView'
import type { UpgradeReport, UpgradeSupport } from '@/services/adapters/types-upgrade'

const route = useRoute()
const router = useRouter()
const clusterId = computed(() => route.params.cluster as string)

const { report, loading, error, check } = useUpgradeReadiness(clusterId)
onMounted(() => void check())
watch(clusterId, () => void check())

const requested = computed(() => (typeof route.query.target === 'string' ? route.query.target : undefined))
const target = computed(() => (report.value ? resolveTarget(report.value, requested.value) : null))
// A target the report does not have (an old link, a restored route) falls back
// to the default, and the URL follows so a shared link shows what is on screen
// — at once too, when the report was already kept.
watch([report, requested], () => {
  if (report.value && requested.value !== undefined && target.value !== requested.value) {
    void router.replace({ query: { ...route.query, target: target.value ?? undefined } })
  }
}, { immediate: true })

const targetOptions = computed(() => (report.value ? targetsOf(report.value).map((t) => ({ value: t, label: t })) : []))
const targetModel = computed({
  get: () => target.value ?? '',
  set: (value: string) => void router.replace({ query: { ...route.query, target: value } }),
})

const view = computed(() => (report.value ? viewOf(report.value, target.value) : null))
const asOf = computed(() => (report.value ? dataAsOf(report.value) : ''))
const stale = computed(() => (asOf.value ? isStale(asOf.value) : false))
const platform = computed(() => (report.value ? PLATFORM_TITLES[report.value.platform] ?? report.value.platform : ''))
const supportShown = computed<UpgradeSupport[]>(() => {
  if (!report.value) return []
  const [current, ...targets] = report.value.support
  const chosen = targets.find((s) => s.minor === target.value)
  return [current, chosen].filter((s): s is UpgradeSupport => !!s)
})

// Export: the whole report as Markdown, made when asked.
const clusters = useClustersStore()
const notify = useNotifications()
const { saveFile } = useFileExport()
const exportOpen = ref(false)
const exportText = ref('')
const exportName = ref('')

const EXPORT_FAILED = 'Markdown export failed'

/** The report's export as of now: its file name, and the text to make when needed. */
function exportOf(shown: UpgradeReport): { fileName: string; make: () => string } {
  const now = new Date()
  const clusterName = clusters.getCluster(clusterId.value)?.name || clusterId.value
  return {
    fileName: upgradeMarkdownFileName(clusterName, shown.currentMinor, now),
    make: () => upgradeMarkdown(shown, { clusterId: clusterId.value, clusterName, target: target.value, now }),
  }
}

function viewMarkdown() {
  if (!report.value) return
  const made = exportOf(report.value)
  try {
    exportText.value = made.make()
  } catch (err) {
    notify.error(EXPORT_FAILED, err instanceof Error ? err.message : String(err))
    return
  }
  exportName.value = made.fileName
  exportOpen.value = true
}

async function saveMarkdown() {
  if (!report.value) return
  const made = exportOf(report.value)
  await saveFile(made.fileName, made.make, { done: 'Saved the report as Markdown', failed: EXPORT_FAILED })
}

watch(exportOpen, (open) => {
  if (!open) exportText.value = ''
})
// The report gone (another identity, a cleared cluster): its text goes too.
watch(report, (shown) => {
  if (!shown) exportOpen.value = false
})

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`
}
</script>

<template>
  <div class="h-full overflow-y-auto p-4 flex flex-col gap-4" data-testid="upgrade-tab">
    <!-- First check running -->
    <div v-if="!report && loading" class="flex flex-1 items-center justify-center gap-2 text-sm text-muted-foreground" data-testid="upgrade-loading">
      <Loader2 class="size-4 animate-spin" />
      Checking the cluster…
    </div>

    <!-- First check failed -->
    <div v-else-if="!report && error" class="flex items-center gap-2 rounded-md border px-3 py-2 text-sm" data-testid="upgrade-error">
      <TriangleAlert class="size-4 shrink-0 text-status-error" />
      <span class="flex-1">Could not check the cluster: {{ error }}</span>
      <Button size="sm" variant="outline" @click="check(true)">Retry</Button>
    </div>

    <template v-else-if="report && view">
      <!-- Version, target, data date, recheck -->
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm" data-testid="upgrade-header">
        <span>
          <span class="text-muted-foreground">Current</span>
          <span class="ml-1 font-medium">{{ report.serverVersion }}</span>
          <span class="ml-1 text-muted-foreground">· {{ platform }}</span>
        </span>
        <span v-if="targetOptions.length > 0" class="flex items-center gap-2">
          <span class="text-muted-foreground">Target</span>
          <ChoiceMenu v-model="targetModel" :options="targetOptions" name="Target version" />
        </span>
        <span class="flex-1" />
        <span
          class="text-xs"
          :class="stale ? 'text-status-warning' : 'text-muted-foreground'"
          :title="stale ? `The built-in data is older than ${STALE_DATA_DAYS} days; a newer app version has newer data.` : undefined"
          data-testid="upgrade-data-date"
        >
          Data as of {{ asOf }}<template v-if="stale"> (may be out of date)</template>
        </span>
        <span v-if="report.checkedAt" class="text-xs text-muted-foreground">Checked {{ formatRelativeTime(report.checkedAt) }}</span>
        <DropdownMenu>
          <DropdownMenuTrigger as-child>
            <Button size="sm" variant="outline" data-testid="upgrade-export">
              <Download class="size-3.5" />
              Export
              <ChevronDown class="size-3 opacity-50" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem data-testid="upgrade-export-view" @click="viewMarkdown">View as Markdown</DropdownMenuItem>
            <DropdownMenuItem data-testid="upgrade-export-save" @click="saveMarkdown">Save as Markdown</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Button size="sm" variant="outline" :disabled="loading" data-testid="upgrade-recheck" @click="check(true)">
          <Loader2 v-if="loading" class="size-3.5 animate-spin" />
          <RefreshCw v-else class="size-3.5" />
          Recheck
        </Button>
      </div>

      <p v-if="error" class="text-xs text-status-error" data-testid="upgrade-recheck-error">The last recheck failed: {{ error }}</p>

      <div v-if="report.notApplicable" class="rounded-md border px-3 py-2 text-sm text-muted-foreground" data-testid="upgrade-not-applicable">
        {{ report.notApplicable }}
      </div>

      <template v-else>
        <p v-if="!target" class="rounded-md border px-3 py-2 text-sm text-muted-foreground" data-testid="upgrade-no-target">
          No newer Kubernetes version is known as of {{ report.dataDate }}.
        </p>

        <!-- Summary -->
        <div v-else class="flex flex-wrap items-center gap-3 text-sm" data-testid="upgrade-summary">
          <span :class="view.counts.blocker > 0 ? 'text-status-error font-medium' : 'text-muted-foreground'">
            {{ plural(view.counts.blocker, 'blocker', 'blockers') }}
          </span>
          <span :class="view.counts.warning > 0 ? 'text-status-warning font-medium' : 'text-muted-foreground'">
            {{ plural(view.counts.warning, 'warning', 'warnings') }}
          </span>
          <span class="text-muted-foreground">{{ view.counts.info }} info</span>
          <span v-if="view.later > 0" class="text-xs text-muted-foreground">
            {{ plural(view.later, 'more finding', 'more findings') }} in later versions
          </span>
        </div>

        <!-- Support dates of the current and the target minor -->
        <ul v-if="supportShown.length > 0" class="space-y-0.5 text-xs text-muted-foreground" data-testid="upgrade-support">
          <li v-for="support in supportShown" :key="support.minor">
            <span class="font-medium text-foreground">{{ support.product }} {{ support.minor }}</span>: {{ phasesText(support) }}
          </li>
        </ul>

        <!-- The cluster as it is -->
        <UpgradeFindingSection
          v-if="view.general.length > 0"
          title="Whatever the target"
          :findings="view.general"
          data-testid="upgrade-general"
        />

        <!-- Step by step -->
        <UpgradeFindingSection
          v-for="item in view.steps"
          :key="item.step.to"
          :title="`${item.step.from} → ${item.step.to}`"
          :findings="item.findings"
          :data-testid="`upgrade-step-${item.step.to}`"
        >
          <template #badges>
            <span v-if="!item.step.available" class="text-xs text-status-warning">Not available on {{ platform }} yet</span>
            <span v-if="item.step.noApiData" class="text-xs text-muted-foreground">API checks do not cover this step</span>
          </template>
          <template #empty>
            <p class="text-sm text-muted-foreground">Nothing found for this step.</p>
          </template>
        </UpgradeFindingSection>

        <!-- The add-ons' own deprecated APIs: not the upgrade's to remove -->
        <UpgradeFindingSection
          v-if="view.addons.length > 0"
          title="Add-on APIs — not removed by this upgrade"
          :findings="view.addons"
          data-testid="upgrade-addons"
        />

        <!-- Recognised components and their versions on the way to the target -->
        <section v-if="report.components.length > 0" class="space-y-2" data-testid="upgrade-components-section">
          <h3 class="text-sm font-semibold">Components</h3>
          <UpgradeComponentsTable :components="report.components" :target="target" />
        </section>
      </template>

      <!-- What could be checked -->
      <section class="space-y-2">
        <h3 class="text-sm font-semibold">What was checked</h3>
        <UpgradeCoverageList :coverage="report.coverage" />
      </section>
    </template>

    <MarkdownExportDialog
      v-model:open="exportOpen"
      title="Upgrade readiness report"
      :text="exportText"
      :file-name="exportName"
    />
  </div>
</template>
