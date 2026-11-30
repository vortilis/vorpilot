<template>
  <!--
    NodeLeaseSection — Shows the coordination.k8s.io/v1 Lease from kube-node-lease namespace.
    Displays holderIdentity, leaseDurationSeconds, and renewTime.
    Fetched via useRelatedResource (one-shot getResource). Self-hides on error or not found.
  -->
  <fieldset v-if="loading || leaseData" class="section-card">
    <legend class="section-title">Node Lease</legend>
    <div v-if="loading" class="text-muted-foreground text-sm py-2">Loading...</div>
    <table v-else-if="leaseData" class="detail-table">
      <tbody>
        <tr class="detail-row">
          <td class="detail-td text-muted-foreground">Holder Identity</td>
          <td class="detail-td font-mono">{{ leaseData.holderIdentity }}</td>
        </tr>
        <tr class="detail-row">
          <td class="detail-td text-muted-foreground">Lease Duration</td>
          <td class="detail-td">{{ leaseData.leaseDurationSeconds }}s</td>
        </tr>
        <tr class="detail-row">
          <td class="detail-td text-muted-foreground">Renew Time</td>
          <td class="detail-td">{{ leaseData.renewTime }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * NodeLeaseSection — renders the Lease object for a Node from kube-node-lease namespace.
 * Fetches via useRelatedResource('kube-node-lease', 'leases', nodeName).
 * Self-hides when lease not found (error silently ignored — not all clusters have leases).
 */
import { computed } from 'vue'
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useRelatedResource } from '@/composables/useRelatedResource'

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
}>()

const nodeName = computed(() => props.resource.metadata.name)

const { resource: leaseResource, loading } = useRelatedResource({
  clusterId: props.clusterId,
  namespace: 'kube-node-lease',
  resourceType: 'leases',
  name: nodeName.value,
})

interface LeaseData {
  holderIdentity: string
  leaseDurationSeconds: number
  renewTime: string
}

const leaseData = computed<LeaseData | null>(() => {
  if (!leaseResource.value) return null
  const spec = leaseResource.value.spec as Record<string, unknown> | undefined
  if (!spec) return null
  const renewRaw = spec.renewTime as string | undefined
  return {
    holderIdentity: (spec.holderIdentity as string) ?? '—',
    leaseDurationSeconds: (spec.leaseDurationSeconds as number) ?? 0,
    renewTime: renewRaw ? formatRelativeTime(renewRaw) : '—',
  }
})
</script>
