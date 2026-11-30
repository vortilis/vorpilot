<template>
  <!--
    TaintsSection — Node taints table with effect coloring.
    Reads spec.taints[] from the Node resource.
    Self-hides when no taints present.
    Structure mirrors TolerationsSection but: different source, no Operator/Seconds columns.
  -->
  <fieldset v-if="taints.length > 0" class="section-card">
    <legend class="section-title">Taints</legend>
    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Key</th>
          <th class="detail-th">Value</th>
          <th class="detail-th">Effect</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(t, i) in taints" :key="i" class="detail-row">
          <td class="detail-td taint-mono">{{ t.key }}</td>
          <td class="detail-td taint-mono">{{ t.value ?? '—' }}</td>
          <td class="detail-td">
            <span :class="['chip', effectChipClass(t.effect)]">{{ t.effect }}</span>
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * TaintsSection — Node taint table for Node detail view.
 * Reads spec.taints from the Node resource.
 * Effect chip coloring mirrors TolerationsSection.effectChipClass().
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface Taint {
  key: string
  value?: string
  effect: string
}

const taints = computed((): Taint[] => {
  // Node taints are at spec.taints (not status)
  const spec = props.resource.spec as Record<string, unknown> | undefined
  const raw = spec?.taints as Array<Record<string, unknown>> | undefined
  if (!raw) return []
  return raw.map(t => ({
    key: (t.key as string) ?? '',
    value: t.value as string | undefined,
    effect: (t.effect as string) ?? '',
  }))
})

// Chip coloring mirrors TolerationsSection (copied for isolation — not shared)
function effectChipClass(effect: string): string {
  switch (effect) {
    case 'NoSchedule': return 'chip--secret'       // yellow — warning
    case 'NoExecute': return 'chip--env'            // blue — eviction
    case 'PreferNoSchedule': return 'chip--port'    // neutral — soft
    default: return 'chip--port'
  }
}
</script>

<style scoped>
/* .section-card, .section-title, .detail-table, .detail-th, .detail-td, .detail-row, .chip — globals.css */
.taint-mono { font-family: ui-monospace, monospace; }
</style>
