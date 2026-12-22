<!--
  HelmFailureTab — why a revision's operation failed or has not finished:
  Helm's error, how long a pending revision has waited (as progress while
  Scout says its operation runs, else as a possible interruption), the hooks with how
  their last run went (failed first), and the resources of the manifest that
  are not ready, missing, or not readable by the user. A Job or Pod hook shows
  its recent events and log tail in place (a failed one opened at once) and
  links to its page; every resource links to its detail page.
-->
<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useResourceNavigation } from '@/composables/useResourceNavigation'
import HelmHookDiagnostics from './HelmHookDiagnostics.vue'
import HelmResourceLink from './HelmResourceLink.vue'
import { durationText } from './helmView'
import type { HelmHook, HelmReleaseFailure } from '@/services/adapters/types-helm'
import type { HelmLoadError } from './useHelmReleases'

const props = defineProps<{
  /** The cluster the release is in, for the hooks' events and logs. */
  cluster: string
  failure: HelmReleaseFailure | null
  loading: boolean
  error: HelmLoadError | null
  /** Scout says the revision's operation is still running: its wait is progress, not a sign it died. */
  running?: boolean
}>()
const emit = defineEmits<{ (e: 'load'): void }>()

const { navigateToByKindKey } = useResourceNavigation()

onMounted(() => {
  if (!props.failure && !props.loading) emit('load')
})

const pending = computed(() => props.failure?.summary.status.startsWith('pending-') ?? false)

function phaseClass(phase: string): string {
  switch (phase) {
    case 'Failed': return 'text-status-error'
    case 'Running': return 'text-status-warning'
    case 'Succeeded': return 'text-status-success'
    default: return 'text-muted-foreground'
  }
}

function stateClass(state: string): string {
  switch (state) {
    case 'NOT_READY': return 'text-status-error'
    case 'MISSING': return 'text-status-warning'
    default: return 'text-muted-foreground'
  }
}

const STATE_LABELS: Record<string, string> = {
  NOT_READY: 'not ready', MISSING: 'missing', FORBIDDEN: 'no access', UNKNOWN: 'unknown',
}

/** Hooks are Jobs or Pods mostly: those have pods, hence events and logs. */
function runsPods(hook: HelmHook): boolean {
  return hook.kind === 'Job' || hook.kind === 'Pod'
}

function openHook(hook: HelmHook) {
  const key = hook.kind === 'Job' ? 'batch.jobs' : hook.kind === 'Pod' ? 'pods' : ''
  if (key) navigateToByKindKey(key, hook.name, { namespace: hook.namespace || undefined })
}

function hookKey(hook: HelmHook): string {
  return `${hook.kind}/${hook.namespace}/${hook.name}`
}

// A failed hook opens with its events and logs; the others on demand.
const expanded = ref(new Set<string>())
watch(() => props.failure, failure => {
  const failed = (failure?.hooks ?? []).filter(hook => runsPods(hook) && hook.lastRun.phase === 'Failed')
  expanded.value = new Set(failed.map(hookKey))
}, { immediate: true })

function toggle(hook: HelmHook) {
  const next = new Set(expanded.value)
  if (next.has(hookKey(hook))) next.delete(hookKey(hook))
  else next.add(hookKey(hook))
  expanded.value = next
}
</script>

<template>
  <div class="p-4 overflow-auto h-full space-y-5 text-sm">
    <p v-if="loading && !failure" class="text-muted-foreground">Checking the release…</p>
    <p v-else-if="error" class="text-status-error">Could not explain the revision: {{ error.message }}</p>

    <template v-else-if="failure">
      <section>
        <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide mb-1">Helm says</h3>
        <p class="break-words">{{ failure.summary.description || 'No description.' }}</p>
        <p v-if="pending && failure.pendingSeconds > 0 && running" class="mt-1 text-muted-foreground" data-testid="helm-running-for">
          Running for {{ durationText(failure.pendingSeconds) }}.
        </p>
        <p v-else-if="pending && failure.pendingSeconds > 0" class="mt-1 text-status-warning">
          Waiting for {{ durationText(failure.pendingSeconds) }}. If no Helm operation is running, it was interrupted.
        </p>
      </section>

      <section>
        <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide mb-1">Hooks</h3>
        <p v-if="failure.hooks.length === 0" class="text-muted-foreground">The chart has no hooks.</p>
        <table v-else class="w-full">
          <tbody>
            <template v-for="hook in failure.hooks" :key="`${hook.kind}/${hook.name}`">
              <tr class="border-b border-border/40">
                <td class="py-1 pr-3">
                  <button v-if="runsPods(hook)" class="hover:underline underline-offset-2" @click="openHook(hook)">
                    <span class="text-muted-foreground">{{ hook.kind }}</span> {{ hook.name }}
                  </button>
                  <span v-else><span class="text-muted-foreground">{{ hook.kind }}</span> {{ hook.name }}</span>
                </td>
                <td class="py-1 pr-3 text-xs text-muted-foreground">{{ hook.events.join(', ') }}</td>
                <td class="py-1 pr-3 text-xs tabular-nums text-muted-foreground">weight {{ hook.weight }}</td>
                <td class="py-1 pr-3 font-medium" :class="phaseClass(hook.lastRun.phase)">{{ hook.lastRun.phase || 'not run' }}</td>
                <td class="py-1 text-right">
                  <button
                    v-if="runsPods(hook)"
                    class="text-xs underline underline-offset-2"
                    :data-testid="`helm-hook-toggle-${hook.name}`"
                    @click="toggle(hook)"
                  >
                    {{ expanded.has(hookKey(hook)) ? 'Hide' : 'Events and logs' }}
                  </button>
                </td>
              </tr>
              <tr v-if="expanded.has(hookKey(hook))" class="border-b border-border/40">
                <td colspan="5"><HelmHookDiagnostics :cluster="cluster" :hook="hook" /></td>
              </tr>
            </template>
          </tbody>
        </table>
      </section>

      <section>
        <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide mb-1">
          Resources not ready ({{ failure.resources.length }} of {{ failure.resourcesChecked }} checked)
        </h3>
        <p v-if="failure.resources.length === 0" class="text-status-success">Every resource of the manifest is ready.</p>
        <table v-else class="w-full">
          <tbody>
            <tr
              v-for="state in failure.resources"
              :key="`${state.resource.kind}/${state.resource.namespace}/${state.resource.name}`"
              class="border-b border-border/40 align-top"
            >
              <td class="py-1 pr-3"><HelmResourceLink :resource="state.resource" /></td>
              <td class="py-1 pr-3 whitespace-nowrap font-medium" :class="stateClass(state.state)">
                {{ STATE_LABELS[state.state] ?? state.state }}
              </td>
              <td class="py-1 text-muted-foreground break-words">
                <span v-if="state.reason" class="font-mono text-xs">{{ state.reason }}</span>
                <span v-if="state.reason && state.message"> — </span>{{ state.message }}
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="failure.truncated" class="mt-1 text-xs text-muted-foreground">Only the first {{ failure.resourcesChecked }} resources were checked.</p>
      </section>
    </template>
  </div>
</template>
