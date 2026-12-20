<script setup lang="ts">
/**
 * RiskSummary — what is risky in an RBAC form, above its Create button: the
 * first line of each severity group (rbacRisks.ts), most severe first, and
 * "+N" for the rest, which shows every line. Never blocks a create.
 */
import { computed, ref } from 'vue'
import { ShieldAlert } from 'lucide-vue-next'
import { collapsedRisks, sortRisks, type Risk, type Severity } from '../../createForm/rbacRisks'

const props = defineProps<{ risks: readonly Risk[] }>()

const expanded = ref(false)
const all = computed(() => sortRisks(props.risks))
const collapsed = computed(() => collapsedRisks(all.value))
const shown = computed(() => (expanded.value ? all.value : collapsed.value))
const hidden = computed(() => all.value.length - collapsed.value.length)

const tone = (severity: Severity) => (severity <= 2 ? 'text-destructive' : severity <= 4 ? 'text-status-warning' : 'text-muted-foreground')
</script>

<template>
  <div v-if="all.length > 0" class="flex items-start gap-2 text-xs" data-testid="risk-summary">
    <ShieldAlert class="mt-0.5 size-3.5 shrink-0 text-status-warning" />
    <ul class="flex flex-1 flex-col gap-0.5">
      <li v-for="risk in shown" :key="risk.text" :class="tone(risk.severity)" data-testid="risk-line">{{ risk.text }}</li>
    </ul>
    <button
      v-if="hidden > 0"
      type="button"
      class="shrink-0 text-muted-foreground underline-offset-2 hover:underline"
      data-testid="risk-more"
      @click="expanded = !expanded"
    >
      {{ expanded ? 'Less' : `+${hidden}` }}
    </button>
  </div>
</template>
