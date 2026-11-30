<template>
  <!--
    PolicyRulesSection — RBAC policy rules table: Resources / API Groups / Resource Names / Verbs.
    ClusterRole: also shows AggregationRule labelSelectors when present.
    Self-hides when rules is absent or empty and no aggregationRule.
  -->
  <fieldset v-if="hasContent" class="section-card">
    <legend class="section-title">Policy Rules</legend>

    <!-- AggregationRule (ClusterRole only) -->
    <div v-if="aggregationSelectors.length > 0" class="mb-3">
      <p class="text-xs text-muted-foreground mb-1">Aggregation Rule</p>
      <div class="flex flex-wrap gap-1">
        <span
          v-for="chip in aggregationSelectors"
          :key="chip"
          class="chip chip--label"
        >{{ chip }}</span>
      </div>
    </div>

    <!-- Rules table -->
    <table v-if="rules.length > 0" class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Resources</th>
          <th class="detail-th">API Groups</th>
          <th class="detail-th">Resource Names</th>
          <th class="detail-th">Verbs</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in rules" :key="i" class="detail-row">
          <td class="detail-td font-mono text-sm">{{ row.resources }}</td>
          <td class="detail-td text-muted-foreground text-sm">{{ row.apiGroups }}</td>
          <td class="detail-td text-muted-foreground text-sm">{{ row.resourceNames }}</td>
          <td class="detail-td">
            <span v-for="v in row.verbs" :key="v" class="chip chip--label mr-1">{{ v }}</span>
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * PolicyRulesSection — renders rules for Role and ClusterRole.
 * ClusterRole: additionally renders aggregationRule.clusterRoleSelectors as chips.
 * Registered via 'policy-rules' SectionType.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface RuleRow { resources: string; apiGroups: string; resourceNames: string; verbs: string[] }

const rules = computed<RuleRow[]>(() => {
  const raw = (props.resource as unknown as Record<string, unknown>).rules
  if (!Array.isArray(raw)) return []
  return (raw as Record<string, unknown>[]).map(r => ({
    resources: ((r.resources as string[] | undefined) ?? ['*']).join(', '),
    apiGroups: ((r.apiGroups as string[] | undefined) ?? ['']).map(g => g || '""').join(', '),
    resourceNames: ((r.resourceNames as string[] | undefined) ?? []).join(', ') || '—',
    verbs: (r.verbs as string[] | undefined) ?? [],
  }))
})

// AggregationRule: only present on ClusterRole
const aggregationSelectors = computed<string[]>(() => {
  const agg = (props.resource as unknown as Record<string, unknown>).aggregationRule as Record<string, unknown> | undefined
  const selectors = agg?.clusterRoleSelectors as Record<string, unknown>[] | undefined
  if (!selectors) return []
  const chips: string[] = []
  for (const sel of selectors) {
    const ml = sel.matchLabels as Record<string, string> | undefined
    if (ml) chips.push(...Object.entries(ml).map(([k, v]) => `${k}=${v}`))
  }
  return chips
})

const hasContent = computed(() => rules.value.length > 0 || aggregationSelectors.value.length > 0)
</script>
