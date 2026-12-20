<script setup lang="ts">
/**
 * ServiceAccountSubject — a ServiceAccount subject of a binding: its
 * namespace (a namespace of the cluster or one typed) and its name, picked
 * from the ServiceAccounts of that namespace. The row has its own list, made
 * while the row is a ServiceAccount and read again when its namespace
 * changes. Picking a namespace here stops it following the binding's
 * (useBindingForm). In a RoleBinding an empty namespace reads as the
 * binding's own.
 */
import { computed, inject } from 'vue'
import SearchSelect from '@/components/SearchSelect.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import { useContextStore } from '@/stores/contextStore'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, writeValue } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import { subjectPath } from '../../createForm/bindingKinds'
import { PICKERS, usePickerList } from '../../composables/usePickerList'
import type { BindingForm } from '../../composables/useBindingForm'

const props = defineProps<{
  form: BindingForm
  index: number
  clusterId: string
}>()

const { doc } = inject(FORM_DOC)!
const context = useContextStore()

const path = computed(() => subjectPath(props.index))
const namespaceModel = computed({
  get: () => String(getAt(doc.object, [...path.value, 'namespace']) ?? ''),
  set: (next: string) => {
    writeValue(doc, [...path.value, 'namespace'], next.trim() || undefined)
    props.form.markNamespacePicked(props.index)
  },
})
/** Where the ServiceAccount is looked for: its namespace, or the binding's when empty in a RoleBinding. */
const listNamespace = computed(() => namespaceModel.value || (props.form.kind === 'RoleBinding' ? props.form.namespace.value : ''))
const picker = usePickerList(props.clusterId, listNamespace, PICKERS.serviceAccounts)
const namespaceOptions = computed(() => context.namespaces.map(value => ({ value })))
const namespaceError = computed(() => fieldError(doc, [...path.value, 'namespace']))
</script>

<template>
  <div class="grid flex-1 grid-cols-2 items-start gap-3">
    <div class="flex flex-col gap-1.5">
      <span class="text-sm font-medium">
        Namespace<span v-if="form.kind === 'ClusterRoleBinding'" class="text-destructive"> *</span>
      </span>
      <SearchSelect
        v-model="namespaceModel" :options="namespaceOptions" allow-typed placeholder="Choose a namespace…"
        data-testid="subject-namespace"
      />
      <p v-if="namespaceError" class="text-xs text-destructive">{{ namespaceError }}</p>
    </div>
    <ObjectPicker :path="[...path, 'name']" label="ServiceAccount" :picker="picker" required />
  </div>
</template>
