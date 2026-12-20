<script setup lang="ts">
/**
 * SubjectEditor — one subject of a binding: its kind (ServiceAccount, User,
 * Group), then a ServiceAccount's namespace and name (ServiceAccountSubject)
 * or a User's or Group's name, typed or picked from the names the cluster's
 * bindings use. A switch of kind removes the other kind's fields. Under it,
 * whom the subject stands for when that is wider than it reads, and a
 * ServiceAccount of another namespace getting the permissions here.
 */
import { computed, inject } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import SearchSelect from '@/components/SearchSelect.vue'
import ServiceAccountSubject from './ServiceAccountSubject.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, writeValue } from '../../createForm/formDoc'
import {
  SUBJECT_KINDS, subjectNote, subjectPath, subjectRisk, type SubjectKind,
} from '../../createForm/bindingKinds'
import type { BindingForm } from '../../composables/useBindingForm'

const props = defineProps<{
  form: BindingForm
  index: number
  clusterId: string
}>()

const { doc } = inject(FORM_DOC)!

const path = computed(() => subjectPath(props.index))
const subject = computed(() => props.form.subjects.value[props.index])
const kind = computed<SubjectKind>({
  get: () => subject.value?.kind ?? 'ServiceAccount',
  set: next => props.form.chooseSubjectKind(props.index, next),
})
const nameModel = computed({
  get: () => subject.value?.name ?? '',
  set: (next: string) => writeValue(doc, [...path.value, 'name'], next.trim() || undefined),
})
const nameOptions = computed(() => (kind.value === 'ServiceAccount' ? [] : props.form.nameSuggestions(kind.value).map(value => ({ value }))))
const nameError = computed(() => fieldError(doc, [...path.value, 'name']))
const note = computed(() => (subject.value ? subjectNote(subject.value, props.form.kind, props.form.namespace.value) : null))
const risk = computed(() => (subject.value ? subjectRisk(subject.value) : null))
</script>

<template>
  <div class="flex flex-col gap-1.5 rounded-md border border-border p-3" data-testid="binding-subject">
    <div class="flex items-start gap-3">
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Kind</span>
        <ChoiceMenu v-model="kind" name="Subject kind" :options="SUBJECT_KINDS" />
      </div>
      <ServiceAccountSubject v-if="kind === 'ServiceAccount'" :form="form" :index="index" :cluster-id="clusterId" />
      <div v-else class="flex flex-1 flex-col gap-1.5">
        <span class="text-sm font-medium">Name<span class="text-destructive"> *</span></span>
        <SearchSelect
          v-model="nameModel" :options="nameOptions" allow-typed
          :placeholder="kind === 'User' ? 'Choose or type a user…' : 'Choose or type a group…'" data-testid="subject-name"
        />
        <p v-if="nameError" class="text-xs text-destructive">{{ nameError }}</p>
      </div>
      <Button variant="ghost" size="sm" class="mt-6" :aria-label="`Remove subject ${index + 1}`" @click="form.removeSubject(index)">
        <X class="size-3.5" />
      </Button>
    </div>
    <PathErrors :paths="[path]" />
    <p v-if="note" class="text-xs text-muted-foreground" data-testid="subject-note">{{ note }}</p>
    <p v-if="risk" class="text-xs text-status-warning" data-testid="subject-risk">{{ risk.text }}</p>
  </div>
</template>
