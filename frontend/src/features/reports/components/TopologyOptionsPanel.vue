<script setup lang="ts">
/**
 * TopologyOptionsPanel - What the topology graph shows, laid over the canvas and
 * always at hand: a change applies at once (useTopology), the graph stays usable.
 * With the check of the network policies on, it is their legend too, and says
 * what the check does not cover. Folds into its header; that is remembered.
 */
import { computed, useId } from 'vue'
import { ChevronDown, ChevronUp, Loader2 } from 'lucide-vue-next'
import { Checkbox } from '@/components/ui/checkbox'
import type { TopologyPolicyCheck } from '@/services/adapters/types'
import { MAX_TOPOLOGY_DEPTH, topologyPanelOpen as open, type TopologyChoices } from '../composables/useTopology'

const props = defineProps<{
  options: TopologyChoices
  loading: boolean
  /** There is a graph, made with these options unless loading */
  hasGraph: boolean
  policyCheck?: TopologyPolicyCheck
}>()

const emit = defineEmits<{ change: [options: Partial<TopologyChoices>] }>()

const SHOWN: readonly { option: Exclude<keyof TopologyChoices, 'maxDepth' | 'checkNetworkPolicies'>; label: string }[] = [
  { option: 'includeNetwork', label: 'Services, Ingress, Gateway API' },
  { option: 'includeConfig', label: 'ConfigMaps, Secrets' },
  { option: 'includeStorage', label: 'Volumes' },
  { option: 'includeRbac', label: 'Roles and bindings' },
  { option: 'includeScaling', label: 'HPA, PDB' },
  { option: 'includePods', label: 'Pods' },
]

const bodyId = useId()

// While another graph is on its way, nothing is said of the check of this one
const checked = computed(() => props.hasGraph && !props.loading)
</script>

<template>
  <!-- Its width is known to TopologyCanvas (PANEL_WIDTH) -->
  <section
    class="absolute right-4 top-4 z-10 flex max-h-[calc(100%-2rem)] w-60 flex-col rounded-lg border border-border bg-card text-xs shadow-xs"
    aria-label="Topology options"
    data-testid="topology-options"
  >
    <button
      type="button"
      class="flex shrink-0 items-center gap-2 px-3 py-2 text-left font-medium"
      :aria-expanded="open"
      :aria-controls="bodyId"
      data-testid="topology-options-toggle"
      @click="open = !open"
    >
      Options
      <Loader2 v-if="loading" class="size-3.5 animate-spin text-muted-foreground" aria-label="Loading" />
      <component :is="open ? ChevronUp : ChevronDown" class="ml-auto size-4 text-muted-foreground" />
    </button>

    <div v-if="open" :id="bodyId" class="flex min-h-0 flex-col gap-2 overflow-y-auto border-t border-border px-3 py-2">
      <div class="flex items-center justify-between gap-2">
        <span :id="`${bodyId}-depth`">Depth</span>
        <div class="inline-flex rounded-md border border-border p-0.5" role="group" :aria-labelledby="`${bodyId}-depth`">
          <button
            v-for="depth in MAX_TOPOLOGY_DEPTH"
            :key="depth"
            type="button"
            class="rounded-sm px-2 py-0.5"
            :class="options.maxDepth === depth ? 'bg-accent font-medium' : 'text-muted-foreground hover:text-foreground'"
            :aria-pressed="options.maxDepth === depth"
            :data-testid="`topology-depth-${depth}`"
            @click="emit('change', { maxDepth: depth })"
          >
            {{ depth }}
          </button>
        </div>
      </div>

      <label v-for="{ option, label } in SHOWN" :key="option" class="flex cursor-pointer items-center gap-2">
        <Checkbox
          :model-value="options[option]"
          :data-testid="`topology-${option}`"
          @update:model-value="emit('change', { [option]: $event === true })"
        />
        {{ label }}
      </label>

      <div class="flex flex-col gap-1 border-t border-border pt-2" data-testid="topology-policies">
        <label class="flex cursor-pointer items-center gap-2">
          <Checkbox
            :model-value="options.checkNetworkPolicies"
            data-testid="topology-checkNetworkPolicies"
            @update:model-value="emit('change', { checkNetworkPolicies: $event === true })"
          />
          Check network policies
        </label>
        <template v-if="options.checkNetworkPolicies">
          <div class="mt-1 flex items-center gap-2">
            <span class="h-0.5 w-5 shrink-0 bg-destructive" /> No traffic allowed
          </div>
          <div class="flex items-center gap-2">
            <span class="h-0.5 w-5 shrink-0 bg-status-warning" /> Allowed from some
          </div>
          <div class="flex items-center gap-2">
            <span class="h-0.5 w-5 shrink-0 bg-status-success" /> Allowed workload
          </div>
          <p class="text-muted-foreground">
            Incoming traffic to Services, as the policies say. Whether the cluster's network enforces them is not checked.
          </p>
          <div v-if="checked && !policyCheck" class="text-status-warning">The network policies were not checked</div>
          <div v-if="checked && policyCheck?.failures.length" class="text-status-warning">
            Not everything was checked
            <div v-for="failure in policyCheck.failures" :key="failure" class="wrap-anywhere">{{ failure }}</div>
          </div>
          <div v-if="checked && policyCheck?.ignored.length" class="text-status-warning">
            Not taken into account: {{ policyCheck.ignored.join(', ') }}
          </div>
        </template>
      </div>
    </div>
  </section>
</template>
