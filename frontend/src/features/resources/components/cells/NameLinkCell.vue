<script lang="ts" setup>
/**
 * NameLinkCell — Renders the resource name as a router-link to the detail page.
 *
 * Wired via globalMiddleware.mutateColumns.name.component.
 * Uses buildDetailUrl for URL construction (shared with ResourceView).
 * @click.stop on the link prevents row selection when clicking the name; the
 * row it leaves from still becomes the focused one (tableRowFocus).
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
  resourceType: string
}>()

const to = computed(() =>
  buildDetailUrl({
    clusterId: props.clusterId,
    resourceType: props.resourceType,
    name: props.row.name,
    namespace: props.row.namespace,
  })
)

const focusRow = useTableRowFocus()
</script>

<template>
  <RouterLink
    class="cell-link"
    :to="to"
    @click.stop="focusRow?.(row.uid)"
  >
    {{ row.name }}
  </RouterLink>
</template>

<style scoped>
@import '@/styles/cell-link.css';
</style>
