<template>
  <!--
    CSINodeSection — Renders CSINode drivers: name, nodeID, allocatable max volumes.
    Self-hides when spec.drivers absent or empty.
  -->
  <fieldset v-if="drivers.length > 0" class="section-card">
    <legend class="section-title">CSI Drivers</legend>
    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Driver</th>
          <th class="detail-th">Node ID</th>
          <th class="detail-th">Max Volumes</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="d in drivers" :key="d.name" class="detail-row">
          <td class="detail-td font-medium">{{ d.name }}</td>
          <td class="detail-td font-mono text-muted-foreground">{{ d.nodeID }}</td>
          <td class="detail-td text-muted-foreground">{{ d.allocatable?.count ?? '—' }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * CSINodeSection — renders CSINode spec.drivers as a table.
 * Registered via 'csinode-drivers' SectionType.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface CSINodeDriver {
  name: string
  nodeID: string
  allocatable?: { count?: number }
}

const drivers = computed<CSINodeDriver[]>(() => {
  const raw = (props.resource.spec as Record<string, unknown> | undefined)?.drivers
  return Array.isArray(raw) ? (raw as CSINodeDriver[]) : []
})
</script>
