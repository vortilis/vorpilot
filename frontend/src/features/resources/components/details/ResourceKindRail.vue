<!-- vorp/frontend/src/features/resources/components/details/ResourceKindRail.vue -->
<template>
  <nav class="kind-rail" aria-label="Resource kinds">
    <div v-for="fam in renderedFamilies" :key="fam.family" class="rail-family">
      <div class="rail-family-label text-muted-foreground">{{ fam.label }}</div>
      <button
        v-for="g in fam.groups"
        :key="g.kindKey"
        type="button"
        class="rail-item"
        :class="{ 'rail-item--selected': g.kindKey === selectedKey }"
        :aria-current="g.kindKey === selectedKey ? 'true' : undefined"
        @click="$emit('select', g.kindKey)"
      >
        <component :is="metaFor(g).icon" class="size-4 shrink-0" :class="metaFor(g).colorClass" />
        <span class="rail-item-name">{{ g.kind }}</span>
        <span
          v-if="g.error"
          class="text-status-error text-xs ml-1"
          :title="g.error"
          role="img"
          aria-label="error"
        >●</span>
        <span
          v-else-if="g.loading && g.items.length === 0"
          class="rail-item-count text-muted-foreground ml-auto"
          aria-label="loading"
        >…</span>
        <span v-else class="rail-item-count text-muted-foreground ml-auto">{{ g.items.length }}</span>
      </button>
    </div>
  </nav>
</template>

<script setup lang="ts">
/**
 * ResourceKindRail — master pane of NamespaceAllResourcesView's master-detail
 * layout. Regroups the (already-filtered, kind-sorted) `groups` by family via
 * kindMeta, renders families in FAMILY_ORDER with a count badge per Kind and a
 * red error dot for errored Kinds. Emits select(kindKey) on click; selectedKey
 * marks the active row. Presentational only — no data fetching, no router.
 */
import { computed } from 'vue'
import type { KindGroup } from '@/composables/useNamespaceAllResources'
import { getKindMeta, FAMILY_ORDER, FAMILY_LABEL, type KindFamily } from '@/features/resources/lib/kindMeta'

const props = defineProps<{
  groups: KindGroup[]
  selectedKey: string | null
}>()

defineEmits<{ (e: 'select', kindKey: string): void }>()

function metaFor(g: KindGroup) {
  return getKindMeta(g.kind, g.kindKey)
}

// Group `groups` by family, then emit in canonical FAMILY_ORDER, skipping
// families that have no kinds. `groups` is already kind-sorted upstream, so the
// per-family order is preserved (no re-sort needed).
const renderedFamilies = computed(() => {
  const byFamily = new Map<KindFamily, KindGroup[]>()
  for (const g of props.groups) {
    const fam = getKindMeta(g.kind, g.kindKey).family
    const bucket = byFamily.get(fam) ?? []
    bucket.push(g)
    byFamily.set(fam, bucket)
  }
  return FAMILY_ORDER
    .filter(f => byFamily.has(f))
    .map(f => ({ family: f, label: FAMILY_LABEL[f], groups: byFamily.get(f)! }))
})
</script>

<style scoped>
.kind-rail {
  width: 280px;
  flex-shrink: 0;
  overflow-y: auto;
  border-right: 1px solid var(--border);
}
.rail-family-label {
  font-size: 0.6875rem;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  padding: 8px 12px 4px;
}
.rail-item {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  width: 100%;
  padding: 6px 12px;
  background: transparent;
  border: 0;
  font: inherit;
  color: inherit;
  cursor: pointer;
  text-align: left;
}
.rail-item:hover { background: var(--interactive-hover); }
.rail-item--selected { background: var(--table-selected); }
.rail-item-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rail-item-count { font-variant-numeric: tabular-nums; font-size: 0.75rem; }
</style>
