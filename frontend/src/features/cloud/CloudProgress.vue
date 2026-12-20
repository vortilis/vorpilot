<!--
  CloudProgress — a discovery as it runs: each stage's count, the time left,
  and a row per identity (its sign-in check, and what that check had to say
  though it passed — an AWS profile's region not enabled; the list of all its
  scopes, when asked for, and why it failed; its scopes done of all, what
  failed and why; while a list of all scopes is open, the amount of work is
  unknown, so the bar only pulses and no time left is said). Scopes without
  the cloud's Kubernetes API are one folded
  line, not failures. An identity, or everything, can be cancelled while it
  runs; what failed or was cancelled can run again, unless everything was
  cancelled (then only a new discovery lists again). A sign-in the check asks
  for can be done from the row while the unit can run again. Once Go no
  longer holds the discovery (the write replaced it, or it expired; the
  store marks it so at once) the progress is shown as it ended, without
  controls.
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { ChevronDown, ChevronRight, LogIn, RotateCcw, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import type { backend } from '../../../wailsjs/go/models'
import {
  formatEstimate, identityProgress, retryableUnits, stageLabel, stageProgress, type IdentityProgress, type ProviderTerms,
} from './cloudModel'

const props = withDefaults(defineProps<{
  snapshot: backend.CloudJobSnapshot | null
  /** Go still holds the job: it can be cancelled and run again. */
  live: boolean
  terms: ProviderTerms
  /** Identities a person can sign in from here. */
  signInAllowed: (identity: string) => boolean
  signingIn: string
  /** Offer "Cancel all" (it cancels the whole job: a sync shows one per cloud, without it). */
  cancelAll?: boolean
}>(), { cancelAll: true })

const emit = defineEmits<{
  cancel: [identity: string]
  retry: [units: string[]]
  signIn: [identity: string]
}>()

const running = computed(() => props.snapshot?.state === 'running')
const stages = computed(() => stageProgress(props.snapshot))
const rows = computed(() => identityProgress(props.snapshot))
const ended = computed(() => stages.value.reduce((n, s) => n + s.ended, 0))
const total = computed(() => stages.value.reduce((n, s) => n + s.total, 0))
const percent = computed(() => (total.value ? Math.round((ended.value / total.value) * 100) : 0))
/**
 * A list of all scopes is still open: the lists it adds are not counted yet,
 * so neither the share done nor the time left means anything until it ends.
 */
const listingScopes = computed(() => stages.value.some(s => s.stage === 'scopes' && s.ended < s.total))
const failed = computed(() => retryableUnits(props.snapshot))
const canRetry = computed(() => props.live && props.snapshot?.state !== 'cancelled')

const open = ref(new Set<string>())
function toggle(key: string): void {
  const next = new Set(open.value)
  if (!next.delete(key)) next.add(key)
  open.value = next
}

const OPEN = new Set(['pending', 'running'])

/** Whether an identity has units left: its check, its list of scopes or its scopes' lists. */
function unfinished(row: IdentityProgress): boolean {
  return row.running > 0 || row.finished < row.total || OPEN.has(row.signIn?.state ?? '') || OPEN.has(row.scopeList?.state ?? '')
}

const STATE_LABELS: Record<string, string> = {
  pending: 'waiting', running: 'checking…', done: 'signed in', failed: 'failed', skipped: 'skipped', cancelled: 'cancelled',
}
</script>

<template>
  <div class="space-y-3" data-testid="cloud-progress">
    <div class="flex items-center gap-3 text-sm">
      <Progress
        :model-value="running && listingScopes ? 0 : percent"
        class="h-2 flex-1"
        :class="{ 'animate-pulse': running && listingScopes }"
        data-testid="cloud-progress-bar"
      />
      <span v-for="stage in stages" :key="stage.stage" class="text-muted-foreground" :data-testid="`cloud-stage-${stage.stage}`">
        {{ stageLabel(stage.stage, terms) }} {{ stage.ended }}/{{ stage.total }}
      </span>
      <span v-if="running && !listingScopes" class="text-muted-foreground" data-testid="cloud-estimate">{{ formatEstimate(snapshot?.estimateMs ?? -1) }}</span>
      <span v-else-if="snapshot?.state === 'cancelled'" class="text-muted-foreground">Cancelled</span>
      <Button v-if="running && live && cancelAll" variant="ghost" size="sm" data-testid="cloud-cancel-all" @click="emit('cancel', '')">
        <X class="mr-1 size-4" />
        Cancel all
      </Button>
      <Button
        v-if="!running && canRetry && failed.length"
        variant="outline"
        size="sm"
        data-testid="cloud-retry-all"
        @click="emit('retry', failed)"
      >
        <RotateCcw class="mr-1 size-4" />
        Retry failed ({{ failed.length }})
      </Button>
    </div>

    <ul class="divide-y rounded-lg border text-sm">
      <li v-for="row in rows" :key="row.identity" class="space-y-1 px-4 py-2" :data-testid="`cloud-progress-${row.identity}`">
        <div class="flex items-center gap-3">
          <span class="min-w-0 flex-1 truncate font-medium">{{ row.identity }}</span>
          <span v-if="row.signIn" class="text-xs" :class="row.signIn.state === 'failed' ? 'text-status-error' : 'text-muted-foreground'">
            {{ STATE_LABELS[row.signIn.state] ?? row.signIn.state }}
          </span>
          <span v-if="row.scopeList?.state === 'running'" class="text-xs text-muted-foreground" :data-testid="`cloud-progress-listing-${row.identity}`">
            listing {{ terms.scopes.toLowerCase() }}…
          </span>
          <span class="text-xs text-muted-foreground">{{ row.finished }}/{{ row.total }} {{ terms.scopes.toLowerCase() }}</span>
          <Button
            v-if="row.signIn?.class === 'sign-in-required' && signInAllowed(row.identity) && canRetry"
            variant="outline"
            size="sm"
            :disabled="!!signingIn"
            :data-testid="`cloud-progress-sign-in-${row.identity}`"
            @click="emit('signIn', row.identity)"
          >
            <LogIn class="mr-1 size-4" />
            Sign in
          </Button>
          <Button
            v-if="running && live && unfinished(row)"
            variant="ghost"
            size="sm"
            :data-testid="`cloud-cancel-${row.identity}`"
            @click="emit('cancel', row.identity)"
          >
            Cancel
          </Button>
          <Button
            v-if="canRetry && row.failures.length && !running"
            variant="ghost"
            size="sm"
            :data-testid="`cloud-retry-${row.identity}`"
            @click="emit('retry', row.failures.map(u => u.id))"
          >
            Retry
          </Button>
        </div>
        <p v-if="row.signIn?.state === 'failed'" class="text-xs text-status-error">{{ row.signIn.message }}</p>
        <p
          v-else-if="row.signIn?.state === 'done' && row.signIn.message"
          class="text-xs text-status-warning"
          :data-testid="`cloud-progress-notice-${row.identity}`"
        >
          {{ row.signIn.message }}
        </p>
        <p
          v-if="row.scopeList && (row.scopeList.state === 'failed' || row.scopeList.state === 'cancelled')"
          class="text-xs"
          :class="row.scopeList.state === 'failed' ? 'text-status-error' : 'text-muted-foreground'"
          :data-testid="`cloud-progress-scope-list-${row.identity}`"
        >
          {{ terms.scopes }} not listed: {{ row.scopeList.message }}
        </p>
        <button
          v-if="row.failures.some(u => u.stage === 'clusters')"
          type="button"
          class="flex items-center gap-1 text-xs text-status-error"
          @click="toggle(`failed:${row.identity}`)"
        >
          <component :is="open.has(`failed:${row.identity}`) ? ChevronDown : ChevronRight" class="size-3" />
          {{ row.failures.filter(u => u.stage === 'clusters').length }} {{ terms.scopes.toLowerCase() }} not listed, or listed in part
        </button>
        <ul v-if="open.has(`failed:${row.identity}`)" class="space-y-0.5 pl-4 text-xs" data-testid="cloud-progress-failures">
          <li v-for="unit in row.failures.filter(u => u.stage === 'clusters')" :key="unit.id">
            <span class="font-mono">{{ unit.scope }}</span>: {{ unit.message }}
          </li>
        </ul>
        <button
          v-if="row.apiDisabled.length"
          type="button"
          class="flex items-center gap-1 text-xs text-muted-foreground"
          :data-testid="`cloud-api-off-${row.identity}`"
          @click="toggle(`off:${row.identity}`)"
        >
          <component :is="open.has(`off:${row.identity}`) ? ChevronDown : ChevronRight" class="size-3" />
          {{ row.apiDisabled.length }} {{ row.apiDisabled.length === 1 ? terms.scope : terms.scopes.toLowerCase() }} {{ terms.skippedScopes }}
        </button>
        <p v-if="open.has(`off:${row.identity}`)" class="pl-4 font-mono text-xs text-muted-foreground">
          {{ row.apiDisabled.map(u => u.scope).join(', ') }}
        </p>
      </li>
    </ul>
  </div>
</template>
