<template>
  <!--
    StatusKpiGrid — Shared KPI card grid for workload status sections.
    Renders a row of metric cards from KpiItem[].
    CSS extracted from DeploymentStatusSection — do not duplicate elsewhere.
  -->
  <fieldset class="section-card">
    <legend class="section-title">{{ title }}</legend>

    <!-- Compact mode: inline label: value rows (auto when items <= 2) -->
    <div v-if="isCompact" class="kpi-compact">
      <div
        v-for="item in items"
        :key="item.label"
        class="kpi-compact-row"
      >
        <span class="kpi-compact-label">{{ item.label }}</span>
        <div v-if="item.chips && item.chips.length > 0" class="kpi-chips">
          <ResourceRefLink v-for="chip in item.chips" :key="chip" :link="chipLinks(item).get(chip) ?? null">
            <span class="chip chip--label">{{ chip }}</span>
          </ResourceRefLink>
        </div>
        <ResourceRefLink
          v-else-if="item.value != null"
          :link="itemLink(item)"
        >
          <span :class="['kpi-compact-value', item.valueClass]">{{ item.value }}</span>
        </ResourceRefLink>
      </div>
    </div>

    <!-- Standard mode: card grid (for workloads with many KPI items) -->
    <div v-else class="kpi-grid">
      <div
        v-for="item in items"
        :key="item.label"
        :class="['kpi-card', item.alert && 'kpi-card--alert']"
      >
        <span class="kpi-label">{{ item.label }}</span>
        <!-- Chip mode: renders label chips instead of scalar value -->
        <div v-if="item.chips && item.chips.length > 0" class="kpi-chips">
          <ResourceRefLink v-for="chip in item.chips" :key="chip" :link="chipLinks(item).get(chip) ?? null">
            <span class="chip chip--label">{{ chip }}</span>
          </ResourceRefLink>
        </div>
        <!-- Scalar mode: single value + optional sub -->
        <template v-else>
          <ResourceRefLink :link="itemLink(item)">
            <span
              v-if="item.value != null"
              :class="['kpi-value', item.valueClass]"
            >
              {{ item.value }}
            </span>
          </ResourceRefLink>
          <span v-if="item.sub" class="kpi-sub">{{ item.sub }}</span>
        </template>
      </div>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * StatusKpiGrid — shared KPI card grid renderer for workload status sections.
 * Accepts KpiItem[] and a section title. All KPI CSS lives here.
 * KpiItem type defined in statusKpiUtils.ts — single source of truth.
 *
 * Auto-compact: when items.length <= 2, renders inline label: value rows
 * instead of card grid (better for resources with few fields like IngressClass).
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import { resolveKpiRef, resolveKpiChipRefs } from '@/utils/resourceLinkRegistry'
import type { ResourceLink } from '@/utils/resourceLinkRegistry'
import type { KpiItem } from './statusKpiUtils'

const props = defineProps<{
  title: string
  items: KpiItem[]
  /** Resource type for KPI link resolution (e.g., 'pods', 'statefulsets'). Optional for backward compat. */
  resourceType?: string
  /** Current resource namespace for link resolution */
  namespace?: string
}>()

/** Resolve link for a scalar KPI value */
function itemLink(item: KpiItem): ResourceLink | null {
  if (!props.resourceType || !item.value) return null
  return resolveKpiRef(props.resourceType, item.label, item.value, props.namespace)
}

/** Resolve links for chip values. Called in template per item -- pure function, fast lookup. */
function chipLinks(item: KpiItem): Map<string, ResourceLink> {
  if (!props.resourceType || !item.chips?.length) return new Map()
  return resolveKpiChipRefs(props.resourceType, item.label, item.chips, props.namespace)
}

const isCompact = computed(() => props.items.length <= 2)
</script>

<style scoped>
/* Extracted verbatim from DeploymentStatusSection.vue — single source of truth */
.kpi-grid {
  display: flex;
  gap: 0.5rem;
  flex-wrap: wrap;
}

.kpi-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  min-width: 5rem;
  padding: 0.375rem 0.75rem;
  border: 1px solid var(--border);
  border-radius: 0.375rem;
}

.kpi-card--alert {
  border-color: var(--status-error);
}

.kpi-label {
  font-size: 0.65rem;
  color: var(--muted-foreground);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.kpi-value {
  font-size: 0.875rem;
  font-weight: 600;
  line-height: 1.2;
}

.kpi-sub {
  font-size: 0.65rem;
  color: var(--muted-foreground);
}

/* Compact mode: inline label: value rows */
.kpi-compact {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

.kpi-compact-row {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
}

.kpi-compact-label {
  font-size: 0.7rem;
  color: var(--muted-foreground);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  min-width: 6rem;
  flex-shrink: 0;
}

.kpi-compact-value {
  font-size: 0.8rem;
  font-family: ui-monospace, monospace;
  color: var(--foreground);
}

/* Chip row for both modes */
.kpi-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem;
  margin-top: 0.125rem;
}
</style>
