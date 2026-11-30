<script lang="ts" setup>
/**
 * NodeLinkCell — Renders a pod's node name as a router-link to the node detail page.
 *
 * Wired via podsMiddleware.mutateColumns.node.component.
 * Node is always cluster-scoped — no namespace in the URL.
 * Node name is read from cells[column.cellIndex] (server PrinterColumn value).
 * @click.stop prevents row selection when clicking the node link; the row it
 * leaves from still becomes the focused one (tableRowFocus).
 */
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { buildDetailUrl } from '@/utils/buildDetailUrl'
import { useTableRowFocus } from '../../composables/tableRowFocus'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
  clusterId: string
  resourceType: string  // unused, kept for interface parity with component column contract
}>()

const nodeName = computed(() =>
  props.column.cellIndex >= 0 ? (props.row.cells[props.column.cellIndex] ?? '') : ''
)

const to = computed(() =>
  nodeName.value
    ? buildDetailUrl({ clusterId: props.clusterId, resourceType: 'nodes', name: nodeName.value })
    : ''
)

const focusRow = useTableRowFocus()
</script>

<template>
  <RouterLink
    v-if="nodeName && to"
    class="cell-link"
    :to="to"
    @click.stop="focusRow?.(row.uid)"
  >
    {{ nodeName }}
  </RouterLink>
  <span v-else class="text-muted-foreground">---</span>
</template>

<style scoped>
@import '@/styles/cell-link.css';
</style>
