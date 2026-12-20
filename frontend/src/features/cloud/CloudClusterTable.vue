<!--
  CloudClusterTable — the clusters a discovery found, as they come: name,
  scope, location, version, the identity that listed it (when there are
  several) and its marks. A cluster not ready, or whose entry needs a newer
  CLI than this machine's (marked with the version), cannot be chosen. One added
  before for the same identity is chosen by its own click only, not by
  "choose all"; one whose address an entry has already, or reachable only
  from the cloud's network, is chosen like any, with the mark saying so. A
  ready cluster in another state than the cloud's usual one (degraded,
  reconciling) shows that state. A cluster can be ignored from its row
  (CloudIgnoreButton says what that does): it stays listed, marked, and
  "choose all" leaves it out, in every later discovery too, until it is no
  longer ignored.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Checkbox } from '@/components/ui/checkbox'
import type { backend } from '../../../wailsjs/go/models'
import { chosenByAll, clusterMarks, markLabel, selectable, type ProviderTerms } from './cloudModel'
import CloudIgnoreButton from './CloudIgnoreButton.vue'

const props = defineProps<{
  clusters: backend.CloudCluster[]
  selected: string[]
  terms: ProviderTerms
  /** Whether the ignoring of a cluster is being changed. */
  ignoring: (cluster: backend.CloudCluster) => boolean
}>()

const emit = defineEmits<{
  'update:selected': [keys: string[]]
  ignore: [cluster: backend.CloudCluster, on: boolean]
}>()

const rows = computed(() => [...props.clusters].sort((a, b) =>
  a.scope.localeCompare(b.scope) || a.name.localeCompare(b.name) || a.identity.localeCompare(b.identity)))
const byAll = computed(() => rows.value.filter(chosenByAll))
const selectedSet = computed(() => new Set(props.selected))
const manyIdentities = computed(() => new Set(props.clusters.map(c => c.identity)).size > 1)
const allChosen = computed(() => byAll.value.length > 0 && byAll.value.every(c => selectedSet.value.has(c.key)))

function toggle(key: string, on: boolean): void {
  emit('update:selected', on ? [...props.selected, key] : props.selected.filter(k => k !== key))
}

/** Chooses all but the clusters added before and the ignored ones (those chosen by hand stay), or clears the choice. */
function toggleAll(on: boolean): void {
  const kept = props.selected.filter(key => !byAll.value.some(c => c.key === key))
  emit('update:selected', on ? [...kept, ...byAll.value.map(c => c.key)] : [])
}
</script>

<template>
  <div class="overflow-auto rounded-lg border" data-testid="cloud-cluster-table">
    <table class="w-full text-sm">
      <thead class="border-b bg-muted/40 text-left text-xs text-muted-foreground">
        <tr>
          <th class="w-8 px-3 py-2">
            <Checkbox
              :model-value="allChosen"
              :disabled="byAll.length === 0"
              aria-label="Choose all"
              data-testid="cloud-clusters-all"
              @update:model-value="(v: boolean | 'indeterminate') => toggleAll(v === true)"
            />
          </th>
          <th class="px-3 py-2 font-medium">Cluster</th>
          <th class="px-3 py-2 font-medium">{{ terms.scope }}</th>
          <th class="px-3 py-2 font-medium">Location</th>
          <th class="px-3 py-2 font-medium">Version</th>
          <th v-if="manyIdentities" class="px-3 py-2 font-medium">{{ terms.identity }}</th>
          <th class="px-3 py-2 font-medium" />
          <th class="w-px px-3 py-2" />
        </tr>
      </thead>
      <tbody class="divide-y">
        <tr
          v-for="cluster in rows"
          :key="cluster.key"
          :class="{ 'text-muted-foreground': !selectable(cluster) || cluster.ignored }"
          :data-testid="`cloud-cluster-${cluster.name}`"
        >
          <td class="px-3 py-1.5">
            <Checkbox
              :model-value="selectedSet.has(cluster.key)"
              :disabled="!selectable(cluster)"
              :aria-label="`Choose ${cluster.name}`"
              @update:model-value="(v: boolean | 'indeterminate') => toggle(cluster.key, v === true)"
            />
          </td>
          <td class="px-3 py-1.5 font-medium">{{ cluster.name }}</td>
          <td class="px-3 py-1.5 font-mono text-xs">{{ cluster.scope }}</td>
          <td class="px-3 py-1.5 text-xs">{{ cluster.region }}</td>
          <td class="px-3 py-1.5 text-xs">{{ cluster.version }}</td>
          <td v-if="manyIdentities" class="truncate px-3 py-1.5 text-xs">{{ cluster.identity }}</td>
          <td class="px-3 py-1.5">
            <span class="flex flex-wrap gap-1">
              <span
                v-if="!cluster.notReady && terms.readyStatus && cluster.status && cluster.status !== terms.readyStatus"
                class="rounded-xs border border-status-warning/50 px-1.5 text-xs text-status-warning"
                data-testid="cloud-cluster-status"
              >
                {{ cluster.status.toLowerCase() }}
              </span>
              <span
                v-for="mark in clusterMarks(cluster)"
                :key="mark"
                class="rounded-xs border px-1.5 text-xs"
                :class="mark === 'private' || mark === 'newer-tool' ? 'border-status-warning/50 text-status-warning' : 'text-muted-foreground'"
                :data-testid="`cloud-mark-${mark}`"
              >
                {{ markLabel(cluster, mark) }}
              </span>
            </span>
          </td>
          <td class="px-3 py-1.5 text-right">
            <CloudIgnoreButton
              :ignored="cluster.ignored"
              :disabled="ignoring(cluster)"
              :data-testid="`cloud-ignore-${cluster.name}`"
              @click="emit('ignore', cluster, !cluster.ignored)"
            />
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
