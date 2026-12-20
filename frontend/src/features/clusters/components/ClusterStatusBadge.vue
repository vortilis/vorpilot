<script setup lang="ts">
/**
 * ClusterStatusBadge — a cluster's state as a dot and a word, the words of the
 * cluster page: Connected, Checking, Connecting, Sign-in needed, Sign-in
 * expired, Access refused, Unreachable. Sign-in states are calm gray (they
 * wait for the user, as in the cluster switcher), a failure red. "Access
 * refused" is the cluster page's own reading of a rejected sign-in (the
 * cloud's session is valid, the cluster does not let the identity in): the
 * page says so with `refused`.
 */
import { computed } from 'vue'
import type { ClusterInfo } from '@/services/adapters/types'
import { isNeedsAuth } from '@/lib/clusterDisplay'

const props = defineProps<{ cluster: ClusterInfo; probing?: boolean; refused?: boolean }>()

const view = computed(() => {
  const { status } = props.cluster
  if (status === 'CLUSTER_STATUS_HEALTHY') return { label: 'Connected', dot: 'bg-status-success' }
  if (status === 'CLUSTER_STATUS_DEGRADED') return { label: 'Degraded', dot: 'bg-status-warning' }
  if (props.probing) return { label: 'Connecting', dot: 'bg-muted-foreground animate-pulse' }
  if (status === 'CLUSTER_STATUS_UNVERIFIED') return { label: 'Sign-in needed', dot: 'bg-muted-foreground' }
  if (status === 'CLUSTER_STATUS_UNHEALTHY') {
    if (props.refused) return { label: 'Access refused', dot: 'bg-status-error' }
    return isNeedsAuth(props.cluster)
      ? { label: 'Sign-in expired', dot: 'bg-muted-foreground' }
      : { label: 'Unreachable', dot: 'bg-status-error' }
  }
  return { label: 'Checking', dot: 'bg-muted-foreground/60 animate-pulse' }
})
</script>

<template>
  <span class="inline-flex items-center gap-1.5 text-xs text-muted-foreground" data-testid="cluster-status">
    <span class="size-2 shrink-0 rounded-full" :class="view.dot" />
    {{ view.label }}
  </span>
</template>
