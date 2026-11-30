<!--
  HelmHistoryTab — the release's revisions, newest first: view any revision
  across the page, compare two revisions' manifests or user values side by
  side (each read in full when compared), or roll back to one (the page opens
  the dialog).
-->
<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import ReadOnlyDiff from '@/components/ReadOnlyDiff.vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import HelmPicker from './HelmPicker.vue'
import { useScoutClient } from '@/services/scoutClient'
import HelmStatusBadge from './HelmStatusBadge.vue'
import { shortAge } from './helmView'
import type { HelmReleaseDetail, HelmReleaseHistory, HelmReleaseSummary } from '@/services/adapters/types-helm'
import { helmErrorMessage } from '@/services/adapters/types-helm'
import type { HelmLoadError } from './useHelmReleases'
import type { HelmReleaseRef } from './useHelmRelease'

const props = defineProps<{
  target: HelmReleaseRef
  history: HelmReleaseHistory | null
  loading: boolean
  error: HelmLoadError | null
  /** The revision the page shows (0 = latest). */
  current: number
  /** Offer rollbacks (the transport supports operations). */
  canRollBack?: boolean
}>()
const emit = defineEmits<{ (e: 'load'): void; (e: 'view', revision: number): void; (e: 'rollback', revision: number): void }>()

/** What a row offers: a rollback to an older revision; restoring an uninstalled latest one. */
function rollbackLabel(rev: HelmReleaseSummary): string {
  if (!props.canRollBack) return ''
  if (rev.revision !== latest.value) return 'Roll back'
  return rev.status === 'uninstalled' ? 'Restore' : ''
}

const client = useScoutClient()

onMounted(() => {
  if (!props.history && !props.loading) emit('load')
})

const latest = computed(() => props.history?.revisions[0]?.revision ?? 0)
const picked = ref<number[]>([])
const what = ref<string>('manifest')
const compareOptions = [
  { value: 'manifest', label: 'Manifest' },
  { value: 'values', label: 'User values' },
]
const compared = shallowRef<[HelmReleaseDetail, HelmReleaseDetail] | null>(null)
const comparing = ref(false)
const compareError = ref('')

function togglePick(revision: number) {
  const at = picked.value.indexOf(revision)
  if (at >= 0) picked.value.splice(at, 1)
  else picked.value = [...picked.value, revision].slice(-2)
  compared.value = null
}

async function compare() {
  if (picked.value.length !== 2 || !client.getHelmRelease) return
  const [older, newer] = [...picked.value].sort((a, b) => a - b)
  comparing.value = true
  compareError.value = ''
  try {
    const t = props.target
    compared.value = await Promise.all([
      client.getHelmRelease(t.cluster, t.namespace, t.name, older),
      client.getHelmRelease(t.cluster, t.namespace, t.name, newer),
    ])
  } catch (err) {
    compareError.value = helmErrorMessage(err)
  } finally {
    comparing.value = false
  }
}

const original = computed(() => (what.value === 'manifest' ? compared.value?.[0].manifest : compared.value?.[0].userValuesYaml) ?? '')
const modified = computed(() => (what.value === 'manifest' ? compared.value?.[1].manifest : compared.value?.[1].userValuesYaml) ?? '')

function isViewed(revision: number): boolean {
  return props.current === revision || (props.current === 0 && revision === latest.value)
}
</script>

<template>
  <div class="flex flex-col h-full text-sm">
    <div class="p-4 overflow-auto" :class="compared ? 'max-h-[40%]' : 'flex-1'">
      <p v-if="loading && !history" class="text-muted-foreground">Loading history…</p>
      <p v-else-if="error" class="text-status-error">Could not load the history: {{ error.message }}</p>
      <template v-else-if="history">
        <div class="flex items-center gap-2 mb-2">
          <span class="text-xs text-muted-foreground">Pick two revisions to compare.</span>
          <HelmPicker v-model="what" label="Compare" size="xs" :options="compareOptions" />
          <Button size="sm" variant="outline" class="h-7" :disabled="picked.length !== 2 || comparing" @click="compare">
            {{ comparing ? 'Reading…' : 'Compare' }}
          </Button>
          <span v-if="compareError" class="text-xs text-status-error">{{ compareError }}</span>
        </div>
        <table class="w-full">
          <thead class="text-xs text-muted-foreground border-b border-border">
            <tr class="text-left">
              <th class="py-1 pr-2 w-6" />
              <th class="py-1 pr-3 font-medium">Revision</th>
              <th class="py-1 pr-3 font-medium">Status</th>
              <th class="py-1 pr-3 font-medium">Chart</th>
              <th class="py-1 pr-3 font-medium">Updated</th>
              <th class="py-1 pr-3 font-medium">Description</th>
              <th class="py-1" />
            </tr>
          </thead>
          <tbody>
            <tr v-for="rev in history.revisions" :key="rev.revision" class="border-b border-border/40" :class="{ 'bg-muted/40': isViewed(rev.revision) }">
              <td class="py-1 pr-2">
                <Checkbox
                  :model-value="picked.includes(rev.revision)"
                  :aria-label="`Pick revision ${rev.revision}`"
                  @update:model-value="togglePick(rev.revision)"
                />
              </td>
              <td class="py-1 pr-3 tabular-nums">{{ rev.revision }}</td>
              <td class="py-1 pr-3"><HelmStatusBadge :status="rev.status" /></td>
              <td class="py-1 pr-3">{{ rev.chartVersion ? `${rev.chart}-${rev.chartVersion}` : '—' }}</td>
              <td class="py-1 pr-3 text-muted-foreground" :title="rev.updated">{{ shortAge(rev.updated) }}</td>
              <td class="py-1 pr-3 text-muted-foreground truncate max-w-0 w-1/2" :title="rev.description">{{ rev.description }}</td>
              <td class="py-1 whitespace-nowrap">
                <button v-if="!isViewed(rev.revision)" class="text-xs underline underline-offset-2" @click="emit('view', rev.revision === latest ? 0 : rev.revision)">View</button>
                <span v-else class="text-xs text-muted-foreground">viewing</span>
                <button
                  v-if="rollbackLabel(rev)"
                  class="ml-3 text-xs underline underline-offset-2"
                  :data-testid="`helm-rollback-${rev.revision}`"
                  @click="emit('rollback', rev.revision)"
                >
                  {{ rollbackLabel(rev) }}
                </button>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="history.labelsOnly > 0" class="mt-1 text-xs text-muted-foreground">
          The {{ history.labelsOnly }} oldest revisions show only what their labels hold.
        </p>
      </template>
    </div>
    <div v-if="compared" class="flex-1 min-h-0 border-t border-border">
      <ReadOnlyDiff :original="original" :modified="modified" />
    </div>
  </div>
</template>
