<!--
  StorageBar — Simple horizontal bar widget for storage usage metrics.

  Used by StoragePanel for PVC and node disk usage display.
  For CPU/RAM cluster totals, see HealthHeroGauges.vue (radial gauges).

  Props:
    value      - 0-100 (usage percent)
    label      - optional left label
    sublabel   - optional right sublabel (e.g., "2.4 GiB free")
    thresholds - { warn: 70, critical: 90 } (defaults from STORAGE_WARN/CRITICAL)
-->
<script setup lang="ts">
import { computed } from 'vue'
import { STORAGE_WARN_THRESHOLD, STORAGE_CRITICAL_THRESHOLD } from '../../lib/healthTypes'

interface Props {
  value: number
  label?: string
  sublabel?: string
  thresholds?: { warn: number; critical: number }
}

const props = withDefaults(defineProps<Props>(), {
  value: 0,
  thresholds: () => ({
    warn: STORAGE_WARN_THRESHOLD,
    critical: STORAGE_CRITICAL_THRESHOLD,
  }),
})

const barColor = computed(() => {
  if (props.value >= props.thresholds.critical) return 'bg-status-error'
  if (props.value >= props.thresholds.warn) return 'bg-status-warning'
  return 'bg-status-success'
})

const barWidth = computed(() => `${Math.min(100, Math.max(0, props.value))}%`)
</script>

<template>
  <div class="flex flex-col gap-1">
    <div v-if="label || sublabel" class="flex items-center justify-between">
      <span v-if="label" class="text-xs text-foreground truncate">{{ label }}</span>
      <span v-if="sublabel" class="text-xs text-muted-foreground shrink-0">{{ sublabel }}</span>
    </div>
    <div class="h-1.5 w-full bg-muted rounded-full overflow-hidden">
      <div
        class="h-full rounded-full transition-all duration-300"
        :class="barColor"
        :style="{ width: barWidth }"
      />
    </div>
  </div>
</template>
