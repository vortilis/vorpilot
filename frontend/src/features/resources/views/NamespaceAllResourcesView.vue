<template>
  <div class="relative h-full w-full">
    <div class="all-resources-route-view">
    <header class="detail-header">
      <BackButton @click="goBack" />

      <!-- Breadcrumb intentionally OMITS namespace: namespaces are cluster-scoped,
           the resource itself IS the namespace (`{{ name }}`). -->
      <div class="breadcrumb">
        <span class="resource-type">{{ resourceType }}</span>
        <span class="separator">/</span>
        <span class="name">{{ name }}</span>
        <span class="separator">/</span>
        <span class="page-label">all resources</span>
      </div>

      <div class="flex items-center gap-1 ml-auto">
        <!-- Totals pill — derived from groups, no new data. -->
        <span
          v-if="groups.length > 0"
          class="totals-pill text-xs text-muted-foreground hidden sm:inline-flex"
          :title="`${totalItems} resources across ${groups.length} kinds`"
        >{{ totalItems }} resources · {{ groups.length }} kinds</span>

        <!-- Pin button -->
        <Button
          v-if="isPinnable"
          variant="ghost"
          size="icon"
          class="size-8"
          :class="[
            isCurrentViewPinned ? 'text-primary' : 'text-muted-foreground',
            isPinDisabled && 'opacity-50 cursor-not-allowed',
          ]"
          :aria-disabled="isPinDisabled"
          :title="pinTooltip"
          @click="togglePin"
        >
          <Pin class="size-4" :fill="isCurrentViewPinned ? 'currentColor' : 'none'" />
        </Button>

        <Button
          variant="ghost"
          size="icon"
          class="size-8"
          title="Details"
          @click="goToDetail"
        >
          <FileText class="size-4" />
        </Button>
        <Button
          variant="ghost"
          size="icon"
          class="size-8"
          title="Refresh"
          :disabled="!ready"
          @click="refreshContent"
        >
          <RefreshCw class="size-4" />
        </Button>
      </div>
    </header>

    <!--
      State-message gating intentionally checks `groups.length === 0` so a mid-session
      discovery dropout (cluster disconnect → discoveryStore.status flips back from
      'ready' to 'loading'/'error') does NOT wipe already-populated blocks. The user
      sees the last-known-good data; user-driven refetches are blocked by the
      Refresh button's `:disabled="!ready"` and `refreshKind`'s `isReady` early
      return; in-flight `fetchKind` calls finish normally because `generation`
      is not advanced (the watchEffect bails early on `!discovery.isReady`).

      Intentionally a <div>, not <main>: AppLayout.vue already renders a
      <main> wrapping <router-view>, and HTML allows only one <main> per
      document. Sibling views (TopologyRouteView, ResourceDetailPage) also
      use <div> for their content slot.
    -->
    <div class="content-body">
      <div v-if="!ready && groups.length === 0" class="state-message text-muted-foreground">
        Waiting for discovery…
      </div>
      <div v-else-if="loading && groups.length === 0" class="state-message text-muted-foreground">
        Loading resources…
      </div>
      <div v-else-if="ready && !loading && groups.length === 0" class="state-message text-muted-foreground">
        No resources visible in this namespace.
      </div>
      <div v-else class="master-detail">
        <ResourceKindRail
          :groups="groups"
          :selected-key="selectedKey"
          @select="onSelect"
        />
        <KindItemsTable
          :selected="selectedGroup"
          @refresh="onRefreshSelected"
        />
      </div>
    </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * NamespaceAllResourcesView - Full-screen routed view that lists all
 * namespaced resources for a Namespace, grouped by Kind.
 *
 *  - Header (back / breadcrumb / pin / refresh).
 *  - Body: per-Kind grouped tables via useNamespaceAllResources.
 *  - Click navigation to nested resources.
 *
 * Route: /c/:cluster/:resourceType/:name/all-resources
 *
 * Guard: redirects (router.replace) to resource-detail when
 * resourceType !== 'namespaces' (mirrors TopologyRouteView guard pattern).
 *
 * Keyboard shortcuts:
 *  - Escape → goBack
 *
 * Note on duplication with TopologyRouteView: the header markup is intentionally
 * cloned rather than extracted into a shared <RouteHeader> component. Extraction
 * is deferred until a third consumer exists.
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { FileText, RefreshCw, Pin } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { BackButton } from '@/components/ui/back-button'
import { useKeyboardManager } from '@/composables/keyboard'
import { usePinAction } from '@/composables/usePinAction'
import type { HandlerContext } from '@/composables/keyboard/types'
import ResourceKindRail from '@/features/resources/components/details/ResourceKindRail.vue'
import KindItemsTable from '@/features/resources/components/details/KindItemsTable.vue'
import { FAMILY_ORDER, getKindMeta } from '@/features/resources/lib/kindMeta'
import { useNamespaceAllResources, type KindGroup } from '@/composables/useNamespaceAllResources'

/**
 * Pure selection resolver (unit-testable, router-free):
 *  - queryKind present AND matches a group's kindKey → that key (stable selection)
 *  - else → first kind in FAMILY_ORDER (the rail's visual top)
 *  - groups empty → null
 *
 * Local (not exported): `<script setup>` cannot contain ES module exports. The
 * three branches are covered via the integration test's ?kind= deep-link +
 * fallback cases.
 */
