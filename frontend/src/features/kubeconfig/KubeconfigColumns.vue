<!--
  KubeconfigColumns — the kubeconfig page's three columns (users, contexts,
  clusters) in one scroll container, with the links drawn in the two gutters
  between them.

  Every row sits where kubeconfigLayout put it (absolute top), and each
  gutter is an SVG as tall as the columns whose viewBox is 100 wide and
  layout.height tall, stretched to the gutter's width (preserveAspectRatio
  none, strokes kept even by non-scaling-stroke): a link's ends are the rows'
  y from the layout, so nothing is measured and nothing moves on resize.
  Links are elbows on their bus's lane; lit ones are drawn last, on top.

  The contexts column holds the group headers: a click collapses or expands
  the group (toggle). What the selected row links to (selectedIds) stays lit
  while the mouse is elsewhere; what the hovered row links to (hoveredIds) is
  lit more faintly on top; the rest is dimmed by half. The rows' lines and
  badges are computed once per layout, so hovering only swaps classes.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import type { backend } from '../../../wailsjs/go/models'
import KubeconfigRow from './KubeconfigRow.vue'
import { linkPath, type KubeconfigLayout, type LayoutEdge, type LayoutRow } from './kubeconfigLayout'
import { authSummary, rowTone, serverHost, type ContextState, type Severity } from './kubeconfigLabels'

const props = defineProps<{
  view: backend.KubeconfigView
  layout: KubeconfigLayout
  /** The selected rows (one, or several with Cmd/Ctrl-click) */
  selection: Set<string>
  /** The selected rows and what they link to; null with nothing selected */
  selectedIds: Set<string> | null
  /** The hovered row and what it links to; null with nothing hovered */
  hoveredIds: Set<string> | null
  states: Map<string, ContextState>
  severities: Map<string, Severity>
}>()

const emit = defineEmits<{
  select: [id: string, additive: boolean]
  hover: [id: string | null]
  toggle: [groupId: string]
}>()

const contexts = computed(() => new Map(props.view.contexts.map(c => [c.id, c])))
const clusters = computed(() => new Map(props.view.clusters.map(c => [c.id, c])))
const users = computed(() => new Map(props.view.users.map(u => [u.id, u])))
const fileLabels = computed(() => new Map(props.view.files.map(f => [f.path, f.label])))
const labelsByOrder = computed(() => new Map(props.view.files.map(f => [f.order, f.label])))
const severalFiles = computed(() => props.view.files.filter(f => f.exists).length > 1)

function subtitleOf(row: LayoutRow): string {
  if (row.missing) return 'Not defined in any file'
  if (row.shadowed) {
    const entity = contexts.value.get(row.id) ?? clusters.value.get(row.id) ?? users.value.get(row.id)
    return `Overridden by ${fileLabels.value.get(entity?.shadowedBy ?? '') ?? ''}`
  }
  if (row.kind === 'context') {
    const context = contexts.value.get(row.id)
    return [context?.namespace ? `ns ${context.namespace}` : '', props.states.get(row.id)?.label ?? '']
      .filter(Boolean).join(' · ')
  }
  const detail = row.kind === 'cluster'
    ? serverHost(clusters.value.get(row.id)?.server ?? '')
    : authSummary(users.value.get(row.id)!)
  return row.unused ? `${detail} · not used` : detail
}

/** Each row's line, computed once per layout: hovering does not touch it. */
const subtitles = computed(() => {
  const lines = new Map<string, string>()
  for (const row of [...props.layout.users, ...props.layout.contexts, ...props.layout.clusters]) {
    if (row.kind !== 'group') lines.set(row.id, subtitleOf(row))
  }
  return lines
})

function fileBadge(row: LayoutRow): string {
  return severalFiles.value && row.fileOrder > 0 ? `#${row.fileOrder}` : ''
}

function toneOf(id: string) {
  return rowTone(id, props.selection, props.selectedIds, props.hoveredIds)
}

function inSet(ids: Set<string> | null, edge: LayoutEdge): boolean {
  return ids !== null && ids.has(edge.contextId) && ids.has(edge.targetId)
}

/** 2: the selection's link, 1: the hover's, 0: neither. */
function edgeRank(edge: LayoutEdge): number {
  if (inSet(props.selectedIds, edge)) return 2
  return inSet(props.hoveredIds, edge) ? 1 : 0
}

const anythingLit = computed(() => props.selectedIds !== null || props.hoveredIds !== null)

function edgeClass(edge: LayoutEdge): string {
  const rank = edgeRank(edge)
  if (edge.missing) return rank > 0 || !anythingLit.value ? 'stroke-status-error' : 'stroke-status-error opacity-40'
  if (rank === 2) return 'stroke-primary'
  if (rank === 1) return 'stroke-primary/50'
  return anythingLit.value ? 'stroke-muted-foreground/25' : 'stroke-muted-foreground/50'
}

