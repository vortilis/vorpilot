<script setup lang="ts">
/**
 * AffinityTolerationsTab — the Tolerations tab of the Affinity dialog: which
 * node taints the pods accept. Each row is key, Equal / Exists, value and
 * effect (any effect when empty), plus seconds to stay for NoExecute. The
 * taints the nodes have are offered to add in one pick.
 */
import { computed } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import type { AffinityForm, TaintEffect, Toleration, TolerationOperator } from './affinityModel'
import { taintId, type NodeTaint } from './nodeScheduling'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import SuggestMenu from './SuggestMenu.vue'

const props = defineProps<{ taints: readonly (NodeTaint & { count: number })[] }>()
const form = defineModel<AffinityForm>({ required: true })

const OPERATORS: { value: TolerationOperator; label: string }[] = [
  { value: 'Equal', label: 'Equal' },
  { value: 'Exists', label: 'Exists' },
]
/** The two operators, plus one the form does not know when a row was read with it (kept as is). */
const operatorOptions = (t: Toleration) => (OPERATORS.some(o => o.value === t.operator) ? OPERATORS : [...OPERATORS, { value: t.operator, label: t.operator }])
const EFFECTS: { value: TaintEffect; label: string }[] = [
  { value: '', label: 'Any effect' },
  { value: 'NoSchedule', label: 'NoSchedule' },
  { value: 'PreferNoSchedule', label: 'PreferNoSchedule' },
  { value: 'NoExecute', label: 'NoExecute' },
]

const taintSuggestions = computed(() => props.taints.map(t => ({
  value: taintId(t),
  label: `${t.key}${t.value ? `=${t.value}` : ''}:${t.effect}`,
  count: t.count,
})))

function setTolerations(tolerations: Toleration[]): void {
  form.value = { ...form.value, tolerations }
}

function set(index: number, patch: Partial<Toleration>): void {
  setTolerations(form.value.tolerations.map((t, i) => (i === index ? { ...t, ...patch } : t)))
}

function addFromTaint(id: string): void {
  const taint = props.taints.find(t => taintId(t) === id)
  if (!taint) return
  const toleration: Toleration = taint.value
    ? { key: taint.key, operator: 'Equal', value: taint.value, effect: taint.effect as TaintEffect }
    : { key: taint.key, operator: 'Exists', value: '', effect: taint.effect as TaintEffect }
  setTolerations([...form.value.tolerations, toleration])
}

function setSeconds(index: number, text: string): void {
  const n = Number.parseInt(text, 10)
  set(index, { tolerationSeconds: Number.isNaN(n) ? undefined : Math.max(0, n) })
}
</script>

<template>
  <section class="space-y-2">
    <p class="text-xs text-muted-foreground">
      A node taint keeps pods away unless they tolerate it. Exists with no key tolerates every taint.
    </p>
    <div v-for="(t, i) in form.tolerations" :key="i" class="flex items-center gap-1.5" data-testid="affinity-toleration">
      <Input :model-value="t.key" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="key" @update:model-value="v => set(i, { key: String(v) })" />
      <ChoiceMenu :model-value="t.operator" :options="operatorOptions(t)" name="Operator" @update:model-value="v => set(i, { operator: v })" />
      <Input
        v-if="t.operator !== 'Exists'"
        :model-value="t.value" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="value"
        @update:model-value="v => set(i, { value: String(v) })"
      />
      <span v-else class="flex-1" />
      <ChoiceMenu :model-value="t.effect" :options="EFFECTS" name="Effect" @update:model-value="v => set(i, { effect: v })" />
      <Input
        v-if="t.effect === 'NoExecute'"
        :model-value="t.tolerationSeconds ?? ''" type="number" min="0" class="h-8 w-20 text-xs" placeholder="seconds"
        title="How long pods stay on a node after the taint appears; empty is for ever"
        @update:model-value="v => setSeconds(i, String(v))"
      />
      <button type="button" class="inline-flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground" aria-label="Remove the toleration" @click="setTolerations(form.tolerations.filter((_, j) => j !== i))">
        <X class="size-3.5" />
      </button>
    </div>
    <div class="flex items-center gap-2">
      <Button variant="outline" size="sm" data-testid="affinity-add-toleration" @click="setTolerations([...form.tolerations, { key: '', operator: 'Equal', value: '', effect: '' }])">
        <Plus class="size-4" /> Add toleration
      </Button>
      <SuggestMenu :items="taintSuggestions" title="Add one of the nodes' taints" @pick="addFromTaint" />
    </div>
  </section>
</template>
