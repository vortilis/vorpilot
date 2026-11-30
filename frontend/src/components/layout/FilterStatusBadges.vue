<script setup lang="ts">
/**
 * FilterStatusBadges — Read-only badge island in StatusBar
 *
 * Renders 5 fixed-order indicators (DD · G · NS · LB · FLD) that mirror
 * the global filter state surfaced by FilterBar but stay visible on every
 * route (incl. detail pages and reports where FilterBar is hidden). Badges
 * are non-clickable; tooltips render the filter content only when the
 * badge is active.
 *
 * Source-of-truth contract:
 *   DD  — URL ?drilldownFrom= via parseDrilldownFrom() (no store; URL is
 *         the single source of truth — mirrors FilterBar.vue `drilldownInfo`)
 *   G   — useFilterStore.hasFilter
 *   NS  — useContextStore.!isAllNamespaces
 *   LB  — useLabelFilterStore.hasFilters
 *   FLD — fieldStore.filters.filter(f => !fieldStore.managedKeys.has(f.key))
 *         (mirrors FilterBar.vue `visibleFieldFilters` — duplicated 1-liner by design,
 *         locked by the `FLD ignores tracker-managed keys` regression
 *         test in FilterStatusBadges.test.ts.)
 *
 * Memory: no subscriptions, no timers, no onUnmounted — all sources are
 * computed refs over Pinia stores or the route query.
 */
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { parseDrilldownFrom } from '@/composables/useDrilldown'
import { useFilterStore } from '@/stores/filterStore'
import { useLabelFilterStore } from '@/stores/labelFilterStore'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'
import { useContextStore } from '@/stores/contextStore'

const route = useRoute()
const filterStore = useFilterStore()
const labelStore = useLabelFilterStore()
const fieldStore = useFieldFilterStore()
const contextStore = useContextStore()

// ---------------------------------------------------------------------------
// Badge sources
// ---------------------------------------------------------------------------

// DD — URL drilldown (no store; URL is the only source of truth).
const drilldownInfo = computed(() => parseDrilldownFrom(route.query.drilldownFrom))
const hasDrilldown = computed(() => drilldownInfo.value !== null)
const drilldownTooltip = computed(() => {
  const info = drilldownInfo.value
  if (!info) return ''
  const type = info.sourceType
  const capital = type.charAt(0).toUpperCase() + type.slice(1)
  return `${capital}/${info.sourceName}`
})

// G — global text filter (command palette / Cmd+F flow).
const hasG = computed(() => filterStore.hasFilter)
const gText = computed(() => filterStore.text)

// NS — namespace selector active (not "All namespaces").
const isNsActive = computed(() => !contextStore.isAllNamespaces)
// `?? ''` is cosmetic — when inactive, NS is rendered as a dim placeholder
// without consulting nsLabel; kept for symmetry with the other tooltip-text
// computeds (lazy evaluation, no runtime cost).
const nsLabel = computed(() => contextStore.namespace ?? '')

// LB — label filters.
const hasLB = computed(() => labelStore.hasFilters)
const labelTooltip = computed(() => labelStore.labelSelector)

// FLD — field filters excluding tracker-managed keys.
// Mirrors FilterBar.vue by contract; the regression is locked by the
// `FLD ignores tracker-managed keys` test in FilterStatusBadges.test.ts.
const visibleFieldFilters = computed(() =>
  fieldStore.filters.filter(f => !fieldStore.managedKeys.has(f.key)),
)
const hasFLD = computed(() => visibleFieldFilters.value.length > 0)
// Tooltip shows the FULL fieldSelector (incl. managed keys) — intentional
// mismatch: managed keys remain part of the URL contract even when hidden
// from the visible-chip list, and exposing them to power users is fine.
const fldTooltip = computed(() => fieldStore.fieldSelector)
</script>

