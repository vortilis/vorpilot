<template>
  <!--
    IngressRulesSection — Ingress routing rules: host/path/pathType/backend table.
    Self-hides when spec.rules is absent or empty.
  -->
  <fieldset v-if="rules.length > 0" class="section-card">
    <legend class="section-title">Rules</legend>

    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Host</th>
          <th class="detail-th">Path</th>
          <th class="detail-th">Path Type</th>
          <th class="detail-th">Backend</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in rules" :key="i" class="detail-row">
          <td class="detail-td font-mono">{{ row.host }}</td>
          <td class="detail-td font-mono text-muted-foreground">{{ row.path }}</td>
          <td class="detail-td text-muted-foreground">{{ row.pathType }}</td>
          <td class="detail-td font-mono">
            <ResourceRefLink :link="backendLink(row)">
              {{ row.backend }}
            </ResourceRefLink>
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * IngressRulesSection — renders Ingress spec.rules as host/path/backend table.
 * Self-hides when no rules. Registered via 'ingress-rules' SectionType.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ResourceLink } from '@/utils/resourceLinkRegistry'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface RuleRow { host: string; path: string; pathType: string; backend: string }

const rules = computed<RuleRow[]>(() => {
  const raw = (props.resource.spec as Record<string, unknown> | undefined)?.rules
  if (!Array.isArray(raw)) return []
  const rows: RuleRow[] = []
  for (const rule of raw as Record<string, unknown>[]) {
    const host = (rule.host as string) ?? '*'
    const http = rule.http as Record<string, unknown> | undefined
    const paths = (http?.paths as Record<string, unknown>[] | undefined) ?? []
    for (const p of paths) {
      const backend = p.backend as Record<string, unknown> | undefined
      const svc = backend?.service as Record<string, unknown> | undefined
      const port = svc?.port as Record<string, unknown> | undefined
      const backendStr = svc ? `${svc.name}:${port?.number ?? port?.name ?? '—'}` : '—'
      rows.push({
        host,
        path: (p.path as string) ?? '/',
        pathType: (p.pathType as string) ?? '—',
        backend: backendStr,
      })
    }
  }
  return rows
})

function backendLink(row: RuleRow): ResourceLink | null {
  if (row.backend === '—') return null
  const colonIdx = row.backend.indexOf(':')
  const name = colonIdx > 0 ? row.backend.slice(0, colonIdx) : row.backend
  return { kind: 'Service', name, namespace: props.resource.metadata.namespace }
}
</script>
