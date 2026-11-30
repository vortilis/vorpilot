<template>
  <!--
    EndpointsSubsetsSection — Renders Endpoints subsets: addresses and ports per subset.
    Self-hides when subsets array is empty or absent.
  -->
  <fieldset v-if="subsets.length > 0" class="section-card">
    <legend class="section-title">Subsets</legend>
    <div v-for="(subset, idx) in subsets" :key="idx" class="mb-3 last:mb-0">
      <!-- Addresses table (ready + not ready) -->
      <p class="text-xs text-muted-foreground mb-1">Addresses</p>
      <table class="detail-table mb-2">
        <thead>
          <tr>
            <th class="detail-th">IP</th>
            <th class="detail-th">Node</th>
            <th class="detail-th">Target Ref</th>
            <th class="detail-th">Status</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="addr in subset.addresses ?? []" :key="'r-' + addr.ip" class="detail-row">
            <td class="detail-td font-mono">{{ addr.ip }}</td>
            <td class="detail-td text-muted-foreground">
              <ResourceRefLink :link="addr.nodeName ? { kind: 'Node', name: addr.nodeName } : null">
                {{ addr.nodeName ?? '—' }}
              </ResourceRefLink>
            </td>
            <td class="detail-td text-muted-foreground">
              <ResourceRefLink :link="addr.targetRef ? { kind: addr.targetRef.kind, name: addr.targetRef.name, namespace: resource.metadata.namespace } : null">
                {{ addr.targetRef ? `${addr.targetRef.kind}/${addr.targetRef.name}` : '—' }}
              </ResourceRefLink>
            </td>
            <td class="detail-td text-status-success">Ready</td>
          </tr>
          <tr v-for="addr in subset.notReadyAddresses ?? []" :key="'nr-' + addr.ip" class="detail-row">
            <td class="detail-td font-mono text-status-error">{{ addr.ip }}</td>
            <td class="detail-td text-muted-foreground">
              <ResourceRefLink :link="addr.nodeName ? { kind: 'Node', name: addr.nodeName } : null">
                {{ addr.nodeName ?? '—' }}
              </ResourceRefLink>
            </td>
            <td class="detail-td text-muted-foreground">
              <ResourceRefLink :link="addr.targetRef ? { kind: addr.targetRef.kind, name: addr.targetRef.name, namespace: resource.metadata.namespace } : null">
                {{ addr.targetRef ? `${addr.targetRef.kind}/${addr.targetRef.name}` : '—' }}
              </ResourceRefLink>
            </td>
            <td class="detail-td text-status-error">Not Ready</td>
          </tr>
        </tbody>
      </table>
      <!-- Ports table -->
      <p class="text-xs text-muted-foreground mb-1">Ports</p>
      <table class="detail-table">
        <thead>
          <tr>
            <th class="detail-th">Name</th>
            <th class="detail-th">Port</th>
            <th class="detail-th">Protocol</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="port in subset.ports ?? []" :key="port.port" class="detail-row">
            <td class="detail-td">{{ port.name || '—' }}</td>
            <td class="detail-td font-mono">{{ port.port }}</td>
            <td class="detail-td text-muted-foreground">{{ port.protocol ?? 'TCP' }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * EndpointsSubsetsSection — renders Endpoints subsets: per-subset address + port tables.
 * Self-hides when subsets is empty. Registered via 'endpoints-subsets' SectionType.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface EndpointAddress {
  ip: string
  nodeName?: string
  targetRef?: { kind: string; name: string }
}
interface EndpointPort {
  name?: string
  port: number
  protocol?: string
}
interface EndpointSubset {
  addresses?: EndpointAddress[]
  notReadyAddresses?: EndpointAddress[]
  ports?: EndpointPort[]
}

const subsets = computed<EndpointSubset[]>(() => {
  // Endpoints subsets are at resource root (not spec.subsets)
  const raw = (props.resource as unknown as Record<string, unknown>).subsets
  return Array.isArray(raw) ? (raw as EndpointSubset[]) : []
})
</script>
