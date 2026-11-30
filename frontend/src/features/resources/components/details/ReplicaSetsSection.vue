<template>
  <!--
    ReplicaSetsSection — Deployment detail: owned ReplicaSets with New/Old classification.
    Live watch subscription with server-side ownerReferences fieldSelector.
    Server-formatted table cells (NAME, DESIRED, CURRENT, READY, AGE).
    Self-hides when no owned RS found.
  -->
  <fieldset v-if="hasData" class="section-card">
    <legend class="section-title">ReplicaSets</legend>
    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Name</th>
          <th class="detail-th">Status</th>
          <th class="detail-th">Desired</th>
          <th class="detail-th">Current</th>
          <th class="detail-th">Ready</th>
          <th class="detail-th">Age</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="rs in sortedRS" :key="rs.name" class="detail-row">
          <td class="detail-td font-mono text-xs">
            <ResourceRefLink :link="{ kind: 'ReplicaSet', name: rs.name, namespace: resource.metadata.namespace }">
              {{ rs.name }}
            </ResourceRefLink>
          </td>
          <td class="detail-td">
            <span
              class="inline-flex items-center rounded-xs px-1.5 py-0.5 text-xs font-medium"
              :class="rs.isNew ? 'bg-status-success/20 text-status-success' : 'bg-muted text-muted-foreground'"
            >
              {{ rs.isNew ? 'New' : 'Old' }}
            </span>
          </td>
          <td class="detail-td">{{ rs.desired }}</td>
          <td class="detail-td">{{ rs.current }}</td>
          <td class="detail-td">{{ rs.ready }}</td>
          <td class="detail-td text-muted-foreground">{{ rs.age }}</td>
        </tr>
      </tbody>
    </table>
    <p v-if="loading" class="text-muted-foreground text-xs mt-2">Loading...</p>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * ReplicaSetsSection — owned RS for Deployment detail.
 *
 * Uses useWatchRelatedResources with server-side ownerReferences fieldSelector
 * for live-updating ReplicaSet data. Table cells provide server-formatted values
 * (NAME, DESIRED, CURRENT, READY, AGE) — same format as kubectl.
 *
 * Classifies New RS (highest DESIRED replicas, tie-break: latest creationTimestamp)
 * vs Old. Hides Old RS with 0 desired replicas (same as kubectl).
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useWatchRelatedResources } from '@/composables/useWatchRelatedResources'
import { buildOwnerRefFieldSelector } from '@/composables/useDrilldown'

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
}>()

const { rows, loading } = useWatchRelatedResources({
  clusterId: props.clusterId,
  namespace: props.resource.metadata.namespace ?? '',
  resourceType: 'replicasets',
  fieldSelector: buildOwnerRefFieldSelector(props.resource.metadata.name, 'Deployment'),
  contextId: props.resource.metadata.name,
})

// Table cells format from Scout: { NAME, DESIRED, CURRENT, READY, AGE }
// cells[] order: [0]=NAME, [1]=DESIRED, [2]=CURRENT, [3]=READY, [4]=AGE

interface RsRow {
  name: string
  isNew: boolean
  desired: string
  current: string
  ready: string
  age: string
  /** Parsed desired count for New/Old classification */
  _desiredNum: number
  /** Creation timestamp for tie-breaking */
  _createdAt: number
}

const sortedRS = computed((): RsRow[] => {
  if (rows.value.length === 0) return []

  const parsed: RsRow[] = rows.value.map(row => {
    const desiredNum = parseInt(row.cells[1] ?? '0', 10) || 0
    return {
      name: row.name,
      isNew: false,
      desired: row.cells[1] ?? '0',
      current: row.cells[2] ?? '0',
      ready: row.cells[3] ?? '0',
      age: row.cells[4] ?? '—',
      _desiredNum: desiredNum,
      _createdAt: row.creationTimestamp?.getTime() ?? 0,
    }
  })

  // Classify New RS: highest desired replicas, tie-break by latest creationTimestamp
  let bestIdx = 0
  for (let i = 1; i < parsed.length; i++) {
    const cur = parsed[i]
    const best = parsed[bestIdx]
    if (cur._desiredNum > best._desiredNum ||
        (cur._desiredNum === best._desiredNum && cur._createdAt > best._createdAt)) {
      bestIdx = i
    }
  }
  parsed[bestIdx].isNew = true

  // Hide Old RS with 0 desired replicas (inactive/garbage — same as kubectl)
  const visible = parsed.filter(r => r.isNew || r._desiredNum > 0)

  // Sort: New RS first, then by creationTimestamp descending
  return visible.sort((a, b) => {
    if (a.isNew !== b.isNew) return a.isNew ? -1 : 1
    return b._createdAt - a._createdAt
  })
})

const hasData = computed(() => sortedRS.value.length > 0 || loading.value)
</script>