/** Lit links last, the selection's on top: drawn over the buses they share. */
function litLast(edges: LayoutEdge[]): LayoutEdge[] {
  if (!anythingLit.value) return edges
  const ranked = edges.map(edge => ({ edge, rank: edgeRank(edge) }))
  return [0, 1, 2].flatMap(rank => ranked.filter(r => r.rank === rank).map(r => r.edge))
}

const userEdges = computed(() => litLast(props.layout.userEdges))
const clusterEdges = computed(() => litLast(props.layout.clusterEdges))

const columns = computed(() => [
  { key: 'users', title: 'Users', rows: props.layout.users },
  { key: 'contexts', title: 'Contexts', rows: props.layout.contexts },
  { key: 'clusters', title: 'Clusters', rows: props.layout.clusters },
])

function rowCount(rows: LayoutRow[]): number {
  return rows.filter(r => r.kind !== 'group').length
}
</script>

<template>
  <div class="min-h-0 flex-1 overflow-auto px-4 pb-4" data-testid="kubeconfig-columns" @mouseleave="emit('hover', null)">
    <div class="sticky top-0 z-10 grid grid-cols-[minmax(0,1fr)_4rem_minmax(0,1fr)_4rem_minmax(0,1fr)] bg-background py-2 text-xs font-medium text-muted-foreground">
      <template v-for="(column, index) in columns" :key="column.key">
        <div v-if="index > 0" />
        <div class="px-1">{{ column.title }} ({{ rowCount(column.rows) }})</div>
      </template>
    </div>
    <div class="grid grid-cols-[minmax(0,1fr)_4rem_minmax(0,1fr)_4rem_minmax(0,1fr)]">
      <template v-for="(column, index) in columns" :key="column.key">
        <svg
          v-if="index > 0"
          class="block w-full"
          :height="layout.height"
          :viewBox="`0 0 100 ${Math.max(layout.height, 1)}`"
          preserveAspectRatio="none"
          aria-hidden="true"
          :data-testid="`kubeconfig-links-${index === 1 ? 'users' : 'clusters'}`"
        >
          <path
            v-for="edge in (index === 1 ? userEdges : clusterEdges)"
            :key="`${edge.contextId}>${edge.targetId}`"
            :d="index === 1 ? linkPath(edge.targetY, edge.contextY, edge.lane) : linkPath(edge.contextY, edge.targetY, edge.lane)"
            fill="none"
            stroke-width="1.5"
            stroke-linejoin="round"
            vector-effect="non-scaling-stroke"
            :stroke-dasharray="edge.missing ? '4 3' : undefined"
            :class="edgeClass(edge)"
          />
        </svg>
        <div class="relative min-w-0" :style="{ height: `${layout.height}px` }" :data-testid="`kubeconfig-column-${column.key}`">
          <template v-for="row in column.rows" :key="row.id">
            <div
              v-if="row.kind === 'group'"
              class="absolute inset-x-0 flex items-end pb-1"
              :style="{ top: `${row.top}px`, height: `${row.height}px` }"
              :data-row-id="row.id"
            >
              <button
                type="button"
                class="flex w-full min-w-0 items-center gap-1.5 text-left text-xs font-medium text-muted-foreground transition-opacity hover:text-foreground"
                :class="{ 'opacity-50': toneOf(row.id) === 'dimmed', 'text-foreground': toneOf(row.id) === 'selected' || toneOf(row.id) === 'related' }"
                :aria-expanded="!row.collapsed"
                :data-testid="`kubeconfig-group-${row.id}`"
                @click="emit('toggle', row.id)"
                @mouseenter="emit('hover', row.id)"
              >
                <ChevronRight class="size-3.5 shrink-0 transition-transform" :class="{ 'rotate-90': !row.collapsed }" />
                <span class="truncate">{{ row.name }}</span>
                <span class="shrink-0 font-normal">· {{ row.count }} {{ row.count === 1 ? 'context' : 'contexts' }}</span>
              </button>
            </div>
            <KubeconfigRow
              v-else
              :row="row"
              :subtitle="subtitles.get(row.id) ?? ''"
              :file-badge="fileBadge(row)"
              :file-label="labelsByOrder.get(row.fileOrder) ?? ''"
              :severity="severities.get(row.id)"
              :state="row.kind === 'context' ? states.get(row.id) : undefined"
              :current="row.kind === 'context' && !row.shadowed && row.name === view.currentContext"
              :tone="toneOf(row.id)"
              @select="(id: string, additive: boolean) => emit('select', id, additive)"
              @hover="emit('hover', $event || null)"
            />
          </template>
        </div>
      </template>
    </div>
  </div>
</template>
