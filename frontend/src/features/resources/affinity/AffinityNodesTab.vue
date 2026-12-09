<script setup lang="ts">
/**
 * AffinityNodesTab — the Nodes tab of the Affinity dialog: nodeSelector
 * (key = value, every one must match), required node affinity (groups joined
 * by OR, conditions in a group by AND) and preferred node affinity (a weight
 * 1–100 per group). Label keys and values come suggested from the nodes.
 */
import { computed } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import type { AffinityForm, Expression, NodeOperator, NodeTerm } from './affinityModel'
import { labelKeyItems, labelValueItems } from './nodeScheduling'
import { parseWeight } from './weight'
import ExpressionRow from './ExpressionRow.vue'
import SuggestMenu from './SuggestMenu.vue'

const props = defineProps<{ labels: Map<string, Map<string, number>> }>()
const form = defineModel<AffinityForm>({ required: true })

const OPERATORS: NodeOperator[] = ['In', 'NotIn', 'Exists', 'DoesNotExist', 'Gt', 'Lt']
const newExpression = (): Expression => ({ key: '', operator: 'In', values: [] })

const keySuggestions = computed(() => labelKeyItems(props.labels))
const valueSuggestions = (key: string) => labelValueItems(props.labels, key)

function update(patch: Partial<AffinityForm>): void {
  form.value = { ...form.value, ...patch }
}

function setSelector(index: number, field: 'key' | 'value', value: string): void {
  update({ nodeSelector: form.value.nodeSelector.map((e, i) => (i === index ? { ...e, [field]: value } : e)) })
}

function setTerm<T extends NodeTerm>(list: 'required' | 'preferred', index: number, term: T): void {
  update({ [list]: (form.value[list] as T[]).map((t, i) => (i === index ? term : t)) })
}

function setExpression(list: 'required' | 'preferred', termIndex: number, index: number, expression: Expression): void {
  const term = form.value[list][termIndex]
  setTerm(list, termIndex, { ...term, expressions: term.expressions.map((e, i) => (i === index ? expression : e)) })
}

function removeExpression(list: 'required' | 'preferred', termIndex: number, index: number): void {
  const term = form.value[list][termIndex]
  setTerm(list, termIndex, { ...term, expressions: term.expressions.filter((_, i) => i !== index) })
}

function addExpression(list: 'required' | 'preferred', termIndex: number): void {
  const term = form.value[list][termIndex]
  setTerm(list, termIndex, { ...term, expressions: [...term.expressions, newExpression()] })
}
</script>

<template>
  <div class="space-y-5">
    <section class="space-y-2">
      <h3 class="text-sm font-medium">Node selector</h3>
      <p class="text-xs text-muted-foreground">Pods run only on nodes that have every one of these labels.</p>
      <div v-for="(entry, i) in form.nodeSelector" :key="i" class="flex items-center gap-1.5" data-testid="affinity-selector-row">
        <Input :model-value="entry.key" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="key" @update:model-value="v => setSelector(i, 'key', String(v))" />
        <SuggestMenu :items="keySuggestions" title="Label keys of the nodes" @pick="v => setSelector(i, 'key', v)" />
        <span class="text-muted-foreground">=</span>
        <Input :model-value="entry.value" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="value" @update:model-value="v => setSelector(i, 'value', String(v))" />
        <SuggestMenu :items="valueSuggestions(entry.key)" title="Values on the nodes" @pick="v => setSelector(i, 'value', v)" />
        <button type="button" class="inline-flex size-8 items-center justify-center rounded-md text-muted-foreground hover:bg-accent" aria-label="Remove the label" @click="update({ nodeSelector: form.nodeSelector.filter((_, j) => j !== i) })">
          <X class="size-3.5" />
        </button>
      </div>
      <Button variant="outline" size="sm" data-testid="affinity-add-selector" @click="update({ nodeSelector: [...form.nodeSelector, { key: '', value: '' }] })">
        <Plus class="size-4" /> Add label
      </Button>
    </section>

    <section class="space-y-2">
      <h3 class="text-sm font-medium">Required node affinity</h3>
      <p class="text-xs text-muted-foreground">Pods run only on nodes that match one of the groups; every condition of a group must hold.</p>
      <template v-for="(term, t) in form.required" :key="`r${t}`">
        <p v-if="t > 0" class="text-xs font-medium text-muted-foreground">OR</p>
        <div class="space-y-1.5 rounded-md border p-2" data-testid="affinity-required-term">
          <ExpressionRow
            v-for="(expression, i) in term.expressions" :key="i"
            :model-value="expression" :operators="OPERATORS" :labels="labels"
            @update:model-value="e => setExpression('required', t, i, e)"
            @remove="removeExpression('required', t, i)"
          />
          <div class="flex gap-2">
            <Button variant="ghost" size="sm" @click="addExpression('required', t)"><Plus class="size-4" /> Condition</Button>
            <Button variant="ghost" size="sm" @click="update({ required: form.required.filter((_, j) => j !== t) })">Remove group</Button>
          </div>
        </div>
      </template>
      <Button variant="outline" size="sm" data-testid="affinity-add-required" @click="update({ required: [...form.required, { expressions: [newExpression()], kept: {} }] })">
        <Plus class="size-4" /> Add group
      </Button>
    </section>

    <section class="space-y-2">
      <h3 class="text-sm font-medium">Preferred node affinity</h3>
      <p class="text-xs text-muted-foreground">The scheduler favours nodes that match a group, by its weight; pods still run elsewhere.</p>
      <div v-for="(term, t) in form.preferred" :key="`p${t}`" class="space-y-1.5 rounded-md border p-2" data-testid="affinity-preferred-term">
        <label class="flex items-center gap-2 text-xs text-muted-foreground">
          Weight
          <Input
            :model-value="term.weight" type="number" min="1" max="100" class="h-8 w-20 text-xs"
            @update:model-value="v => { const w = parseWeight(v); if (w !== undefined) setTerm('preferred', t, { ...term, weight: w }) }"
          />
        </label>
        <ExpressionRow
          v-for="(expression, i) in term.expressions" :key="i"
          :model-value="expression" :operators="OPERATORS" :labels="labels"
          @update:model-value="e => setExpression('preferred', t, i, e)"
          @remove="removeExpression('preferred', t, i)"
        />
        <div class="flex gap-2">
          <Button variant="ghost" size="sm" @click="addExpression('preferred', t)"><Plus class="size-4" /> Condition</Button>
          <Button variant="ghost" size="sm" @click="update({ preferred: form.preferred.filter((_, j) => j !== t) })">Remove group</Button>
        </div>
      </div>
      <Button variant="outline" size="sm" @click="update({ preferred: [...form.preferred, { weight: 50, expressions: [newExpression()], kept: {} }] })">
        <Plus class="size-4" /> Add preferred group
      </Button>
    </section>
  </div>
</template>
