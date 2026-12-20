<script setup lang="ts" generic="Op extends string">
/**
 * ExpressionRow — one condition of a node term or a label selector: key,
 * operator, values (comma-separated; hidden for Exists / DoesNotExist), with
 * label keys and values suggested when the row is given some: the nodes' in
 * the Affinity dialog (with their node counts), the namespaces' names in a
 * NetworkPolicy's namespace selector (no counts). The menus' titles come with
 * the suggestions.
 */
import { computed } from 'vue'
import { X } from 'lucide-vue-next'
import { Input } from '@/components/ui/input'
import { expressionValues, takesValues, type Expression } from './affinityModel'
import { labelKeyItems, labelValueItems } from './nodeScheduling'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import SuggestMenu from './SuggestMenu.vue'

const props = withDefaults(defineProps<{
  operators: readonly Op[]
  /** Label key → value → count, for suggestions; absent: none. */
  labels?: Map<string, Map<string, number>>
  /** false: the counts mean nothing here and are not shown. */
  counted?: boolean
  keyTitle?: string
  valueTitle?: string
}>(), { counted: true, keyTitle: 'Label keys of the nodes', valueTitle: 'Values on the nodes' })

const expression = defineModel<Expression<Op>>({ required: true })
const emit = defineEmits<{ remove: [] }>()

const operatorOptions = computed(() => props.operators.map(op => ({ value: op, label: op })))
const keySuggestions = computed(() => labelKeyItems(props.labels, props.counted))
const valueSuggestions = computed(() => labelValueItems(props.labels, expression.value.key, props.counted))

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
    <SuggestMenu :items="keySuggestions" :title="keyTitle" @pick="v => set('key', v)" />
    <ChoiceMenu :model-value="expression.operator" :options="operatorOptions" name="Operator" @update:model-value="v => set('operator', v)" />
    <template v-if="takesValues(expression.operator)">
      <Input v-model="valuesText" class="h-8 min-w-0 flex-1 font-mono text-xs" placeholder="values, comma-separated" />
      <SuggestMenu :items="valueSuggestions" :title="valueTitle" @pick="addValue" />
    </template>
    <span v-else class="flex-1" />
    <button type="button" class="inline-flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground" aria-label="Remove the condition" @click="emit('remove')">
      <X class="size-3.5" />
    </button>
  </div>
</template>
