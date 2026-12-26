<!--
  NodeLabelsHint — why nodes cannot be grouped by the chosen labels, and what to
  change so that they can: kube-state-metrics missing from the store, or a label
  it is not told to export. The settings are ready to copy.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Check, Copy, Info } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useSectionCopy } from '@/composables/useSectionCopy'
import { allowlistFlag, allowlistValues } from './nodeGroups'

const props = defineProps<{
  /** The chosen labels the metrics lack. */
  missing: string[]
  /** Of them, the ones no node has now: exporting them would not help. */
  gone: string[]
  /** The store has kube-state-metrics' node metrics. */
  nodeStateMetrics: boolean
}>()

const { copyValue, isCopied } = useSectionCopy()

const wanted = computed(() => props.missing.filter(key => !props.gone.includes(key)))
const settings = computed(() => [
  { key: 'flag', title: 'kube-state-metrics flag', text: allowlistFlag(wanted.value) },
  { key: 'values', title: 'Values of the kube-prometheus-stack chart', text: allowlistValues(wanted.value) },
])
const plural = computed(() => wanted.value.length > 1)
</script>

<template>
  <section class="flex max-w-3xl flex-col gap-3 rounded-md border p-4 text-sm" data-testid="node-labels-hint">
    <p v-for="key in gone" :key="key" data-testid="node-label-gone">
      No node of this cluster has a value for <code>{{ key }}</code> now. Choose other labels.
    </p>
    <template v-if="wanted.length > 0">
      <p class="flex items-start gap-2">
        <Info class="mt-0.5 size-4 shrink-0 text-muted-foreground" />
        <span>
          <template v-for="(key, i) in wanted" :key="key"><template v-if="i > 0">, </template><code>{{ key }}</code></template>
          {{ plural ? 'are' : 'is' }} not in the metrics.
          To group nodes over time, VorPilot reads their labels from <code>kube_node_labels</code> of kube-state-metrics,
          which exports only the labels it is told to.
        </span>
      </p>
      <p v-if="!nodeStateMetrics" class="text-status-warning" data-testid="node-labels-no-ksm">
        The metrics store has no data of kube-state-metrics about nodes: install it, or let the store scrape it.
      </p>
      <p>Add the {{ plural ? 'labels' : 'label' }} in one of these ways. Keep the node labels already listed there.</p>
      <div v-for="setting in settings" :key="setting.key" class="flex flex-col gap-1">
        <div class="flex items-center justify-between gap-2 text-xs text-muted-foreground">
          {{ setting.title }}
          <Button variant="ghost" size="sm" class="h-6 px-2 text-xs" :data-testid="`copy-${setting.key}`" @click="copyValue(setting.key, setting.text)">
            <component :is="isCopied(setting.key) ? Check : Copy" class="size-3" />
            {{ isCopied(setting.key) ? 'Copied' : 'Copy' }}
          </Button>
        </div>
        <pre class="overflow-x-auto rounded-md bg-muted px-3 py-2 text-xs">{{ setting.text }}</pre>
      </div>
      <p class="text-muted-foreground">
        The charts start when the {{ plural ? 'labels reach' : 'label reaches' }} the metrics: earlier history cannot be grouped.
      </p>
    </template>
  </section>
</template>
