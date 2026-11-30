<!--
  HelmChartVersions — the versions of a release's chart in the configured
  sources, newest first, the ones above the installed version marked, with
  appVersion and the chart's changelog link when it has one. Asked once when
  shown; the sources that could not be read are named on one line at the end,
  with the short reason, and the others still list. Nothing is
  asked when the deployment has no sources. With canUpgrade each other
  version offers an upgrade (or a downgrade) to it — except in a source whose
  chart of that name is another project's (its home and sources share nothing
  with the installed chart's), which is listed as such.
-->
<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { helmErrorMessage, type HelmChartProject, type HelmChartSourceVersions } from '@/services/adapters/types-helm'

const props = defineProps<{ chart: string; version: string; project?: HelmChartProject; canUpgrade?: boolean }>()
const emit = defineEmits<{ upgrade: [source: string, version: string] }>()

/** Versions shown per source before "more". */
const SHOWN = 8

const client = useScoutClient()
const sources = shallowRef<HelmChartSourceVersions[] | null>(null)
const disabled = ref(false)
const error = ref('')
const expanded = ref(new Set<string>())

// Leaving the page stops asking the sources (gRPC-Web).
const life = new AbortController()
onUnmounted(() => life.abort())

onMounted(async () => {
  if (!client.listHelmSources || !client.getHelmChartVersions || !props.chart) return
  try {
    const configured = await client.listHelmSources()
    if (!configured.outboundEnabled || configured.sources.length === 0) {
      disabled.value = true
      return
    }
    sources.value = await client.getHelmChartVersions(props.chart, props.version, props.project, life.signal)
  } catch (err) {
    if (!life.signal.aborted) error.value = helmErrorMessage(err)
  }
})

/** Sources that answered, and the ones that could not be read (one line at the end). */
const answered = computed(() => (sources.value ?? []).filter(entry => !entry.error))
const unread = computed(() => (sources.value ?? []).filter(entry => entry.error))

function toggle(source: string) {
  const next = new Set(expanded.value)
  if (next.has(source)) next.delete(source)
  else next.add(source)
  expanded.value = next
}
</script>

<template>
  <section class="text-sm" data-testid="helm-chart-versions">
    <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide mb-1">Available versions</h3>
    <p v-if="disabled" class="text-muted-foreground">No chart sources are configured.</p>
    <p v-else-if="error" class="text-status-error">Could not read the chart sources: {{ error }}</p>
    <p v-else-if="!sources" class="text-muted-foreground">Asking the chart sources…</p>
    <p v-else-if="answered.length === 0 && unread.length === 0" class="text-muted-foreground">No configured source holds {{ chart }}.</p>
    <div v-for="entry in answered" :key="entry.source" class="mb-2">
      <p class="text-xs text-muted-foreground">{{ entry.source }}</p>
      <p v-if="entry.foreign" class="text-xs text-muted-foreground" data-testid="helm-versions-foreign">
        Holds another project's chart named {{ chart }}: its home and sources differ from the installed chart's.
      </p>
      <ul v-else class="text-xs">
        <li
          v-for="v in expanded.has(entry.source) ? entry.versions : entry.versions.slice(0, SHOWN)"
          :key="v.version"
          class="flex items-center gap-2 py-0.5"
        >
          <span class="font-mono" :class="v.newer ? 'text-status-info' : v.version === version ? 'font-semibold' : 'text-muted-foreground'">
            {{ v.version }}
          </span>
          <span v-if="v.version === version" class="text-muted-foreground">installed</span>
          <span v-if="v.appVersion" class="text-muted-foreground">app {{ v.appVersion }}</span>
          <a v-if="v.changelog" :href="v.changelog" target="_blank" rel="noopener noreferrer" class="underline underline-offset-2">changelog</a>
          <button
            v-if="canUpgrade && !entry.foreign && v.version !== version"
            class="underline underline-offset-2 text-muted-foreground hover:text-foreground"
            data-testid="helm-version-upgrade"
            @click="emit('upgrade', entry.source, v.version)"
          >
            {{ v.newer ? 'upgrade' : 'switch' }}
          </button>
        </li>
      </ul>
      <button
        v-if="!entry.foreign && entry.versions.length > SHOWN"
        class="text-xs underline underline-offset-2 text-muted-foreground"
        @click="toggle(entry.source)"
      >
        {{ expanded.has(entry.source) ? 'Fewer' : `All ${entry.versions.length}` }}
      </button>
    </div>
    <p v-if="unread.length" class="text-xs text-muted-foreground" data-testid="helm-versions-unread">
      Not read: <span v-for="(entry, i) in unread" :key="entry.source">{{ i ? '; ' : '' }}{{ entry.source }} ({{ entry.error }})</span>
    </p>
  </section>
</template>
