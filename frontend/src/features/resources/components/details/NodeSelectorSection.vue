<template>
  <fieldset v-if="entries.length > 0 || affinityRules.length > 0" class="section-card">
    <legend class="section-title">Node Selector</legend>

    <div class="constraint-groups">
      <!-- nodeSelector: key=value chips -->
      <div v-if="entries.length > 0" class="constraint-group">
        <span class="constraint-label text-muted-foreground">Selector:</span>
        <div class="chips-row">
          <span
            v-for="entry in entries"
            :key="entry.key"
            class="chip chip--env"
          >
            {{ entry.key }}={{ entry.value }}
          </span>
        </div>
      </div>

      <!-- nodeAffinity required -->
      <div v-if="requiredRules.length > 0" class="constraint-group">
        <span class="constraint-label text-muted-foreground">Required:</span>
        <div class="chips-row">
          <span
            v-for="(rule, i) in requiredRules"
            :key="'req-' + i"
            class="chip chip--secret"
            :title="`Required: ${rule.key} ${rule.operator} [${rule.values.join(', ')}]`"
          >
            {{ rule.key }} {{ rule.operator }} {{ formatValues(rule) }}
          </span>
        </div>
      </div>

      <!-- nodeAffinity preferred -->
      <div v-if="preferredRules.length > 0" class="constraint-group">
        <span class="constraint-label text-muted-foreground">Preferred:</span>
        <div class="chips-row">
          <span
            v-for="(rule, i) in preferredRules"
            :key="'pref-' + i"
            class="chip chip--port"
            :title="`Preferred (weight: ${rule.weight}): ${rule.key} ${rule.operator} [${rule.values.join(', ')}]`"
          >
            {{ rule.key }} {{ rule.operator }} {{ formatValues(rule) }}
            <span class="weight-badge">(w:{{ rule.weight }})</span>
          </span>
        </div>
      </div>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * NodeSelectorSection - nodeSelector chips + nodeAffinity rules for Pod and workload pod templates.
 *
 * Shows three types of node placement constraints:
 * - nodeSelector: simple key=value chips
 * - nodeAffinity required: must-match expressions (yellow chips)
 * - nodeAffinity preferred: soft-preference expressions with weight (neutral chips)
 *
 * Self-hides when no nodeSelector AND no nodeAffinity present.
 * Parent guard: v-if="hasSection('node-selector') && descriptor.envSource"
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { EnvSource } from '@/config/detailDescriptorConfig'
import type { NodeAffinityRule } from '@/utils/parseVolumeUtils'
import { resolveTemplateSpec, parseNodeSelector, parseNodeAffinity } from '@/utils/parseVolumeUtils'

const props = defineProps<{
  resource: ParsedResource
  envSource: EnvSource
}>()

const podSpec = computed(() => resolveTemplateSpec(props.resource, props.envSource))

const entries = computed(() => {
  if (!podSpec.value) return []
  return parseNodeSelector(podSpec.value)
})

const affinityRules = computed(() => {
  if (!podSpec.value) return []
  return parseNodeAffinity(podSpec.value)
})

const requiredRules = computed(() => affinityRules.value.filter(r => r.kind === 'required'))
const preferredRules = computed(() => affinityRules.value.filter(r => r.kind === 'preferred'))

function formatValues(rule: NodeAffinityRule): string {
  if (rule.operator === 'Exists' || rule.operator === 'DoesNotExist') return ''
  if (rule.values.length === 1) return `[${rule.values[0]}]`
  return `[${rule.values.join(', ')}]`
}
</script>

<style scoped>
/* .section-card, .section-title, .chips-row, .chip — globals.css */

.constraint-groups {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.constraint-group {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
}

.constraint-label {
  font-size: 0.75rem;
  font-weight: 500;
  white-space: nowrap;
  min-width: 4.5rem;
}

.weight-badge {
  font-size: 0.65rem;
  opacity: 0.7;
  margin-left: 0.25rem;
}
</style>
