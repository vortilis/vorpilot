<!--
  HelmOverviewTab — a revision at a glance: status, chart and app versions,
  dates, Helm's description of the operation, the chart's description and
  kubeVersion, the chart's versions in the configured sources (each offering
  an upgrade when canUpgrade), and the release notes. A failed or pending
  revision points to the Failure tab.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import HelmStatusBadge from './HelmStatusBadge.vue'
import HelmChartVersions from './HelmChartVersions.vue'
import { needsFailureReason } from './helmView'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'

const props = defineProps<{ detail: HelmReleaseDetail; canUpgrade?: boolean }>()
const emit = defineEmits<{ (e: 'show-failure'): void; (e: 'upgrade', source: string, version: string): void }>()

const summary = computed(() => props.detail.summary)
const troubled = computed(() => needsFailureReason(summary.value.status))

function when(iso: string): string {
  return iso ? new Date(iso).toLocaleString() : '—'
}
</script>

<template>
  <div class="space-y-4 p-4 overflow-auto h-full">
    <div
      v-if="troubled"
      class="flex items-start gap-2 rounded-sm border border-status-error/40 bg-status-error/10 p-3 text-sm"
      data-testid="helm-why-failed"
    >
      <AlertTriangle class="size-4 mt-0.5 text-status-error shrink-0" />
      <div class="flex-1">
        <p class="font-medium">This revision {{ summary.status === 'failed' ? 'failed' : 'has not finished' }}</p>
        <p v-if="summary.description" class="text-muted-foreground mt-0.5 break-words">{{ summary.description }}</p>
        <button class="mt-1 text-xs underline underline-offset-2" @click="emit('show-failure')">Why it failed</button>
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
