<script setup lang="ts">
/**
 * ListEditor — a list of single-line strings for a create-form field (command,
 * arguments, a list drawn from a schema). Emits a new array on every change.
 */
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

const props = defineProps<{
  modelValue: string[]
  placeholder?: string
  numeric?: boolean
  invalid?: boolean
}>()

const emit = defineEmits<{ 'update:modelValue': [value: string[]] }>()

function update(index: number, value: string): void {
  emit('update:modelValue', props.modelValue.map((item, i) => (i === index ? value : item)))
}

function add(): void {
  emit('update:modelValue', [...props.modelValue, ''])
}

function remove(index: number): void {
  emit('update:modelValue', props.modelValue.filter((_, i) => i !== index))
}
</script>

<template>
  <div class="flex flex-col gap-2">
    <div v-for="(item, index) in modelValue" :key="index" class="flex items-center gap-2">
      <Input
        :model-value="item"
        :placeholder="placeholder"
        :inputmode="numeric ? 'numeric' : undefined"
        :aria-invalid="invalid || undefined"
        class="flex-1 font-mono"
        @update:model-value="update(index, String($event))"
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