<template>
  <!--
    Layout: 5 fixed-order slots; active = semantic colour + Tooltip wrapper,
    inactive = dim placeholder without wrapper (suppresses Radix hover).

    A11y: role=status + aria-live=polite announce
    filter changes politely to screen readers. Active badges carry an
    aria-label (kind + payload) since tooltips don't fire for keyboard /
    screen-reader users — badges are non-focusable <span>s by design.
    Inactive badges are aria-hidden.
  -->
  <div
    class="flex items-center gap-1.5"
    data-testid="filter-status-badges"
    role="status"
    aria-live="polite"
    aria-label="Active filters"
  >
    <!-- DD ------------------------------------------------------------- -->
    <Tooltip v-if="hasDrilldown">
      <TooltipTrigger as-child>
        <span
          class="text-[10px] font-mono uppercase tracking-wider text-filter-drilldown cursor-default select-none"
          :aria-label="`Drilldown: ${drilldownTooltip}`"
        >
          DD
        </span>
      </TooltipTrigger>
      <TooltipContent side="top" :side-offset="4">
        {{ drilldownTooltip }}
      </TooltipContent>
    </Tooltip>
    <span
      v-else
      class="text-[10px] font-mono uppercase tracking-wider text-muted-foreground/40 cursor-default select-none"
      aria-hidden="true"
    >DD</span>

    <!-- G --------------------------------------------------------------- -->
    <Tooltip v-if="hasG">
      <TooltipTrigger as-child>
        <span
          class="text-[10px] font-mono uppercase tracking-wider text-status-warning cursor-default select-none"
          :aria-label="`Text filter: ${gText}`"
        >
          G
        </span>
      </TooltipTrigger>
      <TooltipContent side="top" :side-offset="4">
        {{ gText }}
      </TooltipContent>
    </Tooltip>
    <span
      v-else
      class="text-[10px] font-mono uppercase tracking-wider text-muted-foreground/40 cursor-default select-none"
      aria-hidden="true"
    >G</span>

    <!-- NS ------------------------------------------------------------- -->
    <Tooltip v-if="isNsActive">
      <TooltipTrigger as-child>
        <span
          class="text-[10px] font-mono uppercase tracking-wider text-namespace-active cursor-default select-none"
          :aria-label="`Namespace: ${nsLabel}`"
        >
          NS
        </span>
      </TooltipTrigger>
      <TooltipContent side="top" :side-offset="4">
        {{ nsLabel }}
      </TooltipContent>
    </Tooltip>
    <span
      v-else
      class="text-[10px] font-mono uppercase tracking-wider text-muted-foreground/40 cursor-default select-none"
      aria-hidden="true"
    >NS</span>

    <!-- LB ------------------------------------------------------------- -->
    <Tooltip v-if="hasLB">
      <TooltipTrigger as-child>
        <span
          class="text-[10px] font-mono uppercase tracking-wider text-status-info cursor-default select-none"
          :aria-label="`Label filter: ${labelTooltip}`"
        >
          LB
        </span>
      </TooltipTrigger>
      <TooltipContent side="top" :side-offset="4">
        {{ labelTooltip }}
      </TooltipContent>
    </Tooltip>
    <span
      v-else
      class="text-[10px] font-mono uppercase tracking-wider text-muted-foreground/40 cursor-default select-none"
      aria-hidden="true"
    >LB</span>

    <!-- FLD ------------------------------------------------------------ -->
    <Tooltip v-if="hasFLD">
      <TooltipTrigger as-child>
        <span
          class="text-[10px] font-mono uppercase tracking-wider text-status-info cursor-default select-none"
          :aria-label="`Field filter: ${fldTooltip}`"
        >
          FLD
        </span>
      </TooltipTrigger>
      <TooltipContent side="top" :side-offset="4">
        {{ fldTooltip }}
      </TooltipContent>
    </Tooltip>
    <span
      v-else
      class="text-[10px] font-mono uppercase tracking-wider text-muted-foreground/40 cursor-default select-none"
      aria-hidden="true"
    >FLD</span>
  </div>
</template>
