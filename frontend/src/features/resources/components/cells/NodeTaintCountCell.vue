<script lang="ts" setup>
/**
 * NodeTaintCountCell — Taint count display for node columns.
 *
 * Reads structuredData.taints[] ({ key, value?, effect }) from the node row.
 * Shows the count; 0 taints → muted em-dash. Color reflects node *lifecycle*
 * state, not effect: cluster-autoscaler teardown / node-down → red, deletion
 * candidate / cordoned → amber, common pool & role taints → muted
 * (see lib/taintUtils.classifyNodeTaints). Tooltip lists each taint, coloring
 * the one(s) that triggered the highlight so the reason is visible.
 *
 * Absent taints array = genuinely 0 (proto omits the field when spec.taints is
 * empty), not an "unknown/loading" state — so no pending placeholder is needed.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { classifyNodeTaints, getNodeTaintColorClass } from '@/lib/taintUtils'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const taints = computed(() => props.row.structuredData?.taints ?? [])
const count = computed(() => taints.value.length)

// Aggregate color: highest severity across all taints (see taintUtils).
const colorClass = computed(() => getNodeTaintColorClass(taints.value))

// Tooltip lines with per-taint severity color so the triggering taint stands out.
// Benign taints keep default text (not muted) to stay readable in the tooltip.
const taintLines = computed(() =>
  taints.value.map(t => {
    const kv = t.value ? `${t.key}=${t.value}` : t.key
    const sev = classifyNodeTaints([t])
    return {
      text: t.effect ? `${kv}:${t.effect}` : kv,
      colorClass: sev === 'error' ? 'text-status-error'
        : sev === 'warning' ? 'text-status-warning'
          : '',
    }
  })
)
</script>

<template>
  <!-- No taints: muted em-dash, no tooltip -->
  <span v-if="count === 0" class="font-mono text-xs text-muted-foreground">—</span>

  <Tooltip v-else :delay-duration="500">
    <TooltipTrigger as-child>
      <span :class="['font-mono text-xs', colorClass]">{{ count }}</span>
    </TooltipTrigger>
    <TooltipContent side="top" :side-offset="4" class="text-xs space-y-0.5">
      <p
        v-for="(line, i) in taintLines"
        :key="i"
        :class="['font-mono', line.colorClass]"
      >{{ line.text }}</p>
    </TooltipContent>
  </Tooltip>
</template>
