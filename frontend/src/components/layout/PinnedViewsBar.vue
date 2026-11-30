<script setup lang="ts">
/**
 * PinnedViewsBar - Horizontal tab bar for pinned views
 *
 * Rendered by AppLayout between CommandPaletteHeader and main content.
 * Visibility controlled by v-if + Transition in AppLayout (shown only when pins exist).
 * NOTE: <Transition> wraps the component in AppLayout, NOT inside this component.
 * This ensures leave-animation plays when last pin is removed (v-if=false destroys component).
 *
 * Auto-update watcher: watches [route.fullPath, filterStore.text].
 * When activePinId is set and base path matches, calls updateActivePin().
 *
 * Tab click: freezes watcher (setActivePinId(null)), suppresses beforeEach
 * carry (disableCarry()), then router.push(pin.path). filterStore.text is NOT
 * touched — afterEach stamps leaving view and syncs text from destination URL.
 *
 * Filter indicators: mirrors RecentViewItem.vue pattern (inline, no sub-component).
 *
 * Cluster label: pins store the context; the tab shows the catalog label
 * (display name of a remote cluster) via lib/clusterDisplay.
 *
 * The bar shows `effectivePins` — pins of clusters the catalog does
 * not hold (hidden from this user or gone) are not shown, but stay stored.
 */
