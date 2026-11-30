<template>
  <fieldset class="section-card">
    <legend class="section-title">Conditions</legend>

    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Type</th>
          <th class="detail-th">Status</th>
          <th class="detail-th">Last Transition</th>
          <th class="detail-th">Reason</th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="condition in conditions"
          :key="condition.type"
          class="detail-row"
        >
          <td class="detail-td font-medium">{{ condition.type }}</td>
          <td class="detail-td">
            <span
              :class="['status-badge', statusBadgeClass(condition)]"
              :title="condition.message || undefined"
            >
              {{ condition.status }}
            </span>
          </td>
          <td class="detail-td text-muted-foreground">
            {{ formatTransitionTime(condition.lastTransitionTime) }}
          </td>
          <td class="detail-td text-muted-foreground">
            {{ condition.reason || '—' }}
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * ConditionsSection - Conditions table for K8s resources
 *
 * Renders status.conditions as a table with color-coded status badges.
 * Negative conditions (Node pressure types, vendor-specific errors) have inverted
 * color semantics: True = problem (red), False = healthy (green).
 * Uses explicit set + keyword heuristic (error, pressure, etc.) for unknown conditions.
 *
 * Message shown via native title tooltip (may be long — avoids layout issues).
 * Conditional rendering (show only when conditions exist) is handled by parent.
 */
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import type { K8sCondition } from '@/config/detailDescriptorConfig'

const props = defineProps<{
  conditions: K8sCondition[]
}>()

// Conditions where True = problem (inverted semantics).
// Explicit set for known conditions + keyword heuristic for unknown ones.
const NEGATIVE_CONDITIONS = new Set([
  // Node core conditions
  'memorypressure',
  'diskpressure',
  'pidpressure',
  'networkunavailable',
  // node-problem-detector conditions
  'frequentunregisternetdevice',
  'swap',
  'sysctlchanged',
  'frequentcontainerdrestart',
  'deprecatedconfigsfieldincontainerdconfiguration',
  'deprecatedpullingschemav1image',
  'corruptdockeroverlay2',
  'cperhardwareerrorfatal',
  'deprecatedmirrorsfieldincontainerdconfiguration',
  'deprecatedothercontainerdfeatures',
  'deprecatedauthsfieldincontainerdconfiguration',
  'readonlyrootfilesystem',
  'readonlyfilesystem',
  'frequentkubeletrestart',
  'kerneldeadlock',
  'xfsshutdown',
  'deprecatedusingv1alpha2cri',
  'frequentdockerrestart',
  // node-problem-detector health checker conditions
  'kubeletunhealthy',
  'containerruntimeunhealthy',
  // node-problem-detector custom plugin conditions
  'ntpproblem',
])

// Keywords that indicate a negative condition (True = problem).
// Catches vendor-specific conditions like NebiusContainerRuntimeError.
const NEGATIVE_KEYWORDS = [
  'error', 'pressure', 'unavailable', 'unhealthy',
  'problem', 'deadlock', 'shutdown', 'corrupt', 'fatal',
]

function isNegativeCondition(type: string): boolean {
  const lower = type.toLowerCase()
  if (NEGATIVE_CONDITIONS.has(lower)) return true
  return NEGATIVE_KEYWORDS.some((kw) => lower.includes(kw))
}

function statusBadgeClass(condition: K8sCondition): string {
  const isNegative = isNegativeCondition(condition.type)

  if (condition.status === 'Unknown') {
    return 'badge-warning'
  }

  const isTrue = condition.status === 'True'
  const isHealthy = isNegative ? !isTrue : isTrue

  return isHealthy ? 'badge-success' : 'badge-error'
}

function formatTransitionTime(time?: string): string {
  if (!time) return '—'
  return formatRelativeTime(time)
}
</script>

<style scoped>
/* .section-card, .section-title, .detail-table, .detail-th, .detail-td, .detail-row — globals.css */

.status-badge {
  display: inline-flex;
  align-items: center;
  padding: 0.125rem 0.5rem;
  border-radius: 0.25rem;
  font-size: 0.75rem;
  font-weight: 500;
  cursor: default;
}

.badge-success {
  background: color-mix(in oklch, var(--status-success) 15%, transparent);
  color: var(--status-success);
}

.badge-error {
  background: color-mix(in oklch, var(--status-error) 15%, transparent);
  color: var(--status-error);
}

.badge-warning {
  background: color-mix(in oklch, var(--status-warning) 15%, transparent);
  color: var(--status-warning);
}
</style>
