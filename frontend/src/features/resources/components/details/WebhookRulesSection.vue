<template>
  <!--
    WebhookRulesSection — per-webhook rules table.
    Columns: Name | Target | Operations | Resources | FailurePolicy | Timeout | MatchPolicy
    MutatingWebhookConfiguration adds: ReinvocationPolicy column.
    Self-hides when spec.webhooks is absent or empty.
  -->
  <fieldset v-if="rows.length > 0" class="section-card">
    <legend class="section-title">Webhook Rules</legend>
    <div class="overflow-x-auto">
      <table class="detail-table">
        <thead>
          <tr>
            <th class="detail-th">Name</th>
            <th class="detail-th">Target</th>
            <th class="detail-th">Operations</th>
            <th class="detail-th">Resources</th>
            <th class="detail-th">Failure Policy</th>
            <th class="detail-th">Timeout</th>
            <th class="detail-th">Match Policy</th>
            <th v-if="isMutating" class="detail-th">Reinvocation</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="row.name" class="detail-row">
            <td class="detail-td font-medium">{{ row.name }}</td>
            <td class="detail-td font-mono text-xs">{{ row.target }}</td>
            <td class="detail-td">
              <span v-for="op in row.operations" :key="op" class="chip chip--label mr-1">{{ op }}</span>
            </td>
            <td class="detail-td text-xs text-muted-foreground">{{ row.resources }}</td>
            <td class="detail-td">
              <span
                :class="row.failurePolicy === 'Fail' ? 'text-status-warning' : undefined"
              >{{ row.failurePolicy }}</span>
            </td>
            <td class="detail-td font-mono">{{ row.timeoutSeconds }}s</td>
            <td class="detail-td text-muted-foreground">{{ row.matchPolicy ?? '—' }}</td>
            <td v-if="isMutating" class="detail-td text-muted-foreground">{{ row.reinvocationPolicy ?? '—' }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * WebhookRulesSection — renders spec.webhooks[] as a detailed rules table.
 * Supports both ValidatingWebhookConfiguration and MutatingWebhookConfiguration.
 * isMutating prop enables the reinvocationPolicy column.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{
  resource: ParsedResource
  /** True for MutatingWebhookConfiguration (adds reinvocationPolicy column) */
  isMutating?: boolean
}>()

interface WebhookRow {
  name: string
  target: string
  operations: string[]
  resources: string
  failurePolicy: string
  timeoutSeconds: number
  matchPolicy?: string
  reinvocationPolicy?: string
}

const webhooks = computed<Record<string, unknown>[]>(() => {
  // Webhook configurations store webhooks[] at resource root, not under spec
  const raw = (props.resource as unknown as Record<string, unknown>).webhooks
  return Array.isArray(raw) ? raw as Record<string, unknown>[] : []
})

const rows = computed<WebhookRow[]>(() => {
  return webhooks.value.map(w => {
    // Parse clientConfig: prefer service (namespace/name:port), fall back to url
    const clientConfig = w.clientConfig as Record<string, unknown> | undefined
    const svc = clientConfig?.service as Record<string, unknown> | undefined
    const target = svc
      ? `${svc.namespace}/${svc.name}:${(svc.port as number) ?? 443}`
      : (clientConfig?.url as string) ?? '—'

    // Aggregate operations and resources across all rules entries
    const rulesArr = (w.rules as Record<string, unknown>[] | undefined) ?? []
    const operations = [...new Set(rulesArr.flatMap(r => (r.operations as string[] | undefined) ?? []))]
    const resources = rulesArr.flatMap(r => (r.resources as string[] | undefined) ?? []).join(', ') || '—'

    return {
      name: (w.name as string) ?? '—',
      target,
      operations,
      resources,
      failurePolicy: (w.failurePolicy as string) ?? 'Fail',
      timeoutSeconds: (w.timeoutSeconds as number) ?? 10,
      matchPolicy: w.matchPolicy as string | undefined,
      reinvocationPolicy: w.reinvocationPolicy as string | undefined,
    }
  })
})
</script>
