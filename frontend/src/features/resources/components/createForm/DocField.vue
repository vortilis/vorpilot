<script setup lang="ts">
/**
 * DocField — one field of a create form that edits the form's object
 * directly (formDoc.ts) at a path: label, input, hint, error. Kinds:
 *   - text / multiline: typed text (valueTypes.ts); invalid text is kept as a
 *     draft and shown with its error, never written into the object;
 *   - choice: one of options through ChoiceMenu ("" = not set);
 *   - map: rows of key/value (labels, selectors), kept as a draft so order
 *     and half-typed rows survive; the object gets the valid ones;
 *   - list: a list of scalars (command, args).
 * The state comes from the injected FormDocContext; hand-made sections and
 * the schema's "Other fields" draw their leaves with it.
 */
import { computed, inject, useId } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import KeyValueEditor from './KeyValueEditor.vue'
import ListEditor from './ListEditor.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import {
  fieldError, readItems, readRows, readText, writeItems, writeRows, writeText, writeValue, type Row,
} from '../../createForm/formDoc'
import { parseText, type ValueRules, type ValueType } from '../../createForm/valueTypes'
import type { Path } from '../../createForm/objectPath'
import type { ChoiceOption } from '../../createForm/formDocContext'

const props = withDefaults(defineProps<{
  path: Path
  label: string
  kind?: 'text' | 'multiline' | 'choice' | 'map' | 'list'
  type?: ValueType
  rules?: ValueRules
  required?: boolean
  placeholder?: string
  hint?: string
  secret?: boolean
  options?: readonly ChoiceOption[]
  keyPlaceholder?: string
  valuePlaceholder?: string
  multilineValues?: boolean
  /** map / list: keep {} or [] when emptied (the schema requires it). */
  keepEmpty?: boolean
  /** map: read-only rows above the editable ones. */
  locked?: readonly { key: string; value: string }[]
  /** Shows a remove button (an optional field the user added). */
  removable?: boolean
  /** Rendered in a monospace font (names, paths). */
  mono?: boolean
}>(), { kind: 'text', type: 'string' })

const emit = defineEmits<{ remove: [] }>()

const { doc } = inject(FORM_DOC)!
const id = `doc-field-${useId()}`

const error = computed(() => fieldError(doc, props.path))
const invalid = computed(() => Boolean(error.value))

const text = computed(() => readText(doc, props.path, props.type))
function setText(next: string | number): void {
  writeText(doc, props.path, props.type, String(next), props.rules)
}

const choice = computed(() => text.value)
function setChoice(next: string): void {
  const parsed = parseText(props.type, next, props.rules)
  writeValue(doc, props.path, parsed.ok ? parsed.value : next)
}

const rows = computed(() => readRows(doc, props.path))
function setRows(next: { key: string; value: string; id?: number }[]): void {
  const withIds: Row[] = next.map((row, index) => ({ id: row.id ?? -(index + 1), key: row.key, value: row.value }))
  writeRows(doc, props.path, withIds, { valueType: props.type, keepEmpty: props.keepEmpty })
}

const items = computed(() => readItems(doc, props.path, props.type))
function setItems(next: string[]): void {
  writeItems(doc, props.path, next, props.type, { keepEmpty: props.keepEmpty })
}
</script>

<template>
  <div class="relative flex flex-col gap-1.5">
    <div class="flex items-center justify-between gap-2">
      <label :for="id" class="text-sm font-medium">
        {{ label }}<span v-if="required" class="text-destructive"> *</span>
      </label>
      <Button
        v-if="removable"
        variant="ghost" size="icon" class="size-6" :title="`Remove ${label}`"
        @click="emit('remove')"
      >
        <X class="size-3.5" />
      </Button>
    </div>

    <Input
      v-if="kind === 'text'"
      :id="id"
      :model-value="text"
      :placeholder="placeholder"
      :type="secret ? 'password' : undefined"
      :autocomplete="secret ? 'new-password' : undefined"
      :data-1p-ignore="secret || undefined"
      :data-lpignore="secret || undefined"
      :inputmode="type === 'integer' || type === 'octal' ? 'numeric' : undefined"
      :aria-invalid="invalid || undefined"
      :class="mono ? 'font-mono' : undefined"
      @update:model-value="setText"
    />

    <Textarea
      v-else-if="kind === 'multiline'"
      :id="id"
      :model-value="text"
      :placeholder="placeholder"
      rows="3"
      :aria-invalid="invalid || undefined"
      @update:model-value="setText"
    />

    <ChoiceMenu
      v-else-if="kind === 'choice'"
      :id="id"
      wide
      :name="label"
      :invalid="invalid"
      :options="options ?? []"
      :model-value="choice"
      @update:model-value="setChoice"
    />

    <KeyValueEditor
      v-else-if="kind === 'map'"
      :model-value="rows"
      :key-placeholder="keyPlaceholder"
      :value-placeholder="valuePlaceholder"
      :multiline="multilineValues"
      :locked="locked"
      :invalid="invalid"
      @update:model-value="setRows"
    />

    <ListEditor
      v-else-if="kind === 'list'"
      :model-value="items"
      :placeholder="placeholder"
      :numeric="type === 'integer'"
      :invalid="invalid"
      @update:model-value="setItems"
    />

    <p v-if="error" class="text-xs text-destructive" data-testid="doc-field-error">{{ error }}</p>
    <p v-else-if="hint" class="text-xs text-muted-foreground">{{ hint }}</p>
  </div>
</template>
