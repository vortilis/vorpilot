<script lang="ts" setup>
/**
 * PodNameCell — the pod's name, with an icon of who runs it before it
 * Wired via podsMiddleware.mutateColumns.name.component.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { podOwnerMark } from '@/lib/podOwner'
import NameLinkCell from './NameLinkCell.vue'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
  clusterId: string
  resourceType: string
}>()

const mark = computed(() => podOwnerMark(props.row.structuredData?.owner))
</script>

<template>
  <span class="flex min-w-0 items-center gap-1.5">
    <span v-if="mark" class="inline-flex shrink-0" :title="mark.label" :aria-label="mark.label" role="img">
      <component :is="mark.icon" class="size-3.5 text-muted-foreground" />
    </span>
    <span class="min-w-0 truncate">
      <NameLinkCell :row="row" :column="column" :cluster-id="clusterId" :resource-type="resourceType" />
    </span>
  </span>
</template>
