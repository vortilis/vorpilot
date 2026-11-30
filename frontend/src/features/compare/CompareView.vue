<script setup lang="ts">
/**
 * CompareView — the compare page (/compare): two resources, in one cluster or
 * in two, as a read-only side-by-side diff of their manifests.
 *
 * The sides come from the query (lib/resourceCompare.ts). Each manifest is
 * read once (GetManifest, JSON); the toggles re-render the normalized YAML
 * without new reads, Refresh reads both again, Swap exchanges the sides in
 * the URL and the panes at once, without reading again. A side that cannot be read (gone, forbidden, its cluster no longer
 * in the catalog) says why in its header and shows empty in the diff, so the
 * other side can still be read. Back and Esc return to where the comparison
 * was opened from.
 */
import { computed, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeftRight, GitCompare, RefreshCw } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import ReadOnlyDiff from '@/components/ReadOnlyDiff.vue'
import ReportPageHeader from '@/features/reports/components/ReportPageHeader.vue'
import { useScoutClient } from '@/services/scoutClient'
import { useClustersStore } from '@/stores/clustersStore'
import { clusterLabel } from '@/lib/clusterDisplay'
import { classifyGrpcError } from '@/services/resourceActions-workload'
import {
  compareQuery, compareSideLabel, compareYaml, parseCompareQuery, type CompareSide,
} from '@/lib/resourceCompare'

const route = useRoute()
const router = useRouter()
const client = useScoutClient()
const clustersStore = useClustersStore()

const sides = computed(() => parseCompareQuery(route.query))

interface SideState {
  object: Record<string, unknown> | null
  error: string | null
}

const left = shallowRef<SideState>({ object: null, error: null })
const right = shallowRef<SideState>({ object: null, error: null })
const loading = ref(false)
const hideServerFields = ref(true)
const hideStatus = ref(true)

// A read that lands after a newer one (Swap, Refresh, another link) is dropped.
let generation = 0

async function readSide(side: CompareSide): Promise<SideState> {
  // Absent from a live catalog: gone or not visible. Before the first list
  // (a link opened directly) the read goes ahead and Scout answers.
  if (clustersStore.isLive && !clustersStore.getCluster(side.clusterId)) {
    return { object: null, error: 'This cluster is not available.' }
  }
  if (!client.getManifest) return { object: null, error: 'Reading manifests is not supported here.' }
  try {
    const response = await client.getManifest({
      clusterId: side.clusterId, namespace: side.namespace, resourceType: side.resourceType, name: side.name, format: 'json',
    })
    return { object: JSON.parse(response.manifest) as Record<string, unknown>, error: null }
  } catch (err) {
    const { code, friendlyMessage } = classifyGrpcError(err)
    return { object: null, error: code === 'not_found' ? 'Not found.' : friendlyMessage }
  }
}

const EMPTY: SideState = { object: null, error: null }
const sideKey = (side: CompareSide) => JSON.stringify([side.clusterId, side.resourceType, side.namespace, side.name])
/** The sides the shown manifests belong to (left key, right key). */
let shownFor: [string, string] | null = null

async function load(): Promise<void> {
  const value = sides.value
  if (!value) return
  const started = ++generation
  loading.value = true
  const [l, r] = await Promise.all([readSide(value.left), readSide(value.right)])
  if (started !== generation) return
  left.value = l
  right.value = r
  shownFor = [sideKey(value.left), sideKey(value.right)]
  loading.value = false
}

// A swap exchanges what is already read; any other pair clears the panes so
// a header never names a resource the pane below does not show.
watch(() => route.fullPath, () => {
  if (route.name !== 'compare' || !sides.value) return
  const next: [string, string] = [sideKey(sides.value.left), sideKey(sides.value.right)]
  if (shownFor && !loading.value && next[0] === shownFor[1] && next[1] === shownFor[0]) {
    ;[left.value, right.value] = [right.value, left.value]
    shownFor = next
    return
  }
  left.value = EMPTY
  right.value = EMPTY
  shownFor = null
  void load()
}, { immediate: true })

const options = computed(() => ({ hideServerFields: hideServerFields.value, hideStatus: hideStatus.value }))
const leftYaml = computed(() => (left.value.object ? compareYaml(left.value.object, options.value) : ''))
const rightYaml = computed(() => (right.value.object ? compareYaml(right.value.object, options.value) : ''))
const identical = computed(() => !!left.value.object && !!right.value.object && leftYaml.value === rightYaml.value)

function label(side: CompareSide): string {
  const cluster = clustersStore.getCluster(side.clusterId)
  return compareSideLabel(side, cluster ? clusterLabel(cluster) : side.clusterId)
}

function swap(): void {
  const value = sides.value
  if (value) void router.replace({ name: 'compare', query: compareQuery(value.right, value.left) })
}

const resourceTypeLabel = computed(() => sides.value?.left.resourceType.split('.').pop() ?? '')
</script>

<template>
  <div class="flex h-full flex-col overflow-hidden bg-background">
    <ReportPageHeader title="Compare" :subtitle="resourceTypeLabel" :fallback-route="() => '/'">
      <template #icon><GitCompare class="size-5 text-muted-foreground" /></template>
      <template #actions>
        <label class="flex items-center gap-1.5 px-2 text-sm">
          <Checkbox v-model="hideServerFields" data-testid="compare-hide-server-fields" />
          Hide server fields
        </label>
        <label class="flex items-center gap-1.5 px-2 text-sm">
          <Checkbox v-model="hideStatus" data-testid="compare-hide-status" />
          Hide status
        </label>
        <Button size="sm" variant="outline" :disabled="!sides" data-testid="compare-swap" @click="swap">
          <ArrowLeftRight class="mr-1 size-4" />
          Swap
        </Button>
        <Button size="sm" variant="outline" :disabled="!sides || loading" data-testid="compare-refresh" @click="load">
          <RefreshCw class="mr-1 size-4" :class="{ 'animate-spin': loading }" />
          Refresh
        </Button>
      </template>
    </ReportPageHeader>

    <div v-if="!sides" class="p-6 text-sm text-muted-foreground" data-testid="compare-invalid">
      Nothing to compare: pick two resources in a table (Compare) or one and "Compare with…".
    </div>
    <template v-else>
      <div class="grid grid-cols-2 gap-px border-b border-border bg-border text-xs">
        <div class="truncate bg-background px-4 py-2" data-testid="compare-left">
          <span class="font-medium">{{ label(sides.left) }}</span>
          <span v-if="left.error" class="ml-2 text-destructive">{{ left.error }}</span>
        </div>
        <div class="truncate bg-background px-4 py-2" data-testid="compare-right">
          <span class="font-medium">{{ label(sides.right) }}</span>
          <span v-if="right.error" class="ml-2 text-destructive">{{ right.error }}</span>
        </div>
      </div>
      <p v-if="identical" class="border-b border-border px-4 py-1.5 text-xs text-muted-foreground" data-testid="compare-identical">
        No differences{{ hideServerFields || hideStatus ? ' with the hidden fields left out' : '' }}.
      </p>
      <div class="min-h-0 flex-1">
        <ReadOnlyDiff :original="leftYaml" :modified="rightYaml" />
      </div>
    </template>
  </div>
</template>
