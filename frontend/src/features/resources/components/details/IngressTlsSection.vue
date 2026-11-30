<template>
  <!--
    IngressTlsSection — Ingress TLS configuration: default backend + TLS entries.
    Self-hides when neither defaultBackend nor TLS entries present.
  -->
  <fieldset v-if="hasContent" class="section-card">
    <legend class="section-title">TLS</legend>

    <!-- Default Backend -->
    <div v-if="defaultBackend" class="mb-2">
      <span class="text-muted-foreground text-xs font-medium mr-2">Default Backend:</span>
      <ResourceRefLink :link="defaultBackendLink">
        <span class="font-mono text-sm">{{ defaultBackend }}</span>
      </ResourceRefLink>
    </div>

    <!-- TLS entries -->
    <table v-if="tlsEntries.length > 0" class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Secret</th>
          <th class="detail-th">Hosts</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="tls in tlsEntries" :key="tls.secretName" class="detail-row">
          <td class="detail-td font-mono">
            <ResourceRefLink :link="tls.secretName !== '—' ? { kind: 'Secret', name: tls.secretName, namespace: props.resource.metadata.namespace } : null">
              {{ tls.secretName }}
            </ResourceRefLink>
          </td>
          <td class="detail-td">
            <span v-for="h in tls.hosts" :key="h" class="chip chip--label mr-1">{{ h }}</span>
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * IngressTlsSection — renders Ingress TLS: defaultBackend + TLS secret/hosts table.
 * Self-hides when no TLS data. Registered via 'ingress-tls' SectionType.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ResourceLink } from '@/utils/resourceLinkRegistry'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface TlsEntry { secretName: string; hosts: string[] }

const defaultBackend = computed<string | null>(() => {
  const db = (props.resource.spec as Record<string, unknown> | undefined)?.defaultBackend as Record<string, unknown> | undefined
  if (!db) return null
  const svc = db.service as Record<string, unknown> | undefined
  if (!svc) return null
  const port = svc.port as Record<string, unknown> | undefined
  return `${svc.name}:${port?.number ?? port?.name ?? '—'}`
})

const tlsEntries = computed<TlsEntry[]>(() => {
  const tls = (props.resource.spec as Record<string, unknown> | undefined)?.tls
  if (!Array.isArray(tls)) return []
  return tls.map((t: Record<string, unknown>) => ({
    secretName: (t.secretName as string) ?? '—',
    hosts: (t.hosts as string[] | undefined) ?? [],
  }))
})

const defaultBackendLink = computed<ResourceLink | null>(() => {
  if (!defaultBackend.value) return null
  const colonIdx = defaultBackend.value.indexOf(':')
  const name = colonIdx > 0 ? defaultBackend.value.slice(0, colonIdx) : defaultBackend.value
  return { kind: 'Service', name, namespace: props.resource.metadata.namespace }
})

const hasContent = computed(() =>
  !!defaultBackend.value || tlsEntries.value.length > 0
)
</script>
