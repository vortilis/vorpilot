<template>
  <!--
    UsingPodsSection — PVC detail: pods that mount this claim.
    Live watch subscription with server-side fieldSelector on
    spec.volumes[].persistentVolumeClaim.claimName.
    Self-hides when no pods found and not loading.
  -->
  <fieldset v-if="rows.length > 0 || loading" class="section-card">
    <legend class="section-title">Used By</legend>
    <p v-if="loading" class="text-muted-foreground text-sm">Loading...</p>
    <table v-else-if="rows.length > 0" class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Pod</th>
          <th class="detail-th">Status</th>
          <th class="detail-th">Node</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="pod in podRows" :key="pod.name" class="detail-row">
          <td class="detail-td font-mono text-xs">
            <ResourceRefLink :link="{ kind: 'Pod', name: pod.name, namespace: resource.metadata.namespace }">
              {{ pod.name }}
            </ResourceRefLink>
          </td>
          <td class="detail-td">{{ pod.status }}</td>
          <td class="detail-td text-muted-foreground">
            <ResourceRefLink :link="pod.node ? { kind: 'Node', name: pod.node } : null">
              {{ pod.node || '—' }}
            </ResourceRefLink>
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * UsingPodsSection — pods using this PVC (live watch subscription).
 *
 * Server-side filter via Scout fieldSelector on spec.volumes[].persistentVolumeClaim.claimName.
 * Table cells provide server-formatted values (NAME, READY, STATUS, RESTARTS, AGE, IP, NODE...).
 * Column indices resolved dynamically from tableDefinition.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useWatchRelatedResources } from '@/composables/useWatchRelatedResources'

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
}>()

const pvcName = props.resource.metadata.name

const { rows, loading, tableDefinition } = useWatchRelatedResources({
  clusterId: props.clusterId,
  namespace: props.resource.metadata.namespace ?? '',
  resourceType: 'pods',
  fieldSelector: `spec.volumes[].persistentVolumeClaim.claimName=${pvcName}`,
  contextId: pvcName,
})

/** Resolve column index by name from server-provided table definition */
function colIndex(name: string): number {
  if (!tableDefinition.value) return -1
  return tableDefinition.value.columns.findIndex(c => c.name === name)
}

interface PodDisplay {
  name: string
  status: string
  node: string
}

const podRows = computed((): PodDisplay[] =>
  rows.value.map(row => {
    const statusIdx = colIndex('STATUS')
    const nodeIdx = colIndex('NODE')
    return {
      name: row.name,
      status: statusIdx >= 0 ? (row.cells[statusIdx] ?? 'Unknown') : 'Unknown',
      node: nodeIdx >= 0 ? (row.cells[nodeIdx] ?? '') : '',
    }
  })
)
</script>
