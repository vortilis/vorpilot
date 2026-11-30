<template>
  <!--
    LimitRangeSection — Renders LimitRange limits: Type/Resource/Min/Max/Default/DefaultRequest.
    Self-hides when spec.limits is absent or empty.
  -->
  <fieldset v-if="limits.length > 0" class="section-card">
    <legend class="section-title">Limits</legend>
    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Type</th>
          <th class="detail-th">Resource</th>
          <th class="detail-th">Min</th>
          <th class="detail-th">Max</th>
          <th class="detail-th">Default Request</th>
          <th class="detail-th">Default Limit</th>
        </tr>
      </thead>
      <tbody>
        <!-- Flatten limit entries: for each LimitRangeItem, for each resource key -->
        <tr v-for="row in flatRows" :key="`${row.type}-${row.resource}`" class="detail-row">
          <td class="detail-td font-medium">{{ row.type }}</td>
          <td class="detail-td">{{ row.resource }}</td>
          <td class="detail-td text-muted-foreground font-mono">{{ row.min ?? '—' }}</td>
          <td class="detail-td text-muted-foreground font-mono">{{ row.max ?? '—' }}</td>
          <td class="detail-td text-muted-foreground font-mono">{{ row.defaultRequest ?? '—' }}</td>
          <td class="detail-td text-muted-foreground font-mono">{{ row.defaultLimit ?? '—' }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * LimitRangeSection — renders spec.limits as a flat resource table.
 * Each LimitRangeItem (Container/Pod/PersistentVolumeClaim) is expanded by resource key.
 * Self-hides when limits absent. Registered via 'limitrange-limits' SectionType.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface LimitRow {
  type: string
  resource: string
  min?: string
  max?: string
  defaultRequest?: string
  defaultLimit?: string
}

const limits = computed(() => {
  const raw = (props.resource.spec as Record<string, unknown> | undefined)?.limits
  return Array.isArray(raw) ? raw as Record<string, unknown>[] : []
})

const flatRows = computed<LimitRow[]>(() => {
  // Flatten LimitRangeItem list into per-resource rows
  const rows: LimitRow[] = []
  for (const item of limits.value) {
    const type = (item.type as string) ?? '—'
    const allKeys = new Set([
      ...Object.keys((item.min as object | undefined) ?? {}),
      ...Object.keys((item.max as object | undefined) ?? {}),
      ...Object.keys((item.defaultRequest as object | undefined) ?? {}),
      ...Object.keys((item.default as object | undefined) ?? {}),
    ])
    for (const key of allKeys) {
      rows.push({
        type,
        resource: key,
        min: (item.min as Record<string, string> | undefined)?.[key],
        max: (item.max as Record<string, string> | undefined)?.[key],
        defaultRequest: (item.defaultRequest as Record<string, string> | undefined)?.[key],
        defaultLimit: (item.default as Record<string, string> | undefined)?.[key],
      })
    }
  }
  return rows
})
</script>
