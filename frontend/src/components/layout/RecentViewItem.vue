<script setup lang="ts">
/**
 * RecentViewItem - Single item in the Recent Views dropdown
 *
 * Displays: cluster label, namespace/resource type, filter indicator badges,
 * and a remove button. Tooltip shows full filter breakdown on hover.
 * The view stores the context; the label comes from the catalog via
 * lib/clusterDisplay (display name of a remote cluster).
 *
 * Props:
 *   view - RecentView from recentViewsStore
 *
 * Emits:
 *   remove - user clicked X (passes view.path)
 *
 * Filter indicator color semantics (mirrors FilterBar / FilterChip):
 *   labels    -> text-muted-foreground (Tag icon)
 *   fields    -> text-status-warning   (SlidersHorizontal icon)
 *   drilldown -> text-primary          (ArrowDownRight icon)
 *   text      -> text-muted-foreground (Search icon)
 */
import { computed } from 'vue'
import { Tag, SlidersHorizontal, ArrowDownRight, Search, X } from 'lucide-vue-next'
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from '@/components/ui/tooltip'
import { parseViewFilters } from '@/lib/parseViewFilters'
import { useClusterDisplayName } from '@/lib/clusterDisplay'
import type { RecentView } from '@/stores/recentViewsStore'

const props = defineProps<{
  view: RecentView
}>()

const clusterName = useClusterDisplayName()

const emit = defineEmits<{
  remove: [path: string]
}>()

// Parse filters on-demand (no caching - dropdown is shown rarely)
const filterSummary = computed(() => parseViewFilters(props.view.path))

const hasAnyFilter = computed(
  () =>
    filterSummary.value.labelCount > 0 ||
    filterSummary.value.fieldCount > 0 ||
    filterSummary.value.hasDrilldown ||
    filterSummary.value.hasTextFilter
)

// Format label filters for tooltip display
const labelSummaryText = computed(() => {
  const formatLabelFilter = (f: typeof filterSummary.value.labelFilters[0]) => {
    if (f.type === 'equals') return `${f.key}=${f.value}`
    if (f.type === 'notEquals') return `${f.key}!=${f.value}`
    if (f.type === 'exists') return f.key
    return `!${f.key}`
  }
  return filterSummary.value.labelFilters.map(formatLabelFilter).join(', ')
})

// Format field filters for tooltip display
const fieldSummaryText = computed(() => {
  const formatFieldFilter = (f: typeof filterSummary.value.fieldFilters[0]) => {
    const op = f.type === 'equals' ? '=' : '!='
    return `${f.key}${op}${f.value}`
  }
  return filterSummary.value.fieldFilters.map(formatFieldFilter).join(', ')
})

function handleRemove(event: MouseEvent): void {
  event.stopPropagation()
  event.preventDefault()
  emit('remove', props.view.path)
}
</script>

<template>
  <!-- TooltipProvider is mounted in SidebarProvider (wraps app root); local provider not needed -->
  <Tooltip :delay-duration="300">
    <TooltipTrigger as-child>
      <!-- Outer div matches DropdownMenuItem slot content shape -->
      <div class="flex items-start justify-between gap-3 w-full min-w-0">
        <!-- Left: cluster + namespace/label + filter indicators -->
        <div class="flex flex-col gap-0.5 min-w-0">
          <span class="text-xs text-muted-foreground truncate">{{ clusterName(view.cluster) }}</span>
          <span class="text-sm truncate">{{ view.namespace }}/{{ view.label }}</span>

          <!-- Filter indicator strip -->
          <div v-if="hasAnyFilter" class="flex items-center gap-1.5 mt-0.5">
            <!-- Label filters -->
            <span
              v-if="filterSummary.labelCount > 0"
              class="inline-flex items-center gap-0.5 text-[10px] text-muted-foreground"
            >
              <Tag class="size-2.5" />
              {{ filterSummary.labelCount }}
            </span>

            <!-- Field filters -->
            <span
              v-if="filterSummary.fieldCount > 0"
              class="inline-flex items-center gap-0.5 text-[10px] text-status-warning"
            >
              <SlidersHorizontal class="size-2.5" />
              {{ filterSummary.fieldCount }}
            </span>

            <!-- Drilldown -->
            <ArrowDownRight
              v-if="filterSummary.hasDrilldown"
              class="size-2.5 text-primary"
            />

            <!-- Text filter -->
            <Search
              v-if="filterSummary.hasTextFilter"
              class="size-2.5 text-muted-foreground"
            />
          </div>
        </div>

        <!-- Right: remove button -->
        <button
          class="opacity-0 group-hover:opacity-100 hover:text-destructive transition-opacity shrink-0 mt-0.5"
          aria-label="Remove from recent"
          @click="handleRemove"
        >
          <X class="size-3" />
        </button>
      </div>
    </TooltipTrigger>

    <!-- Tooltip: only shown when there are filters -->
    <TooltipContent v-if="hasAnyFilter" side="left" class="max-w-xs text-xs space-y-1">
      <!-- Drilldown -->
      <p v-if="filterSummary.drilldownLabel">
        <span class="text-muted-foreground">Drilldown:</span>
        <span class="ml-1 text-primary font-mono">{{ filterSummary.drilldownLabel }}</span>
      </p>

      <!-- Label filters -->
      <p v-if="filterSummary.labelCount > 0">
        <span class="text-muted-foreground">Labels:</span>
        <span class="ml-1 font-mono">{{ labelSummaryText }}</span>
      </p>

      <!-- Field filters -->
      <p v-if="filterSummary.fieldCount > 0">
        <span class="text-muted-foreground">Fields:</span>
        <span class="ml-1 font-mono">{{ fieldSummaryText }}</span>
      </p>

      <!-- Text filter -->
      <p v-if="filterSummary.textFilter">
        <span class="text-muted-foreground">Filter:</span>
        <span class="ml-1 font-mono">"{{ filterSummary.textFilter }}"</span>
      </p>
    </TooltipContent>
  </Tooltip>
</template>
