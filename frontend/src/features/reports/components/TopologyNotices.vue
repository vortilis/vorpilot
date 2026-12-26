<script setup lang="ts">
/**
 * TopologyNotices - What a shown topology graph lacks: resources left out, as
 * there are too many, and those that could not be loaded, by name under the
 * reason. Laid over the canvas; the names can be put away, as someone who may
 * only view has some of them on every graph.
 */
import { computed, ref } from 'vue'
import { AlertCircle, X } from 'lucide-vue-next'
import type { TopologyError, TopologyErrorCode, TopologyGraph } from '@/services/adapters/types'

const props = defineProps<{
  graph: TopologyGraph
  errors: TopologyError[]
}>()

const WHY: Partial<Record<TopologyErrorCode, string>> = {
  FORBIDDEN: 'You have no permission to read',
  NOT_FOUND: 'Does not exist',
  TIMEOUT: 'The cluster did not answer in time',
}

/** The hub's name for the whole build, when its time ran out. */
const WHOLE_GRAPH = 'context'

/** Resources named under a reason before the rest is asked for. */
const FIRST = 3

/** "Secret/shop/cert" is an object, "networkpolicies/shop" a list. */
function nameOf(resourceId: string): string {
  const [what, namespace, ...name] = resourceId.split('/')
  if (name.length > 0) return `${what} ${name.join('/')}${namespace ? ` (${namespace})` : ''}`
  return `${what} (${namespace || 'whole cluster'})`
}

const missing = computed(() => {
  const byReason = new Map<string, string[]>()
  for (const { resourceId, code, message } of props.errors) {
    if (resourceId === WHOLE_GRAPH) continue
    const why = WHY[code] ?? message
    byReason.set(why, [...(byReason.get(why) ?? []), nameOf(resourceId)])
  }
  return [...byReason].map(([why, names]) => ({ why, names }))
})
const timedOut = computed(() => props.errors.some((error) => error.resourceId === WHOLE_GRAPH))

const all = ref(false)
const hidden = ref(false)
</script>

<template>
  <!-- Leaves the corner of the zoom controls free -->
  <div class="absolute left-4 top-4 flex max-h-[calc(100%-10rem)] w-80 flex-col gap-2 text-xs">
    <div v-if="graph.truncated" class="flex gap-2 rounded-lg border border-status-warning/50 bg-card p-3">
      <AlertCircle class="size-4 shrink-0 text-status-warning" />
      <div>
        <div class="font-medium">Only {{ graph.nodes.length }} resources are shown</div>
        <div class="text-muted-foreground">There are more. Lower the depth or leave some kinds out in the options.</div>
      </div>
    </div>

    <div v-if="timedOut" class="flex gap-2 rounded-lg border border-status-warning/50 bg-card p-3">
      <AlertCircle class="size-4 shrink-0 text-status-warning" />
      <div class="font-medium">The graph is not complete: the cluster did not answer in time</div>
    </div>

    <div
      v-if="missing.length > 0 && !hidden"
      class="flex min-h-0 gap-2 rounded-lg border border-status-warning/50 bg-card p-3"
      data-testid="topology-missing"
    >
      <AlertCircle class="size-4 shrink-0 text-status-warning" />
      <div class="min-w-0 flex-1 overflow-y-auto">
        <div class="font-medium">Not on the graph</div>
        <div v-for="{ why, names } in missing" :key="why" class="wrap-anywhere">
          <span class="text-muted-foreground">{{ why }}:</span>
          {{ (all ? names : names.slice(0, FIRST)).join(', ') }}
          <button v-if="!all && names.length > FIRST" type="button" class="text-primary hover:underline" @click="all = true">
            and {{ names.length - FIRST }} more
          </button>
        </div>
      </div>
      <button
        type="button"
        class="self-start text-muted-foreground hover:text-foreground"
        aria-label="Hide"
        data-testid="topology-missing-hide"
        @click="hidden = true"
      >
        <X class="size-4" />
      </button>
    </div>
  </div>
</template>
