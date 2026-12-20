<script setup lang="ts">
/**
 * KeyPicker — a key of a ConfigMap or Secret (an env var from a key, a
 * volume's item): the keys of the picked object, read when the list is first
 * opened (useObjectKeys), or any typed key — the object may not exist yet or
 * may not be readable. Writes the key into the form's object at path.
 */
import { computed, inject, ref, useId, watch } from 'vue'
import SearchSelect from '@/components/SearchSelect.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, readText, writeValue } from '../../createForm/formDoc'
import { keysProblem, type KeySource, type ObjectKeys } from '../../composables/useObjectKeys'
import type { Path } from '../../createForm/objectPath'

const props = defineProps<{
  path: Path
  source: KeySource
  /** The picked ConfigMap or Secret; no keys to offer without one. */
  objectName: string
  keys: ObjectKeys
  /** Offer a ConfigMap's binaryData keys too (files of a volume; an env var cannot use them). */
  withBinary?: boolean
  label?: string
  required?: boolean
}>()

const { doc } = inject(FORM_DOC)!
const id = `key-picker-${useId()}`
const open = ref(false)

const value = computed({
  get: () => readText(doc, props.path, 'string'),
  set: (next: string) => writeValue(doc, props.path, next.trim() || undefined),
})
const entry = computed(() => props.keys.entry(props.source, props.objectName))
watch(open, next => {
  if (next && props.objectName) void props.keys.load(props.source, props.objectName)
})
const options = computed(() =>
  [...(entry.value?.keys ?? []), ...(props.withBinary ? entry.value?.binaryKeys ?? [] : [])].map(key => ({ value: key })))
const error = computed(() => fieldError(doc, props.path))
const note = computed(() => {
  if (!props.objectName) return `Pick the ${props.source === 'secrets' ? 'Secret' : 'ConfigMap'} to see its keys.`
  return keysProblem(props.source, entry.value?.status)
})
</script>

<template>
  <div class="flex flex-col gap-1.5">
    <label :for="id" class="text-sm font-medium">
      {{ label ?? 'Key' }}<span v-if="required" class="text-destructive"> *</span>
    </label>
    <SearchSelect
      :id="id"
      v-model="value"
      v-model:open="open"
      :options="options"
      :loading="entry?.status === 'loading'"
      placeholder="Choose or type a key…"
      empty-text="No keys."
      allow-typed
      :aria-invalid="Boolean(error) || undefined"
    />
    <p v-if="error" class="text-xs text-destructive">{{ error }}</p>
    <p v-else-if="note" class="text-xs text-muted-foreground">{{ note }}</p>
  </div>
</template>
