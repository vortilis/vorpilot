<template>
  <!--
    NamespaceQuotaSection — Lists all ResourceQuota objects in a Namespace.
    Renders one table block per quota. Uses useRelatedResources for one-shot fetch.
    Self-hides when no quotas found and not loading. Shows loading/error states.
    NOTE: Different from ResourceQuotaSection (which parses a single quota manifest).
  -->
  <fieldset v-if="loading || error || quotas.length > 0" class="section-card">
    <legend class="section-title">Resource Quotas</legend>
    <div v-if="loading" class="text-muted-foreground text-sm py-2">Loading...</div>
    <div v-else-if="error" class="text-status-error text-sm py-2">{{ error }}</div>
    <div v-else-if="quotas.length === 0" class="text-muted-foreground text-sm py-2">No resource quotas</div>
    <div v-else class="quota-cards">
      <div v-for="quota in quotas" :key="quota.name" class="quota-card">
        <div class="quota-card-header">
          <span class="quota-card-name">{{ quota.name }}</span>
          <span v-for="scope in quota.scopes" :key="scope" class="chip chip--label chip--xs">{{ scope }}</span>
        </div>
        <div class="card-divider" />
        <table class="detail-table">
          <thead>
            <tr>
              <th class="detail-th">Resource</th>
              <th class="detail-th">Used</th>
              <th class="detail-th">Hard</th>
              <th class="detail-th">Usage</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in quota.rows" :key="row.resource" class="detail-row">
              <td class="detail-td font-medium">{{ row.resource }}</td>
              <td class="detail-td font-mono">{{ row.used ?? '—' }}</td>
              <td class="detail-td font-mono">{{ row.hard }}</td>
              <td class="detail-td">
                <span v-if="row.pct != null" :class="['font-mono', pctClass(row.pct)]">{{ row.pct }}%</span>
                <span v-else class="text-muted-foreground">—</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * NamespaceQuotaSection — renders all ResourceQuota objects in a Namespace.
 * Fetches via useRelatedResources('resourcequotas'). Parses status.hard + status.used.
 * Reuses ResourceQuotaSection row-parsing logic (re-implemented inline — different data shape).
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useRelatedResources } from '@/composables/useRelatedResources'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
}>()

const { items, loading, error } = useRelatedResources({
  clusterId: props.clusterId,
  // Namespace is cluster-scoped — use metadata.name (the namespace's own name), not metadata.namespace
  namespace: props.resource.metadata.name,
  resourceType: 'resourcequotas',
})

interface QuotaRow { resource: string; used?: string; hard: string; pct?: number }
interface QuotaBlock { name: string; scopes: string[]; rows: QuotaRow[] }

/** Resource types that use CPU parsing (millicores normalization) */
const CPU_RESOURCES = new Set(['cpu', 'limits.cpu', 'requests.cpu'])
/** Resource types that use memory parsing (bytes normalization) */
const MEM_RESOURCES = new Set([
  'memory', 'limits.memory', 'requests.memory',
  'ephemeral-storage', 'limits.ephemeral-storage', 'requests.ephemeral-storage',
])

/**
 * Parse K8s quota quantity to a number for percentage calculation.
 * Uses type-aware parsing: CPU → parseCpuValue (handles m/n suffixes),
 * Memory → parseMemValue (handles Ki/Mi/Gi), counts → parseInt.
 */
function parseQuotaValue(val: string, resourceKey: string): number | null {
  if (!val) return null
  if (CPU_RESOURCES.has(resourceKey)) return parseCpuValue(val)
  if (MEM_RESOURCES.has(resourceKey)) return parseMemValue(val)
  // Count resources (pods, services, configmaps, etc.) — plain integers
  return parseInt(val, 10) || null
}

function computePct(used: string | undefined, hard: string, resourceKey: string): number | undefined {
  if (!used) return undefined
  const usedNum = parseQuotaValue(used, resourceKey)
  const hardNum = parseQuotaValue(hard, resourceKey)
  if (usedNum == null || hardNum == null || hardNum === 0) return undefined
  return Math.round((usedNum / hardNum) * 100)
}

function pctClass(pct: number): string {
  if (pct >= 95) return 'text-status-error'
  if (pct >= 80) return 'text-status-warning'
  return 'text-status-success'
}

const quotas = computed<QuotaBlock[]>(() => {
  return items.value.map(item => {
    const metadata = item.metadata as Record<string, unknown> | undefined
    const spec = item.spec as Record<string, unknown> | undefined
    const status = item.status as Record<string, unknown> | undefined
    const hard = (status?.hard as Record<string, string> | undefined) ?? {}
    const used = (status?.used as Record<string, string> | undefined) ?? {}
    const scopes = Array.isArray(spec?.scopes) ? spec!.scopes as string[] : []
    const rows: QuotaRow[] = Object.keys(hard).map(key => ({
      resource: key,
      used: used[key],
      hard: hard[key],
      pct: computePct(used[key], hard[key], key),
    }))
    return {
      name: (metadata?.name as string) ?? '—',
      scopes,
      rows,
    }
  })
})
</script>

<style scoped>
.quota-cards {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 0.5rem;
}

/* .card-divider — globals.css */

.quota-card {
  border: 1px solid var(--border);
  border-radius: 0.375rem;
  padding: 0.5rem 0.75rem;
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

.quota-card-header {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}

.quota-card-name {
  font-weight: 500;
  font-size: 0.875rem;
}
</style>
