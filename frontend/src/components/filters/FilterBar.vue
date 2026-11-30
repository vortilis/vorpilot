<script setup lang="ts">
/**
 * FilterBar Component
 *
 * Displays active label, field, and drilldown filters above QuickInfoBar.
 * Shows only when any filter is active, with slide-down animation.
 *
 * On Deployment → Pods drilldown, the tracker registers
 * `metadata.ownerReferences[].name` and `.kind` as managed keys; this bar
 * hides those keys from the orange field-chip list (visibleFieldFilters)
 * and renders blue RS chips derived from the current URL fieldSelector.
 * Blue chips have NO × button — they are tracker-owned; users remove them
 * by clearing the drilldown via the main drilldown chip or its × button.
 */
import { computed } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { useLabelFilterStore } from '@/stores/labelFilterStore'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'
import { parseDrilldownFrom, clearDrilldownNavigation, dismissDrilldown } from '@/composables/useDrilldown'
import { parseFieldSelector } from '@/lib/fieldSelectorParser'
import FilterChip from './FilterChip.vue'
import { Tag, SlidersHorizontal, ArrowDownRight, X } from 'lucide-vue-next'

const route = useRoute()
const router = useRouter()
const labelStore = useLabelFilterStore()
const fieldStore = useFieldFilterStore()

const drilldownInfo = computed(() => parseDrilldownFrom(route.query.drilldownFrom))
const hasDrilldown = computed(() => drilldownInfo.value !== null)

const drilldownLabel = computed(() => {
  if (!drilldownInfo.value) return ''
  const type = drilldownInfo.value.sourceType
  const name = drilldownInfo.value.sourceName
  const capitalType = type.charAt(0).toUpperCase() + type.slice(1)
  return `${capitalType}/${name}`
})

/**
 * Field filters excluding tracker-managed keys.
 * When the Deployment → Pods tracker is mounted, it registers
 * `metadata.ownerReferences[].name` and `.kind` via setManagedKeys;
 * those filters are rendered as blue RS chips instead of orange ones.
 * When managedKeys is empty, this equals fieldStore.filters (back-compat).
 */
const visibleFieldFilters = computed(() =>
  fieldStore.filters.filter(f => !fieldStore.managedKeys.has(f.key)),
)

/**
 * Active RS names parsed from the URL's ?fieldSelector=. Source of truth
 * is the URL (not fieldStore.filters) — honours the "URL is source of
 * truth" CONSTRAINT. Only `equals` on metadata.ownerReferences[].name
 * is collected; the serializer expands `in (a,b,c)` into three equals
 * filters via parseFieldSelector (see the parser round-trip tests).
 * Dedupe + sort for stable rendering order. Runtime cost: one parse per
 * route.query.fieldSelector change, O(N) over string length; N < 500
 * chars per URL-length budget.
 *
 * Kind gate: the tracker writes a sentinel `name=<deployment-name>,
 * kind=Deployment` when the Deployment has zero active ReplicaSets
 * (scale-to-0 case) so the pods subscription keeps a match-nothing
 * filter. Blue chips must NOT render in that case — the sentinel is
 * the Deployment itself, not a ReplicaSet — so we gate on an explicit
 * `kind=ReplicaSet` equals clause.
 */
const activeRsNames = computed<string[]>(() => {
  if (drilldownInfo.value?.sourceType !== 'deployments') return []
  const fs = (route.query.fieldSelector as string) || ''
  if (!fs) return []
  const parsed = parseFieldSelector(fs)
  const hasReplicaSetKind = parsed.some(
    f => f.key === 'metadata.ownerReferences[].kind' && f.type === 'equals' && f.value === 'ReplicaSet',
  )
  if (!hasReplicaSetKind) return []
  const names = parsed
    .filter(f => f.key === 'metadata.ownerReferences[].name' && f.type === 'equals')
    .map(f => f.value)
  return [...new Set(names)].sort()
})

function handleDrilldownClick(): void {
  clearDrilldownNavigation(router, route)
}

function handleDrilldownDismiss(): void {
  dismissDrilldown(router, route)
}

function handleClearAll(): void {
  labelStore.clearAll()
  fieldStore.clearAll()
}

