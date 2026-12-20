<script setup lang="ts">
/**
 * LabelSelectorEditor — a label selector at a path of the form's object
 * (formDoc.ts): its labels (matchLabels, a map field) and its conditions
 * (matchExpressions), each drawn by the Affinity dialog's ExpressionRow over
 * the object — there is one condition editor in the app. A condition's values
 * are an items draft at its values path, so a trailing comma survives typing;
 * Exists and DoesNotExist remove the values. Errors land under the row they
 * are about. What an empty selector means here is said under it (empty is a
 * value: the form keeps {}); a "Fill from a workload" button and the lines
 * about what it selects come in the slots.
 */
import { computed, inject } from 'vue'
import { Plus } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import ExpressionRow from '../../affinity/ExpressionRow.vue'
import { takesValues, type Expression, type PodOperator } from '../../affinity/affinityModel'
import { FORM_DOC } from '../../createForm/formDocContext'
import {
  addElement, readItems, readText, removeElement, removeField, writeItems, writeText, writeValue,
} from '../../createForm/formDoc'
import { getAt, type Path } from '../../createForm/objectPath'
import { keyedElements } from '../../createForm/itemIds'
import { NAMESPACE_NAME_LABEL, SELECTOR_OPERATORS, isEmptySelector } from '../../createForm/labelSelectors'

const props = defineProps<{
  path: Path
  title: string
  /** What an empty selector selects here: "Empty: every pod in the namespace."; '' when the page says it itself. */
  emptyText: string
  /** Label key → value → count, suggested in the conditions (namespaces' or ClusterRoles' labels). */
  suggestions?: Map<string, Map<string, number>>
  /** Offers "Namespaces by name": a condition on the namespace's name label. */
  byName?: boolean
  /** The title of the suggested values (what the suggestions count). */
  valueTitle?: string
}>()

const { doc } = inject(FORM_DOC)!

const expressionsPath = computed<Path>(() => [...props.path, 'matchExpressions'])
const conditions = computed(() => keyedElements(getAt(doc.object, expressionsPath.value)))
const empty = computed(() => isEmptySelector(getAt(doc.object, props.path)))

function expressionAt(index: number): Expression<PodOperator> {
  const at = [...expressionsPath.value, index]
  const operator = getAt(doc.object, [...at, 'operator'])
  return {
    key: readText(doc, [...at, 'key'], 'string'),
    operator: (typeof operator === 'string' ? operator : 'In') as PodOperator,
    values: readItems(doc, [...at, 'values'], 'string'),
    typed: true,
  }
}

/** Writes what the row changed: its key, its operator (values go with Exists), its values. */
function setExpression(index: number, next: Expression<PodOperator>): void {
  const at = [...expressionsPath.value, index]
  const current = expressionAt(index)
  if (next.key !== current.key) writeText(doc, [...at, 'key'], 'string', next.key)
  if (next.operator !== current.operator) {
    writeValue(doc, [...at, 'operator'], next.operator)
    if (!takesValues(next.operator)) removeField(doc, [...at, 'values'])
  }
  if (takesValues(next.operator) && next.values.join(',') !== current.values.join(',')) {
    writeItems(doc, [...at, 'values'], next.values, 'string')
  }
}

function addCondition(key?: string): void {
  addElement(doc, expressionsPath.value, key ? { key, operator: 'In' } : { operator: 'In' })
}

function removeCondition(index: number): void {
  removeElement(doc, expressionsPath.value, index)
}

const rowPaths = (index: number): Path[] => {
  const at = [...expressionsPath.value, index]
  return [at, [...at, 'key'], [...at, 'operator'], [...at, 'values']]
}
</script>

<template>
  <section class="flex flex-col gap-2">
    <div class="flex items-end justify-between gap-4">
      <h3 class="text-sm font-medium">{{ title }}</h3>
      <slot name="actions" />
    </div>
    <PathErrors :paths="[path]" />
    <DocField :path="[...path, 'matchLabels']" label="Match labels" kind="map" key-placeholder="app" value-placeholder="web" />
    <div v-if="conditions.length > 0" class="flex flex-col gap-1.5">
      <span class="text-sm font-medium">Conditions</span>
      <template v-for="{ key, index } in conditions" :key="key">
        <ExpressionRow
          :model-value="expressionAt(index)"
          :operators="SELECTOR_OPERATORS"
          :labels="suggestions"
          :counted="false"
          key-title="Label keys"
          :value-title="valueTitle ?? 'Namespaces'"
          @update:model-value="next => setExpression(index, next)"
          @remove="removeCondition(index)"
        />
        <PathErrors :paths="rowPaths(index)" />
      </template>
    </div>
    <PathErrors :paths="[expressionsPath]" />
    <div class="flex flex-wrap gap-2">
      <Button variant="outline" size="sm" @click="addCondition()">
        <Plus class="size-3.5" />
        Add condition
      </Button>
      <Button v-if="byName" variant="outline" size="sm" @click="addCondition(NAMESPACE_NAME_LABEL)">
        <Plus class="size-3.5" />
        Namespaces by name
      </Button>
    </div>
    <p v-if="empty && emptyText" class="text-xs text-muted-foreground" data-testid="selector-empty">{{ emptyText }}</p>
    <slot />
  </section>
</template>