import { computed, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { X, Tag, SlidersHorizontal, ArrowDownRight, Search } from 'lucide-vue-next'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'
import { usePinnedViewsStore } from '@/stores/pinnedViewsStore'
import { useFilterStore } from '@/stores/filterStore'
import { parseViewFilters, buildEffectivePath, stripDrilldownParam } from '@/lib/parseViewFilters'
import { useClusterDisplayName } from '@/lib/clusterDisplay'
import type { PinnedView } from '@/stores/pinnedViewsStore'

const route = useRoute()
const router = useRouter()
const pinnedStore = usePinnedViewsStore()
const filterStore = useFilterStore()
const clusterName = useClusterDisplayName()
const { pinnedViews, effectivePins, activePinId } = storeToRefs(pinnedStore)

// --- Auto-update watcher ---
// Watches route.fullPath AND filterStore.text because text filter is
// NOT reflected in route.fullPath during normal view usage.
watch(
  () => [route.fullPath, filterStore.text] as const,
  ([, filterText], [oldFullPath]) => {
    if (!activePinId.value) return
    const activePin = pinnedViews.value.find(p => p.id === activePinId.value)
    if (!activePin) return
    // Deactivation: if user navigated away from pin's base path, clear active state.
    // This MUST run for ALL pin types (list, detail, topology).
    const activePinBasePath = activePin.path.split('?')[0]
    if (route.path !== activePinBasePath) {
      pinnedStore.setActivePinId(null)
      return
    }

    // Detail and topology pins are static snapshots -- no path/filter auto-update.
    // Deactivation above still works; only the UPDATE logic below is skipped.
    if (activePin.type && activePin.type !== 'list') return

    // Freeze if navigation (route.fullPath changed) stripped pin's structural params.
    // Sidebar produces a "clean" URL matching the base path but missing
    // labelSelector/fieldSelector/filter the pin had. Snapshot model: pin preserves state.
    // When only filterStore.text changes (user typing), route.fullPath stays the same
    // so this guard is skipped — pin updates dynamically with text filter changes.
    if (route.fullPath !== oldFullPath) {
      const pinParams = new URLSearchParams(activePin.path.split('?')[1] ?? '')
      if ((pinParams.has('labelSelector') && !route.query.labelSelector) ||
          (pinParams.has('fieldSelector') && !route.query.fieldSelector) ||
          (pinParams.has('filter') && !route.query.filter)) {
        pinnedStore.setActivePinId(null)
        return
      }
    }
    const effectivePath = stripDrilldownParam(buildEffectivePath(route.fullPath, filterText))
    const currentNs = (route.query.ns as string) || 'All'
    pinnedStore.updateActivePin(effectivePath, currentNs)
  },
  // immediate: false - no update on mount, pin already has correct state
)

// --- Tab click handler ---
// Order: freeze watcher → suppress carry → navigate → activate new pin.
// filterStore.text is NOT touched here — afterEach relies on it holding the
// OLD value to stamp the leaving view's recent entry (router line 224).
// afterEach line 246 sets filterStore.text from the destination URL params.
async function handleTabClick(pin: PinnedView): Promise<void> {
  // No-op if clicking the already-active tab (prevents NavigationDuplicated
  // and flag leak — guards don't fire on duplicate navigation).
  if (pinnedStore.activePinId === pin.id) return

  // Freeze: watcher guard (activePinId === null) prevents overwriting source pin's path
  pinnedStore.setActivePinId(null)
  // Suppress beforeEach carry: pin.path already has the correct filter (or none)
  filterStore.disableCarry()
  await router.push(pin.path)
  pinnedStore.setActivePinId(pin.id)
}

// --- Close (unpin) ---
function handleClose(event: MouseEvent, pinId: string): void {
  event.stopPropagation()
  pinnedStore.unpin(pinId)
}

// --- Cached filter summaries (computed map to avoid N re-computations per render) ---
const filterSummaries = computed(() =>
  new Map(pinnedViews.value.map(p => [p.id, parseViewFilters(p.path)]))
)

// --- Per-pin helpers using cached Map (lookup by pin.id, not pin.path) ---
// Template uses pinSummary(pin.id) once per pin, avoiding repeated Map lookups.
function pinSummary(pinId: string) {
  return filterSummaries.value.get(pinId) ?? { labelCount: 0, fieldCount: 0, hasDrilldown: false, drilldownLabel: null, hasTextFilter: false, textFilter: null, labelFilters: [], fieldFilters: [] }
}

function hasAnyFilter(pinId: string): boolean {
  const s = pinSummary(pinId)
  return s.labelCount > 0 || s.fieldCount > 0 || s.hasDrilldown || s.hasTextFilter
}

function getLabelSummaryText(pinId: string): string {
  return pinSummary(pinId).labelFilters.map(f => {
    if (f.type === 'equals') return `${f.key}=${f.value}`
    if (f.type === 'notEquals') return `${f.key}!=${f.value}`
    if (f.type === 'exists') return f.key
    return `!${f.key}`
  }).join(', ')
}

function getFieldSummaryText(pinId: string): string {
  return pinSummary(pinId).fieldFilters.map(f => {
    const op = f.type === 'equals' ? '=' : '!='
    return `${f.key}${op}${f.value}`
  }).join(', ')
}

/**
 * Extract resource name from pin path for detail/topology labels.
 * List pins show cluster/namespace only. Detail/topology append /resourceName.
 */
function pinResourceName(pin: PinnedView): string {
  if (!pin.type || pin.type === 'list') return ''
  // Path format: /c/:cluster/:resourceType/:name[/topology]
  const segments = pin.path.split('?')[0].split('/')
  // segments: ['', 'c', cluster, resourceType, name, 'topology'?]
  const nameSegment = segments[4]
  return nameSegment ? `/${nameSegment}` : ''
}
</script>

<template>
  <!-- Root element: NO <Transition> here — Transition wraps this component in AppLayout.vue.
       Putting <Transition> inside + v-if outside would kill the leave animation
       because v-if destroys the component before Transition can animate. -->
  <div
    class="flex h-9 shrink-0 items-center gap-0 border-b border-border bg-background overflow-x-auto"
    style="scrollbar-width: none;"
  >
    <div
      v-for="pin in effectivePins"
      :key="pin.id"
      class="group relative flex items-center h-full shrink-0 cursor-pointer select-none"
      :class="[
        'border-r border-border px-3',
        pin.id === activePinId
          ? 'bg-accent text-foreground'
          : 'text-muted-foreground hover:bg-muted hover:text-foreground',
      ]"
      @click="handleTabClick(pin)"
    >
      <!-- Active pin bottom indicator -->
      <div
        v-if="pin.id === activePinId"
        class="absolute bottom-0 left-0 right-0 h-0.5 bg-primary"
      />

      <!-- TODO: render dynamic icon (lucide) using pin.icon name lookup -->
      <!-- <component :is="getIconComponent(pin.icon)" class="size-3 shrink-0 mr-1.5" /> -->

      <!-- Label + context (type-aware) -->
      <span class="text-xs font-medium whitespace-nowrap">{{ pin.label }}</span>
      <span class="ml-1 text-[10px] text-muted-foreground whitespace-nowrap">
        {{ clusterName(pin.cluster) }}/{{ pin.namespace }}{{ pinResourceName(pin) }}
      </span>

      <!-- Filter indicator strip (mirrors RecentViewItem.vue visual pattern; tooltip side="bottom" for tab bar) -->
      <!-- v-if on Tooltip (not on trigger child): as-child requires exactly one child element -->
      <Tooltip v-if="hasAnyFilter(pin.id)" :delay-duration="400">
        <TooltipTrigger as-child>
          <div
            class="ml-1.5 flex items-center gap-1"
          >
            <span
              v-if="pinSummary(pin.id).labelCount > 0"
              class="inline-flex items-center gap-0.5 text-[10px] text-muted-foreground"
            >
              <Tag class="size-2.5" />{{ pinSummary(pin.id).labelCount }}
            </span>
            <span
              v-if="pinSummary(pin.id).fieldCount > 0"
              class="inline-flex items-center gap-0.5 text-[10px] text-status-warning"
            >
              <SlidersHorizontal class="size-2.5" />{{ pinSummary(pin.id).fieldCount }}
            </span>
            <ArrowDownRight
              v-if="pinSummary(pin.id).hasDrilldown"
              class="size-2.5 text-primary"
            />
            <Search
              v-if="pinSummary(pin.id).hasTextFilter"
              class="size-2.5 text-muted-foreground"
            />
          </div>
        </TooltipTrigger>
        <TooltipContent side="bottom" class="max-w-xs text-xs space-y-1">
          <p v-if="pinSummary(pin.id).drilldownLabel">
            <span class="text-muted-foreground">Drilldown:</span>
            <span class="ml-1 text-primary font-mono">{{ pinSummary(pin.id).drilldownLabel }}</span>
          </p>
          <p v-if="pinSummary(pin.id).labelCount > 0">
            <span class="text-muted-foreground">Labels:</span>
            <span class="ml-1 font-mono">{{ getLabelSummaryText(pin.id) }}</span>
          </p>
          <p v-if="pinSummary(pin.id).fieldCount > 0">
            <span class="text-muted-foreground">Fields:</span>
            <span class="ml-1 font-mono">{{ getFieldSummaryText(pin.id) }}</span>
          </p>
          <p v-if="pinSummary(pin.id).textFilter">
            <span class="text-muted-foreground">Filter:</span>
            <span class="ml-1 font-mono">"{{ pinSummary(pin.id).textFilter }}"</span>
          </p>
        </TooltipContent>
      </Tooltip>

      <!-- Close button (visible on group hover) -->
      <button
        class="ml-2 opacity-0 group-hover:opacity-100 hover:text-destructive transition-opacity shrink-0"
        aria-label="Unpin view"
        @click="handleClose($event, pin.id)"
      >
        <X class="size-3" />
      </button>
    </div>
  </div>
</template>
