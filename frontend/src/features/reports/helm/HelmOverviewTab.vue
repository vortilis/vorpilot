<!--
  HelmOverviewTab — a revision at a glance: status, chart and app versions,
  dates, Helm's description of the operation, the chart's description and
  kubeVersion, the chart's versions in the configured sources (each offering
  an upgrade when canUpgrade), and the release notes. A failed or pending
  revision points to the Failure tab — as progress, not failure, while its
  operation still runs (running: Scout's operationRunning for the revision
  shown), since a pending record is also what a running operation writes.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { AlertTriangle, RefreshCw } from 'lucide-vue-next'
import HelmStatusBadge from './HelmStatusBadge.vue'
import HelmChartVersions from './HelmChartVersions.vue'
import { needsFailureReason } from './helmView'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'

const props = defineProps<{ detail: HelmReleaseDetail; canUpgrade?: boolean; running?: boolean }>()
const emit = defineEmits<{ (e: 'show-failure'): void; (e: 'upgrade', source: string, version: string): void }>()

const summary = computed(() => props.detail.summary)
const troubled = computed(() => needsFailureReason(summary.value.status))
const failed = computed(() => summary.value.status === 'failed')

function when(iso: string): string {
  return iso ? new Date(iso).toLocaleString('en-US', { dateStyle: 'long', timeStyle: 'short' }) : '—'
}
</script>

<template>
  <div class="space-y-4 p-4 overflow-auto h-full">
    <div
      v-if="troubled && running && !failed"
      class="flex items-start gap-2 rounded-sm border border-status-info/40 bg-status-info/10 p-3 text-sm"
      data-testid="helm-in-progress"
    >
      <RefreshCw class="size-4 mt-0.5 text-status-info shrink-0 animate-spin" />
      <div class="flex-1">
        <p class="font-medium">The operation is still running</p>
        <p v-if="summary.description" class="text-muted-foreground mt-0.5 break-words">{{ summary.description }}</p>
        <button class="mt-1 text-xs underline underline-offset-2" @click="emit('show-failure')">What it waits for</button>
      </div>
    </div>
    <div
      v-else-if="troubled"
      class="flex items-start gap-2 rounded-sm border border-status-error/40 bg-status-error/10 p-3 text-sm"
      data-testid="helm-why-failed"
    >
      <AlertTriangle class="size-4 mt-0.5 text-status-error shrink-0" />
      <div class="flex-1">
        <p class="font-medium">This revision {{ failed ? 'failed' : 'has not finished' }}</p>
        <p v-if="summary.description" class="text-muted-foreground mt-0.5 break-words">{{ summary.description }}</p>
        <button class="mt-1 text-xs underline underline-offset-2" @click="emit('show-failure')">
          {{ failed ? 'Why it failed' : 'Why it has not finished' }}
        </button>
      </div>
    </div>

    <dl class="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1.5 text-sm">
      <dt class="text-muted-foreground">Status</dt>
      <dd><HelmStatusBadge :status="summary.status" /></dd>
      <dt class="text-muted-foreground">Revision</dt>
      <dd class="tabular-nums">{{ summary.revision }}</dd>
      <dt class="text-muted-foreground">Chart</dt>
      <dd>{{ summary.chart }}-{{ summary.chartVersion }}</dd>
      <dt class="text-muted-foreground">App version</dt>
      <dd>{{ summary.appVersion || '—' }}</dd>
      <dt class="text-muted-foreground">First deployed</dt>
      <dd>{{ when(detail.firstDeployed) }}</dd>
      <dt class="text-muted-foreground">Last deployed</dt>
      <dd>{{ when(summary.updated) }}</dd>
      <dt class="text-muted-foreground">Description</dt>
      <dd class="break-words">{{ summary.description || '—' }}</dd>
      <template v-if="detail.chartDescription">
        <dt class="text-muted-foreground">Chart description</dt>
        <dd class="break-words">{{ detail.chartDescription }}</dd>
      </template>
      <template v-if="detail.kubeVersion">
        <dt class="text-muted-foreground">Kubernetes version</dt>
        <dd><code class="text-xs">{{ detail.kubeVersion }}</code></dd>
      </template>
    </dl>

    <HelmChartVersions
      v-if="detail.summary.chart"
      :key="`${detail.summary.chart}@${detail.summary.chartVersion}`"
      :chart="detail.summary.chart"
      :version="detail.summary.chartVersion"
      :project="{ home: detail.summary.chartHome ?? '', sources: detail.summary.chartSources ?? [] }"
      :can-upgrade="canUpgrade"
      @upgrade="(source, version) => emit('upgrade', source, version)"
    />

    <div v-if="detail.notes">
      <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide mb-1">Notes</h3>
      <pre class="text-xs whitespace-pre-wrap rounded-sm bg-muted/50 p-3 font-mono">{{ detail.notes }}</pre>
    </div>
  </div>
</template>
