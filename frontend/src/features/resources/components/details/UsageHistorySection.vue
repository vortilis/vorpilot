<template>
  <!--
    UsageHistorySection — "Usage history" on detail pages: CPU and
    memory of a pod, a workload's pods (past revisions and CronJob runs
    included) or a namespace's pods (with its quota), a node's CPU, memory and
    disk, a claim's fill and forecast. The panel hides itself without a store.
  -->
  <UsageHistoryPanel
    :target="target"
    :kind-label="kindLabel"
    :extra-references="extraReferences"
    :created-ms="createdMs"
  />
</template>

<script setup lang="ts">
/**
 * UsageHistorySection — the detail page's target for UsageHistoryPanel; for
 * a namespace also its ResourceQuotas, drawn as reference lines.
 */
import { computed, ref, watch } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useScoutClient } from '@/services/scoutClient'
import UsageHistoryPanel from './UsageHistoryPanel.vue'
import type { UsageHistoryTarget } from '../../composables/useUsageHistory'
import { hasUsageHistory, quotaReferences, type ExtraReferences } from '../../lib/usageHistory'

const props = defineProps<{ resource: ParsedResource; clusterId: string }>()

const target = computed<UsageHistoryTarget | null>(() => {
  const kind = props.resource.kind
  if (!hasUsageHistory(kind, props.resource.apiVersion)) return null
  // A Node and a Namespace are cluster-scoped: no namespace, the name says it.
  const clusterScoped = kind === 'Node' || kind === 'Namespace'
  return {
    clusterId: props.clusterId,
    kind,
    namespace: clusterScoped ? '' : props.resource.metadata.namespace ?? '',
    name: props.resource.metadata.name,
  }
})

// The quota follows the namespace shown: the section may stay mounted while
// the page moves to another object, so the read is keyed on the
// cluster and namespace and a late answer for an earlier one is dropped.
const client = useScoutClient()
const quotaItems = ref<Record<string, unknown>[]>([])
let quotaRequest = 0
watch(
  () => (props.resource.kind === 'Namespace' ? `${props.clusterId}\u0000${props.resource.metadata.name}` : ''),
  async key => {
    const id = ++quotaRequest
    quotaItems.value = []
    if (!key || !client.listResources) return
    try {
      const response = await client.listResources({
        clusterId: props.clusterId, namespace: props.resource.metadata.name, resourceType: 'resourcequotas',
      })
      if (id === quotaRequest) quotaItems.value = response.items
    } catch {
      // No quota lines: the chart stands without them.
    }
  },
  { immediate: true },
)

const extraReferences = computed<ExtraReferences>(() => quotaReferences(quotaItems.value))

const kindLabel = computed(() => {
  const kind = props.resource.kind
  return kind === 'PersistentVolumeClaim' ? 'claim' : kind.toLowerCase()
})

const createdMs = computed(() => {
  const created = Date.parse(props.resource.metadata.creationTimestamp ?? '')
  return Number.isNaN(created) ? undefined : created
})
</script>
