<template>
  <!--
    ResourceQuotaSection — Renders ResourceQuota: scopes + used/hard table.
    Self-hides when status.hard absent.
  -->
  <fieldset v-if="hasData" class="section-card">
    <legend class="section-title">Resource Quota</legend>
    <!-- Scopes chips -->
    <div v-if="scopes.length > 0" class="flex gap-1 flex-wrap mb-3">
      <span v-for="scope in scopes" :key="scope" class="chip chip--label">{{ scope }}</span>
    </div>
    <!-- Used / Hard table -->
    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Resource</th>
          <th class="detail-th">Used</th>
          <th class="detail-th">Hard</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="row in usageRows" :key="row.resource" class="detail-row">
          <td class="detail-td font-medium">{{ row.resource }}</td>
          <td class="detail-td font-mono">{{ row.used ?? '—' }}</td>
          <td class="detail-td font-mono">{{ row.hard }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * ResourceQuotaSection — renders scopes + resource used/hard from status.
 * Registered via 'resourcequota-usage' SectionType.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface UsageRow {
  resource: string
  used?: string
  hard: string
}

const scopes = computed<string[]>(() => {
  const raw = (props.resource.spec as Record<string, unknown> | undefined)?.scopes
  return Array.isArray(raw) ? (raw as string[]) : []
})

const hard = computed<Record<string, string>>(() => {
  const raw = (props.resource.status as Record<string, unknown> | undefined)?.hard
  return (raw as Record<string, string> | undefined) ?? {}
})

const used = computed<Record<string, string>>(() => {
  const raw = (props.resource.status as Record<string, unknown> | undefined)?.used
  return (raw as Record<string, string> | undefined) ?? {}
})

const hasData = computed(() => Object.keys(hard.value).length > 0)

const usageRows = computed<UsageRow[]>(() => {
  return Object.keys(hard.value).map(key => ({
    resource: key,
    used: used.value[key],
    hard: hard.value[key],
  }))
})
</script>
