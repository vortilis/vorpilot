<script setup lang="ts">
/**
 * FormFieldInput — draws one field of a create form by its kind:
 * label, input, hint and its error. The same component serves curated forms
 * and the scalar, map and list nodes of forms built from a schema (see
 * SchemaObjectEditor), which add option labels and hidden (password) text.
 */
import { computed, useId } from 'vue'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Checkbox } from '@/components/ui/checkbox'
import KeyValueEditor from './KeyValueEditor.vue'
import ListEditor from './ListEditor.vue'
import type { FieldValue, FormField, KeyValue } from '../../createForm/fieldModel'

const props = defineProps<{
  field: FormField
  modelValue: FieldValue
  error?: string
}>()

const emit = defineEmits<{ 'update:modelValue': [value: FieldValue] }>()

const id = `create-field-${useId()}`
const invalid = computed(() => Boolean(props.error))

function set(value: FieldValue): void {
  emit('update:modelValue', value)
}
</script>

<template>
  <div class="flex flex-col gap-1.5">
    <label :for="id" class="text-sm font-medium">
      {{ field.label }}<span v-if="field.required" class="text-destructive"> *</span>
    </label>

    <Input
      v-if="field.kind === 'text' || field.kind === 'number'"
      :id="id"
      :model-value="String(modelValue ?? '')"
      :placeholder="field.placeholder"
      :type="field.secret ? 'password' : undefined"
      :inputmode="field.kind === 'number' ? 'numeric' : undefined"
      :aria-invalid="invalid || undefined"
      @update:model-value="set(String($event))"
    />

    <Textarea
      v-else-if="field.kind === 'multiline'"
      :id="id"
      :model-value="String(modelValue ?? '')"
      :placeholder="field.placeholder"
      rows="3"
      :aria-invalid="invalid || undefined"
      @update:model-value="set($event)"
    />

    <select
      v-else-if="field.kind === 'select'"
      :id="id"
      :value="String(modelValue ?? '')"
      class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm focus:outline-hidden focus:ring-2 focus:ring-ring"
      @change="set(($event.target as HTMLSelectElement).value)"
    >
      <option v-for="option in field.options" :key="option" :value="option">{{ field.optionLabels?.[option] ?? option }}</option>
    </select>

    <div v-else-if="field.kind === 'boolean'" class="flex items-center gap-2">
      <Checkbox :id="id" :model-value="Boolean(modelValue)" @update:model-value="set(Boolean($event))" />
    </div>

    <KeyValueEditor
      v-else-if="field.kind === 'keyValue' || field.kind === 'env'"
      :model-value="modelValue as KeyValue[]"
      :key-placeholder="field.kind === 'env' ? 'NAME' : 'key'"
      :multiline="field.multilineValues"
      :invalid="invalid"
      @update:model-value="set($event)"
    />

    <ListEditor
      v-else-if="field.kind === 'stringList' || field.kind === 'ports'"
      :model-value="modelValue as string[]"
      :placeholder="field.kind === 'ports' ? '8080' : field.placeholder"
      :numeric="field.kind === 'ports'"
      :invalid="invalid"
      @update:model-value="set($event)"
    />

    <p v-if="error" class="text-xs text-destructive">{{ error }}</p>
    <p v-else-if="field.hint" class="text-xs text-muted-foreground">{{ field.hint }}</p>
  </div>
</template>
