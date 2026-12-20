<!--
  CloudSyncView — the Desktop's "Sync cloud clusters" page
  (/kubeconfig/cloud?mode=sync): a sync of the entries Add from cloud wrote
  and of the connections remembered for sync, over every cloud at once. It
  starts when the page opens (or takes up the sync or write Go holds): each
  cloud's progress first — its identities, sign-ins and lists, which can be
  cancelled (an identity, or the whole sync from the header), signed in and
  run again (before any, a slow shell startup file it waits for is said,
  CloudShellWait); a running sign-in is said above, where it can be cancelled
  run again; a running sign-in is said above, where it can be cancelled
  (CloudSignInBanner) — then what it found to choose from
  (CloudSyncFinding), what the choice writes (CloudSyncReview), and the
  write's outcome with Undo and, when new clusters need it, a restart. No
  question for a large organisation: the time left is shown and the sync can
  be cancelled.
-->
<script setup lang="ts">
import { computed, onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { AlertCircle, RefreshCw, RotateCcw, X } from 'lucide-vue-next'
import { BackButton } from '@/components/ui/back-button'
import { Button } from '@/components/ui/button'
import { reloadApp } from '@/composables/usePlatform'
import { useCloudSyncStore } from './cloudSyncStore'
import { cloudIdentityLists, providerPart, providerTerms } from './cloudModel'
import { useCloudJob } from './useCloudJob'
import CloudProgress from './CloudProgress.vue'
import CloudShellWait from './CloudShellWait.vue'
import CloudSignInBanner from './CloudSignInBanner.vue'
import CloudSyncFinding from './CloudSyncFinding.vue'
import CloudSyncReview from './CloudSyncReview.vue'

const router = useRouter()
const store = useCloudSyncStore()

const providers = computed(() => [...new Set((store.snapshot?.units ?? []).map(u => u.provider).filter(Boolean))].sort())
const identityLists = computed(() => cloudIdentityLists(store.snapshot))
const result = computed(() => store.write?.result ?? null)
/** Who signs in, with the cloud: one name may be an identity of two clouds. */
const signingInLabel = computed(() => {
  if (!store.signingIn) return ''
  const [provider, identity] = store.signingIn.split('\n')
  return `${identity} (${providerTerms(provider).label})`
})

useCloudJob(() => store.jobId, {
  onSnapshot: store.setSnapshot,
  onGone: store.lost,
  onError: (message) => { store.actionError = message },
})
useCloudJob(() => store.writeJobId, {
  onSnapshot: store.setWrite,
  onGone: store.writeLost,
  onError: (message) => { store.actionError = message },
})

onMounted(async () => {
  if (!(await store.adoptActiveJob())) await store.start()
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
      <h1 class="text-xl font-semibold">Sync cloud clusters</h1>
      <Button
        v-if="store.running"
        class="ml-auto"
        variant="ghost"
        size="sm"
        data-testid="cloud-sync-cancel"
        @click="store.cancel('', '')"
      >
        <X class="mr-2 size-4" />
        Cancel the sync
      </Button>
      <Button
        :class="{ 'ml-auto': !store.running }"
        variant="outline"
        size="sm"
        :disabled="store.running || store.writeRunning || (!!store.writeJobId && !store.write)"
        data-testid="cloud-sync-again"
        @click="store.start"
      >
        <RefreshCw class="mr-2 size-4" />
        Sync again
      </Button>
    </div>

    <p v-if="store.actionError" class="flex items-center gap-1.5 border-b px-6 py-2 text-sm text-status-error" data-testid="cloud-sync-error">
      <AlertCircle class="size-4 shrink-0" />
      {{ store.actionError }}
    </p>

    <CloudSignInBanner v-if="store.signingIn" :identity="signingInLabel" @cancel="store.cancelSignIn" />

    <div class="min-h-0 flex-1 space-y-6 overflow-auto px-6 py-6">
      <template v-if="store.writeJobId || store.write">
        <section class="space-y-2" data-testid="cloud-sync-result">
          <p v-if="!store.write || store.writeRunning" class="text-sm text-muted-foreground">Writing...</p>
          <template v-else-if="result">
            <p v-if="result.error" class="text-sm text-status-error">{{ result.error }}</p>
            <p v-else class="text-sm" data-testid="cloud-sync-result-done">
              {{ store.undone ? 'Undone.' : `Added ${result.written.length}, updated ${(result.replaced ?? []).length}, deleted ${(result.deleted ?? []).length}.` }}
            </p>
            <ul v-if="(result.skipped ?? []).length" class="space-y-0.5 text-xs text-status-warning">
              <li v-for="s in result.skipped" :key="s.key">Left {{ s.name || 'an entry' }}: {{ s.reason }}</li>
            </ul>
            <ul class="space-y-0.5 text-xs text-status-error">
              <li v-for="u in (store.write?.units ?? []).filter(u => u.stage === 'credentials' && u.state === 'failed')" :key="u.id">
                A new cluster was left out: {{ u.message }}
              </li>
            </ul>
            <p v-if="store.undoError" class="text-sm text-status-error">{{ store.undoError }}</p>
            <div class="flex items-center gap-2">
              <Button
                v-if="result.editId && !store.undone"
                variant="outline"
                size="sm"
                :disabled="store.undoing"
                data-testid="cloud-sync-undo"
                @click="store.undo"
              >
                <RotateCcw class="mr-2 size-4" />
                Undo
              </Button>
              <Button v-if="result.needsRestart && !store.undone" size="sm" data-testid="cloud-sync-restart-now" @click="reloadApp">
                Restart now
              </Button>
              <Button variant="ghost" size="sm" data-testid="cloud-sync-back" @click="store.clearWrite">Back to what the sync found</Button>
            </div>
          </template>
        </section>
      </template>

      <template v-else-if="store.snapshot">
        <section v-for="provider in providers" :key="provider" class="space-y-2" :data-testid="`cloud-sync-progress-${provider}`">
          <h2 class="text-sm font-medium">{{ providerTerms(provider).label }}</h2>
          <p
            v-if="identityLists.get(provider) && ['failed', 'cancelled'].includes(identityLists.get(provider)!.state)"
            class="flex items-center gap-2 text-xs text-status-error"
          >
            <span class="flex-1">
              The CLI's {{ providerTerms(provider).identities.toLowerCase() }} could not be listed: {{ identityLists.get(provider)!.message }}
            </span>
            <Button
              v-if="store.retryable"
              variant="ghost"
              size="sm"
              @click="store.retry([identityLists.get(provider)!.id])"
            >
              Retry
            </Button>
          </p>
          <CloudProgress
            :snapshot="providerPart(store.snapshot, provider)"
            :live="!store.gone"
            :terms="providerTerms(provider)"
            :sign-in-allowed="() => true"
            :signing-in="store.signingIn"
            :cancel-all="false"
            @cancel="(identity: string) => store.cancel(provider, identity)"
            @retry="store.retry"
            @sign-in="(identity: string) => store.signIn(provider, identity)"
          />
        </section>
        <CloudShellWait v-if="!providers.length && store.running" />
        <p v-if="!providers.length && store.running" class="text-sm text-muted-foreground">Starting...</p>

        <template v-if="store.found">
          <CloudSyncFinding />
          <CloudSyncReview />
        </template>
        <p v-else-if="!store.running" class="text-sm text-muted-foreground">Working out what changed...</p>
      </template>
    </div>
  </div>
</template>
