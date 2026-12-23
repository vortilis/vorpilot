<template>
  <!--
    NodeCapacitySection — "Node Resources" table: capacity / allocatable / usage /
    requests / limits per resource. Capacity + Allocatable read from status.capacity/
    allocatable on the Node object. Requests + Limits read from per-node enricher metrics
    (useNodeMetrics), generic over ALL resource types via the Scout nested maps.
    Usage (cpu/memory) is pod-summed % with node-level % in parens. Percent is of
    Allocatable. Row-building lives in nodeCapacityRows.ts. Self-hides if no capacity data.
  -->
  <fieldset v-if="rows.length > 0" class="section-card">
    <legend class="section-title">Node Resources</legend>
    <div class="table-scroll">
      <table class="detail-table">
        <thead>
          <tr>
            <th class="detail-th">Resource</th>
            <th class="detail-th">Capacity</th>
            <th class="detail-th">Allocatable</th>
            <th class="detail-th">
              <Tooltip :delay-duration="300">
                <TooltipTrigger as-child>
                  <span class="cursor-help underline decoration-dotted underline-offset-2">Usage</span>
                </TooltipTrigger>
                <TooltipContent side="top" :side-offset="4" class="max-w-xs space-y-1 text-xs">
                  <p class="font-medium">Usage — % of allocatable (CPU &amp; memory)</p>
                  <p>• First value: sum of pod usage on this node.</p>
                  <p>
                    • In parentheses: whole-node usage including system overhead
                    (kubelet, container runtime, kernel) — the figure
                    <span class="font-mono">kubectl top nodes</span> reports.
                  </p>
                </TooltipContent>
              </Tooltip>
            </th>
            <th class="detail-th">Requests</th>
            <th class="detail-th">Limits</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="row.resource" class="detail-row">
            <td class="detail-td cap-mono">{{ row.resource }}</td>
            <td class="detail-td cap-nowrap">{{ row.capacity }}</td>
            <td class="detail-td cap-nowrap">{{ row.allocatable }}</td>
            <td class="detail-td cap-nowrap">{{ row.usage }}</td>
            <td class="detail-td cap-nowrap">{{ row.requests }}</td>
            <td class="detail-td cap-nowrap">{{ row.limits }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-if="accessDenied" class="cap-note" data-testid="node-metrics-no-access">
      No access to node metrics in this cluster — usage, requests and limits are not shown.
    </p>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * NodeCapacitySection — "Node Resources": Capacity / Allocatable / Usage / Requests / Limits
 * for Node detail. Capacity/Allocatable from status.capacity|allocatable; Usage + Requests +
 * Limits from useNodeMetrics (enricher totals — same source as Cluster Dashboard). All row
 * formatting is delegated to buildCapacityRows (nodeCapacityRows.ts) so it stays unit-testable.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useNodeMetrics } from '@/composables/useNodeMetrics'
import { buildCapacityRows } from './nodeCapacityRows'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{ resource: ParsedResource; clusterId: string }>()

// accessDenied: the user may not list nodes — say why the metric columns are empty
const { metrics, accessDenied } = useNodeMetrics(() => props.clusterId, () => props.resource.metadata.name)

const rows = computed(() =>
  buildCapacityRows(props.resource.status as Record<string, unknown> | undefined, metrics.value),
)
</script>

<style scoped>
/* .section-card, .section-title, .detail-table, .detail-th, .detail-td, .detail-row — globals.css */
.table-scroll { overflow-x: auto; } /* generic rows can be many/wide on narrow panels */
.cap-mono { font-family: ui-monospace, monospace; }
.cap-nowrap { white-space: nowrap; } /* keep "abs (pct)" cells from wrapping mid-value */
.cap-note { margin: 6px 0 0; font-size: 0.75rem; color: var(--muted-foreground); }
</style>
