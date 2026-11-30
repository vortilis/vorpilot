<template>
  <!--
    EndpointSliceSection — Renders EndpointSlice: address type, ports, and endpoints table.
    Self-hides when endpoints array is empty or absent.
  -->
  <fieldset v-if="endpoints.length > 0" class="section-card">
    <legend class="section-title">Endpoint Slice</legend>
    <!-- Address type chip -->
    <div v-if="addressType" class="flex gap-1 flex-wrap mb-3">
      <span class="chip chip--label">{{ addressType }}</span>
    </div>
    <!-- Ports table -->
    <div v-if="ports.length > 0" class="mb-3">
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
          <tr v-for="port in ports" :key="`${port.name}-${port.port}`" class="detail-row">
            <td class="detail-td">{{ port.name || '—' }}</td>
            <td class="detail-td font-mono">{{ port.port }}</td>
            <td class="detail-td text-muted-foreground">{{ port.protocol ?? 'TCP' }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <!-- Endpoints table -->
    <p class="text-xs text-muted-foreground mb-1">Endpoints</p>
    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Addresses</th>
          <th class="detail-th">Ready</th>
          <th class="detail-th">Hostname</th>
          <th class="detail-th">Node</th>
          <th class="detail-th">Zone</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(ep, idx) in endpoints" :key="idx" class="detail-row">
          <td class="detail-td font-mono">{{ (ep.addresses ?? []).join(', ') || '—' }}</td>
          <td class="detail-td" :class="ep.conditions?.ready === false ? 'text-status-error' : 'text-status-success'">
            {{ ep.conditions?.ready == null ? '—' : ep.conditions.ready ? 'Yes' : 'No' }}
          </td>
          <td class="detail-td text-muted-foreground">{{ ep.hostname ?? '—' }}</td>
          <td class="detail-td text-muted-foreground">
            <ResourceRefLink :link="ep.nodeName ? { kind: 'Node', name: ep.nodeName } : null">
              {{ ep.nodeName ?? '—' }}
            </ResourceRefLink>
          </td>
          <td class="detail-td text-muted-foreground">{{ ep.zone ?? '—' }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * EndpointSliceSection — renders EndpointSlice: addressType chip, ports table, endpoints table.
 * Self-hides when endpoints is empty. Registered via 'endpointslice-info' SectionType.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface SlicePort {
  name?: string
  port: number
  protocol?: string
}
interface SliceEndpoint {
  addresses?: string[]
  conditions?: { ready?: boolean; serving?: boolean; terminating?: boolean }
  hostname?: string
  nodeName?: string
  zone?: string
}

// addressType is a root-level field on EndpointSlice
const addressType = computed<string | undefined>(() => {
  return (props.resource as unknown as Record<string, unknown>).addressType as string | undefined
})

// ports are at root level on EndpointSlice
const ports = computed<SlicePort[]>(() => {
  const raw = (props.resource as unknown as Record<string, unknown>).ports
  return Array.isArray(raw) ? (raw as SlicePort[]) : []
})

// endpoints are at root level on EndpointSlice
const endpoints = computed<SliceEndpoint[]>(() => {
  const raw = (props.resource as unknown as Record<string, unknown>).endpoints
  return Array.isArray(raw) ? (raw as SliceEndpoint[]) : []
})
</script>
