<script setup lang="ts">
/**
 * CommandBlock — one command of "How to fix", with a copy button. Placeholders
 * (<name>) are highlighted and the copy says to fill them in: as pasted they
 * would be shell redirections. A note says a side effect (PowerShell keeps
 * KUBECONFIG for the session). The command is built and quoted by
 * lib/commandLine.ts; this only shows it.
 */
import { computed, ref, watch } from 'vue'
import { Check, Copy } from 'lucide-vue-next'
import { copyToClipboard } from '@/utils/clipboard'
import { useTimeout } from '@/composables/useTimeout'
import type { BuiltCommand } from '../lib/commandLine'

const props = defineProps<{ command: BuiltCommand }>()

const state = ref<'idle' | 'copied' | 'failed'>('idle')
const resetState = useTimeout()
watch(() => props.command.text, () => { state.value = 'idle' })

/** The text in runs, placeholders apart, for highlighting. */
const parts = computed(() => {
  const names = new Set(props.command.placeholders.map(p => `<${p}>`))
  if (names.size === 0) return [{ text: props.command.text, placeholder: false }]
  return props.command.text.split(/(<[^<>\s]+>)/).filter(Boolean).map(text => ({ text, placeholder: names.has(text) }))
})

async function copy(): Promise<void> {
  state.value = (await copyToClipboard(props.command.text)) ? 'copied' : 'failed'
  resetState.set(() => { state.value = 'idle' }, 1500)
}
</script>

<template>
  <div class="space-y-1" data-testid="cluster-command">
    <div class="flex items-start gap-2 rounded-md bg-muted px-2 py-1.5">
      <pre class="min-w-0 flex-1 whitespace-pre-wrap break-all font-mono text-xs" data-testid="cluster-command-text"><template
        v-for="(part, i) in parts" :key="i"
      ><span v-if="part.placeholder" class="rounded-xs bg-status-warning/25 px-0.5">{{ part.text }}</span><template v-else>{{ part.text }}</template></template></pre>
      <button
        type="button"
        class="inline-flex shrink-0 items-center gap-1 rounded-xs px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-background hover:text-foreground"
        :aria-label="state === 'idle' ? 'Copy the command' : state === 'copied' ? 'Copied' : 'Copy failed'"
        data-testid="cluster-command-copy"
        @click="copy"
      >
        <component :is="state === 'copied' ? Check : Copy" class="size-3" />
        {{ state === 'idle' ? 'Copy' : state === 'copied' ? 'Copied' : 'Copy failed' }}
      </button>
    </div>
    <p v-if="command.placeholders.length" class="text-xs text-muted-foreground" data-testid="cluster-command-placeholders">
      Replace {{ command.placeholders.map(p => `<${p}>`).join(', ') }} before running it.
    </p>
    <p v-if="command.note" class="text-xs text-muted-foreground" data-testid="cluster-command-note">{{ command.note }}</p>
  </div>
</template>
