<script setup lang="ts" generic="Op extends string">
/**
 * ExpressionRow — one condition of a node term or a pod label selector: key,
 * operator, values (comma-separated; hidden for Exists / DoesNotExist), with
 * the nodes' label keys and values suggested when the row is about nodes.
 */
import { computed } from 'vue'
import { X } from 'lucide-vue-next'
import { Input } from '@/components/ui/input'
import { expressionValues, takesValues, type Expression } from './affinityModel'
import { labelKeyItems, labelValueItems } from './nodeScheduling'
import ChoiceMenu from './ChoiceMenu.vue'
import SuggestMenu from './SuggestMenu.vue'

const props = defineProps<{
  operators: readonly Op[]
  /** Node label key → value → node count, for suggestions; absent for pod labels. */
  labels?: Map<string, Map<string, number>>
}>()

const expression = defineModel<Expression<Op>>({ required: true })
const emit = defineEmits<{ remove: [] }>()

const operatorOptions = computed(() => props.operators.map(op => ({ value: op, label: op })))
const keySuggestions = computed(() => labelKeyItems(props.labels))
const valueSuggestions = computed(() => labelValueItems(props.labels, expression.value.key))

// Kept as typed (a trailing comma stays while typing) and marked typed:
// spaces and empty values are dropped when the condition is checked and
// written. Values as read (an empty label value is valid) stay as they are.
const valuesText = computed({
  get: () => expression.value.values.join(','),
  set: (text: string) => { expression.value = { ...expression.value, values: text === '' ? [] : text.split(','), typed: true } },
})

function set<K extends keyof Expression<Op>>(field: K, value: Expression<Op>[K]): void {
  expression.value = { ...expression.value, [field]: value }
}

function addValue(value: string): void {
  const current = expressionValues(expression.value)
  if (!current.includes(value)) expression.value = { ...expression.value, values: [...current, value] }
}
</script>

<template>
  <div class="flex items-center gap-1.5" data-testid="affinity-expression">
    <Input :model-value="expression.key" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="key" @update:model-value="v => set('key', String(v))" />
    <SuggestMenu :items="keySuggestions" title="Label keys of the nodes" @pick="v => set('key', v)" />
    <ChoiceMenu :model-value="expression.operator" :options="operatorOptions" name="Operator" @update:model-value="v => set('operator', v)" />
    <template v-if="takesValues(expression.operator)">
      <Input v-model="valuesText" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="values, comma-separated" />
      <SuggestMenu :items="valueSuggestions" title="Values on the nodes" @pick="addValue" />
    </template>
    <span v-else class="flex-1" />
    <button type="button" class="inline-flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground" aria-label="Remove the condition" @click="emit('remove')">
      <X class="size-3.5" />
    </button>
  </div>
</template>
