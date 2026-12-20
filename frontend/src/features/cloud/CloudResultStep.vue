<!--
  CloudResultStep — the write as it runs, then what it did: the clusters
  written under which names, those left out and why, what a written entry
  needs (a plugin path that an upgrade breaks), and whether the file joined
  the files VorPilot uses. When the app must restart to show the clusters,
  "Restart now" passes the result over the restart (cloudHandoff) and
  restarts; Undo takes the edit back instead (the file returns, a file the
  write created to its minimal content, and stays among the files used,
  which does no harm). Without a restart the contexts' state shows at once,
  from the live catalog. "Add more clusters" goes back to the discovery the
  write came from (sourceJobId), with what stayed written marked added. A
  write Go no longer holds that ended unseen says so.

  After the restart (handoff) the step shows the contexts' state only: Undo
  lived in the process that wrote, so the Kubeconfig page is the way to edit
  or delete the entries.
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { AlertTriangle, CheckCircle2, RefreshCw, Undo2, XCircle } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { reloadApp } from '@/composables/usePlatform'
import { useClustersStore } from '@/stores/clustersStore'
import { contextState } from '@/features/kubeconfig/kubeconfigLabels'
import { useCloudWizardStore } from './cloudWizardStore'
import { parseCloudError, stageProgress } from './cloudModel'
import { saveHandoff, type CloudHandoff } from './cloudHandoff'

const props = defineProps<{ handoff: CloudHandoff | null }>()
const emit = defineEmits<{ startOver: [] }>()

const router = useRouter()
const store = useCloudWizardStore()
const clustersStore = useClustersStore()

const job = computed(() => store.write)
const result = computed(() => job.value?.result ?? null)
const running = computed(() => store.writeRunning)
const undone = computed(() => store.undone)
/** The write came from the discovery the wizard holds: more of its clusters can be added. */
const fromDiscovery = computed(() => !!store.discovery && job.value?.sourceJobId === store.discovery.id)
const stages = computed(() => stageProgress(job.value))
const percent = computed(() => {
  const total = stages.value.reduce((n, s) => n + s.total, 0)
  return total ? Math.round((stages.value.reduce((n, s) => n + s.ended, 0) / total) * 100) : 0
})
const nameOf = computed(() => new Map((job.value?.clusters ?? []).map(c => [c.key, c.name])))
const credentials = computed(() => (job.value?.units ?? []).filter(u => u.stage === 'credentials'))
// A write Go no longer holds ended unseen, most likely written: its units say
// nothing of what was left out (cloudModel.endedSnapshot only ends them).
const outcomeUnknown = computed(() => !result.value && store.writeGone)
const leftOut = computed(() => (outcomeUnknown.value ? [] : credentials.value.filter(u => u.state !== 'done')))
// A notice is about an entry written; with nothing written there is none to heed.
const notices = computed(() => (result.value?.error ? [] : credentials.value.filter(u => u.state === 'done' && u.message)))
const written = computed(() => result.value?.written ?? [])

/** The contexts to show the state of: the handoff's, or the ones just written. */
const contexts = computed(() => (props.handoff ? props.handoff.contexts : written.value.map(w => w.name)))
const catalog = computed(() => new Map(clustersStore.clusters.map(c => [c.context, c])))
const showStates = computed(() => !!props.handoff || (!!result.value?.editId && !result.value.needsRestart && !undone.value))

const restarting = ref(false)

async function restart(): Promise<void> {
  if (!result.value) return
  restarting.value = true
  saveHandoff({ file: result.value.file, contexts: written.value.map(w => w.name), at: Date.now() })
  await reloadApp()
}

const TONES: Record<string, string> = { success: 'bg-status-success', danger: 'bg-status-error', neutral: 'bg-muted-foreground/40' }
</script>

