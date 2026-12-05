<!--
  KubeconfigProblems — the kubeconfig page's summary of what is wrong with the
  files: counts by severity and the list (open by default when there is an
  error or a warning). A problem of a context, cluster or user selects its row.
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { AlertCircle, AlertTriangle, ChevronRight, Info } from 'lucide-vue-next'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import type { backend } from '../../../wailsjs/go/models'
import { severityCounts } from './kubeconfigLabels'

const props = defineProps<{
  problems: backend.KubeconfigViewProblem[]
}>()

const emit = defineEmits<{
  select: [id: string]
}>()

const counts = computed(() => severityCounts(props.problems))
const open = ref(counts.value.error + counts.value.warning > 0)

const summary = computed(() => {
  const { error, warning, info } = counts.value
  const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`
  return [
    error ? plural(error, 'error') : '',
    warning ? plural(warning, 'warning') : '',
    info ? plural(info, 'note') : '',
  ].filter(Boolean).join(' · ')
})
</script>

<template>
  <Collapsible v-if="problems.length" v-model:open="open" class="group/collapsible border-b" data-testid="kubeconfig-problems">
    <CollapsibleTrigger class="flex w-full items-center gap-2 px-6 py-2 text-left text-sm hover:bg-muted/50">
      <AlertCircle v-if="counts.error" class="size-4 shrink-0 text-status-error" />
      <AlertTriangle v-else-if="counts.warning" class="size-4 shrink-0 text-status-warning" />
      <Info v-else class="size-4 shrink-0 text-muted-foreground" />
      <span class="flex-1" data-testid="kubeconfig-problems-summary">{{ summary }}</span>
      <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
    </CollapsibleTrigger>
    <CollapsibleContent>
      <ul class="max-h-48 space-y-1 overflow-auto px-6 pb-3 text-sm">
        <li v-for="(problem, i) in problems" :key="i" class="flex gap-1.5" data-testid="kubeconfig-problem">
          <AlertCircle v-if="problem.severity === 'error'" class="mt-0.5 size-4 shrink-0 text-status-error" />
          <AlertTriangle v-else-if="problem.severity === 'warning'" class="mt-0.5 size-4 shrink-0 text-status-warning" />
          <Info v-else class="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          <button
            v-if="problem.entityId"
            type="button"
            class="text-left hover:underline"
            @click="emit('select', problem.entityId)"
          >{{ problem.message }}</button>
          <span v-else>{{ problem.message }}</span>
        </li>
      </ul>
    </CollapsibleContent>
  </Collapsible>
</template>
