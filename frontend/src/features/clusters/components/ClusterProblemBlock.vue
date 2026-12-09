<script setup lang="ts">
/**
 * ClusterProblemBlock — "How to fix" of a cluster that does not serve: its
 * steps (a label, a sentence, a command to copy, a link to an app page) and
 * the full error text, folded, with a copy button. The steps come from
 * lib/clusterFixes.ts.
 */
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { Check, Copy } from 'lucide-vue-next'
import { copyToClipboard } from '@/utils/clipboard'
import { useTimeout } from '@/composables/useTimeout'
import type { ClusterProblem } from '../lib/clusterFixes'
import CommandBlock from './CommandBlock.vue'

defineProps<{ problem: ClusterProblem; rawError?: string }>()

const router = useRouter()
const copied = ref(false)
const reset = useTimeout()

async function copyRaw(text: string): Promise<void> {
  copied.value = await copyToClipboard(text)
  reset.set(() => { copied.value = false }, 1500)
}
</script>

<template>
  <section class="space-y-3" data-testid="cluster-problem">
    <template v-if="problem.steps.length">
      <h2 class="text-sm font-semibold">How to fix</h2>
      <ol class="space-y-3">
        <li v-for="(step, i) in problem.steps" :key="i" class="flex gap-2" data-testid="cluster-fix-step">
          <span class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-[10px] font-semibold text-muted-foreground">{{ i + 1 }}</span>
          <div class="min-w-0 flex-1 space-y-1.5">
            <p class="text-sm">{{ step.label }}</p>
            <CommandBlock v-if="step.command" :command="step.command" />
            <p v-if="step.text" class="text-xs text-muted-foreground">{{ step.text }}</p>
            <button
              v-if="step.link"
              type="button"
              class="text-xs text-primary underline-offset-4 hover:underline"
              data-testid="cluster-fix-link"
              @click="router.push(step.link.to)"
            >
              {{ step.link.label }}
            </button>
          </div>
        </li>
      </ol>
    </template>

    <details v-if="rawError" class="group rounded-md border px-3 py-2 text-xs" data-testid="cluster-raw-error">
      <summary class="cursor-pointer select-none text-muted-foreground">Full error</summary>
      <div class="mt-2 flex items-start gap-2">
        <pre class="min-w-0 flex-1 whitespace-pre-wrap break-all font-mono">{{ rawError }}</pre>
        <button
          type="button"
          class="inline-flex shrink-0 items-center gap-1 rounded-xs px-1.5 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
          aria-label="Copy the error"
          @click="copyRaw(rawError)"
        >
          <component :is="copied ? Check : Copy" class="size-3" />
          {{ copied ? 'Copied' : 'Copy' }}
        </button>
      </div>
    </details>
  </section>
</template>
