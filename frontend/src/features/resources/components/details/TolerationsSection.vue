<template>
  <fieldset v-if="tolerations.length > 0" class="section-card">
    <legend class="section-title">Tolerations</legend>

    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Key</th>
          <th class="detail-th">Operator</th>
          <th class="detail-th">Value</th>
          <th class="detail-th">Effect</th>
          <th class="detail-th">Seconds</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(t, i) in tolerations" :key="i" class="detail-row">
          <td class="detail-td tol-mono">{{ t.key || '*' }}</td>
          <td class="detail-td text-muted-foreground">{{ t.operator }}</td>
          <td class="detail-td tol-mono">{{ t.value || '—' }}</td>
          <td class="detail-td">
            <span v-if="t.effect" :class="['chip', effectChipClass(t.effect)]">{{ t.effect }}</span>
            <span v-else class="text-muted-foreground">Any</span>
          </td>
          <td class="detail-td text-muted-foreground">
            {{ t.tolerationSeconds != null ? t.tolerationSeconds + 's' : '—' }}
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * TolerationsSection - Toleration table for Pod and workload pod templates.
 *
 * Self-hides when no tolerations are present.
 * Parent guard: v-if="hasSection('tolerations') && descriptor.envSource"
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { EnvSource } from '@/config/detailDescriptorConfig'
import { resolveTemplateSpec, parseTolerations } from '@/utils/parseVolumeUtils'

const props = defineProps<{
  resource: ParsedResource
  envSource: EnvSource
}>()

const tolerations = computed(() => {
  const spec = resolveTemplateSpec(props.resource, props.envSource)
  if (!spec) return []
  return parseTolerations(spec)
})

function effectChipClass(effect: string): string {
  switch (effect) {
    case 'NoSchedule': return 'chip--secret'        // yellow — warning (theme token)
    case 'NoExecute': return 'chip--env'             // blue — eviction (theme token)
    case 'PreferNoSchedule': return 'chip--port'     // neutral — soft (theme token)
    default: return 'chip--port'
  }
}
</script>

<style scoped>
/* .section-card, .section-title, .detail-table, .detail-th, .detail-td, .detail-row, .chip — globals.css */
.tol-mono { font-family: ui-monospace, monospace; }
</style>
