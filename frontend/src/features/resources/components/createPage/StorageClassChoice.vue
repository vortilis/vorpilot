<script setup lang="ts">
/**
 * StorageClassChoice — a claim's StorageClass (a PVC, a StatefulSet's claim
 * template): the cluster's default — named when the list says which —, none
 * (static volumes only: storageClassName ""), or one picked from the
 * cluster's classes. The list is read when this mounts, so the default can be
 * named at once; "no default" is said only of a list read in full. hint: a
 * line the page adds about the class (when the volume is made).
 */
import { computed, inject, onMounted } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import {
  classModeOf, defaultClassLabel, defaultClassOf, noDefaultClass, setClassMode, type ClassMode,
} from '../../createForm/pvcKinds'
import type { Path } from '../../createForm/objectPath'
import type { PickerList } from '../../composables/usePickerList'

const props = defineProps<{
  /** The claim spec's storageClassName. */
  path: Path
  classes: PickerList
  hint?: string
}>()

const { doc } = inject(FORM_DOC)!

onMounted(() => props.classes.open())

const defaults = computed(() => defaultClassOf({
  status: props.classes.status.value, truncated: props.classes.truncated.value,
  names: props.classes.names.value, notes: props.classes.notes.value,
}))

const options = computed<{ value: ClassMode; label: string }[]>(() => [
  { value: 'default', label: defaultClassLabel(defaults.value) },
  { value: 'none', label: 'No class (static volumes only)' },
  { value: 'named', label: 'A class…' },
])

const mode = computed({
  get: () => classModeOf(doc, props.path),
  set: (next: ClassMode) => setClassMode(doc, props.path, next),
})

const note = computed(() => {
  if (mode.value === 'default' && noDefaultClass(defaults.value)) {
    return 'The cluster has no default class: the claim waits for a volume that matches it.'
  }
  return props.hint ?? ''
})
</script>

<template>
  <div class="flex flex-col gap-1.5" data-testid="storage-class">
    <span class="text-sm font-medium">StorageClass</span>
    <ChoiceMenu v-model="mode" wide name="StorageClass" :options="options" />
    <PathErrors v-if="mode !== 'named'" :paths="[path]" />
    <ObjectPicker v-if="mode === 'named'" :path="path" label="Class" :picker="classes" required />
    <p v-if="note" class="text-xs text-muted-foreground" data-testid="storage-class-note">{{ note }}</p>
  </div>
</template>
