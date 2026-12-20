<!--
  CloudWizardView — the Desktop's "Add from cloud" page (/kubeconfig/cloud):
  the cloud, its accounts and their sign-in, the projects to list, the
  clusters found, where to write them, and what was written. The cloud's own
  CLI does the work (Go runs it); the entries go into a kubeconfig file the
  person chooses, through the kubeconfig page's editor.

  The step is in the URL (?step=), so Back goes a step back; a step the
  wizard cannot show yet falls back to the one it is at. The state lives in
  cloudWizardStore and outlives the page; the page follows the running jobs
  (useCloudJob), takes up a job Go holds that the store does not know (a
  reloaded page), shows a running sign-in on every step with a way to cancel
  it, and cancels it when it goes. After the restart a write needs, the
  result step shows the handoff "Restart now" saved (cloudHandoff), once.
-->
<script setup lang="ts">
import { computed, onMounted, onUnmounted, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { AlertCircle } from 'lucide-vue-next'
import { BackButton } from '@/components/ui/back-button'
import { WIZARD_STEPS, useCloudWizardStore, type WizardStep } from './cloudWizardStore'
import { providerTerms } from './cloudModel'
import { takeHandoff, type CloudHandoff } from './cloudHandoff'
import { useCloudJob } from './useCloudJob'
import CloudProviderStep from './CloudProviderStep.vue'
import CloudIdentityStep from './CloudIdentityStep.vue'
import CloudScopeStep from './CloudScopeStep.vue'
import CloudClustersStep from './CloudClustersStep.vue'
import CloudWriteStep from './CloudWriteStep.vue'
import CloudResultStep from './CloudResultStep.vue'
import CloudSignInBanner from './CloudSignInBanner.vue'

const route = useRoute()
const router = useRouter()
const store = useCloudWizardStore()

/** What "Restart now" passed over the restart; read once, on the first mount after it. */
const handoff = shallowRef<CloudHandoff | null>(takeHandoff())

const terms = computed(() => providerTerms(store.provider))
const labels = computed<Record<WizardStep, string>>(() => ({
  provider: 'Cloud',
  identities: terms.value.identities,
  scopes: terms.value.scopes,
  clusters: 'Clusters',
  write: 'Write',
  result: 'Result',
}))
const shown = computed<WizardStep>(() => (handoff.value ? 'result' : store.step))

function isStep(value: unknown): value is WizardStep {
  return typeof value === 'string' && (WIZARD_STEPS as readonly string[]).includes(value)
}

// The URL's step wins when the wizard can show it; otherwise the URL follows the wizard.
watch(() => route.query.step, (wanted) => {
  if (handoff.value) return
  if (isStep(wanted) && store.reachable(wanted)) store.step = wanted
  else if (wanted !== store.step) void router.replace({ query: { ...route.query, step: store.step } })
}, { immediate: true })

watch(() => store.step, (current) => {
  if (route.query.step !== current) void router.push({ query: { ...route.query, step: current } })
})

function go(to: WizardStep): void {
  if (handoff.value || !store.reachable(to)) return
  store.step = to
}

/** Leaves the handoff for a new run of the wizard. */
async function startOver(): Promise<void> {
  handoff.value = null
  await store.reset()
  if (route.query.step !== store.step) void router.replace({ query: { ...route.query, step: store.step } })
}

useCloudJob(() => store.discoveryJobId, {
  onSnapshot: store.setDiscovery,
  onGone: store.discoveryLost,
  onError: (message) => { store.actionError = message },
})
useCloudJob(() => store.writeJobId, {
  onSnapshot: store.setWrite,
  onGone: store.writeLost,
  onError: (message) => { store.actionError = message },
})

onMounted(() => {
  if (!handoff.value) void store.adoptActiveJob()
})

// A sign-in waits for the browser; one started here does not outlive the page.
onUnmounted(() => {
  void store.cancelSignIn()
})
</script>

<template>
  <div class="flex h-full flex-col">
    <div class="flex items-center gap-4 border-b bg-background px-6 py-4">
      <BackButton @click="router.back()" />
      <h1 class="text-xl font-semibold">Add from cloud</h1>
    </div>

    <ol class="flex flex-wrap items-center gap-1 border-b px-6 py-2 text-sm" data-testid="cloud-steps">
      <li v-for="(id, index) in WIZARD_STEPS" :key="id" class="flex items-center gap-1">
        <button
          type="button"
          class="flex items-center gap-1.5 rounded-md px-2 py-1 disabled:cursor-default"
          :class="id === shown ? 'bg-accent font-medium' : 'text-muted-foreground enabled:hover:bg-muted/50'"
          :disabled="!!handoff || !store.reachable(id)"
          :aria-current="id === shown ? 'step' : undefined"
          :data-testid="`cloud-step-${id}`"
          @click="go(id)"
        >
          <span class="flex size-5 items-center justify-center rounded-full border text-xs">{{ index + 1 }}</span>
          {{ labels[id] }}
        </button>
        <span v-if="index < WIZARD_STEPS.length - 1" class="text-muted-foreground">›</span>
      </li>
    </ol>

    <p
      v-if="store.actionError"
      class="flex items-center gap-1.5 border-b px-6 py-2 text-sm text-status-error"
      data-testid="cloud-action-error"
    >
      <AlertCircle class="size-4 shrink-0" />
      {{ store.actionError }}
    </p>

    <CloudSignInBanner v-if="store.signingIn" :identity="store.signingIn" @cancel="store.cancelSignIn" />

    <div class="min-h-0 flex-1 overflow-auto">
      <CloudResultStep v-if="shown === 'result'" :handoff="handoff" @start-over="startOver" />
      <CloudProviderStep v-else-if="shown === 'provider'" />
      <CloudIdentityStep v-else-if="shown === 'identities'" />
      <CloudScopeStep v-else-if="shown === 'scopes'" />
      <CloudClustersStep v-else-if="shown === 'clusters'" />
      <CloudWriteStep v-else-if="shown === 'write'" />
    </div>
  </div>
</template>
