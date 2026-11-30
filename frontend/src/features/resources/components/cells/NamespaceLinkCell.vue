<script lang="ts" setup>
/**
 * NamespaceLinkCell — Renders the resource's namespace as a router-link to the namespace detail page.
 *
 * Wired via globalMiddleware.mutateColumns.namespace.component.
 * Uses buildDetailUrl with resourceType='namespaces'; Namespace is cluster-scoped,
 * so the URL omits ?ns=.
 * Reads from row.namespace (first-class field) rather than cells[cellIndex] —
 * cellIndex varies across Scout TABLE_DEFINITIONs.
 * Falls back to plain '---' when namespace is missing (e.g. cluster-scoped rows
 * that slip through filtering).
 * @click.stop on the link prevents row selection when clicking the namespace;
 * the row it leaves from still becomes the focused one (tableRowFocus).
 */
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { buildDetailUrl } from '@/utils/buildDetailUrl'
import { useTableRowFocus } from '../../composables/tableRowFocus'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn  // unused, kept for component column contract parity
  clusterId: string
  resourceType: string  // unused, namespace always links to 'namespaces' resource
}>()

const ns = computed(() => props.row.namespace ?? '')

const to = computed(() =>
  ns.value
    ? buildDetailUrl({ clusterId: props.clusterId, resourceType: 'namespaces', name: ns.value })
    : ''
)

const focusRow = useTableRowFocus()
</script>

<template>
  <RouterLink
    v-if="ns && to"
    class="cell-link"
    :to="to"
    @click.stop="focusRow?.(row.uid)"
  >
    {{ ns }}
  </RouterLink>
  <span v-else class="text-muted-foreground">---</span>
</template>

<style scoped>
@import '@/styles/cell-link.css';
</style>
