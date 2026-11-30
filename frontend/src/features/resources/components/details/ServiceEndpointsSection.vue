<template>
  <!--
    ServiceEndpointsSection — Live EndpointSlices for a Service.
    Subscribes via useEmbeddedEndpoints (labelSelector filter, server-side).
    Renders flattened endpoint rows: Address, Port, Protocol, Ready, NodeName, Zone.
    Self-hides when no endpoint slices loaded and not loading/error.
  -->
  <fieldset v-if="rows.length > 0 || isLoading || error" class="section-card">
    <legend class="section-title">Endpoints</legend>

    <!-- Error state -->
    <p v-if="error" class="text-status-error text-sm">{{ error }}</p>

    <!-- Loading state (stream active, no data yet) -->
    <p v-else-if="isLoading" class="text-muted-foreground text-sm">Loading endpoints...</p>

    <!-- Empty (stream live, all slices empty) -->
    <p v-else-if="rows.length === 0" class="text-muted-foreground text-sm">No endpoints</p>

    <!-- Endpoints table -->
    <table v-else class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Address</th>
          <th class="detail-th">Port</th>
          <th class="detail-th">Protocol</th>
          <th class="detail-th">Ready</th>
          <th class="detail-th">Node</th>
          <th class="detail-th">Zone</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in rows" :key="i" class="detail-row">
          <td class="detail-td font-mono text-xs">{{ row.address }}</td>
          <td class="detail-td">{{ row.port }}</td>
          <td class="detail-td">{{ row.protocol }}</td>
          <td class="detail-td">
            <span :class="row.ready ? 'text-status-success' : 'text-status-error'">
              {{ row.ready ? 'Ready' : 'NotReady' }}
            </span>
          </td>
          <td class="detail-td text-muted-foreground">
            <ResourceRefLink :link="row.nodeName ? { kind: 'Node', name: row.nodeName } : null">
              {{ row.nodeName ?? '—' }}
            </ResourceRefLink>
          </td>
          <td class="detail-td text-muted-foreground">{{ row.zone ?? '—' }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * ServiceEndpointsSection — live EndpointSlice view for Service detail.
 * Delegates subscription to useEmbeddedEndpoints.
 * Flattens EndpointSlice.endpoints[] x ports[] into display rows.
 *
 * EndpointSlice K8s object shape:
 *   endpoints[].addresses[]       -> IP strings
 *   endpoints[].conditions.ready  -> boolean
 *   endpoints[].nodeName          -> string | undefined
 *   endpoints[].zone              -> string | undefined
 *   ports[].port                  -> number
 *   ports[].protocol              -> "TCP" | "UDP"
 *   ports[].name                  -> string | undefined
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useEmbeddedEndpoints } from '@/composables/useEmbeddedEndpoints'

interface EndpointRow {
  address: string
  port: number | string
  protocol: string
  ready: boolean
  nodeName: string | undefined
  zone: string | undefined
}

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
}>()

const namespace = computed(() => props.resource.metadata.namespace ?? '')
const serviceName = computed(() => props.resource.metadata.name)

const { endpointSlices, isLoading, error } = useEmbeddedEndpoints({
  clusterId: () => props.clusterId,
  namespace,
  serviceName,
})

/**
 * Flatten endpointSlices into EndpointRow[].
 * For each slice: iterate endpoints[], cross-join with slice-level ports[].
 * Each endpoint address gets one row per port.
 */
const rows = computed((): EndpointRow[] => {
  const result: EndpointRow[] = []

  for (const slice of endpointSlices.value) {
    const endpoints = slice.endpoints as Array<Record<string, unknown>> | undefined
    const ports = slice.ports as Array<Record<string, unknown>> | undefined

    if (!endpoints) continue

    // Default to a single "no port" entry if ports are absent
    const portList = ports && ports.length > 0
      ? ports
      : [{ port: '—', protocol: '—' }]

    for (const ep of endpoints) {
      const addresses = ep.addresses as string[] | undefined
      if (!addresses || addresses.length === 0) continue

      const conditions = ep.conditions as Record<string, unknown> | undefined
      const ready = conditions?.ready !== false
      const nodeName = ep.nodeName as string | undefined
      const zone = ep.zone as string | undefined

      for (const addr of addresses) {
        for (const p of portList) {
          result.push({
            address: addr,
            port: (p.port as number | string) ?? '—',
            protocol: (p.protocol as string) ?? '—',
            ready,
            nodeName,
            zone,
          })
        }
      }
    }
  }

  return result
})
</script>
