<script setup lang="ts">
/**
 * ObjectPicker — a field that names an object of the cluster (a ConfigMap, a
 * PVC, a ServiceAccount): a searchable list read when it is first opened
 * (usePickerList), where any typed name can be used too — the object may not
 * exist yet, or the list may not be readable. Writes the name into the form's
 * object at path; an optional one can be cleared. A picked name that the list
 * (re-read after a namespace change) does not hold is pointed out.
 */
import { computed, inject, ref, useId, watch } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import SearchSelect from '@/components/SearchSelect.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, readText, writeValue } from '../../createForm/formDoc'
import { pickerProblem, MAX_NAMES, type PickerList } from '../../composables/usePickerList'
import type { Path } from '../../createForm/objectPath'

const props = defineProps<{
  path: Path
  label: string
  picker: PickerList
  required?: boolean
  hint?: string
  placeholder?: string
  /** The page says a name that is not there itself (with what follows from it), so the picker does not. */
  pageSaysMissing?: boolean
}>()

const { doc } = inject(FORM_DOC)!
const id = `object-picker-${useId()}`

const value = computed({
  get: () => readText(doc, props.path, 'string'),
  set: (next: string) => writeValue(doc, props.path, next.trim() || undefined),
})
const open = ref(false)
// The list is read on the first opening — or, once a name is picked, as soon
// as it is gone (a namespace change), to say whether the name is still there.
watch(open, next => {
  if (next) props.picker.open()
})
watch(
  [() => props.picker.status.value, value],
  ([status, name]) => {
    if (status === 'idle' && name) props.picker.open()
  },
  { immediate: true },
)
const options = computed(() => props.picker.names.value.map(name => {
  const note = props.picker.notes.value[name]
  return note ? { value: name, label: `${name} (${note})` } : { value: name }
}))
const error = computed(() => fieldError(doc, props.path))
const missing = computed(() =>
  !props.pageSaysMissing && Boolean(value.value) && props.picker.status.value === 'ready' && !props.picker.truncated.value
  && !props.picker.names.value.includes(value.value))
const note = computed(() => {
  // A list that could not be read keeps the field's own hint too (what an empty value means).
  const problem = pickerProblem(props.picker.status.value)
  if (problem) return props.hint ? `${problem} ${props.hint}` : problem
  if (missing.value) return `"${value.value}" is not here; it may not exist yet.`
  if (props.picker.truncated.value) return `Showing the first ${MAX_NAMES}; type a name to use another.`
  return props.hint
})
</script>

<template>
  <div class="flex flex-col gap-1.5">
    <label :for="id" class="text-sm font-medium">
      {{ label }}<span v-if="required" class="text-destructive"> *</span>
    </label>
    <div class="flex items-center gap-1">
      <SearchSelect
        :id="id"
        v-model="value"
        v-model:open="open"
        :options="options"
        :loading="picker.status.value === 'loading'"
        :placeholder="placeholder ?? 'Choose or type a name…'"
        empty-text="None here."
        allow-typed
        :aria-invalid="Boolean(error) || undefined"
      />
      <Button
        v-if="!required && value"
        variant="ghost" size="icon" class="size-8 shrink-0" :title="`Clear ${label}`"
        @click="value = ''"
      >
        <X class="size-3.5" />
      </Button>
    </div>
    <p v-if="error" class="text-xs text-destructive">{{ error }}</p>
    <p v-else-if="note" class="text-xs" :class="missing ? 'text-status-warning' : 'text-muted-foreground'">{{ note }}</p>
  </div>
</template>
