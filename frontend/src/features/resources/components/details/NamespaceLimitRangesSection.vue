<template>
  <!--
    NamespaceLimitRangesSection — Lists all LimitRange objects in a Namespace.
    Renders one table block per LimitRange. Uses useRelatedResources for one-shot fetch.
    Parsing mirrors LimitRangeSection.vue logic (applied per fetched item).
  -->
  <fieldset v-if="loading || error || limitRanges.length > 0" class="section-card">
    <legend class="section-title">Limit Ranges</legend>
    <div v-if="loading" class="text-muted-foreground text-sm py-2">Loading...</div>
    <div v-else-if="error" class="text-status-error text-sm py-2">{{ error }}</div>
    <div v-else-if="limitRanges.length === 0" class="text-muted-foreground text-sm py-2">No limit ranges</div>
    <table v-else class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Type</th>
          <th class="detail-th">Resource</th>
          <th class="detail-th">Min</th>
          <th class="detail-th">Max</th>
          <th class="detail-th">Default Req</th>
          <th class="detail-th">Default Lim</th>
        </tr>
      </thead>
      <tbody>
        <template v-for="lr in limitRanges" :key="lr.name">
          <!-- LimitRange group header row -->
          <tr class="lr-group-row">
            <td colspan="6" class="detail-td lr-group-name">{{ lr.name }}</td>
          </tr>
          <tr v-for="row in lr.rows" :key="`${lr.name}-${row.type}-${row.resource}`" class="detail-row">
            <td class="detail-td font-medium pl-4">{{ row.type }}</td>
            <td class="detail-td pl-4">{{ row.resource }}</td>
            <td class="detail-td text-muted-foreground font-mono">{{ row.min ?? '—' }}</td>
            <td class="detail-td text-muted-foreground font-mono">{{ row.max ?? '—' }}</td>
            <td class="detail-td text-muted-foreground font-mono">{{ row.defaultRequest ?? '—' }}</td>
            <td class="detail-td text-muted-foreground font-mono">{{ row.defaultLimit ?? '—' }}</td>
          </tr>
        </template>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * NamespaceLimitRangesSection — renders all LimitRange objects in a Namespace.
 * Fetches via useRelatedResources('limitranges'). Flattening mirrors LimitRangeSection.vue.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useRelatedResources } from '@/composables/useRelatedResources'

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
}>()

const { items, loading, error } = useRelatedResources({
  clusterId: props.clusterId,
  // Namespace is cluster-scoped — use metadata.name (the namespace's own name), not metadata.namespace
  namespace: props.resource.metadata.name,
  resourceType: 'limitranges',
})

interface LimitRow {
  type: string; resource: string
  min?: string; max?: string; defaultRequest?: string; defaultLimit?: string
}
interface LimitRangeBlock { name: string; rows: LimitRow[] }

const limitRanges = computed<LimitRangeBlock[]>(() => {
  return items.value.map(item => {
    const metadata = item.metadata as Record<string, unknown> | undefined
    const spec = item.spec as Record<string, unknown> | undefined
    const rawLimits = Array.isArray(spec?.limits) ? spec!.limits as Record<string, unknown>[] : []
    const rows: LimitRow[] = []
    for (const limit of rawLimits) {
      const type = (limit.type as string) ?? '—'
      const allKeys = new Set([
        ...Object.keys((limit.min as object | undefined) ?? {}),
        ...Object.keys((limit.max as object | undefined) ?? {}),
        ...Object.keys((limit.defaultRequest as object | undefined) ?? {}),
        ...Object.keys((limit.default as object | undefined) ?? {}),
      ])
      for (const key of allKeys) {
        rows.push({
          type,
          resource: key,
          min: (limit.min as Record<string, string> | undefined)?.[key],
          max: (limit.max as Record<string, string> | undefined)?.[key],
          defaultRequest: (limit.defaultRequest as Record<string, string> | undefined)?.[key],
          defaultLimit: (limit.default as Record<string, string> | undefined)?.[key],
        })
      }
    }
    return { name: (metadata?.name as string) ?? '—', rows }
  })
})
</script>

<style scoped>
.lr-group-row {
  border-top: 1px solid var(--border);
}
.lr-group-row:first-child {
  border-top: none;
}
.lr-group-name {
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--foreground);
  padding-top: 0.5rem;
  padding-bottom: 0.25rem;
}
.pl-4 {
  padding-left: 1rem;
}
</style>