function resolveSelectedKind(
  groups: KindGroup[],
  queryKind: string | null,
): string | null {
  if (groups.length === 0) return null
  if (queryKind && groups.some(g => g.kindKey === queryKind)) return queryKind
  const ordered = [...groups].sort(
    (a, b) =>
      FAMILY_ORDER.indexOf(getKindMeta(a.kind, a.kindKey).family) -
      FAMILY_ORDER.indexOf(getKindMeta(b.kind, b.kindKey).family),
  )
  return ordered[0]?.kindKey ?? null
}

const route = useRoute()
const router = useRouter()
const manager = useKeyboardManager()

// Pin action — sees the new route name via the usePinAction extension
const {
  isPinnable,
  isCurrentViewPinned,
  isPinDisabled,
  pinTooltip,
  togglePin,
} = usePinAction()

// Route params
const cluster = computed(() => route.params.cluster as string)
const resourceType = computed(() => route.params.resourceType as string)
const name = computed(() => route.params.name as string)

// Per-Kind fan-out for all namespaced resources in this namespace.
// Pass the computed refs themselves (NOT .value) so the composable stays
// reactive when the user navigates between namespaces without remounting
// — this route's view key in AppLayout.vue (routeViewKey) changes on an
// identity change only, not with the namespace.
const { groups, loading, ready, refresh, refreshKind } = useNamespaceAllResources({
  clusterId: cluster,
  namespace: name,
})

// Master-detail selection state. The rail emits select(kindKey);
// the table renders selectedGroup. Selection mirrors the `?kind=` query param.
const selectedKey = ref<string | null>(null)
const selectedGroup = computed<KindGroup | null>(
  () => groups.value.find(g => g.kindKey === selectedKey.value) ?? null,
)
const totalItems = computed(() => groups.value.reduce((n, g) => n + g.items.length, 0))

// Resolve selection from groups + ?kind=, then mirror to the URL via replace
// (never push) and ONLY when it differs (no history spam, no replace loop
// that would break Esc → back-exits-view).
watch(
  [groups, () => route.query.kind],
  () => {
    const queryKind = (route.query.kind as string | undefined) ?? null
    const resolved = resolveSelectedKind(groups.value, queryKind)
    if (resolved !== selectedKey.value) selectedKey.value = resolved
    if (resolved && resolved !== queryKind) {
      void router.replace({ query: { ...route.query, kind: resolved } })
    }
  },
  { immediate: true },
)

function onSelect(kindKey: string) {
  selectedKey.value = kindKey
  if (route.query.kind !== kindKey) {
    void router.replace({ query: { ...route.query, kind: kindKey } })
  }
}

function onRefreshSelected() {
  if (selectedKey.value) void refreshKind(selectedKey.value)
}

function goBack() {
  router.back()
}

function refreshContent() {
  void refresh()
}

// Direct link to namespace detail page.
// No `?ns=` query: Namespace kind is cluster-scoped; `name` IS the namespace.
function goToDetail() {
  router.push({
    name: 'resource-detail',
    params: { cluster: cluster.value, resourceType: resourceType.value, name: name.value },
  })
}

// Keyboard handler (pattern: TopologyRouteView)
function handleEscape(_event: KeyboardEvent, context: HandlerContext): boolean {
  if (context.isInputFocused) return false
  goBack()
  return true
}

// Layer ID — pre-defined const, registerLayer returns void
const layerId = `all-resources-route-view-${Date.now()}`

onMounted(() => {
  // Guard: only valid for Namespace kind. Mirror TopologyRouteView's
  // router.replace pattern (NOT 404) for consistency.
  if (resourceType.value !== 'namespaces') {
    router.replace({
      name: 'resource-detail',
      params: { cluster: cluster.value, resourceType: resourceType.value, name: name.value },
      query: route.query,
    })
    return
  }

  // Register keyboard layer
  manager.registerLayer({
    id: layerId,
    priority: 20,
    handlers: new Map([
      ['Escape', handleEscape],
    ]),
    enabled: true,
  })
})

onUnmounted(() => {
  // Safe even when the guard above returned early without registering:
  // useKeyboardManager.unregisterLayer is implemented as Map.delete(id),
  // which no-ops on missing keys (same pattern as TopologyRouteView).
  manager.unregisterLayer(layerId)
})
</script>

<style scoped>
.all-resources-route-view {
  display: flex;
  flex-direction: column;
  height: 100%;
}

.detail-header {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--border);
}

.breadcrumb {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.875rem;
}

.resource-type,
.separator,
.page-label {
  color: var(--muted-foreground);
}

.resource-type,
.page-label {
  text-transform: capitalize;
}

.name {
  color: var(--foreground);
  font-weight: 500;
}

.content-body {
  flex: 1;
  /* Master-detail grid manages its own per-pane scroll; the body itself must
     not scroll (and must allow its flex child to shrink) so the rail and pane
     scroll independently rather than the whole card. */
  min-height: 0;
  overflow: hidden;
  padding: 12px 16px;
}

/* State-message gate paths still need the body to scroll/pad naturally; only
   the grid path takes over scrolling. The state messages are short, so the
   hidden overflow above is harmless for them. */
.master-detail {
  display: grid;
  grid-template-columns: 280px minmax(0, 1fr);
  gap: 14px;
  height: 100%;
  min-height: 0;
}

@media (max-width: 720px) {
  .master-detail {
    grid-template-columns: 1fr;
    grid-template-rows: auto minmax(0, 1fr);
  }
}

.totals-pill {
  white-space: nowrap;
}

.state-message {
  text-align: center;
  padding: 24px;
  font-size: 0.875rem;
}
</style>
