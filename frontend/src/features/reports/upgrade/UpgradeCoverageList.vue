<!--
  UpgradeCoverageList — how much of each check the upgrade report could do:
  a check without access, data or time is said so, never shown as passing.
-->
<script setup lang="ts">
import type { UpgradeCoverage } from '@/services/adapters/types-upgrade'
import { CHECK_TITLES, COVERAGE_LABELS, countedText } from './upgradeView'

defineProps<{ coverage: UpgradeCoverage[] }>()

const TONES: Record<UpgradeCoverage['state'], string> = {
  'checked': 'text-status-success',
  'partial': 'text-status-warning',
  'no-access': 'text-status-warning',
  'no-data': 'text-muted-foreground',
  'not-applicable': 'text-muted-foreground',
  'failed': 'text-status-error',
}
</script>

<template>
  <ul class="divide-y rounded-md border text-sm" data-testid="upgrade-coverage">
    <li v-for="item in coverage" :key="item.check" class="flex items-baseline gap-3 px-3 py-1.5" :data-check="item.check">
      <span class="w-56 shrink-0">{{ CHECK_TITLES[item.check] ?? item.check }}</span>
      <span class="w-28 shrink-0 text-xs font-medium" :class="TONES[item.state]">{{ COVERAGE_LABELS[item.state] }}</span>
      <span class="w-20 shrink-0 text-xs text-muted-foreground tabular-nums">{{ countedText(item) }}</span>
      <span class="min-w-0 flex-1 text-xs text-muted-foreground">{{ item.note }}</span>
    </li>
  </ul>
</template>