/**
 * Wrapper visibility. NOTE: the `fieldStore.hasFilters` term is retained
 * here (not `visibleFieldFilters.length > 0`) — known cosmetic edge
 * pinned by a test: in normal flow a drilldown is always present when
 * managed filters exist, so the bar shows at minimum the drilldown chip.
 * Pinning allows a regression test to catch any non-tracker caller that
 * registers managed keys without a drilldown.
 */
const hasAnyFilter = computed(
  () => hasDrilldown.value || labelStore.hasFilters || fieldStore.hasFilters,
)
</script>

<template>
  <Transition name="slide-down">
    <div
      v-if="hasAnyFilter"
      class="flex items-center gap-2 px-3 py-1.5 bg-muted/50 border-b border-border flex-wrap"
    >
      <!-- Drilldown chip -->
      <template v-if="hasDrilldown">
        <ArrowDownRight class="h-4 w-4 text-primary shrink-0" />
        <span
          class="inline-flex items-center gap-1 px-2 py-0.5 rounded-xs text-xs font-mono
                 bg-primary/15 text-primary border border-primary/30
                 cursor-pointer hover:bg-primary/25 transition-colors"
          role="button"
          tabindex="0"
          :title="'Back to ' + drilldownLabel"
          @click="handleDrilldownClick"
          @keydown.enter="handleDrilldownClick"
          @keydown.space.prevent="handleDrilldownClick"
        >
          {{ drilldownLabel }}
          <button
            type="button"
            aria-label="Dismiss drilldown chip"
            title="Dismiss (keep filters)"
            class="ml-0.5 hover:text-foreground focus-visible:outline-hidden focus-visible:ring-1 focus-visible:ring-ring"
            @click.stop="handleDrilldownDismiss"
          >
            <X class="h-3 w-3" />
          </button>
        </span>

        <!-- Live RS names derived from ?fieldSelector=.
             Rendered only for Deployment → Pods drilldown. No × button —
             chips are tracker-managed; users remove them by clearing the
             drilldown via the main chip or its × button. Arrow separator
             + "ReplicaSets:" label make the chip group semantically clear
             (without the label the names read as generic identifiers). -->
        <template v-if="activeRsNames.length > 0">
          <span class="text-xs text-muted-foreground shrink-0" aria-hidden="true">→</span>
          <span class="text-xs font-medium text-muted-foreground shrink-0">ReplicaSets:</span>
          <div class="flex items-center gap-1 flex-wrap">
            <span
              v-for="name in activeRsNames"
              :key="name"
              class="inline-flex items-center rounded-md bg-primary/15 px-1.5 py-0.5 text-xs font-mono text-primary"
            >{{ name }}</span>
          </div>
        </template>

        <span
          v-if="labelStore.hasFilters || visibleFieldFilters.length > 0"
          class="h-4 w-px bg-border shrink-0"
        />
      </template>

      <!-- Label section (unchanged) -->
      <Tag v-if="labelStore.hasFilters" class="h-4 w-4 text-muted-foreground shrink-0" />
      <div v-if="labelStore.hasFilters" class="flex items-center gap-1.5 flex-wrap min-w-0">
        <FilterChip
          v-for="filter in labelStore.filters"
          :key="filter.id"
          :filter="filter"
          variant="label"
          @remove="labelStore.removeFilter"
        />
      </div>

      <span
        v-if="labelStore.hasFilters && visibleFieldFilters.length > 0"
        class="h-4 w-px bg-border shrink-0"
      />

      <!-- Field section (uses visibleFieldFilters — excludes managed keys) -->
      <template v-if="visibleFieldFilters.length > 0">
        <SlidersHorizontal class="h-4 w-4 text-muted-foreground shrink-0" />
        <div class="flex items-center gap-1.5 flex-wrap min-w-0">
          <FilterChip
            v-for="filter in visibleFieldFilters"
            :key="filter.id"
            :filter="filter"
            variant="field"
            @remove="fieldStore.removeFilter"
          />
        </div>
      </template>

      <button
        v-if="labelStore.hasFilters || visibleFieldFilters.length > 0"
        type="button"
        aria-label="Clear all filters"
        class="ml-auto text-xs text-muted-foreground hover:text-foreground shrink-0"
        @click="handleClearAll"
      >
        Clear All
      </button>
    </div>
  </Transition>
</template>
