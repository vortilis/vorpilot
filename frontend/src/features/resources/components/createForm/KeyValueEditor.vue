<script setup lang="ts">
/**
 * KeyValueEditor — rows of key/value pairs for a create-form field (labels,
 * annotations, a selector, ConfigMap / Secret data). Values are single-line or
 * multi-line. Emits a new array on every change; the parent owns the value.
 * A row with an id keeps its identity while keys are typed (formDoc map
 * drafts); a new row gets one.
 */
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { nextRowId } from '../../createForm/formDoc'

interface EditorRow {
  key: string
  value: string
  id?: number
}

const props = defineProps<{
  modelValue: EditorRow[]
  keyPlaceholder?: string
  valuePlaceholder?: string
  multiline?: boolean
  invalid?: boolean
  /** Keys shown read-only above the rows (a selector mirrored into pod labels). */
  locked?: readonly { key: string; value: string }[]
}>()

const emit = defineEmits<{ 'update:modelValue': [value: EditorRow[]] }>()

function update(index: number, patch: Partial<EditorRow>): void {
  emit('update:modelValue', props.modelValue.map((row, i) => (i === index ? { ...row, ...patch } : row)))
}

function add(): void {
  emit('update:modelValue', [...props.modelValue, { id: nextRowId(), key: '', value: '' }])
}

function remove(index: number): void {
  emit('update:modelValue', props.modelValue.filter((_, i) => i !== index))
}
</script>

<template>
  <div class="flex flex-col gap-2">
    <div v-for="row in locked ?? []" :key="`locked:${row.key}`" class="flex items-start gap-2">
      <Input :model-value="row.key" disabled class="w-2/5 font-mono" />
      <Input :model-value="row.value" disabled class="flex-1 font-mono" />
      <span class="size-9 shrink-0" />
    </div>
    <div v-for="(row, index) in modelValue" :key="row.id ?? index" class="flex items-start gap-2">
      <Input
        :model-value="row.key"
        :placeholder="keyPlaceholder ?? 'key'"
        :aria-invalid="invalid || undefined"
        class="w-2/5 font-mono"
        @update:model-value="update(index, { key: String($event) })"
      />
      <Textarea
        v-if="multiline"
        :model-value="row.value"
        :placeholder="valuePlaceholder ?? 'value'"
        rows="2"
        class="flex-1"
        @update:model-value="update(index, { value: $event })"
      />
      <Input
        v-else
        :model-value="row.value"
        :placeholder="valuePlaceholder ?? 'value'"
        class="flex-1 font-mono"
        @update:model-value="update(index, { value: String($event) })"
      />
      <Button variant="ghost" size="icon" class="shrink-0" title="Remove" @click="remove(index)">
        <X class="size-4" />
      </Button>
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="add">
      <Plus class="size-3.5" />
      Add
    </Button>
  </div>
</template>
