<!--
  HelmStatusBadge — a Helm release status (deployed, failed, pending-upgrade,
  superseded, ...) in its tone: deployed green, failed red, pending and
  uninstalling amber, the rest muted.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { helmStatusTone } from './helmView'

const props = defineProps<{ status: string }>()

const classes = computed(() => {
  switch (helmStatusTone(props.status)) {
    case 'ok': return 'text-status-success bg-status-success/20'
    case 'error': return 'text-status-error bg-status-error/20'
    case 'progress': return 'text-status-warning bg-status-warning/20'
    default: return 'text-muted-foreground bg-muted'
  }
})
</script>

<template>
  <span class="inline-flex items-center rounded-sm px-1.5 py-0.5 text-xs font-medium whitespace-nowrap" :class="classes">
    {{ status || 'unknown' }}
  </span>
</template>
