<script setup lang="ts">
/**
 * AffinityPodsTab — the Pods tab of the Affinity dialog: rules that place the
 * pods next to (affinity) or away from (anti-affinity) pods with given labels,
 * within a topology domain (a node, a zone…). Each rule is required or
 * preferred with a weight. The topology keys the nodes have and the labels of
 * this workload's own pods (the usual "spread my replicas") are suggested.
 */
import { computed } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { podRuleSelects, type AffinityForm, type Expression, type PodOperator, type PodRule } from './affinityModel'
import { parseWeight } from './weight'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import ExpressionRow from './ExpressionRow.vue'
import SuggestMenu from './SuggestMenu.vue'

const props = defineProps<{
  topologyKeys: readonly string[]
  /** Labels of the workload's pod template. */
  podLabels: Record<string, string>
}>()
const form = defineModel<AffinityForm>({ required: true })

const OPERATORS: PodOperator[] = ['In', 'NotIn', 'Exists', 'DoesNotExist']
const KINDS = [
  { value: 'anti-affinity' as const, label: 'Away from' },
  { value: 'affinity' as const, label: 'Next to' },
]
const MODES = [
  { value: 'required' as const, label: 'Required' },
  { value: 'preferred' as const, label: 'Preferred' },
]

const topologySuggestions = computed(() => props.topologyKeys.map(k => ({ value: k, label: k })))
const labelKeySuggestions = computed(() => Object.keys(props.podLabels).map(k => ({ value: k, label: k })))
function labelValueSuggestions(key: string) {
  const value = props.podLabels[key.trim()]
  return value === undefined ? [] : [{ value, label: value || '(empty)' }]
}

function setRules(podRules: PodRule[]): void {
  form.value = { ...form.value, podRules }
}

function set(index: number, patch: Partial<PodRule>): void {
  setRules(form.value.podRules.map((r, i) => (i === index ? { ...r, ...patch } : r)))
}

function setLabel(index: number, labelIndex: number, field: 'key' | 'value', value: string): void {
  const rule = form.value.podRules[index]
  set(index, { matchLabels: rule.matchLabels.map((l, i) => (i === labelIndex ? { ...l, [field]: value } : l)) })
}

function setExpression(index: number, expressionIndex: number, expression: Expression<PodOperator>): void {
  const rule = form.value.podRules[index]
  set(index, { expressions: rule.expressions.map((e, i) => (i === expressionIndex ? expression : e)) })
}

/** A new rule: away from this workload's own pods on other nodes, when the pods have labels. */
function newRule(): PodRule {
  return {
    kind: 'anti-affinity',
    mode: 'preferred',
    weight: 100,
    topologyKey: props.topologyKeys[0] ?? 'kubernetes.io/hostname',
    matchLabels: Object.entries(props.podLabels).map(([key, value]) => ({ key, value })),
    expressions: [],
    kept: {},
  }
}
</script>

<template>
  <section class="space-y-3">
    <p class="text-xs text-muted-foreground">
      Place the pods next to or away from pods with these labels, in the same node, zone or other domain of the topology key.
      A rule sees pods of this namespace unless it names others (kept from YAML).
    </p>
    <div v-for="(rule, r) in form.podRules" :key="r" class="space-y-1.5 rounded-md border p-2" data-testid="affinity-pod-rule">
      <div class="flex flex-wrap items-center gap-1.5">
        <ChoiceMenu :model-value="rule.mode" :options="MODES" name="Rule" @update:model-value="v => set(r, { mode: v })" />
        <ChoiceMenu :model-value="rule.kind" :options="KINDS" name="Placement" @update:model-value="v => set(r, { kind: v })" />
        <span class="text-xs text-muted-foreground">pods with the labels, per</span>
        <Input
          :model-value="rule.topologyKey" class="h-8 min-w-40 flex-1 font-mono text-xs" placeholder="topology key"
          @update:model-value="v => set(r, { topologyKey: String(v) })"
        />
        <SuggestMenu :items="topologySuggestions" title="Topology keys of the nodes" @pick="v => set(r, { topologyKey: v })" />
        <label v-if="rule.mode === 'preferred'" class="flex items-center gap-1 text-xs text-muted-foreground">
          Weight
          <Input
            :model-value="rule.weight" type="number" min="1" max="100" class="h-8 w-16 text-xs"
            @update:model-value="v => { const w = parseWeight(v); if (w !== undefined) set(r, { weight: w }) }"
          />
        </label>
        <button type="button" class="ml-auto inline-flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground" aria-label="Remove the rule" @click="setRules(form.podRules.filter((_, j) => j !== r))">
          <X class="size-3.5" />
        </button>
      </div>
      <p v-if="!rule.topologyKey.trim()" class="text-xs text-destructive">A rule without a topology key is not written.</p>
      <p v-else-if="!podRuleSelects(rule)" class="text-xs text-destructive" data-testid="affinity-pod-rule-empty">
        {{ rule.kept.labelSelector ? 'No labels: the rule matches every pod.' : 'No labels: the rule matches no pods.' }}
      </p>

      <div v-for="(label, l) in rule.matchLabels" :key="`l${l}`" class="flex items-center gap-1.5" data-testid="affinity-pod-label">
        <Input :model-value="label.key" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="label" @update:model-value="v => setLabel(r, l, 'key', String(v))" />
        <SuggestMenu :items="labelKeySuggestions" title="Labels of this workload's pods" @pick="v => setLabel(r, l, 'key', v)" />
        <span class="text-muted-foreground">=</span>
        <Input :model-value="label.value" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="value" @update:model-value="v => setLabel(r, l, 'value', String(v))" />
        <SuggestMenu :items="labelValueSuggestions(label.key)" title="Value on this workload's pods" @pick="v => setLabel(r, l, 'value', v)" />
        <button type="button" class="inline-flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground" aria-label="Remove the label" @click="set(r, { matchLabels: rule.matchLabels.filter((_, j) => j !== l) })">
          <X class="size-3.5" />
        </button>
      </div>
      <ExpressionRow
        v-for="(expression, e) in rule.expressions" :key="`e${e}`"
        :model-value="expression" :operators="OPERATORS"
        @update:model-value="x => setExpression(r, e, x)"
        @remove="set(r, { expressions: rule.expressions.filter((_, j) => j !== e) })"
      />
      <div class="flex gap-2">
        <Button variant="ghost" size="sm" @click="set(r, { matchLabels: [...rule.matchLabels, { key: '', value: '' }] })"><Plus class="size-4" /> Label</Button>
        <Button variant="ghost" size="sm" @click="set(r, { expressions: [...rule.expressions, { key: '', operator: 'In', values: [] }] })"><Plus class="size-4" /> Condition</Button>
      </div>
    </div>
    <Button variant="outline" size="sm" data-testid="affinity-add-pod-rule" @click="setRules([...form.podRules, newRule()])">
      <Plus class="size-4" /> Add rule
    </Button>
  </section>
</template>
