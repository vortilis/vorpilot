<!--
  StoragePanel - Storage usage panel (PVCs and node disk).

  Shows PVCs above warn threshold sorted by usage % desc.
  Shows node disks above warn threshold sorted by usage % desc.
  Empty state: "All volumes healthy" in green.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { CheckCircle } from 'lucide-vue-next'
import StorageBar from './StorageBar.vue'
import NestedRingGauge from './NestedRingGauge.vue'
import { ringFraction, type RingSpec } from '../../lib/ringMath'
import { formatBytesIEC } from '@/lib/format-utils'
import { STORAGE_WARN_THRESHOLD, STORAGE_CRITICAL_THRESHOLD } from '../../lib/healthTypes'
import type { PvcUsage, NodeDiskUsage, DiskSummary } from '../../lib/healthTypes'

interface Props {
  pvcList: PvcUsage[]
  diskList: NodeDiskUsage[]
  diskSummary: DiskSummary
}

const props = defineProps<Props>()

const hasProblems = computed(() => props.pvcList.length > 0 || props.diskList.length > 0)
const problemCount = computed(() => props.pvcList.length + props.diskList.length)

// Peak-disk donut color — reuse the shared storage thresholds (no 70/90 re-literal).
const peakColor = computed(() =>
  props.diskSummary.peakPercent >= STORAGE_CRITICAL_THRESHOLD ? 'var(--status-error)'
  : props.diskSummary.peakPercent >= STORAGE_WARN_THRESHOLD ? 'var(--status-warning)'
  : 'var(--status-success)',
)
const peakRings = computed<RingSpec[]>(() => [
  { frac: ringFraction(props.diskSummary.peakPercent, 100), color: peakColor.value },
])
</script>

<template>
  <div class="bg-card border border-border rounded-sm flex flex-col h-full overflow-hidden">
    <!-- Header -->
    <div class="flex items-center gap-2 px-4 py-3 border-b border-border shrink-0">
      <span class="text-sm font-medium">Storage</span>
      <NestedRingGauge
        v-if="diskSummary.total > 0"
        :rings="peakRings" :size="38" :notch="0" :thickness="5"
      />
      <span v-if="diskSummary.total > 0" class="text-xs text-muted-foreground">
        {{ diskSummary.peakPercent }}% peak · {{ diskSummary.total }} {{ diskSummary.total === 1 ? 'disk' : 'disks' }}
      </span>
      <span v-if="hasProblems" class="text-xs text-status-warning ml-auto">
        {{ problemCount }} issues
      </span>
    </div>

    <!-- Empty state -->
    <div v-if="!hasProblems" class="flex items-center gap-2 px-4 py-6 text-status-success">
      <CheckCircle class="size-4 shrink-0" />
      <span class="text-sm">All volumes healthy</span>
    </div>

    <!-- Content -->
    <div v-else class="flex-1 overflow-y-auto p-4 flex flex-col gap-4">
      <!-- PVC section -->
      <div v-if="pvcList.length > 0" class="flex flex-col gap-2">
        <span class="text-xs text-muted-foreground uppercase tracking-wide">PVC Usage</span>
        <div v-for="pvc in pvcList" :key="`${pvc.namespace}/${pvc.name}`" class="flex flex-col gap-1" :class="pvc.isStale && 'opacity-50'">
          <StorageBar
            :value="pvc.usagePercent"
            :label="`${pvc.namespace}/${pvc.name}`"
            :sublabel="`${pvc.usagePercent}% · ${formatBytesIEC(pvc.freeBytes)} free${pvc.isStale ? ' · stale' : ''}`"
          />
        </div>
      </div>

      <!-- Node disk section -->
      <div v-if="diskList.length > 0" class="flex flex-col gap-2">
        <span class="text-xs text-muted-foreground uppercase tracking-wide">Node Disk</span>
        <div v-for="disk in diskList" :key="disk.nodeName" class="flex flex-col gap-1" :class="disk.isStale && 'opacity-50'">
          <StorageBar
            :value="disk.usagePercent"
            :label="disk.nodeName"
            :sublabel="`${disk.usagePercent}% · ${formatBytesIEC(disk.freeBytes)} free${disk.isStale ? ' · stale' : ''}`"
          />
        </div>
      </div>
    </div>
  </div>
</template>
