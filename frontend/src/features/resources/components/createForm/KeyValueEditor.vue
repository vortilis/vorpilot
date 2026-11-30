<script setup lang="ts">
/**
 * KeyValueEditor — rows of key/value pairs for a create-form field (labels,
 * selector, env, ConfigMap / Secret data). Values are single-line or
 * multi-line. Emits a new array on every change; the parent owns the value.
 */
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import type { KeyValue } from '../../createForm/fieldModel'

const props = defineProps<{
  modelValue: KeyValue[]
  keyPlaceholder?: string
  multiline?: boolean
  invalid?: boolean
}>()

const emit = defineEmits<{ 'update:modelValue': [value: KeyValue[]] }>()

function update(index: number, patch: Partial<KeyValue>): void {
  emit('update:modelValue', props.modelValue.map((row, i) => (i === index ? { ...row, ...patch } : row)))
}

function add(): void {
  emit('update:modelValue', [...props.modelValue, { key: '', value: '' }])
}

function remove(index: number): void {
  emit('update:modelValue', props.modelValue.filter((_, i) => i !== index))
}
</script>

<template>
  <div class="flex flex-col gap-2">
    <div v-for="(row, index) in modelValue" :key="index" class="flex items-start gap-2">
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
        placeholder="value"
        rows="2"
        class="flex-1"
        @update:model-value="update(index, { value: $event })"
      />
      <Input
        v-else
        :model-value="row.value"
        placeholder="value"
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