<template>
  <div class="space-y-4 px-6 py-6" data-testid="cloud-result-step">
    <template v-if="handoff">
      <p class="flex items-center gap-1.5 text-sm" data-testid="cloud-result-handoff">
        <CheckCircle2 class="size-4 shrink-0 text-status-success" />
        {{ handoff.contexts.length }} {{ handoff.contexts.length === 1 ? 'cluster was' : 'clusters were' }} written to
        <span class="font-mono text-xs">{{ handoff.file }}</span> before the restart.
      </p>
      <p class="text-xs text-muted-foreground">
        Undo is not available after a restart: the Kubeconfig page edits or deletes the entries.
      </p>
    </template>

    <p v-else-if="!job" class="text-sm text-muted-foreground">Starting the write...</p>

    <template v-else>
      <div v-if="running" class="flex items-center gap-3 text-sm" data-testid="cloud-result-running">
        <Progress :model-value="percent" class="h-2 flex-1" />
        <span class="text-muted-foreground">Writing {{ credentials.length }} {{ credentials.length === 1 ? 'cluster' : 'clusters' }}...</span>
      </div>

      <p v-else-if="result?.error" class="flex items-start gap-1.5 text-sm text-status-error" data-testid="cloud-result-error">
        <XCircle class="mt-0.5 size-4 shrink-0" />
        <span>Nothing was written: {{ parseCloudError(result.error).message }}</span>
      </p>

      <p v-else-if="outcomeUnknown" class="text-sm text-muted-foreground" data-testid="cloud-result-gone">
        The write's outcome is no longer held (it is kept half an hour): the Kubeconfig page shows the files as they are.
      </p>

      <p v-else-if="result && !undone" class="flex items-center gap-1.5 text-sm" data-testid="cloud-result-written">
        <CheckCircle2 class="size-4 shrink-0 text-status-success" />
        {{ written.length }} {{ written.length === 1 ? 'cluster' : 'clusters' }} written to
        <span class="font-mono text-xs">{{ result.file }}</span>.
      </p>
      <p v-if="undone" class="text-sm" data-testid="cloud-result-undone">
        Undone: the file is back as it was before the write. It stays among the files VorPilot uses, which does no harm.
      </p>

      <ul v-if="written.length && !undone && !showStates" class="space-y-0.5 text-sm">
        <li v-for="entry in written" :key="entry.key">
          <span class="font-mono text-xs">{{ entry.name }}</span>
        </li>
      </ul>

      <ul v-if="!running && leftOut.length" class="space-y-0.5 text-sm" data-testid="cloud-result-left-out">
        <li v-for="unit in leftOut" :key="unit.id" class="text-status-error">
          {{ nameOf.get(unit.cluster) ?? unit.cluster }} was not written: {{ unit.message || unit.state }}
        </li>
      </ul>
      <ul v-if="notices.length && !undone" class="space-y-1 text-sm" data-testid="cloud-result-notices">
        <li v-for="unit in notices" :key="unit.id" class="flex items-start gap-1.5 text-status-warning">
          <AlertTriangle class="mt-0.5 size-4 shrink-0" />
          <span>{{ nameOf.get(unit.cluster) ?? unit.cluster }}: {{ unit.message }}</span>
        </li>
      </ul>
      <p v-if="result?.notSelected && !undone" class="text-sm text-status-warning" data-testid="cloud-result-not-selected">
        The file could not be added to the files VorPilot uses: add it in Settings → Kubeconfig, or Undo.
      </p>

      <div v-if="result?.editId && !undone" class="flex flex-wrap items-center gap-2" data-testid="cloud-result-actions">
        <template v-if="result.needsRestart">
          <span class="flex-1 text-sm text-muted-foreground">
            VorPilot shows these clusters after a restart: open terminals, log tabs and port-forwards close.
          </span>
          <Button :disabled="restarting" data-testid="cloud-result-restart" @click="restart">
            <RefreshCw class="mr-2 size-4" :class="{ 'animate-spin': restarting }" />
            Restart now
          </Button>
        </template>
        <Button
          variant="outline"
          :disabled="store.undoing || restarting"
          title="The file returns to what it was; a file the write created stays, empty, among the files used, which does no harm."
          data-testid="cloud-result-undo"
          @click="store.undoWrite"
        >
          <Undo2 class="mr-2 size-4" />
          Undo
        </Button>
      </div>
      <p v-if="store.undoError" class="text-sm text-status-error">{{ store.undoError }}</p>
    </template>

    <ul v-if="showStates" class="divide-y rounded-lg border text-sm" data-testid="cloud-result-states">
      <li v-for="name in contexts" :key="name" class="flex items-center gap-2 px-4 py-2">
        <span class="size-2 shrink-0 rounded-full" :class="TONES[contextState(catalog.get(name), false).tone]" />
        <span class="min-w-0 flex-1 truncate font-mono text-xs">{{ name }}</span>
        <span class="text-xs text-muted-foreground" :data-testid="`cloud-result-state-${name}`">{{ contextState(catalog.get(name), false).label }}</span>
      </li>
    </ul>

    <div v-if="!running" class="flex justify-end gap-2">
      <Button v-if="handoff" variant="outline" data-testid="cloud-result-again" @click="emit('startOver')">Add more clusters</Button>
      <Button
        v-else-if="fromDiscovery && !restarting"
        variant="outline"
        data-testid="cloud-result-back"
        @click="result?.error ? (store.step = 'write') : store.backToClusters()"
      >
        {{ result?.error ? 'Back to write' : 'Add more clusters' }}
      </Button>
      <Button variant="ghost" data-testid="cloud-result-kubeconfig" @click="router.push('/kubeconfig')">Open the Kubeconfig page</Button>
    </div>
  </div>
</template>
