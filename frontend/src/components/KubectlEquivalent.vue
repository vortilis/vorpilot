<script setup lang="ts">
/**
 * KubectlEquivalent — "Same with kubectl" (or helm) under an action dialog:
 * the command that does what the dialog is about to do
 * (lib/kubectlEquivalent.ts, lib/helmEquivalent.ts), with a copy button. On Server the command carries no --context (the client does
 * not know the names in the user's kubeconfig), so a hint says where to run
 * it. Renders nothing for an empty list: an action without a one-command
 * equivalent shows no line rather than a wrong one.
 */
import { computed, ref, watch } from 'vue'
import { Check, Copy } from 'lucide-vue-next'
import { copyToClipboard } from '@/utils/clipboard'
import { useTimeout } from '@/composables/useTimeout'

const props = withDefaults(defineProps<{
  commands: string[]
  /** The commands carry --context (Desktop); otherwise a hint is shown. */
  withContext: boolean
  /** The command-line tool the commands run (Helm dialogs show helm). */
  tool?: 'kubectl' | 'helm'
}>(), { tool: 'kubectl' })

/** 'copied' / 'failed' after a click, back to the button after a moment. */
const state = ref<'idle' | 'copied' | 'failed'>('idle')
const resetState = useTimeout()
const text = computed(() => props.commands.join('\n'))

// A new command is not the one that was copied.
watch(text, () => { state.value = 'idle' })

async function copy(): Promise<void> {
  state.value = (await copyToClipboard(text.value)) ? 'copied' : 'failed'
  resetState.set(() => { state.value = 'idle' }, 1500)
}
</script>

<template>
  <div v-if="commands.length > 0" class="mt-3 space-y-1" data-testid="kubectl-equivalent">
    <div class="flex items-center justify-between gap-2 text-xs text-muted-foreground">
      <span>Same with {{ tool }}</span>
      <button
        type="button"
        tabindex="-1"
        class="inline-flex items-center gap-1 rounded-xs px-1.5 py-0.5 hover:bg-muted hover:text-foreground"
        :aria-label="state === 'idle' ? `Copy the ${tool} command` : state === 'copied' ? 'Copied' : 'Copy failed'"
        data-testid="kubectl-equivalent-copy"
        @click="copy"
      >
        <component :is="state === 'copied' ? Check : Copy" class="size-3" />
        {{ state === 'idle' ? 'Copy' : state === 'copied' ? 'Copied' : 'Copy failed' }}
      </button>
    </div>
    <pre class="max-h-32 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted px-2 py-1.5 font-mono text-xs" data-testid="kubectl-equivalent-text">{{ text }}</pre>
    <p v-if="!withContext" class="text-xs text-muted-foreground">Run it in this cluster's context of your kubeconfig.</p>
  </div>
</template>
