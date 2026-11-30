<!--
  HelmChartSearch — the first step of installing a chart: search the chart
  sources by name or description and pick one. A chart repository is searched
  through its index; a registry answers an exact chart name only, which the
  hint says, and on Desktop a chart's OCI address is looked up directly. With
  Artifact Hub on, a query also searches the public catalog:
  its charts show their repository there and the catalog's marks (verified
  publisher, official, signed). Asked as the user types (a pause first); a
  newer query stops the older one (gRPC-Web) and drops its late answer.
  Results are grouped by source (Artifact Hub last), each group foldable.
  Sources not read are named on one line.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { ChevronDown, Loader2, Search } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { isDesktopMode } from '@/composables/usePlatform'
import { useScoutClient } from '@/services/scoutClient'
import { helmErrorMessage, type HelmChartSearch, type HelmChartSearchResult } from '@/services/adapters/types-helm'
import { groupSearchResults } from './helmView'

defineProps<{ artifactHub?: boolean }>()
// Desktop looks a typed chart address up directly; a server reads its sources only.
const desktop = isDesktopMode()
const emit = defineEmits<{ pick: [result: HelmChartSearchResult] }>()

/** Where a result comes from, as a key and a test id. */
function originOf(r: HelmChartSearchResult): string {
  return r.source || `artifacthub-${r.artifactHubRepository}`
}

// The results grouped by origin (the sources by name, Artifact Hub last); a
// group the user folded stays folded while the query changes.
const groups = computed(() => groupSearchResults(found.value?.results ?? []))
const collapsed = ref(new Set<string>())
function toggle(key: string) {
  const next = new Set(collapsed.value)
  if (!next.delete(key)) next.add(key)
  collapsed.value = next
}

/** The pause after typing before the sources are asked, in ms. */
const TYPING_PAUSE = 300

const client = useScoutClient()
const query = ref('')
const found = shallowRef<HelmChartSearch | null>(null)
const searching = ref(false)
const error = ref('')
let request = 0
let inFlight: AbortController | null = null
let timer: ReturnType<typeof setTimeout> | undefined
onUnmounted(() => {
  clearTimeout(timer)
  inFlight?.abort()
})

async function search(text: string) {
  if (!client.searchHelmCharts) return
  const mine = ++request
  inFlight?.abort()
  const controller = new AbortController()
  inFlight = controller
  searching.value = true
  try {
    const answer = await client.searchHelmCharts(text, controller.signal)
    if (mine === request) {
      found.value = answer
      error.value = ''
    }
  } catch (err) {
    if (mine === request && !controller.signal.aborted) error.value = helmErrorMessage(err)
  } finally {
    if (mine === request) searching.value = false
  }
}

watch(query, text => {
  clearTimeout(timer)
  timer = setTimeout(() => void search(text.trim()), TYPING_PAUSE)
})
void search('')
</script>

<template>
  <div class="flex flex-col gap-2 min-h-0" data-testid="helm-chart-search">
    <div class="relative">
      <Search class="absolute left-2 top-2 size-4 text-muted-foreground" />
      <Input v-model="query" placeholder="Search charts by name or description" aria-label="Search charts" class="h-8 pl-8" data-testid="helm-chart-query" />
    </div>
    <p class="text-xs text-muted-foreground">
      An OCI registry answers its exact chart name only.<template v-if="desktop"> You can also type a chart's address (oci://registry/path/chart).</template><template v-if="artifactHub"> Artifact Hub answers once you type.</template>
    </p>
    <p v-if="error" class="text-sm text-status-error">Could not search the chart sources: {{ error }}</p>
    <p v-if="searching && !found" class="flex items-center gap-2 text-sm text-muted-foreground">
      <Loader2 class="size-4 animate-spin" /> Searching…
    </p>
    <template v-if="found">
      <p v-if="found.results.length === 0" class="text-sm text-muted-foreground" data-testid="helm-chart-none">No chart matches.</p>
      <div v-if="found.results.length" class="flex-1 min-h-0 max-h-96 overflow-y-auto rounded-sm border border-border" data-testid="helm-chart-groups">
        <section v-for="group in groups" :key="group.key" :data-testid="`helm-chart-group-${group.artifactHub ? 'artifacthub' : group.key}`">
          <Button
            variant="ghost" class="sticky top-0 z-10 w-full h-7 justify-start gap-1.5 rounded-none border-b border-border bg-muted px-2 text-xs font-medium"
            :aria-expanded="!collapsed.has(group.key)" @click="toggle(group.key)"
          >
            <ChevronDown class="size-3.5 transition-transform" :class="{ '-rotate-90': collapsed.has(group.key) }" />
            {{ group.artifactHub ? 'Artifact Hub' : group.key }}
            <span class="text-muted-foreground font-normal">{{ group.results.length }}</span>
          </Button>
          <ul v-if="!collapsed.has(group.key)" class="divide-y divide-border">
            <li v-for="r in group.results" :key="`${originOf(r)}/${r.name}`">
              <Button
                variant="ghost" class="w-full h-auto flex-col items-stretch rounded-none px-3 py-2 text-left font-normal"
                :data-testid="`helm-chart-result-${originOf(r)}-${r.name}`" @click="emit('pick', r)"
              >
                <span class="flex items-center gap-2 text-sm">
                  <span class="font-medium">{{ r.name }}</span>
                  <span class="font-mono text-xs text-muted-foreground">{{ r.version }}</span>
                  <span v-if="r.deprecated" class="rounded-sm bg-status-warning/10 px-1 text-xs text-status-warning">deprecated</span>
                  <span v-if="r.verifiedPublisher" class="rounded-sm bg-muted px-1 text-xs text-muted-foreground">verified publisher</span>
                  <span v-if="r.official" class="rounded-sm bg-muted px-1 text-xs text-muted-foreground">official</span>
                  <span v-if="r.signed" class="rounded-sm bg-muted px-1 text-xs text-muted-foreground">signed</span>
                  <span v-if="r.artifactHubRepository" class="ml-auto text-xs text-muted-foreground">{{ r.artifactHubRepository }}</span>
                </span>
                <span v-if="r.description" class="block truncate text-xs text-muted-foreground">{{ r.description }}</span>
              </Button>
            </li>
          </ul>
        </section>
      </div>
      <p v-if="found.truncated" class="text-xs text-muted-foreground">More charts match: narrow the search.</p>
      <p v-if="found.errors.length" class="text-xs text-muted-foreground" data-testid="helm-chart-search-errors">
        Not read: {{ found.errors.join('; ') }}
      </p>
    </template>
  </div>
</template>
